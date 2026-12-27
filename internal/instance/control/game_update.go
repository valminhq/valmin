package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/config"
	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// Checkpoints of a game_update job, in order. Past updateSwapStarted the live server
// directory is being replaced, so recovery finishes the job rather than discarding it.
const (
	updatePreBackupTaken = "pre_backup_taken"
	updateBuildCached    = "build_cached"
	updateCloned         = "cloned"
	updateModsReplayed   = "mods_replayed"
	updateVersionReady   = "version_ready"
	updateSwapStarted    = "swap_started"
)

var ErrModdedNotConfirmed = errors.New("modded instance was not confirmed for a game update")

func ConfirmModded(inst *store.Instance, confirmed bool) error {
	if confirmed {
		return nil
	}
	modded, err := instance.HasDoorstop(inst.DataDir)
	if err != nil {
		return fmt.Errorf("check whether instance %s is modded: %w", inst.ID, err)
	}
	if modded {
		return ErrModdedNotConfirmed
	}
	return nil
}

// GameUpdater builds a replacement server tree and commits its swap.
type GameUpdater struct {
	DB      *store.DB
	Keeper  *crypto.Keeper
	Engine  *jobs.Engine
	Runtime runtime.Runtime
	Builds  *instance.BuildCache
	Config  *config.Config
	// Setups archives the world before an update, for the setups waiting for one too.
	Setups *SetupJobs
	// Installer replays installed mods onto the new server. Nil refuses to update a modded
	// instance's files rather than drop its mods.
	Installer *manager.Installer
	// GameBuilds records what a fetched build states about itself.
	GameBuilds *GameBuilds
	// Space is where its jobs reserve the disk space they are going to use.
	Space *JobSpace
}

// setAsideGame is where an update sets the replaced game aside, as messages name it.
const setAsideGame = "server" + backup.SupersededSuffix + " in this server's data folder"

// Check returns an InTheWayError when something has the name an update of inst sets the replaced game aside
// under. It changes nothing, so it also runs before a server is stopped for the update.
func (g *GameUpdater) Check(inst *store.Instance) error {
	live := instance.ServerDir(inst.DataDir)
	found, err := present(live + backup.SupersededSuffix)
	if err != nil || !found {
		return err
	}
	return &InTheWayError{
		Folder: setAsideGame, Replacing: "the game", Advice: setAsideAdvice(live, "the game"),
	}
}

func cancelled(ctx context.Context, jh *jobs.Handle) bool {
	return ctx.Err() != nil || jh.CancelRequested(ctx)
}

// updatePhase is one step of the update and the checkpoint that records having finished it.
// A table rather than a run of if-blocks, so the order the phases run in and the order 12 §9.4
// fixes for the checkpoints are the same list.
type updatePhase struct {
	progress   int
	message    string
	checkpoint string
	// left is what the later phases still write, but for the download.
	left int64
	do   func() error
}

// gameUpdateRun is one run's mutable state. The phases are methods on it rather than closures
// over the runner, so each is readable on its own and the runner is just the order they go in.
type gameUpdateRun struct {
	g        *GameUpdater
	inst     *store.Instance
	cacheDir string
	// setupName names the automatic setup saved before the swap, "" to name it after the game, on behalf
	// of requestedBy.
	setupName, requestedBy string
	// world is the backup taken before the update, nil for a server with no world yet.
	world *store.Backup
	// change is the build the server runs and the one it gets, and lastCopy whether the panel holds no copy
	// of the one it loses.
	change   gameChange
	lastCopy bool
	// version is the setup that holds the server as the old game left it, and unsaved why there is none.
	version savedVersion
	unsaved error
	// allowNewWorld installs a build that cannot read the server's world.
	allowNewWorld bool
	// allowSkipped installs a build the server skips.
	allowSkipped bool
	// pinned is the build the update must install, or "" for the branch's current one.
	pinned string
	// buildID is the build the fetch resolved, carried to the clone and to the Finish
	// transaction that records what the instance now runs.
	buildID string
	// need is what each stage writes, and space what is reserved of it.
	need  updateSpace
	space *instance.SpaceReservation
	// restoring is set for an instance unpacked from an installation export, whose server/
	// holds only the files the export kept.
	restoring bool
}

