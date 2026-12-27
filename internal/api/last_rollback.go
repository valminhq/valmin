package api

import (
	"context"
	"fmt"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// lastRollbackView is the newest rollback of a server, for as long as nothing else has changed the server since.
type lastRollbackView struct {
	// SetupID is the version the server went back to, null when it has been deleted since.
	SetupID    *string   `json:"setup_id"`
	Name       string    `json:"name"`
	FinishedAt time.Time `json:"finished_at"`
	// StartFailed is whether the newest start since then failed.
	StartFailed bool `json:"start_failed"`
	// Undo is the rollback that brings the server back to how it was, null when there is none.
	Undo *rollbackUndoView `json:"undo"`
	// Lost is the parts the rollback changed and Undo cannot bring back, all of them without an Undo.
	Lost []control.NoticePart `json:"lost"`
	// Game is the version's game when the server runs another one and the panel has a copy of it, null otherwise.
	Game *setupGameView `json:"game"`
}

// rollbackUndoView is a rollback of the parts named here to the version SetupID.
type rollbackUndoView struct {
	SetupID string `json:"setup_id"`
	store.RollbackParts
	// WorldBackupID is the world to restore with it, null when the world stays.
	WorldBackupID *string `json:"world_backup_id"`
}

// gameFilesOf says what copy the panel has of a game build.
type gameFilesOf func(build string) control.GameFiles

// lastRollback is the newest rollback of inst, whose versions are rows. It is nil when there was none, when something
// has changed the server since, when its files are not in place yet, and when there is nothing to say about it.
func (h *Instances) lastRollback(
	ctx context.Context, inst *store.Instance, rows []store.SavedSetup, gameFiles gameFilesOf,
) (*lastRollbackView, error) {
	last, err := h.DB.LastRollback(ctx, inst.ID)
	if err != nil || last == nil || inst.UnfinishedRollback != "" {
		return nil, err
	}
	history, err := h.DB.ListJobsForInstance(ctx, inst.ID, "", "", startHistoryRows,
		&store.JobFilter{Kinds: instance.RollbackHistoryKinds()})
	if err != nil {
		return nil, fmt.Errorf("read the jobs since the last rollback: %w", err)
	}
	restore, startFailed := instance.StandingRollback(history, last.JobID)
	if restore == nil {
		return nil, nil
	}
	view := &lastRollbackView{Name: last.SetupName, FinishedAt: *restore.FinishedAt, StartFailed: startFailed}
	if row := versionByID(rows, last.SetupID); row != nil {
		view.SetupID, view.Name = &row.ID, row.Name
		if control.GameToRestore(inst, row) != "" && hasGame(gameFiles, row) {
			game, err := h.gameView(ctx, row.GameBuildID, gameFiles)
			if err != nil {
				return nil, err
			}
			view.Game = &game
		}
	}
	if err := h.undoOf(ctx, inst, last, versionByID(rows, last.UndoSetupID), gameFiles, view); err != nil {
		return nil, err
	}
	if view.Undo == nil && len(view.Lost) == 0 && view.Game == nil && !startFailed {
		return nil, nil
	}
	return view, nil
}

// setupBeforeUpdate is the version that goes back to the game inst ran before its newest game update, nil when rows,
// newest first, hold a later one, when a restore was newer than the update, and when the panel has no copy of that
// game.
func (h *Instances) setupBeforeUpdate(
	ctx context.Context, inst *store.Instance, rows []store.SavedSetup, gameFiles gameFilesOf,
) (*string, error) {
	if len(rows) == 0 || !hasGame(gameFiles, &rows[0]) || control.GameToRestore(inst, &rows[0]) == "" {
		return nil, nil
	}
	update := jobs.KindGameUpdate.String()
	history, err := h.DB.ListJobsForInstance(ctx, inst.ID, "", "", startHistoryRows,
		&store.JobFilter{Kinds: []string{update, jobs.KindSetupRestore.String()}})
	if err != nil {
		return nil, fmt.Errorf("read the last change of the game: %w", err)
	}
	for i := range history {
		// A restore that recorded its version has changed the server, also when its files were put in place later.
		switch j := &history[i]; {
		case j.Status == jobs.StatusSucceeded && j.Kind == update:
			return &rows[0].ID, nil
		case j.Status == jobs.StatusSucceeded, deref(j.Checkpoint) == control.RestoreCommitted:
			return nil, nil
		}
	}
	return nil, nil
}

// undoOf puts into view what brings inst back to how it was before last, with the version before it, and what
// cannot come back. before is nil when no version holds that server.
func (h *Instances) undoOf(
	ctx context.Context, inst *store.Instance, last *store.LastRollback, before *store.SavedSetup,
	gameFiles gameFilesOf, view *lastRollbackView,
) error {
	back := last.Changed
	var world *string
	if before == nil {
		back = store.RollbackParts{}
	} else {
		there, err := h.worldBackupThere(ctx, inst, last)
		if err != nil {
			return err
		}
		back.Game = back.Game && hasGame(gameFiles, before)
		back.World = back.World && there
		if back.World {
			world = &last.WorldBackupID
		}
	}
	view.Lost = lostParts(last.Changed, back)
	if back != (store.RollbackParts{}) {
		view.Undo = &rollbackUndoView{SetupID: before.ID, RollbackParts: back, WorldBackupID: world}
	}
	return nil
}

// lostParts names the parts that changed and are not in back.
func lostParts(changed, back store.RollbackParts) []control.NoticePart {
	lost := []control.NoticePart{}
	for _, part := range []struct {
		name          control.NoticePart
		changed, back bool
	}{
		{control.PartMods, changed.Mods, back.Mods},
		{control.PartConfigs, changed.Configs, back.Configs},
		{control.PartSettings, changed.Settings, back.Settings},
		{control.PartGame, changed.Game, back.Game},
		{control.PartWorld, changed.World, back.World},
	} {
		if part.changed && !part.back {
			lost = append(lost, part.name)
		}
	}
	return lost
}

// versionByID is the version id among rows, nil when it is not there.
func versionByID(rows []store.SavedSetup, id string) *store.SavedSetup {
	for i := range rows {
		if rows[i].ID == id {
			return &rows[i]
		}
	}
	return nil
}

// hasGame reports whether the panel knows the game of the version row and has a copy of it.
func hasGame(gameFiles gameFilesOf, row *store.SavedSetup) bool {
	files := gameFiles(row.GameBuildID)
	return files != "" && files != control.GameFilesMissing
}

// gameView is the game build with its version and the state of its copy.
func (h *Instances) gameView(ctx context.Context, build string, gameFiles gameFilesOf) (setupGameView, error) {
	version, err := gameVersionOf(ctx, h.DB, build)
	return setupGameView{Build: build, GameVersion: version, GameFiles: optional(string(gameFiles(build)))}, err
}

// worldBackupThere reports whether the backup last took of the world can be restored on the world inst has loaded.
func (h *Instances) worldBackupThere(
	ctx context.Context, inst *store.Instance, last *store.LastRollback,
) (bool, error) {
	if last.WorldBackupID == "" || last.WorldName != inst.WorldName {
		return false, nil
	}
	b, err := h.DB.BackupByID(ctx, inst.ID, last.WorldBackupID)
	if err != nil || b == nil {
		return false, err
	}
	return setupBackupAvailable(h.Cfg.Data.Root, b.Path)
}
