package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/store"
)

// The steps a restore tells SetupJobs.Reached of, and last the one of a rollback that has done its restore.
const (
	RestoreUnpacked       = "unpacked"
	RestoreGameCopied     = "game copied"
	RestoreArchivePlanned = "archive planned"
	RestoreWorldArchived  = "world archived"
	RestoreVersionSaved   = "current version saved"
	RestoreWorldUnpacked  = "world unpacked"
	RestoreFilesCopied    = "files copied"
	RestoreJournalWritten = "journal written"
	RestoreFilesReplaced  = "files replaced"
	RestoreFilesFlushed   = "files flushed"
	// RestoreCommitted is also the checkpoint of a restore, and of the rollback it is a step of, once the version is
	// recorded. From there on the restore is only ever finished.
	RestoreCommitted    = "committed"
	RestoreFilesInPlace = "files in place"
	RollbackRestored    = "restored"
)

// StageRestore unpacks the version of sub in its server's rollback folder, with a copy of its game when sub
// restores that, and proves its world backup. It changes nothing the server uses, so the server may run. It
// reserves the space the whole restore takes first, and returns that reservation, which the caller releases.
func (s *SetupJobs) StageRestore(
	ctx context.Context, jh *jobs.Handle, sub *SetupRestoreSubmission,
) (*instance.SpaceReservation, error) {
	snap, err := sub.version()
	if err != nil {
		return nil, err
	}
	need, err := s.spaceFor(sub, &snap)
	if err != nil {
		return nil, err
	}
	space, err := s.Space.Disk.Reserve(sub.Instance.DataDir, need)
	if err != nil {
		return nil, err
	}
	if err := s.stageRestore(ctx, jh, sub, &snap, space); err != nil {
		space.Release()
		return nil, err
	}
	return space, nil
}

// stageRestore is StageRestore once the space is reserved. It leaves reserved what is still to be written.
func (s *SetupJobs) stageRestore(
	ctx context.Context, jh *jobs.Handle, sub *SetupRestoreSubmission, snap *SetupSnapshot,
	space *instance.SpaceReservation,
) error {
	inst, world := sub.Instance, sub.World
	files := restoreFiles{inst}
	if err := files.begin(); err != nil {
		return err
	}
	left, err := copiesSize(inst)
	if err != nil {
		return err
	}
	if world != nil {
		jh.Progress(ctx, 10, "checking the world backup")
		found, err := backup.Verify(world.Path, world.WorldName)
		if err != nil {
			return fmt.Errorf("check the world backup: %w", err)
		}
		left += found.WorldBytes
	}
	message := "unpacking the version"
	if snap.Light && len(snap.Mods) > 0 {
		message = "unpacking the version, and downloading the mods it does not keep"
	}
	jh.Progress(ctx, 12, message)
	artifacts := &setupArtifacts{DataRoot: s.DataRoot, Archives: s.Archives}
	if err := artifacts.stage(ctx, snap, sub.Refs, files.dir()); err != nil {
		return err
	}
	if err := stageSetupConfigs(s.DataRoot, files.dir(), snap); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(files.dir(), "extracted")); err != nil {
		return fmt.Errorf("remove the extracted packages: %w", err)
	}
	unpacked, err := instance.DirSize(files.targetDir())
	if err != nil {
		return fmt.Errorf("measure the unpacked version: %w", err)
	}
	s.reached(RestoreUnpacked)
	if sub.Game == "" {
		return space.Resize(left + unpacked)
	}
	own, err := modsSize(inst)
	if err != nil {
		return err
	}
	if err := s.stageGame(ctx, jh, sub, snap, space, left+own+unpacked); err != nil {
		return err
	}
	// The version is on the new game now, which still lacks the server's own files.
	space.Keep(left + own)
	s.reached(RestoreGameCopied)
	return nil
}

