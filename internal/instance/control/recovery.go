package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// Recovery resolves filesystem work left by interrupted instance jobs.
type Recovery struct {
	DB       *store.DB
	Runtime  runtime.Runtime
	DataRoot string
}

// sweepImportStaging removes an interrupted world upload's staging tree.
func (s *Recovery) sweepImportStaging(ctx context.Context, j *store.Job) {
	var payload WorldImportPayload
	if err := json.Unmarshal([]byte(j.Payload), &payload); err != nil {
		slog.WarnContext(ctx, "interrupted import: payload unreadable, staging left in place",
			slog.String("job_id", j.ID), slog.Any("error", err))
		return
	}
	if payload.StagingDir == "" {
		return
	}
	root := instance.ImportStagingRoot(s.DataRoot)
	if !fsutil.Within(root, payload.StagingDir) {
		slog.ErrorContext(ctx, "interrupted import names a staging directory outside the staging root; not removing",
			slog.String("job_id", j.ID), slog.String("staging_dir", payload.StagingDir),
			slog.String("staging_root", root))
		return
	}
	if err := os.RemoveAll(payload.StagingDir); err != nil {
		slog.WarnContext(ctx, "interrupted import: staging directory not removed",
			slog.String("job_id", j.ID), slog.String("staging_dir", payload.StagingDir),
			slog.Any("error", err))
		return
	}
	slog.InfoContext(ctx, "removed the staging directory of an interrupted import",
		slog.String("job_id", j.ID), slog.String("staging_dir", payload.StagingDir))
}

// sweepBackupPart removes the unpublished part file of an interrupted backup.
func (s *Recovery) sweepBackupPart(ctx context.Context, j *store.Job) {
	var payload BackupPayload
	if err := json.Unmarshal([]byte(j.Payload), &payload); err != nil || payload.Dest == "" {
		return
	}
	root := instance.BackupsDir(s.DataRoot)
	if !fsutil.Within(root, payload.Dest) {
		slog.ErrorContext(ctx, "interrupted backup names an archive outside the backups root; not removing",
			slog.String("job_id", j.ID), slog.String("dest", payload.Dest),
			slog.String("backups_root", root))
		return
	}
	if err := os.Remove(payload.Dest + backup.PartSuffix); err != nil && !os.IsNotExist(err) {
		slog.WarnContext(ctx, "interrupted backup: partial archive not removed",
			slog.String("job_id", j.ID), slog.Any("error", err))
	}
}

// sweepPlannedArchive removes what an interrupted stop, restart or setup save left of the archive
// it planned: the partial file, and the published file when no catalogue row names it, which is a
// job that died between writing the archive and committing its row. It acts on the one path the job's payload
// names, and only directly inside the instance's own backup directory, where the panel writes it.
// A row it cannot read leaves the file where it is.
func (s *Recovery) sweepPlannedArchive(ctx context.Context, j *store.Job) {
	if j.InstanceID == nil || *j.InstanceID == "" {
		return
	}
	var plan ArchivePlan
	if err := json.Unmarshal([]byte(j.Payload), &plan); err != nil || plan.ArchivePath == "" || plan.ArchiveID == "" {
		return
	}
	root := filepath.Join(instance.BackupsDir(s.DataRoot), *j.InstanceID)
	if !fsutil.Within(root, plan.ArchivePath) || filepath.Dir(plan.ArchivePath) != root {
		slog.ErrorContext(ctx, "interrupted job names an archive outside the instance's backups; not removing",
			slog.String("job_id", j.ID), slog.String("path", plan.ArchivePath), slog.String("backups_root", root))
		return
	}
	if err := os.Remove(plan.ArchivePath + backup.PartSuffix); err != nil && !os.IsNotExist(err) {
		slog.WarnContext(ctx, "interrupted job: partial archive not removed",
			slog.String("job_id", j.ID), slog.Any("error", err))
	}
	row, err := s.DB.BackupByID(ctx, *j.InstanceID, plan.ArchiveID)
	if err != nil {
		slog.WarnContext(ctx, "interrupted job: could not check the catalogue, archive left in place",
			slog.String("job_id", j.ID), slog.Any("error", err))
		return
	}
	if row != nil {
		return
	}
	if err := os.Remove(plan.ArchivePath); err != nil && !os.IsNotExist(err) {
		slog.WarnContext(ctx, "interrupted job: uncatalogued archive not removed",
			slog.String("job_id", j.ID), slog.Any("error", err))
	}
}