// takeArchive backs up the world as the current game left it and records the backup at once: a failure or a
// panel that stops is when it is needed most. A server with no world yet has nothing to protect and updates
// without a backup.
func (r *gameUpdateRun) takeArchive(ctx context.Context, jh *jobs.Handle) error {
	world, err := r.g.Setups.archiveWorld(ctx, jh, r.inst)
	if err != nil {
		return fmt.Errorf("back up the world before updating: %w", err)
	}
	if world.finish != nil {
		written := world.row.ID
		if err := r.g.DB.InTx(ctx, world.finish); err != nil {
			removeArchive(ctx, world.row)
			return fmt.Errorf("record the backup taken before updating: %w", err)
		}
		dropUnrecorded(ctx, world.row, written)
	}
	r.world = world.row
	return nil
}

// compareGames notes which build the server runs, which one it gets, and whether the panel can still install
// the one it loses. A server being rebuilt has no game to lose.
func (r *gameUpdateRun) compareGames(ctx context.Context) {
	installed, err := instance.InstalledBuildID(r.inst.DataDir)
	if err != nil {
		installed = deref(r.inst.GameBuildID)
	}
	if instance.KnownBuildID(installed) {
		r.change.from = r.g.GameBuilds.recorded(ctx, installed)
		r.change.from.BuildID = installed
	}
	r.change.to = r.g.GameBuilds.recorded(ctx, r.buildID)
	r.change.to.BuildID = r.buildID
	r.lastCopy = r.inst.TestOf == nil && !r.restoring && r.change.from.BuildID != "" &&
		!instance.BuildCached(r.cacheDir, r.change.from.BuildID)
}

// captureVersion captures the server as the old game leaves it as an automatic setup, for commitVersion to
// save, whatever the server saves before mod changes. A setup that cannot be captured does not stop the
// update. A test copy and a server being rebuilt save none.
func (r *gameUpdateRun) captureVersion(ctx context.Context, jh *jobs.Handle) {
	if r.restoring || r.inst.TestOf != nil {
		return
	}
	setup := &automaticSetup{
		name: r.setupName, createdBy: r.requestedBy, before: "update", world: r.world, prunesLater: true,
	}
	if setup.name == "" {
		setup.name = r.change.setupName()
	}
	if r.version, r.unsaved = r.capture(ctx, jh, setup); r.unsaved != nil {
		setup.warn(ctx, jh, r.inst, r.unsaved)
	}
}

// capture stores the bytes setup needs and returns the setup to save. It stages beside the new game, which the
// job clears as it ends, and recovery when the job was cut short.
func (r *gameUpdateRun) capture(ctx context.Context, jh *jobs.Handle, setup *automaticSetup) (savedVersion, error) {
	snap, err := (&SetupState{DB: r.g.DB}).Capture(ctx, r.inst)
	if err != nil {
		return savedVersion{}, err
	}
	snap.Light = r.inst.SetupBeforeUpdate == string(SetupBeforeUpdateLight)
	setup.staging = filepath.Join(instance.UpdateStaging(r.inst.DataDir), "setup")
	return r.g.Setups.saveAutomatic(ctx, jh, r.inst, &snap, setup)
}

// commitVersion saves the captured setup, so that a power cut after the swap leaves it in the list. The swap
// follows whatever happens to ctx, and so does this. One that cannot be saved does not stop the update.
func (r *gameUpdateRun) commitVersion(ctx context.Context, jh *jobs.Handle) {
	if r.version.finish == nil {
		return
	}
	if r.unsaved = r.g.DB.InDurableTx(context.WithoutCancel(ctx), r.version.finish); r.unsaved != nil {
		(&automaticSetup{before: "update"}).warn(ctx, jh, r.inst, r.unsaved)
	}
}