// stageGame copies sub's game into the folder of the new version and puts the unpacked mods and configs of snap on
// it. later is what the restore still writes, those included.
func (s *SetupJobs) stageGame(
	ctx context.Context, jh *jobs.Handle, sub *SetupRestoreSubmission, snap *SetupSnapshot,
	space *instance.SpaceReservation, later int64,
) error {
	inst, next := sub.Instance, restoreFiles{sub.Instance}.next()
	size, _, err := s.Space.game(sub.Game)
	if err != nil {
		return err
	}
	size = s.Space.copied(size, instance.CacheDir(s.DataRoot), inst.DataDir)
	if err := space.Resize(later + size); err != nil {
		return err
	}
	if err := fsutil.MkdirAllExact(instance.ParkedModsDir(next.DataDir)); err != nil {
		return fmt.Errorf("create the folder of the new version: %w", err)
	}
	const from, to = 15, 33
	jh.Progress(ctx, from, "copying the game")
	server := instance.ServerDir(next.DataDir)
	err = instance.CloneBuild(ctx, instance.CacheDir(s.DataRoot), sub.Game, server, func(pct int) {
		space.Keep(later + size*int64(100-pct)/100)
		jh.Progress(ctx, from+(to-from)*pct/100, "copying the game")
	})
	if err != nil {
		return fmt.Errorf("copy the game: %w", err)
	}
	if err := instance.VerifyClonedOwnership(server, s.GameOwner); err != nil {
		return fmt.Errorf("copy the game: %w", err)
	}
	target, err := SetupPaths(snap.Mods, snap.ConfigPaths())
	if err != nil {
		return err
	}
	return ApplySetupPaths(next, restoreFiles{inst}.dir(), nil, target)
}

// reached tells a test that the restore has got to step.
func (s *SetupJobs) reached(step string) {
	if s.Reached != nil {
		s.Reached(step)
	}
}

// setupRestore is one run of a restore job.
type setupRestore struct {
	s       *SetupJobs
	sub     *SetupRestoreSubmission
	payload *SetupJobPayload
	jh      *jobs.Handle
	files   restoreFiles
	plan    setupRestorePlan
	// written are the config revisions, and saved the version of the server as it was, that the commit records.
	written []store.ConfigRevision
	saved   savedVersion
	// world is the ID of the backup taken of the world that was there, "" without one.
	world string
	// final is set when that version could not be saved, so nothing undoes the restore.
	final bool
}

// RunRestore restores sub's version onto its stopped server, and the world in sub.World with it. Everything is
// written beside or with a copy of what it replaces, recorded in one transaction, and then put in place. A
// restore that fails before that transaction changes nothing, and one cut short after it is finished by
// Recovery.SettleRollback.
func (s *SetupJobs) RunRestore(sub *SetupRestoreSubmission, payload *SetupJobPayload) jobs.Runner {
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		run := &setupRestore{s: s, sub: sub, payload: payload, jh: jh, files: restoreFiles{sub.Instance}}
		if err := run.protect(ctx); err != nil {
			return run.undone(ctx, err)
		}
		jh.Progress(ctx, 85, "recording the version")
		if err := run.commit(ctx); err != nil {
			// The transaction may be on the disk although it reported an error.
			inst, readErr := s.DB.InstanceByID(context.WithoutCancel(ctx), sub.Instance.ID)
			if readErr != nil || inst == nil {
				return run.parked("It is not known whether the version was recorded.", err)
			}
			if inst.UnfinishedRollback != jh.ID() {
				return run.undone(ctx, err)
			}
		}
		s.reached(RestoreCommitted)
		return run.complete(ctx)
	}
}

