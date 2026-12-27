package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

const (
	// MaxSetupNameBytes bounds a saved setup's name.
	MaxSetupNameBytes = 120
)

// SetupJobs owns saved setup capture and restore work.
type SetupJobs struct {
	DB       *store.DB
	Runtime  runtime.Runtime
	DataRoot string
	Keeper   *crypto.Keeper
	Worlds   *Worlds
	// Archives fetches the packages a light setup does not keep; nil leaves light setups unable
	// to restore them.
	Archives PackageArchives
	// Backups takes and checks the world backup a save links.
	Backups *Backupper
	// Apply replaces ApplySetupPaths, so a test can fail a restore after it placed files.
	Apply func(inst *store.Instance, staging string, current, target SetupFiles) error
	// Reached, unless nil, is called at each step a restore gets to, so a test can stop the panel there.
	Reached func(step string)
	// Flush replaces fsutil.SyncFS, so a test can see when a restore flushes the disk.
	Flush func(dir string) error
	// Space is where a restore reserves the disk space it is going to use.
	Space *JobSpace
	// GameBuilds knows what each game build reads, and GameOwner is the user the copy of a game must belong to.
	GameBuilds *GameBuilds
	GameOwner  int
	// Engine runs the restores SubmitRestore queues.
	Engine *jobs.Engine
}

// SetupRestoreSubmission is one setup restore to queue: the setup with its package references,
// the fingerprint of the server state the restore was previewed against, and who asked.
type SetupRestoreSubmission struct {
	Instance *store.Instance
	Setup    *store.SavedSetup
	Refs     []store.SetupArtifactRef
	ETag     string
	// Keep is what the restore leaves as the server has it. Without the mods, Refs is empty.
	Keep KeptParts
	// World is the backup whose world replaces the server's, nil to keep that.
	World *store.Backup
	// Game is the game build that replaces the server's, "" to keep that. Only a rollback has one.
	Game string
	// KeepWorld backs up the world whatever the restore changes, as a backup that the operator keeps.
	KeepWorld bool
	// Check refuses the stopped server for what the caller knows of this restore. It runs once the restore has the
	// server for itself, and nil checks nothing more.
	Check func(context.Context, *store.Instance) error
	// Rollback is the job this restore is a step of, which holds the server's chain lock and has staged the
	// version. It is empty for a restore on its own.
	Rollback    string
	RequestedBy string
	// Audit is the request's entry, nil for a restore another job runs.
	Audit *store.AuditEntry
}

// SubmitRestore queues the restore of sub's setup onto its stopped instance. A restore on its own takes the
// chain lock too, since a rollback works in the same folder.
func (s *SetupJobs) SubmitRestore(ctx context.Context, sub *SetupRestoreSubmission) (*store.Job, error) {
	id := sub.Instance.ID
	payload := SetupJobPayload{
		SetupID: sub.Setup.ID, ETag: sub.ETag, ModsOnly: sub.Keep.Settings,
		KeepMods: sub.Keep.Mods, KeepConfigs: sub.Keep.Configs,
		ArchivePlan: planArchive(s.DataRoot, sub.Instance),
	}
	if sub.World != nil {
		payload.BackupID = sub.World.ID
	}
	locks := []string{SetupArtifactLock}
	if sub.Rollback == "" {
		locks = append(locks, jobs.ChainLockKey(id))
	}
	return s.Engine.Submit(ctx, &jobs.Spec{
		Kind: jobs.KindSetupRestore, LockKey: jobs.InstanceLockKey(id), LockKeys: locks,
		InstanceID: &id, InstanceName: sub.Instance.Name, RequestedBy: sub.RequestedBy,
		Payload: payload, Audit: sub.Audit, Admitted: sub.Rollback != "",
		OnClaim: SetupClaim(id, instance.StateStopped),
	}, s.RunRestore(sub, &payload))
}

// errSetupKept refuses to delete a setup the operator keeps.
var errSetupKept = errors.New("this version is marked to be kept; stop keeping it before deleting it")