// fetchBuild puts the build to install in the cache: the pinned one, or the instance's
// branch's current one, under the build id the downloaded bytes declare rather than the one
// the lookup returned. Retries and the download's size are reported on jh.
func (r *gameUpdateRun) fetchBuild(ctx context.Context, jh *jobs.Handle) error {
	password, err := DecryptBranchPassword(ctx, r.g.DB, r.g.Keeper, r.inst.ID)
	if err != nil {
		return err
	}
	in := &instance.BuildCacheInput{
		Runtime:        r.g.Runtime,
		Image:          r.g.Config.Game.SteamCMDImage,
		CacheDir:       r.cacheDir,
		HostCacheDir:   instance.CacheDir(r.g.Config.Data.HostRoot),
		HostDataRoot:   r.g.Config.Data.HostRoot,
		Branch:         r.inst.GameBranch,
		BranchPassword: password,
		Report: func(attempt, of int, err error) {
			jh.Log(fmt.Sprintf("steamcmd attempt %d of %d failed (%v); retrying", attempt, of, err))
			jh.Progress(ctx, 15, fmt.Sprintf("retrying download (attempt %d of %d)", attempt+1, of))
		},
		Progress: func(message string) { jh.Progress(ctx, 15, message) },
		Written:  r.need.written(r.space),
	}
	// A restore installs the build the server ran when the export carried it.
	if r.restoring && r.pinned == "" && r.inst.GameBuildID != nil &&
		instance.BuildCached(r.cacheDir, *r.inst.GameBuildID) {
		r.pinned = *r.inst.GameBuildID
	}
	if r.pinned != "" {
		return r.fetchPinned(ctx, in)
	}
	buildID, err := r.g.Builds.Branch(ctx, in)
	if err != nil {
		return fmt.Errorf("fetch the current build: %w", err)
	}
	r.buildID = buildID
	return nil
}

// fetchPinned takes the pinned build from the cache. A build that has left the cache would be
// downloaded as the branch's current one, so any other build id than the pinned one fails.
func (r *gameUpdateRun) fetchPinned(ctx context.Context, in *instance.BuildCacheInput) error {
	in.BuildID = r.pinned
	buildID, err := r.g.Builds.Ensure(ctx, in)
	if err != nil {
		return fmt.Errorf("fetch build %s: %w", r.pinned, err)
	}
	if buildID != r.pinned {
		return fmt.Errorf("build %s is no longer cached and the branch now serves build %s", r.pinned, buildID)
	}
	r.buildID = buildID
	return nil
}

// checkBuild refuses the fetched build when the server skips it or it cannot read the server's world, but for
// what the submission allows. A rebuild puts back the game the server had, and its start is checked.
func (r *gameUpdateRun) checkBuild(ctx context.Context, jh *jobs.Handle) error {
	if r.restoring {
		return nil
	}
	if !r.allowSkipped {
		skips, err := r.g.DB.UpdateSkips(ctx, r.inst.ID)
		if err != nil {
			return err
		}
		if skips.Build(r.buildID) {
			return &BuildSkippedError{BuildID: r.buildID}
		}
	}
	if r.allowNewWorld {
		jh.Log("an administrator confirmed this update, so the build was not checked against the world")
		return nil
	}
	return r.g.GameBuilds.CheckUpdate(ctx, r.inst, r.buildID)
}