// protect does everything up to the commit: it backs up what the restore replaces, stages the world and
// replaces the files of mods and configs, with a journal to undo it.
func (r *setupRestore) protect(ctx context.Context) error {
	s := r.s
	if r.sub.Rollback == "" {
		space, err := s.StageRestore(ctx, r.jh, r.sub)
		if err != nil {
			return err
		}
		defer space.Release()
	}
	plan, err := s.planRestore(ctx, r.sub)
	if err != nil {
		return err
	}
	r.plan = plan
	if r.sub.Check != nil {
		if err := r.sub.Check(ctx, plan.Instance); err != nil {
			return err
		}
	}
	if err := r.saveCurrent(ctx); err != nil {
		return err
	}
	if r.sub.World != nil {
		r.jh.Progress(ctx, 60, "unpacking the world")
		if err := r.files.stageWorld(r.sub.World); err != nil {
			return err
		}
		s.reached(RestoreWorldUnpacked)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("restore interrupted: %w", err)
	}
	return r.replaceFiles(ctx)
}

// saveCurrent backs up the world when the mods, the game or the world change or the restore keeps it, and captures
// the current setup as the version to go back to. The backup is recorded at once, the version by the commit. A
// version that cannot be captured is logged, and only a failed backup is an error.
func (r *setupRestore) saveCurrent(ctx context.Context) error {
	s, plan := r.s, &r.plan
	before := automaticSetup{
		name: "Before rolling back", createdBy: r.sub.RequestedBy, spare: r.sub.Setup.ID,
		staging: filepath.Join(r.files.dir(), "before"), before: "restore",
	}
	if plan.ModsChanged || r.sub.World != nil || r.sub.Game != "" || r.sub.KeepWorld {
		world, err := r.backUpWorld(ctx)
		if err != nil {
			return err
		}
		before.world = world
		r.world = before.worldID()
	}
	r.jh.Progress(ctx, 55, "saving the current version")
	saved, err := s.saveAutomatic(ctx, r.jh, plan.Instance, &plan.Current, &before)
	if err != nil {
		before.warn(ctx, r.jh, plan.Instance, err)
		r.final = true
	} else if !r.sub.Keep.Mods {
		// A version holds the hashes its files had when it was saved, so the installed ones are compared like that.
		plan.Changed.Mods = !sameMods(saved.mods, plan.Snapshot.Mods)
	}
	r.saved = saved
	s.reached(RestoreVersionSaved)
	return nil
}

// backUpWorld archives the world and records the backup, nil for a server without a world.
func (r *setupRestore) backUpWorld(ctx context.Context) (*store.Backup, error) {
	s, inst := r.s, r.plan.Instance
	// Flushes the job's payload, which names the archive, before the archive is written.
	if err := r.jh.CheckpointDurably(ctx, "backing_up"); err != nil {
		return nil, err
	}
	s.reached(RestoreArchivePlanned)
	r.jh.Progress(ctx, 45, "backing up the world")
	trigger := store.TriggerPreRestore
	if r.plan.ModsChanged || r.sub.Game != "" {
		trigger = store.TriggerPreUpdate
	}
	world, err := s.Worlds.snapshotTo(ctx, inst, trigger, r.payload.ArchivePlan)
	if err != nil {
		return nil, fmt.Errorf("back up the current world: %w", err)
	}
	s.reached(RestoreWorldArchived)
	if world == nil {
		return nil, nil
	}
	world.Kept = r.sub.KeepWorld
	record := joinFinish(keepArchive(ctx, r.jh, s.DB, inst, world), s.linkPending(ctx, r.jh, inst, world))
	if err := s.DB.InTx(ctx, record); err != nil {
		(&Recovery{DB: s.DB, DataRoot: s.DataRoot}).dropPlannedArchive(
			context.WithoutCancel(ctx), r.jh.ID(), inst.ID, r.payload.ArchivePlan)
		return nil, err
	}
	return world, nil
}

// flush puts everything the restore has written so far on the disk.
func (r *setupRestore) flush() error {
	flush := r.s.Flush
	if flush == nil {
		flush = fsutil.SyncFS
	}
	return flush(r.files.inst.DataDir)
}