// SubmitDelete queues the deletion of row, a setup of inst. A setup kept since row was read fails the job and
// stays; one that is already gone counts as deleted.
func (s *SetupJobs) SubmitDelete(
	ctx context.Context, inst *store.Instance, row *store.SavedSetup, requestedBy string, audit *store.AuditEntry,
) (*store.Job, error) {
	id := inst.ID
	return s.Engine.Submit(ctx, &jobs.Spec{
		Kind: jobs.KindSetupDelete, LockKey: jobs.InstanceLockKey(id),
		LockKeys:   []string{SetupArtifactLock},
		InstanceID: &id, InstanceName: inst.Name, RequestedBy: requestedBy,
		Payload: SetupJobPayload{SetupID: row.ID}, Audit: audit,
	}, func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		err := s.DB.DeleteSetup(ctx, id, row.ID)
		if errors.Is(err, store.ErrSetupKept) {
			return jobs.Failed(errcode.InvalidState, errSetupKept)
		}
		if err != nil && !errors.Is(err, store.ErrSetupNotFound) {
			return jobs.Failed(errcode.Internal, err)
		}
		jh.Progress(ctx, 100, "setup deleted")
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	})
}

// DecodeSetupSnapshot reads the durable snapshot attached to a saved setup, with the config
// files row carries.
func DecodeSetupSnapshot(row *store.SavedSetup) (SetupSnapshot, error) {
	var snap SetupSnapshot
	if err := json.Unmarshal([]byte(row.SnapshotJSON), &snap); err != nil {
		return snap, fmt.Errorf("decode saved setup %s: %w", row.ID, err)
	}
	if snap.ConfigTree {
		snap.ConfigFiles, snap.ConfigsTruncated = row.Configs, row.ConfigsTruncated
	}
	return snap, nil
}

// ValidateSettings checks the saved launch values against the current password and world.
func (s *SetupJobs) ValidateSettings(ctx context.Context, inst *store.Instance, saved *ManifestLaunch) error {
	password, err := DecryptPassword(ctx, s.DB, s.Keeper, inst.ID)
	if err != nil {
		return fmt.Errorf("read current server password: %w", err)
	}
	if len(instance.ValidateLaunch(saved.ServerName, inst.WorldName, password)) > 0 {
		return errors.New("saved server name conflicts with the current world name or password")
	}
	if len(instance.ValidateResources(saved.MemLimitMB, saved.CPULimit)) > 0 {
		return errors.New("saved resource limits are no longer valid")
	}
	if saved.BackupKeepCold == nil || saved.BackupKeepHot == nil || saved.BackupOnRestart == nil ||
		*saved.BackupKeepCold < 0 || *saved.BackupKeepHot < 0 {
		return errors.New("saved backup retention is invalid")
	}
	return nil
}

// SetupClaim confirms that a setup job still owns an instance in state at claim.
func SetupClaim(id string, state instance.State) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		ok, err := instance.HoldStateTx(ctx, tx, id, state)
		if err != nil {
			return fmt.Errorf("claim setup job: %w", err)
		}
		if !ok && state == instance.StateStopped {
			return store.ErrInstanceNotStopped
		}
		if !ok {
			return fmt.Errorf("instance %s is no longer %s", id, state)
		}
		return nil
	}
}

// settledInstance reads the instance id, failing unless it is in state and, for a stopped one,
// Docker shows its server down.
func (s *SetupJobs) settledInstance(ctx context.Context, id string, state instance.State) (*store.Instance, error) {
	inst, err := s.DB.InstanceByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read instance for setup job: %w", err)
	}
	if inst == nil {
		return nil, errors.New("instance no longer exists")
	}
	if inst.State != string(state) {
		if state == instance.StateStopped {
			return nil, store.ErrInstanceNotStopped
		}
		return nil, fmt.Errorf("the server is %s, no longer %s", inst.State, state)
	}
	if state != instance.StateStopped {
		return inst, nil
	}
	if err := AssertStopped(ctx, s.Runtime, inst); err != nil {
		return nil, err
	}
	return inst, nil
}