// sweepCloneStaging removes an unpublished clone archive and resolves its world swap.
func (s *Recovery) sweepCloneStaging(ctx context.Context, j *store.Job) {
	if j.InstanceID == nil {
		return
	}
	var payload ClonePayload
	if err := json.Unmarshal([]byte(j.Payload), &payload); err == nil && payload.ArchivePath != "" {
		root := filepath.Join(instance.BackupsDir(s.DataRoot), *j.InstanceID)
		if fsutil.Within(root, payload.ArchivePath) {
			if err := os.Remove(payload.ArchivePath + backup.PartSuffix); err != nil && !os.IsNotExist(err) {
				slog.WarnContext(ctx, "interrupted clone: partial archive not removed",
					slog.String("job_id", j.ID), slog.Any("error", err))
			}
		}
	}
	destination, err := s.DB.InstanceByID(ctx, *j.InstanceID)
	if err != nil || destination == nil {
		return
	}
	if action, err := backup.RecoverSwap(instance.WorldsDir(destination.DataDir)); err != nil {
		slog.ErrorContext(ctx, "interrupted clone: destination world swap unresolved",
			slog.String("job_id", j.ID), slog.Any("error", err))
	} else if action != "no restore swap was in progress" {
		slog.InfoContext(ctx, "recovered interrupted clone world swap",
			slog.String("job_id", j.ID), slog.String("action", action))
	}
}

// sweepUpdateSwap resolves the server tree after an interrupted game update.
func (s *Recovery) sweepUpdateSwap(ctx context.Context, j *store.Job) {
	if j.InstanceID == nil {
		return
	}
	inst, err := s.DB.InstanceByID(ctx, *j.InstanceID)
	if err != nil || inst == nil {
		slog.ErrorContext(ctx, "interrupted game update: instance unreadable, the swap is unresolved",
			slog.String("job_id", j.ID), slog.Any("error", err))
		return
	}
	staged := instance.StagedBuildID(inst.DataDir)
	action, err := instance.RecoverUpdate(inst.DataDir)
	if err != nil {
		slog.ErrorContext(ctx, "interrupted game update: the swap could not be resolved",
			slog.String("job_id", j.ID), slog.String("instance_id", inst.ID),
			slog.String("staged_build_id", staged), slog.Any("error", err))
		return
	}
	slog.InfoContext(ctx, "resolved an interrupted game update: "+action,
		slog.String("job_id", j.ID), slog.String("instance_id", inst.ID),
		slog.String("staged_build_id", staged))
}

// sweepRestoreSwap resolves the worlds folder an interrupted restore left.
func (s *Recovery) sweepRestoreSwap(ctx context.Context, j *store.Job) {
	if inst := s.swapInstance(ctx, j, "interrupted restore"); inst != nil {
		live := filepath.Join(instance.WorldsDir(inst.DataDir), instance.WorldsLocalDir)
		s.sweepWorldSwap(ctx, j, inst, "interrupted restore", live, func() (string, error) {
			return backup.RecoverSwapKeeping(live, backup.IsAutoSave)
		})
	}
}