// replaceFiles copies the files the restore replaces, records them in the journal once the copies are on the
// disk, puts the version's own in their place, and flushes those too. With another game nothing is replaced yet:
// the new folders get the files the server keeps, and take the place of the old ones after the commit.
func (r *setupRestore) replaceFiles(ctx context.Context) error {
	inst, dir, plan := r.plan.Instance, r.files.dir(), &r.plan
	r.jh.Progress(ctx, 65, "saving the current files")
	if err := BackupSetupPaths(inst, dir, plan.Journal); err != nil {
		return err
	}
	written, err := r.s.trackReplacedConfigs(ctx, inst, dir, plan.Journal, plan.Snapshot.ConfigPaths())
	if err != nil {
		return err
	}
	r.written = written
	if r.sub.Game != "" {
		plan.Journal.Whole = true
		if err := r.carryOwnFiles(); err != nil {
			return err
		}
	}
	if err := r.flush(); err != nil {
		return err
	}
	r.s.reached(RestoreFilesCopied)
	// Without a journal nothing is undone, so a server found running keeps its files.
	if err := AssertStopped(ctx, r.s.Runtime, inst); err != nil {
		return err
	}
	plan.Journal.Job = r.jh.ID()
	if err := WriteSetupJournal(dir, plan.Journal); err != nil {
		return err
	}
	r.s.reached(RestoreJournalWritten)
	if r.sub.Game == "" {
		r.jh.Progress(ctx, 80, "replacing mods and config files")
		apply := r.s.Apply
		if apply == nil {
			apply = ApplySetupPaths
		}
		if err := apply(inst, dir, plan.CurrentPaths, plan.TargetPaths); err != nil {
			return err
		}
		r.s.reached(RestoreFilesReplaced)
	}
	if err := r.files.completeWorld(); err != nil {
		return err
	}
	if err := r.flush(); err != nil {
		return err
	}
	r.s.reached(RestoreFilesFlushed)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("restore interrupted: %w", err)
	}
	return AssertStopped(ctx, r.s.Runtime, inst)
}

// carryOwnFiles copies into the new folders the files of the parts that stay, and what no setup manages: files added by
// hand, data that mods wrote, and configs the setups leave out. What the version replaces stays behind.
func (r *setupRestore) carryOwnFiles() error {
	inst, next, current := r.plan.Instance, r.files.next(), r.plan.Managed
	if err := copySetupPaths(inst, next, current.without(r.plan.CurrentPaths)); err != nil {
		return fmt.Errorf("keep the installed files: %w", err)
	}
	added, err := instance.CarryOver(instance.ServerDir(inst.DataDir), instance.ServerDir(next.DataDir),
		func(rel string) bool { return current[SetupRoot{}][rel] })
	if err != nil {
		return fmt.Errorf("keep the files you added: %w", err)
	}
	parked, err := instance.CarryOverAll(instance.ParkedModsDir(inst.DataDir), instance.ParkedModsDir(next.DataDir),
		func(rel string) bool {
			mod, path, _ := strings.Cut(rel, "/")
			return current[SetupRoot{parked: mod}][path]
		})
	if err != nil {
		return fmt.Errorf("keep the files you added to disabled mods: %w", err)
	}
	logCarried(r.jh, &instance.Carried{
		Kept: slices.Concat(added.Kept, parked.Kept), Left: slices.Concat(added.Left, parked.Left),
	})
	return nil
}