// RunSave captures the setup and its package bytes from a stopped or running instance, checking
// before commit that its state and its setup are unchanged.
func (s *SetupJobs) RunSave(inst *store.Instance, payload *SetupJobPayload, requestedBy string) jobs.Runner {
	state := &SetupState{DB: s.DB}
	artifacts := &setupArtifacts{DataRoot: s.DataRoot, Archives: s.Archives}
	settled := instance.State(inst.State)
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		defer func() { _ = os.RemoveAll(payload.StagingDir) }()
		fresh, err := s.settledInstance(ctx, inst.ID, settled)
		if err != nil {
			return jobs.Failed(errcode.Internal, err)
		}
		inst = fresh
		jh.Progress(ctx, 10, "capturing settings and managed mods")
		snap, etag, err := state.Current(ctx, inst)
		if err != nil {
			return jobs.Failed(errcode.Internal, err)
		}
		snap.Light = payload.Light
		jh.Progress(ctx, 30, "retaining package and config files")
		refs, err := s.retainSetup(ctx, inst, &snap, payload.StagingDir)
		if err != nil {
			return jobs.Failed(errcode.Internal, err)
		}
		if err := artifacts.stage(ctx, &snap, refs, payload.StagingDir); err != nil {
			return jobs.Failed(errcode.Internal, fmt.Errorf("verify saved package files: %w", err))
		}
		fresh, err = s.settledInstance(ctx, inst.ID, settled)
		if err != nil {
			return jobs.Failed(errcode.Internal, err)
		}
		_, after, err := state.Current(ctx, fresh)
		if err != nil {
			return jobs.Failed(errcode.Internal, err)
		}
		if after != etag {
			return jobs.Failed(errcode.Internal,
				errors.New("a mod or config file changed while the setup was saved; save it again"))
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			return jobs.Failed(errcode.Internal, err)
		}
		backupID, world, err := s.setupWorldBackup(ctx, jh, inst, payload)
		if err != nil {
			return jobs.Outcome{Status: jobs.StatusFailed, ErrorCode: archiveFailureCode(err), Error: err.Error()}
		}
		archived := keepArchive(ctx, jh, s.DB, inst, world)
		row := &store.SavedSetup{
			ID: payload.SetupID, InstanceID: inst.ID, Name: payload.Name,
			CreatedBy: requestedBy, GameBuildID: deref(inst.GameBuildID),
			WorldName: inst.WorldName, SnapshotJSON: string(raw), BackupID: backupID,
			Configs: snap.ConfigFiles, ConfigsTruncated: snap.ConfigsTruncated,
			WorldPending: payload.LinkNextWorld, ModsFingerprint: ModsFingerprint(snap.Mods),
			Kept: payload.Kept,
		}
		jh.Progress(ctx, 100, savedMessage(payload, world))
		out := jobs.Outcome{Status: jobs.StatusSucceeded, OnFinish: func(ctx context.Context, tx *sql.Tx) error {
			row.BackupID = keptID(world, row.BackupID)
			return store.TxSaveSetup(ctx, tx, row, refs)
		}}
		return out.PrependFinish(archived)
	}
}

// savedMessage is a finished save's message, which says when the world backup payload asks for was
// not taken.
func savedMessage(payload *SetupJobPayload, world *store.Backup) string {
	if payload.BackUpWorld && world == nil {
		return "setup saved without a world backup: the world was never saved"
	}
	return "setup saved"
}

// setupWorldBackup returns the backup a setup save links: the one payload names, or with
// BackUpWorld a verified backup of the world taken now to its planned archive, returned as world
// for the finish to record. A server whose selected world has no file yet gets no backup, which
// the job log says; a backup that cannot be taken or does not verify fails the save.
func (s *SetupJobs) setupWorldBackup(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, payload *SetupJobPayload,
) (backupID string, world *store.Backup, err error) {
	if !payload.BackUpWorld {
		return payload.BackupID, nil, nil
	}
	saved, err := hasSavedWorld(inst)
	if err != nil {
		return "", nil, err
	}
	if !saved {
		jh.Log("warning: the server has no saved world yet, so no world backup was linked")
		return "", nil, nil
	}
	if reason := s.Backups.noRoom(inst); reason != "" {
		return "", nil, fmt.Errorf("no world backup was taken: %s", reason)
	}
	jh.Progress(ctx, 80, "backing up the world")
	row, err := s.verifiedWorldBackup(ctx, jh, inst, payload.ArchivePlan)
	if err != nil {
		return "", nil, fmt.Errorf("back up the world: %w", err)
	}
	return row.ID, row, nil
}

// keptID is the ID of the backup kept for world once the finish has recorded it, or id when the
// save took no world backup.
func keptID(world *store.Backup, id string) string {
	if world == nil {
		return id
	}
	return world.ID
}

// hasSavedWorld reports whether inst's selected world has a file in worlds_local: its .db, its
// .fwl, or any file in the folder named after it. A damaged world counts, so its backup fails
// instead of being skipped. A server can hold other files under worlds/, such as player lists,
// before the game first saves the world.
func hasSavedWorld(inst *store.Instance) (bool, error) {
	for _, ext := range []string{".db", ".fwl"} {
		p, err := instance.WorldPath(inst.DataDir, filepath.Join(instance.WorldsLocalDir, inst.WorldName+ext))
		if err != nil {
			return false, err
		}
		_, err = os.Lstat(p)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("inspect the world of %s: %w", inst.ID, err)
		}
	}
	folder, err := instance.WorldPath(inst.DataDir, filepath.Join(instance.WorldsLocalDir, inst.WorldName))
	if err != nil {
		return false, err
	}
	found, err := holdsFile(folder)
	if err != nil {
		return false, fmt.Errorf("inspect the world of %s: %w", inst.ID, err)
	}
	return found, nil
}