// cloneBuild stages the replacement tree beside the live one and asserts A3/A4: the clone
// must already belong to uid 10000, and is never chown'd into place, since a defensive chown
// masks a clone that ran as the wrong user (Q14).
func (r *gameUpdateRun) cloneBuild(ctx context.Context) error {
	var report func(int)
	if r.need.clone > 0 {
		report = func(pct int) { r.space.Keep(r.need.clone*int64(100-pct)/100 + r.need.mods) }
	}
	if err := instance.StageUpdate(ctx, r.inst.DataDir, r.cacheDir, r.buildID, report); err != nil {
		return fmt.Errorf("stage build %s: %w", r.buildID, err)
	}
	if err := instance.VerifyClonedOwnership(
		instance.StagedServerDir(r.inst.DataDir), instance.WantCloneUID); err != nil {
		return fmt.Errorf("verify the staged clone: %w", err)
	}
	return nil
}

// phases is the update in the order 12 §9.4 fixes, so that order and the checkpoints that
// record it are one list rather than two things to keep in step.
func (r *gameUpdateRun) phases(ctx context.Context, jh *jobs.Handle) []updatePhase {
	mods, clone := r.need.mods, r.need.clone
	return []updatePhase{
		{5, "backing up the world", updatePreBackupTaken, clone + mods, func() error {
			return r.takeArchive(ctx, jh)
		}},
		{
			15,
			"fetching the current build of branch " + r.inst.GameBranch,
			updateBuildCached,
			clone + mods,
			func() error {
				// The swap deletes what may be the last copy of the installed build.
				r.g.GameBuilds.RecordInstalled(ctx, r.inst.DataDir)
				if err := r.fetchBuild(ctx, jh); err != nil {
					return err
				}
				r.space.Shared()
				r.g.GameBuilds.Record(ctx, r.buildID)
				r.compareGames(ctx)
				return r.checkBuild(ctx, jh)
			},
		},
		{35, "cloning the new build", updateCloned, mods, func() error { return r.cloneBuild(ctx) }},
		{60, "putting the mods and configs back", updateModsReplayed, mods, func() error {
			if err := r.g.replayOntoStagedServer(ctx, r.inst, r.restoring); err != nil {
				return err
			}
			if r.restoring {
				return nil
			}
			return r.g.carryAddedFiles(ctx, jh, r.inst)
		}},
		{75, "saving the current version", updateVersionReady, 0, func() error {
			r.captureVersion(ctx, jh)
			return nil
		}},
	}
}

// Run builds a complete replacement server beside the live one and swaps it in
// (ADR-138). Nothing under server/ changes until the last step, so every failure and every
// cancellation before it leaves the instance exactly as it was.
//
// worlds/ is never touched. The split in 02 §3 exists so this operation cannot reach it.
func (g *GameUpdater) Run(sub *GameUpdateSubmission) jobs.Runner {
	return g.runIn(sub, updateSpace{}, nil)
}

// runIn is Run for an update that writes need and has reserved it as space.
func (g *GameUpdater) runIn(sub *GameUpdateSubmission, need updateSpace, space *instance.SpaceReservation) jobs.Runner {
	inst := sub.Instance
	stage := instance.UpdateStaging(inst.DataDir)
	run := &gameUpdateRun{
		g: g, inst: inst, cacheDir: instance.CacheDir(g.Config.Data.Root), pinned: sub.BuildID,
		setupName: sub.SetupName, requestedBy: sub.RequestedBy, allowNewWorld: sub.AllowNewWorld,
		allowSkipped: sub.AllowSkipped, need: need, space: space,
	}

	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		run.restoring = instance.RestorePending(inst.DataDir)
		if run.restoring {
			jh.Log("rebuilding the game installation of a server restored from an installation export")
		}
		// Whatever a previous attempt left is discarded rather than continued. Repairing an
		// interrupted run belongs to the crash sweep, which knows how far that run got; here the
		// live server/ is intact by definition, since a job holding the lock is the only thing
		// that swaps.
		if err := os.RemoveAll(stage); err != nil {
			return run.fail(fmt.Errorf("clear a previous update's staging: %w", err))
		}
		swapping := false
		defer func() {
			if !swapping {
				_ = os.RemoveAll(stage)
			}
		}()

		if outcome := run.stage(ctx, jh); outcome != nil {
			return *outcome
		}
		if outcome := run.beginSwap(ctx, jh); outcome != nil {
			return *outcome
		}

		run.commitVersion(ctx, jh)

		swapping = true
		jh.Progress(ctx, 90, "replacing the server")
		gameLeft, err := run.swap(ctx)
		if err != nil {
			return run.fail(err)
		}
		// Right after the swap: a later update must not take the rebuilt server for a partial one.
		if run.restoring {
			if err := instance.ClearRestorePending(inst.DataDir); err != nil {
				jh.Log("warning: " + err.Error())
			}
		}

		jh.Progress(ctx, 100, run.report(gameLeft))
		return jobs.Outcome{
			Status:   jobs.StatusSucceeded,
			OnFinish: finishGameUpdate(inst.ID, run.buildID),
			// The staging tree holds the replay files; it is removed only once the new build is
			// committed.
			AfterFinish: func(context.Context) { _ = os.RemoveAll(stage) },
		}
	}
}