// commit records the restored version in one transaction that a power cut does not undo: the mods, settings and
// skips, the game, what the restored world was played with, the version to go back to, and the mark that tells recovery
// to finish the restore rather than undo it.
func (r *setupRestore) commit(ctx context.Context) error {
	id := r.plan.Instance.ID
	mods, launch, policy, err := setupStateRows(id, &r.plan.Snapshot)
	if err != nil {
		return err
	}
	settings := &store.SetupSettings{Launch: launch, Backup: policy}
	if r.sub.Keep.Settings {
		settings = nil
	}
	manager.LogSkips(r.jh, r.plan.Moves)
	r.s.logUnqueued(ctx, r.jh, &r.plan)
	game, err := r.recordGame(ctx)
	if err != nil {
		return err
	}
	steps := joinFinish(
		func(ctx context.Context, tx *sql.Tx) error {
			return txRestoreRows(ctx, tx, &r.plan, mods, settings, r.sub.Keep.Mods)
		},
		func(ctx context.Context, tx *sql.Tx) error { return store.TxRecordConfigRevisions(ctx, tx, r.written) },
		r.recordWorld(),
		// Saving the version to go back to drops old ones, and the game decides which are kept.
		game,
		r.saved.finish,
		func(ctx context.Context, tx *sql.Tx) error {
			for _, job := range []string{r.jh.ID(), r.sub.Rollback} {
				if err := store.TxUpdateJobCheckpoint(ctx, tx, job, RestoreCommitted); err != nil {
					return err
				}
			}
			if err := store.TxSetLastRollback(ctx, tx, id, r.record()); err != nil {
				return err
			}
			return store.TxSetUnfinishedRollback(ctx, tx, id, r.jh.ID())
		},
	)
	return r.s.DB.InDurableTx(ctx, steps)
}

// record is what the server remembers of this restore, for a person to undo it. A world that stays although the game
// may not read it counts as changed, since the game may start a new one in its place.
func (r *setupRestore) record() *store.LastRollback {
	changed := r.plan.Changed
	changed.Game = r.sub.Game != ""
	changed.World = r.sub.World != nil || r.sub.KeepWorld
	return &store.LastRollback{
		JobID: r.jh.ID(), SetupID: r.sub.Setup.ID, SetupName: r.sub.Setup.Name, Changed: changed,
		UndoSetupID: r.saved.id, WorldName: r.plan.Instance.WorldName, WorldBackupID: r.world,
	}
}

// recordGame returns the commit's step that records the restored game, nil without one: its build, the Steam branch
// it came from, and a skip of the newer build it replaces, which updates would bring back otherwise.
func (r *setupRestore) recordGame(ctx context.Context) (func(context.Context, *sql.Tx) error, error) {
	build, inst := r.sub.Game, r.plan.Instance
	if build == "" {
		return nil, nil
	}
	left := installedBuild(inst)
	branch, err := r.s.GameBuilds.branchFor(ctx, inst, build)
	if err != nil {
		return nil, err
	}
	builds := r.s.GameBuilds
	change := gameChange{from: builds.builtFrom(ctx, left), to: builds.builtFrom(ctx, build)}
	back := change.goesBack()
	if back {
		r.jh.Log("updates leave " + gameName(&change.from) + " alone from now on")
	}
	if branch != inst.GameBranch {
		r.jh.Log(fmt.Sprintf("the server now follows the Steam branch %s, which its game came from, instead of %s, "+
			"and the password saved for a branch is gone", branch, inst.GameBranch))
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		if err := store.TxSetInstanceBuildID(ctx, tx, inst.ID, build); err != nil {
			return fmt.Errorf("record the restored game: %w", err)
		}
		if branch != inst.GameBranch {
			if err := store.TxUpdateInstanceBranch(ctx, tx, inst.ID, branch, ""); err != nil {
				return fmt.Errorf("record the branch of the restored game: %w", err)
			}
		}
		if !back {
			return nil
		}
		return store.TxSkipGameBuild(ctx, tx, inst.ID, left)
	}, nil
}

// recordWorld returns the commit's step that records what the restored world was played with, nil without one.
// Mods the backup does not name are taken to be those the world will be played with: the version's, or the server's
// own when they stay.
func (r *setupRestore) recordWorld() func(context.Context, *sql.Tx) error {
	b := r.sub.World
	if b == nil {
		return nil
	}
	played := store.WorldPlayed{ModsFingerprint: b.ModsFingerprint, GameBuild: b.GameBuild}
	if played.ModsFingerprint == "" {
		mods := r.plan.Snapshot.Mods
		if r.sub.Keep.Mods {
			mods = r.plan.Current.Mods
		}
		played.ModsFingerprint = ModsFingerprint(mods)
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetWorldReplaced(ctx, tx, r.sub.Instance.ID, played)
	}
}

