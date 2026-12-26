package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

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

	// settling lets one caller at a time settle a rollback's files.
	settling sync.Mutex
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

// sweepPlannedArchive removes what an interrupted stop, restart, setup save or restore left of the archive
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
	s.dropPlannedArchive(ctx, j.ID, *j.InstanceID, plan)
}

// dropPlannedArchive removes the archive plan names for instance id, and its unfinished file, unless a backup
// row names it.
func (s *Recovery) dropPlannedArchive(ctx context.Context, jobID, id string, plan ArchivePlan) {
	root := filepath.Join(instance.BackupsDir(s.DataRoot), id)
	if !fsutil.Within(root, plan.ArchivePath) || filepath.Dir(plan.ArchivePath) != root {
		slog.ErrorContext(ctx, "interrupted job names an archive outside the instance's backups; not removing",
			slog.String("job_id", jobID), slog.String("path", plan.ArchivePath), slog.String("backups_root", root))
		return
	}
	if err := os.Remove(plan.ArchivePath + backup.PartSuffix); err != nil && !os.IsNotExist(err) {
		slog.WarnContext(ctx, "interrupted job: partial archive not removed",
			slog.String("job_id", jobID), slog.Any("error", err))
	}
	row, err := s.DB.BackupByID(ctx, id, plan.ArchiveID)
	if err != nil {
		slog.WarnContext(ctx, "interrupted job: could not check the catalogue, archive left in place",
			slog.String("job_id", jobID), slog.Any("error", err))
		return
	}
	if row != nil {
		return
	}
	if err := os.Remove(plan.ArchivePath); err != nil && !os.IsNotExist(err) {
		slog.WarnContext(ctx, "interrupted job: uncatalogued archive not removed",
			slog.String("job_id", jobID), slog.Any("error", err))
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

// sweepRestoreSwap resolves the worlds folder an interrupted restore left, and returns what its job should
// say, if anything. A restore without a checkpoint had moved nothing, so what is beside the folder is left
// alone.
func (s *Recovery) sweepRestoreSwap(ctx context.Context, j *store.Job) string {
	if j.Checkpoint == nil {
		return ""
	}
	inst := s.swapInstance(ctx, j, "interrupted restore")
	if inst == nil {
		return ""
	}
	return s.sweepWorldSwap(ctx, j, inst, s.restoreSwap(j, inst))
}

// restoreSwap is the swap of inst's worlds that the restore j makes.
func (s *Recovery) restoreSwap(j *store.Job, inst *store.Instance) *worldSwap {
	live := worldsLocalDir(inst)
	return &worldSwap{
		what: "interrupted restore", live: live,
		resolve: func() (string, error) { return backup.RecoverSwapKeeping(live, backup.IsAutoSave) },
		record: func(ctx context.Context) error {
			var payload RestorePayload
			if err := json.Unmarshal([]byte(j.Payload), &payload); err != nil {
				return fmt.Errorf("read the restore's payload: %w", err)
			}
			b, err := s.DB.BackupByID(ctx, inst.ID, payload.BackupID)
			if err != nil {
				return fmt.Errorf("read the restored backup: %w", err)
			}
			return recordRestored(ctx, s.DB, inst.ID, b)
		},
	}
}

// sweepImportSwap resolves the world folder an interrupted import of a 1.0 world left, and returns what its
// job should say, if anything. An import that had not begun to replace it made none of the folders beside
// it, so they are left alone.
func (s *Recovery) sweepImportSwap(ctx context.Context, j *store.Job) string {
	if j.Checkpoint == nil || *j.Checkpoint != importReplacing {
		return ""
	}
	inst := s.swapInstance(ctx, j, "interrupted import")
	if inst == nil || instance.CheckWorldName(inst.WorldName) != nil {
		return ""
	}
	live := importSwapDir(inst)
	return s.sweepWorldSwap(ctx, j, inst, &worldSwap{
		what: "interrupted import", live: live,
		resolve: func() (string, error) { return recoverImport(live) },
		record:  func(ctx context.Context) error { return recordUnplayed(ctx, s.DB, inst.ID) },
	})
}

// newWorldWins reports whether what an interrupted swap leaves at live, once it is resolved, is the new
// world: it is in place with the old one set aside, or ready with nothing in place.
func newWorldWins(live string) bool {
	aside, asideErr := present(live + backup.SupersededSuffix)
	there, liveErr := present(live)
	staged, stagedErr := present(live + backup.StagedSuffix)
	if errors.Join(asideErr, liveErr, stagedErr) != nil {
		return false
	}
	if there {
		return aside
	}
	return staged && backup.StagedIsComplete(live)
}

// parkWithoutWorld puts a server in error whose world an interrupted job left set aside beside live, since
// a start would create an empty one, and returns what to do about it. With nothing set aside it returns "".
func (s *Recovery) parkWithoutWorld(ctx context.Context, inst *store.Instance, live string) (reason string, err error) {
	aside, err := present(live + backup.SupersededSuffix)
	if err != nil || !aside {
		return "", err
	}
	reason = fmt.Sprintf("The panel stopped while this job was running, and the server's world is still set aside "+
		"in %s. Rename that folder to %s before you start the server, which would create an empty world without it.",
		inWorlds(inst, live+backup.SupersededSuffix), filepath.Base(live))
	if state := instance.State(inst.State); state != instance.StateError {
		_, err = instance.SetState(ctx, s.DB, inst.ID, state, instance.StateError)
	}
	return reason, err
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

// worldSwap is the swap of a directory of worlds that an interrupted job left.
type worldSwap struct {
	// what names the interrupted work in the log.
	what string
	// live is the directory the job was replacing.
	live string
	// resolve finishes or undoes the swap and says what it did.
	resolve func() (string, error)
	// record notes what the new world was played with, for when it is the one in place.
	record func(context.Context) error
}

// sweepWorldSwap resolves swap only after proving inst's server is stopped, records the new world when that
// is the one in place afterwards, and parks a server that is left without one. It returns what the job j
// should say when a person has to put the world back, else "".
func (s *Recovery) sweepWorldSwap(
	ctx context.Context, j *store.Job, inst *store.Instance, swap *worldSwap,
) (message string) {
	log := slog.With(slog.String("job_id", j.ID), slog.String("instance_id", inst.ID))
	running, dockerErr := runningInDocker(ctx, s.Runtime, inst)
	if running {
		log.ErrorContext(ctx, swap.what+": the server is running, so the swap is left untouched. "+
			"Stop the container, then resolve the folder and its .new and .old copies by hand",
			slog.String("worlds_dir", swap.live))
		return ""
	}
	record := func() {
		if err := swap.record(ctx); err != nil {
			log.ErrorContext(ctx, swap.what+": its world could not be recorded", slog.Any("error", err))
		}
	}
	wins := newWorldWins(swap.live)
	published, _ := present(swap.live)
	// Resolving removes the folder that shows a published world is the new one, so it is recorded before.
	if wins && published {
		record()
	}
	if dockerErr != nil {
		log.ErrorContext(ctx, swap.what+": could not establish whether the server is stopped, the swap is unresolved",
			slog.Any("error", dockerErr))
	} else if action, err := swap.resolve(); err != nil {
		log.ErrorContext(ctx, swap.what+": the swap could not be resolved", slog.Any("error", err))
	} else {
		log.InfoContext(ctx, "resolved an "+swap.what+": "+action)
	}

	there, err := present(swap.live)
	switch {
	case err != nil:
	case !there:
		message, err = s.parkWithoutWorld(ctx, inst, swap.live)
	case wins && !published:
		record()
	}
	if err != nil {
		log.ErrorContext(ctx, swap.what+": its outcome could not be recorded", slog.Any("error", err))
	}
	return message
}