// stage runs every phase up to the swap, returning the outcome to stop on or nil to carry on.
func (r *gameUpdateRun) stage(ctx context.Context, jh *jobs.Handle) *jobs.Outcome {
	for _, phase := range r.phases(ctx, jh) {
		if cancelled(ctx, jh) {
			outcome := r.abandon()
			return &outcome
		}
		jh.Progress(ctx, phase.progress, phase.message)
		if err := phase.do(); err != nil {
			outcome := r.fail(err)
			return &outcome
		}
		r.space.Keep(phase.left)
		if err := jh.Checkpoint(ctx, phase.checkpoint); err != nil {
			outcome := r.fail(err)
			return &outcome
		}
	}
	return nil
}

// beginSwap finishes the staged server, which can take a while, then closes cancellation and proves the
// server is still down, in that order: both run before the checkpoint that closes cancellation, so the
// policy and the code agree about where the point of no return is. The checkpoint is durable, so that a power cut after the swap leaves the
// backup of the replaced game's world in the list.
func (r *gameUpdateRun) beginSwap(ctx context.Context, jh *jobs.Handle) *jobs.Outcome {
	if err := instance.FinishStagedUpdate(r.inst.DataDir); err != nil {
		outcome := r.fail(err)
		return &outcome
	}
	if cancelled(ctx, jh) {
		outcome := r.abandon()
		return &outcome
	}
	if err := AssertStopped(ctx, r.g.Runtime, r.inst); err != nil {
		outcome := r.fail(err)
		return &outcome
	}
	if err := jh.CheckpointDurably(ctx, updateSwapStarted); err != nil {
		outcome := r.fail(err)
		return &outcome
	}
	return nil
}

// swap puts the staged server in place of the live one and reports whether the replaced game's folder could
// not be deleted.
func (r *gameUpdateRun) swap(ctx context.Context) (gameLeft bool, err error) {
	err = instance.SwapUpdate(r.inst.DataDir)
	if errors.Is(err, backup.ErrSupersededLeft) {
		slog.WarnContext(ctx, "game update: the replaced game was not deleted",
			slog.String("instance_id", r.inst.ID), slog.Any("error", err))
		return true, nil
	}
	return false, err
}

// replayOntoStagedServer rebuilds the instance's own layer on the fresh clone: every installed
// package's manifested files, then the user's config tree over the top.
//
// Package files are placed from the manifest by recorded hash, never by re-running 03 §6.4's
// placement heuristics — M2 measured those disagreeing about file separability, which is the
// whole reason the manifest is load-bearing (ADR-009). Configs go last because a shipped
// default must never win over an edit the operator made (ADR-138, B10). A restored instance
// lays its whole BepInEx tree over the top, since that tree holds only what the export kept.
func (g *GameUpdater) replayOntoStagedServer(ctx context.Context, inst *store.Instance, restoring bool) error {
	if g.Installer == nil {
		return errors.New("this panel has no mod engine, so installed mods cannot be put back")
	}
	if err := g.Installer.StageReplay(ctx, inst, instance.UpdateReplayDir(inst.DataDir)); err != nil {
		return fmt.Errorf("stage the installed mods: %w", err)
	}
	save := instance.SaveUpdateConfigs
	if restoring {
		save = instance.SaveRestoredFiles
	}
	if err := save(inst.DataDir); err != nil {
		return fmt.Errorf("save the user's configs: %w", err)
	}
	if err := instance.ApplyStagedFiles(inst.DataDir); err != nil {
		return fmt.Errorf("put the mods and configs back: %w", err)
	}
	return nil
}