// holdsFile reports whether the folder dir, or one inside it, holds a regular file. A folder that
// does not exist holds none.
func holdsFile(dir string) (bool, error) {
	found := false
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("list %s: %w", dir, err)
	}
	return found, nil
}

// verifiedWorldBackup archives inst's stopped world to plan's archive and checks it as a manual
// backup is checked, with the server seen down on both sides of the copy. Whatever fails after
// the archive is written removes it, so no file is left that no catalogue row names.
func (s *SetupJobs) verifiedWorldBackup(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, plan ArchivePlan,
) (*store.Backup, error) {
	if err := AssertStopped(ctx, s.Runtime, inst); err != nil {
		return nil, err
	}
	row, err := s.Backups.archiveAndVerify(ctx, jh, inst, plan.ArchiveID, plan.ArchivePath, store.TriggerManual, true)
	if err == nil {
		err = AssertStopped(ctx, s.Runtime, inst)
	}
	if err != nil {
		// plan.ArchivePath is built from data.root, the instance id and the planned id. An
		// archive can fail after publishing its file, so it is removed whatever failed.
		_ = os.Remove(plan.ArchivePath)
		return nil, err
	}
	return row, nil
}

// UnavailableArchives names each package of a light setup that it does not keep, has files to
// restore, and can no longer be fetched: its registry is disabled, or it is neither cached nor
// listed.
func (s *SetupJobs) UnavailableArchives(
	ctx context.Context, snap *SetupSnapshot, refs []store.SetupArtifactRef,
) ([]string, error) {
	if !snap.Light {
		return nil, nil
	}
	kept := make(map[string]bool, len(refs))
	for _, ref := range refs {
		kept[ref.FullName] = true
	}
	var missing []string
	for _, mod := range snap.Mods {
		entries, err := setupManifest(&mod)
		if err != nil {
			return nil, err
		}
		if kept[mod.FullName] || len(setupPayloadEntries(entries)) == 0 {
			continue
		}
		available := false
		if src, ok := source.ByName(mod.Source); ok && s.Archives != nil {
			var err error
			if available, err = s.Archives.ArchiveAvailable(ctx, mod.FullName, mod.Version, src); err != nil {
				return nil, err
			}
		}
		if !available {
			missing = append(missing, mod.FullName+" "+mod.Version)
		}
	}
	return missing, nil
}

// retainSetup stores the package and config file bytes snap names, returning the package
// references. It records each package's freshly hashed files in snap.
func (s *SetupJobs) retainSetup(
	ctx context.Context, inst *store.Instance, snap *SetupSnapshot, staging string,
) ([]store.SetupArtifactRef, error) {
	earlier, err := s.newestPackages(ctx, inst.ID)
	if err != nil {
		return nil, err
	}
	artifacts := &setupArtifacts{DataRoot: s.DataRoot, Archives: s.Archives, Earlier: earlier}
	refs, err := artifacts.Save(ctx, inst, snap, staging)
	if err != nil {
		return nil, err
	}
	if err := retainSetupConfigs(ctx, inst, setupblob.New(s.DataRoot), snap.ConfigFiles); err != nil {
		return nil, err
	}
	return refs, nil
}

// newestPackages returns the packages the instance's newest setup kept, by name, nil when it has
// none or its snapshot no longer decodes.
func (s *SetupJobs) newestPackages(ctx context.Context, instanceID string) (map[string]keptPackage, error) {
	row, refs, err := s.DB.NewestSetup(ctx, instanceID)
	if err != nil || row == nil {
		return nil, err
	}
	snap, err := DecodeSetupSnapshot(row)
	if err != nil {
		return nil, nil //nolint:nilerr // a setup that does not decode has nothing to reuse
	}
	byName := make(map[string]*store.SetupArtifactRef, len(refs))
	for i := range refs {
		byName[refs[i].FullName] = &refs[i]
	}
	kept := make(map[string]keptPackage, len(snap.Mods))
	for _, mod := range snap.Mods {
		if ref := byName[mod.FullName]; ref != nil {
			kept[mod.FullName] = keptPackage{mod: mod, ref: ref}
		}
	}
	return kept, nil
}
