package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// updateStatusView compares the installed build with the head of the instance's branch.
// BranchBuildID is null for a branch Steam does not list, a password branch, and so are
// UpdateAvailable and OlderBuild. OlderBuild is whether the update would install an
// older build than the current one.
type updateStatusView struct {
	InstalledBuildID *string    `json:"installed_build_id"`
	PublicBuildID    *string    `json:"public_build_id"`
	Branch           string     `json:"branch"`
	BranchBuildID    *string    `json:"branch_build_id"`
	ObservedAt       *time.Time `json:"observed_at"`
	UpdateAvailable  *bool      `json:"update_available"`
	OlderBuild       *bool      `json:"older_build"`
}

// updateStatus reports the last successful observation; failed checks never replace it.
func (h *Instances) updateStatus(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	v, err := observeUpdateStatus(r.Context(), h.DB, inst)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, v)
}

// observeUpdateStatus is inst's installed build against the last successful observation of its
// branch.
func observeUpdateStatus(ctx context.Context, db *store.DB, inst *store.Instance) (updateStatusView, error) {
	var observed instance.PublicBuild
	found, err := db.KVGet(ctx, instance.PublicBuildKey, &observed)
	if err != nil {
		return updateStatusView{}, fmt.Errorf("read the observed public build: %w", err)
	}
	var last *instance.PublicBuild
	if found {
		last = &observed
	}
	status := instance.ObserveBuild(inst, last)
	v := updateStatusView{Branch: inst.GameBranch, UpdateAvailable: status.Available, OlderBuild: status.Older}
	if status.Installed != "" {
		v.InstalledBuildID = &status.Installed
	}
	if status.Observed != nil {
		v.PublicBuildID, v.ObservedAt = &status.Observed.BuildID, &status.Observed.ObservedAt
	}
	if status.Head != "" {
		v.BranchBuildID = &status.Head
	}
	return v, nil
}

// newBuildNotification owes an update-available notification when the build just observed is
// not the one already recorded. Nil when there is nothing to say, or no notifier wired.