// logCarried names in the job log the added files a new server folder kept and those it could not.
func logCarried(jh *jobs.Handle, carried *instance.Carried) {
	if n := len(carried.Kept); n > 0 {
		jh.Log(fmt.Sprintf("kept %d file(s) that belong to no installed mod: %s", n, listFiles(carried.Kept)))
	}
	if n := len(carried.Left); n > 0 {
		jh.Log(fmt.Sprintf("warning: %d added link(s) or file(s) could not be kept: %s", n, listFiles(carried.Left)))
	}
}

// carryAddedFiles copies the files no installed mod placed onto the staged server, and names in
// the job log what it kept, what the update removes and which mod files lose an edit.
func (g *GameUpdater) carryAddedFiles(ctx context.Context, jh *jobs.Handle, inst *store.Instance) error {
	carried, err := instance.CarryOver(instance.ServerDir(inst.DataDir), instance.StagedServerDir(inst.DataDir), nil)
	if err != nil {
		return fmt.Errorf("keep the files you added: %w", err)
	}
	logCarried(jh, &carried)
	rows, err := g.DB.InstanceMods(ctx, inst.ID)
	if err != nil {
		return fmt.Errorf("read installed mods: %w", err)
	}
	g.reportRemoved(jh, inst, rows, carried.Left)
	g.reportReset(jh, inst, rows)
	return nil
}

// reportRemoved names in the job log the files added outside the trees CarryOver copies and the links among the
// configs, which the update removes. named are files that were already reported.
func (g *GameUpdater) reportRemoved(jh *jobs.Handle, inst *store.Instance, mods []store.InstanceMod, named []string) {
	added, err := instance.FindAddedFiles(inst.DataDir, instance.CacheDir(g.Config.Data.Root), mods)
	if err != nil {
		jh.Log("warning: could not look for added files the update removes: " + err.Error())
		return
	}
	unnamed := func(files []string) []string {
		return slices.DeleteFunc(files, func(f string) bool { return slices.Contains(named, f) })
	}
	links := unnamed(added.ConfigLinks)
	if n := len(links); n > 0 {
		jh.Log(
			fmt.Sprintf("warning: %d link(s) among the config files are removed: %s", n, listFiles(links)),
		)
	}
	var removed []string
	for _, group := range added.Removed {
		removed = append(removed, unnamed(group.Files)...)
	}
	if n := len(removed); n > 0 {
		jh.Log(fmt.Sprintf("warning: %d file(s) added outside BepInEx are removed: %s", n, listFiles(removed)))
	}
}

// reportReset names in the job log the files of mods that were edited by hand, configs aside,
// which the updated server holds as the mods shipped them.
func (g *GameUpdater) reportReset(jh *jobs.Handle, inst *store.Instance, mods []store.InstanceMod) {
	var reset []string
	for i := range mods {
		var manifest []installer.ManifestEntry
		err := json.Unmarshal([]byte(mods[i].FileManifest), &manifest)
		if err == nil {
			var files []string
			files, err = installer.Modified(manifest, instance.ServerDir(inst.DataDir))
			reset = append(reset, files...)
		}
		if err != nil {
			jh.Log(fmt.Sprintf("warning: could not look for edited files of %s: %v", mods[i].FullName, err))
		}
	}
	if n := len(reset); n > 0 {
		jh.Log(fmt.Sprintf("warning: %d mod file(s) edited since they were installed are put back as shipped: %s",
			n, listFiles(reset)))
	}
}