// sweepImportSwap resolves the world folder an interrupted import of a 1.0 world left. An import that had
// not begun to replace it made none of the folders beside it, so they are left alone. A server whose world
// is still set aside afterwards is parked in error, since a start would create an empty one.
func (s *Recovery) sweepImportSwap(ctx context.Context, j *store.Job) {
	if j.Checkpoint == nil || *j.Checkpoint != importReplacing {
		return
	}
	inst := s.swapInstance(ctx, j, "interrupted import")
	if inst == nil || instance.CheckWorldName(inst.WorldName) != nil {
		return
	}
	live := importSwapDir(inst)
	imported := importedWorldWins(live)
	if running := s.sweepWorldSwap(ctx, j, inst, "interrupted import", live, func() (string, error) {
		return recoverImport(live)
	}); running {
		return
	}
	there, err := present(live)
	if err != nil {
		slog.ErrorContext(ctx, "interrupted import: could not look for the server's world",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
		return
	}
	if there {
		if imported {
			s.recordUnplayed(ctx, inst.ID)
		}
		return
	}
	s.parkWithoutWorld(ctx, j, inst)
}

// importedWorldWins reports whether the world an interrupted import leaves at live, once its swap is
// resolved, is the imported one: the old world is set aside, and the new one in place or ready to be.
func importedWorldWins(live string) bool {
	aside, asideErr := present(live + backup.SupersededSuffix)
	there, liveErr := present(live)
	staged, stagedErr := present(live + backup.StagedSuffix)
	if errors.Join(asideErr, liveErr, stagedErr) != nil {
		return false
	}
	return aside && (there || staged && backup.StagedIsComplete(live))
}

// recordUnplayed forgets what the world an interrupted import replaced was played with.
func (s *Recovery) recordUnplayed(ctx context.Context, instanceID string) {
	if err := s.DB.InTx(ctx, unplayedWorld(ctx, s.DB, instanceID)); err != nil {
		slog.ErrorContext(ctx, "interrupted import: the replaced world's mods and game are still recorded",
			slog.String("instance_id", instanceID), slog.Any("error", err))
	}
}

// parkWithoutWorld puts a server in error whose world an interrupted import left set aside, and says so
// on the job j.
func (s *Recovery) parkWithoutWorld(ctx context.Context, j *store.Job, inst *store.Instance) {
	aside, err := present(importSwapDir(inst) + backup.SupersededSuffix)
	if err != nil || !aside {
		return
	}
	reason := fmt.Sprintf("The panel stopped while this job was running, and the server's world is still set aside "+
		"in %s. Rename that folder to %s before you start the server, which would create an empty world without it.",
		filepath.Join(instance.WorldsLocalDir, inst.WorldName+backup.SupersededSuffix), inst.WorldName)
	_, err = instance.SetState(ctx, s.DB, inst.ID, instance.StateStopped, instance.StateError)
	if err := errors.Join(err, s.DB.SetJobError(ctx, j.ID, reason)); err != nil {
		slog.ErrorContext(ctx, "interrupted import: the server has no world and could not be parked",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
	}
}

// recoverImport resolves the swap of an import that had begun to replace live. With nothing set aside
// nothing was replaced, so what the import staged is discarded.
func recoverImport(live string) (string, error) {
	aside, err := present(live + backup.SupersededSuffix)
	if err != nil {
		return "", err
	}
	if !aside {
		if err := backup.DiscardStaged(live); err != nil {
			return "", fmt.Errorf("discard the staged world: %w", err)
		}
		return "discarded what it had staged", nil
	}
	action, err := backup.RecoverSwap(live)
	if err != nil {
		return "", fmt.Errorf("finish the import's swap: %w", err)
	}
	return action, nil
}

// swapInstance reads the instance of an interrupted job that swaps a world, nil when there is none.
func (s *Recovery) swapInstance(ctx context.Context, j *store.Job, what string) *store.Instance {
	if j.InstanceID == nil {
		return nil
	}
	inst, err := s.DB.InstanceByID(ctx, *j.InstanceID)
	if err != nil || inst == nil {
		slog.ErrorContext(ctx, what+": instance unreadable, the swap is unresolved",
			slog.String("job_id", j.ID), slog.Any("error", err))
		return nil
	}
	return inst
}

// sweepWorldSwap runs resolve on the swap of the directory live only after proving inst's server is
// stopped, and reports whether it was found running. what names the interrupted work in the log.
func (s *Recovery) sweepWorldSwap(
	ctx context.Context, j *store.Job, inst *store.Instance, what, live string, resolve func() (string, error),
) (running bool) {
	log := slog.With(slog.String("job_id", j.ID), slog.String("instance_id", inst.ID))
	running, err := runningInDocker(ctx, s.Runtime, inst)
	if err != nil {
		log.ErrorContext(ctx, what+": could not establish whether the server is stopped, the swap is unresolved",
			slog.Any("error", err))
		return false
	}
	if running {
		log.ErrorContext(ctx, what+": the server is running, so the swap is left untouched. "+
			"Stop the container, then resolve the folder and its .new and .old copies by hand",
			slog.String("worlds_dir", live))
		return true
	}
	action, err := resolve()
	if err != nil {
		log.ErrorContext(ctx, what+": the swap could not be resolved", slog.Any("error", err))
		return false
	}
	log.InfoContext(ctx, "resolved an "+what+": "+action)
	return false
}
