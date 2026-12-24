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
// older build than the current one. InstalledVersion and BranchVersion are the game versions players
// see, null for a build the panel has not read.
type updateStatusView struct {
	InstalledBuildID *string    `json:"installed_build_id"`
	PublicBuildID    *string    `json:"public_build_id"`
	Branch           string     `json:"branch"`
	BranchBuildID    *string    `json:"branch_build_id"`
	ObservedAt       *time.Time `json:"observed_at"`
	UpdateAvailable  *bool      `json:"update_available"`
	OlderBuild       *bool      `json:"older_build"`
	InstalledVersion *string    `json:"installed_version"`
	BranchVersion    *string    `json:"branch_version"`
	// WorldFitsInstalled and WorldFitsBranch are whether the installed build, and the head of the branch,
	// read the server's world, null when that is not known.
	WorldFitsInstalled *bool `json:"world_fits_installed"`
	WorldFitsBranch    *bool `json:"world_fits_branch"`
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
	status, err := observeBuild(r.Context(), h.DB, inst)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	v, err := viewUpdateStatus(r.Context(), h.DB, inst, &status)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	builds, world := h.ctl.GameBuilds, h.ctl.GameBuilds.SavedWorld(r.Context(), inst)
	v.WorldFitsInstalled = instance.FitWorld(world, builds.Installed(r.Context(), inst.DataDir).WorldVersion).Known()
	if id := buildToInstall(inst, &status); id != "" {
		v.WorldFitsBranch = instance.FitWorld(world, builds.ToInstall(r.Context(), inst, id).WorldVersion).Known()
	}
	JSON(w, r, http.StatusOK, v)
}

// observeUpdateStatus is inst's installed build against the last successful observation of its
// branch.
func observeUpdateStatus(ctx context.Context, db *store.DB, inst *store.Instance) (updateStatusView, error) {
	status, err := observeBuild(ctx, db, inst)
	if err != nil {
		return updateStatusView{}, err
	}
	return viewUpdateStatus(ctx, db, inst, &status)
}

// viewUpdateStatus renders status with the game versions recorded for its builds.
func viewUpdateStatus(
	ctx context.Context, db *store.DB, inst *store.Instance, status *instance.BuildStatus,
) (v updateStatusView, err error) {
	v = updateStatusView{Branch: inst.GameBranch, UpdateAvailable: status.Available, OlderBuild: status.Older}
	if status.Installed != "" {
		v.InstalledBuildID = &status.Installed
		if v.InstalledVersion, err = gameVersionOf(ctx, db, status.Installed); err != nil {
			return updateStatusView{}, err
		}
	}
	if status.Observed != nil {
		v.PublicBuildID, v.ObservedAt = &status.Observed.BuildID, &status.Observed.ObservedAt
	}
	if status.Head != "" {
		v.BranchBuildID = &status.Head
		if v.BranchVersion, err = gameVersionOf(ctx, db, status.Head); err != nil {
			return updateStatusView{}, err
		}
	}
	return v, nil
}

// observeBuild compares the build inst runs with the last successful update check.
func observeBuild(ctx context.Context, db *store.DB, inst *store.Instance) (instance.BuildStatus, error) {
	var observed instance.PublicBuild
	found, err := db.KVGet(ctx, instance.PublicBuildKey, &observed)
	if err != nil {
		return instance.BuildStatus{}, fmt.Errorf("read the observed public build: %w", err)
	}
	if !found {
		return instance.ObserveBuild(inst, nil), nil
	}
	return instance.ObserveBuild(inst, &observed), nil
}

// headTrustedFor is how long after an update check its branch heads still say what an update installs.
// The check runs every hour, so an older one means checks are failing.
const headTrustedFor = 3 * time.Hour

// buildToInstall is the head of inst's branch when an update would install it, "" when that is not known:
// it was not seen recently, or inst, unpacked from an export, is still to get back the build it had.
func buildToInstall(inst *store.Instance, status *instance.BuildStatus) string {
	if instance.RestorePending(inst.DataDir) || status.Observed == nil ||
		time.Since(status.Observed.ObservedAt) > headTrustedFor {
		return ""
	}
	return status.Head
}

// gameVersionOf is the game version recorded for a build, nil when none is.
func gameVersionOf(ctx context.Context, db *store.DB, buildID string) (*string, error) {
	b, err := db.GameBuild(ctx, buildID)
	if err != nil {
		return nil, fmt.Errorf("read the version of a game build: %w", err)
	}
	return optional(b.GameVersion), nil
}

// newBuildNotification owes an update-available notification when the build just observed is
// not the one already recorded. Nil when there is nothing to say, or no notifier wired.