// maxFilesListed caps how many files one job log line names.
const maxFilesListed = 20

// listFiles joins names for a job log line, naming at most maxFilesListed of them.
func listFiles(names []string) string {
	listed := strings.Join(names[:min(len(names), maxFilesListed)], ", ")
	if extra := len(names) - maxFilesListed; extra > 0 {
		return fmt.Sprintf("%s, and %d more", listed, extra)
	}
	return listed
}

// abandon is a cancellation before the swap. server/ was never touched and the staging tree is
// about to be deleted, so the instance resolves to `stopped` rather than `error` — the same
// reasoning abandonBackup uses, and the reason `updating` has both exits (12 §2.2).
func (r *gameUpdateRun) abandon() jobs.Outcome {
	return jobs.Outcome{
		Status:   jobs.StatusCancelled,
		OnFinish: finishUpdateTo(r.inst.ID, instance.StateStopped),
	}
}

// fail parks the instance in `error` (B7, ADR-137). No failure here starts a server, and none
// resolves itself: a tree that was being replaced is one a human should look at, even when
// nothing was replaced.
//
// A build that cannot read the world, or that the server skips, is refused before any file changes, so that
// server returns to stopped.
//
// The row is left naming the build that is in place, since a swap can fail after publishing it.
func (r *gameUpdateRun) fail(err error) jobs.Outcome {
	code, to := failureCode(err), instance.StateError
	var skipped *BuildSkippedError
	if code == errcode.WorldTooNew || errors.As(err, &skipped) {
		to = instance.StateStopped
	}
	return jobs.Outcome{
		Status: jobs.StatusFailed, ErrorCode: code.String(), Error: err.Error(),
		OnFinish: chainFinish(recordInstalledBuild(r.inst), finishUpdateTo(r.inst.ID, to)),
	}
}

// recordInstalledBuild returns the write that corrects inst's recorded build to the one its server folder
// holds, nil when they agree or that folder names none.
func recordInstalledBuild(inst *store.Instance) func(context.Context, *sql.Tx) error {
	installed, err := instance.InstalledBuildID(inst.DataDir)
	if err != nil || installed == deref(inst.GameBuildID) {
		return nil
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetInstanceBuildID(ctx, tx, inst.ID, installed)
	}
}

// finishUpdateTo leaves `updating` for one of its two exits (12 §2.2).
func finishUpdateTo(instanceID string, to instance.State) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		ok, err := instance.SetStateTx(ctx, tx, instanceID, instance.StateUpdating, to)
		if err != nil {
			return fmt.Errorf("move instance %s to %s: %w", instanceID, to, err)
		}
		if !ok {
			return fmt.Errorf("instance %s is not in updating state", instanceID)
		}
		return nil
	}
}

// finishGameUpdate records the build the instance now runs alongside its return to `stopped`,
// in one transaction: a row saying it runs a build it does not is what every later update
// check would then read. It then applies the setup retention, which keeps the setups of the build
// it left.
func finishGameUpdate(instanceID, buildID string) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		if err := store.TxSetInstanceBuildID(ctx, tx, instanceID, buildID); err != nil {
			return fmt.Errorf("finish game update for instance %s: %w", instanceID, err)
		}
		if err := store.TxPruneAutomaticSetups(ctx, tx, instanceID, ""); err != nil {
			return fmt.Errorf("finish game update for instance %s: %w", instanceID, err)
		}
		ok, err := instance.SetStateTx(ctx, tx, instanceID, instance.StateUpdating, instance.StateStopped)
		if err != nil {
			return fmt.Errorf("finish game update for instance %s: %w", instanceID, err)
		}
		if !ok {
			return fmt.Errorf("finish game update for instance %s: not in updating state", instanceID)
		}
		return nil
	}
}