// complete puts the recorded version in place, whatever happens to the panel's own shutdown meanwhile.
func (r *setupRestore) complete(ctx context.Context) jobs.Outcome {
	ctx = context.WithoutCancel(ctx)
	r.jh.Progress(ctx, 90, "putting the version in place")
	left, err := "", r.files.mayMove(ctx, r.s.Runtime, true)
	if err == nil {
		left, err = r.files.finish()
	}
	if err != nil {
		return r.parked("The version is restored, but its files are not all in place.", err)
	}
	r.s.reached(RestoreFilesInPlace)
	message := restoredMessage(r.sub)
	if r.final {
		message += "; it cannot be undone, because the version before it could not be saved"
	}
	if left != "" {
		message += "; the worlds it replaced could not be deleted, so delete " + left + " before the next restore"
	}
	r.jh.Progress(ctx, 100, message)
	return jobs.Outcome{Status: jobs.StatusSucceeded, OnFinish: func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetUnfinishedRollback(ctx, tx, r.sub.Instance.ID, "")
	}}
}

// restoredMessage says what sub put back.
func restoredMessage(sub *SetupRestoreSubmission) string {
	var parts []string
	add := func(part NoticePart, restored bool) {
		if restored {
			parts = append(parts, string(part))
		}
	}
	whole := !sub.Keep.Mods && !sub.Keep.Configs
	add("version", whole)
	add(PartMods, !whole && !sub.Keep.Mods)
	add(PartConfigs, !whole && !sub.Keep.Configs)
	add(PartSettings, !whole && !sub.Keep.Settings)
	add(PartGame, sub.Game != "")
	add(PartWorld, sub.World != nil)
	switch n := len(parts); n {
	case 0:
		return "nothing had to be restored"
	case 1:
		return parts[0] + " restored"
	default:
		return strings.Join(parts[:n-1], ", ") + " and " + parts[n-1] + " restored"
	}
}

// undone puts back what the restore replaced and reports cause.
func (r *setupRestore) undone(ctx context.Context, cause error) jobs.Outcome {
	// An unfinished earlier restore is not this one's to undo.
	if !errors.Is(cause, errUnsettled) {
		err := r.files.mayMove(context.WithoutCancel(ctx), r.s.Runtime, false)
		if err == nil {
			err = r.files.undo()
		}
		if err != nil {
			return r.parked("The restore failed, and the files it had replaced could not be put back.",
				errors.Join(cause, err))
		}
	}
	what := unchangedStopped
	if errors.Is(cause, instance.ErrServerRunning) {
		what = unchanged
	}
	r.jh.Progress(context.WithoutCancel(ctx), 100, "nothing was changed")
	return jobs.Outcome{
		Status: jobs.StatusFailed, ErrorCode: failureCode(cause).String(),
		Error: what + reason(cause),
	}
}

// parked leaves the server in error until its files are settled, which the panel's check does.
func (r *setupRestore) parked(what string, cause error) jobs.Outcome {
	return jobs.Outcome{
		Status: jobs.StatusFailed, ErrorCode: errcode.Internal.String(),
		Error:    what + " Choose Check this server to try again." + reason(cause),
		OnFinish: finishToError(r.sub.Instance.ID, instance.StateStopped),
	}
}

// How a restore that changed nothing leaves the server.
const (
	unchanged        = "Nothing was changed."
	unchangedStopped = "Nothing was changed, and the server is stopped."
	unchangedRunning = "Nothing was changed, and the server keeps running."
)

// reason is the end of a message that gives err as the reason for what it says.
func reason(err error) string { return " Reason: " + err.Error() }
