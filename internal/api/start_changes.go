package api

import (
	"context"
	"fmt"
	"time"

	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

const (
	// startHistoryRows bounds the jobs read to explain a start, and the config saves.
	startHistoryRows = 200
	// maxStartChanges bounds each list of changes a diagnosis carries.
	maxStartChanges = 10
)

// startChangesView is what changed on a server before a start that went wrong.
type startChangesView struct {
	// Jobs are the mod changes, game updates and setup restores, newest first.
	Jobs []jobView `json:"jobs"`
	// Configs are the config files saved in the panel, newest first; empty for a caller who may
	// not read them.
	Configs []configEditView `json:"configs"`
	// More counts the changes left out of both lists.
	More int `json:"more"`
	// StartedSince is whether the server already started once with these changes.
	StartedSince bool `json:"started_since"`
	// ChangedAfter is whether something changed after the start, so it may no longer apply.
	ChangedAfter bool `json:"changed_after"`
	// Undo is the version to roll back to, null when none was saved, when only the game changed or
	// when the caller may not roll back to one.
	Undo *undoView `json:"undo"`
}

// configEditView is one config file saved in the panel, by its newest save.
type configEditView struct {
	File    string    `json:"file"`
	SavedAt time.Time `json:"saved_at"`
	SavedBy string    `json:"saved_by"`
}

// undoView names a saved setup to roll back to.
type undoView struct {
	SetupID string `json:"setup_id"`
	Name    string `json:"name"`
	// Partial is whether some of the changes are older than the setup, so rolling back keeps them.
	Partial bool `json:"partial"`
}

// startChanges is what u may see of what changed on instance id before the start that began at
// boot, nil when no change is on record or no start is known. history holds the instance's jobs, newest first.
func (h *Instances) startChanges(
	ctx context.Context, u *store.User, id string, history []store.Job, boot time.Time,
) (*startChangesView, error) {
	if boot.IsZero() {
		return nil, nil
	}
	var edits []store.ConfigRevision
	if h.Authz.Can(ctx, u, authz.ConfigRead, id) {
		var err error
		if edits, err = h.DB.ConfigEditsSince(
			ctx,
			id,
			boot.Add(-instance.ChangeHistoryAge),
			startHistoryRows,
		); err != nil {
			return nil, fmt.Errorf("read the config edits before a start: %w", err)
		}
	}
	changes := instance.ChangesBeforeStart(history, edits, boot)
	if changes == nil {
		return nil, nil
	}
	shownJobs := changes.Jobs[:min(len(changes.Jobs), maxStartChanges)]
	shownConfigs := changes.Configs[:min(len(changes.Configs), maxStartChanges)]
	view := &startChangesView{
		Configs:      make([]configEditView, 0, len(shownConfigs)),
		More:         len(changes.Jobs) - len(shownJobs) + len(changes.Configs) - len(shownConfigs),
		StartedSince: changes.StartedSince, ChangedAfter: changes.ChangedAfter,
	}
	var err error
	if view.Jobs, err = jobViewsNamed(ctx, h.DB, shownJobs); err != nil {
		return nil, err
	}
	for i := range shownConfigs {
		c := &shownConfigs[i]
		view.Configs = append(view.Configs, configEditView{
			File: c.File, SavedAt: c.CreatedAt, SavedBy: c.UserName,
		})
	}
	if !h.canSeeSetups(ctx, u, id) {
		return view, nil
	}
	versions, err := h.DB.ListSetups(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read the versions before a start: %w", err)
	}
	if v, partial := changes.UndoVersion(versions); v != nil {
		view.Undo = &undoView{SetupID: v.ID, Name: v.Name, Partial: partial}
	}
	return view, nil
}
