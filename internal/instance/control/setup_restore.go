package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	modconfig "github.com/valminhq/valmin/internal/mods/config"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

// SetupPaths is every file a setup of mods and config files manages, by root. configs are
// paths under the config directory.
func SetupPaths(mods []SetupMod, configs []string) (SetupFiles, error) {
	paths := SetupFiles{}
	for _, mod := range mods {
		entries, err := setupManifest(&mod)
		if err != nil {
			return nil, err
		}
		for _, e := range setupPayloadEntries(entries) {
			var root SetupRoot
			if e.Parked {
				root = SetupRoot{parked: mod.FullName}
			}
			paths.add(root, e.Path)
		}
	}
	for _, name := range configs {
		if err := instance.CheckConfigPath(name); err != nil {
			return nil, fmt.Errorf("invalid saved config: %w", err)
		}
		if name == command.ConfigFile {
			return nil, fmt.Errorf("invalid saved config name %q", name)
		}
		paths.add(SetupRoot{}, instance.ConfigDir+"/"+name)
	}
	return paths, nil
}

func unionSetupPaths(a, b SetupFiles) SetupJournal {
	all := SetupFiles{}
	for _, set := range []SetupFiles{a, b} {
		for root, paths := range set {
			for p := range paths {
				all.add(root, p)
			}
		}
	}
	journal := SetupJournal{}
	for root, paths := range all {
		list := make([]string, 0, len(paths))
		for p := range paths {
			list = append(list, p)
		}
		sort.Strings(list)
		journal.Roots = append(journal.Roots, SetupRootPaths{Root: root.String(), Paths: list})
	}
	sort.Slice(journal.Roots, func(i, j int) bool { return journal.Roots[i].Root < journal.Roots[j].Root })
	return journal
}

// PreflightSetupTargets refuses a target path that a file no package manages already occupies.
func PreflightSetupTargets(inst *store.Instance, current, target SetupFiles) error {
	for rootName, paths := range target {
		root, err := os.OpenRoot(rootName.dir(inst))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("open %s for restore preflight: %w", rootName, err)
		}
		for path := range paths {
			if current[rootName][path] {
				continue
			}
			_, err := root.Stat(filepath.FromSlash(path))
			if err == nil {
				_ = root.Close()
				return unmanagedTarget(path)
			}
			if !errors.Is(err, os.ErrNotExist) {
				_ = root.Close()
				return fmt.Errorf("inspect %s in %s: %w", path, rootName, err)
			}
		}
		_ = root.Close()
	}
	return nil
}

// unmanagedTarget is the preflight error for a target path a file outside the current setup
// occupies. A config file is outside it when the config editor does not list it, such as a
// YAML, JSON or text file over 1 MiB.
func unmanagedTarget(path string) error {
	if installer.UserConfig(path) {
		return fmt.Errorf("unmanaged file already occupies %s: the current setup leaves it out, "+
			"as it does a YAML, JSON or text file over 1 MiB; move or shrink it first", path)
	}
	return fmt.Errorf("unmanaged file already occupies %s", path)
}

// stageSetupConfigs writes the config files of snap into staging's target tree: whole from the
// snapshot for a setup saved before it held the config tree, from verified blobs otherwise.
func stageSetupConfigs(dataRoot, staging string, snap *SetupSnapshot) error {
	dir := filepath.Join(staging, "target", "server", filepath.FromSlash(instance.ConfigDir))
	write := func(name string, content []byte) error {
		dest := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
			return fmt.Errorf("create config staging directory: %w", err)
		}
		if err := os.WriteFile(dest, content, 0o600); err != nil {
			return fmt.Errorf("stage config %s: %w", name, err)
		}
		return nil
	}
	for _, cfg := range snap.Configs {
		if len(cfg.Content) > instance.MaxConfigSize {
			return fmt.Errorf("saved config %s exceeds size limit", cfg.File)
		}
		if err := write(cfg.File, []byte(cfg.Content)); err != nil {
			return err
		}
	}
	blobs := setupblob.New(dataRoot)
	for _, c := range snap.ConfigFiles {
		content, err := ReadSetupConfig(blobs, c)
		if err != nil {
			return err
		}
		if err := write(c.File, content); err != nil {
			return err
		}
	}
	return nil
}

// ReadSetupConfig returns the saved bytes of one config file of a setup, verified against its
// digest.
func ReadSetupConfig(blobs *setupblob.Store, c store.SetupConfigRef) ([]byte, error) {
	path, err := blobs.Verify(c.SHA256)
	if err != nil {
		return nil, fmt.Errorf("verify saved config %s: %w", c.File, err)
	}
	content, err := os.ReadFile(path) // #nosec G304 -- Verify confines path to the blob directory.
	if err != nil {
		return nil, fmt.Errorf("read saved config %s: %w", c.File, err)
	}
	return content, nil
}

// ApplySetupPaths removes the current managed files and writes the target's from staging.
func ApplySetupPaths(inst *store.Instance, staging string, current, target SetupFiles) error {
	for rootName, paths := range current {
		root := rootName.dir(inst)
		list := make([]string, 0, len(paths))
		for p := range paths {
			list = append(list, p)
		}
		sort.Strings(list)
		if err := installer.Remove(list, root); err != nil {
			return fmt.Errorf("remove current %s files: %w", rootName, err)
		}
	}
	for rootName, paths := range target {
		if err := applySetupRoot(inst, staging, rootName, paths); err != nil {
			return err
		}
	}
	return nil
}

// applySetupRoot writes one root's saved files from staging over what removal left.
func applySetupRoot(inst *store.Instance, staging string, rootName SetupRoot, paths map[string]bool) error {
	root, sourceRoot := rootName.dir(inst), rootName.staged(staging)
	changes := make([]installer.Change, 0, len(paths))
	for p := range paths {
		changes = append(changes, installer.Change{
			Placement: installer.Placement{
				Source: filepath.Join(sourceRoot, filepath.FromSlash(p)), Dest: p,
			},
			Action: installer.ActionCreate,
		})
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Dest < changes[j].Dest })
	if err := installer.Apply(changes, root); err != nil {
		return fmt.Errorf("apply saved %s files: %w", rootName, err)
	}
	return nil
}

// dropPendingConfigs removes the pending copy of every config file of inst in journal, in the config tree or as
// a `.cfg` elsewhere, so the next settle can't put an older edit back over the restored file.
func dropPendingConfigs(inst *store.Instance, journal SetupJournal) error {
	for _, group := range journal.Roots {
		name, err := parseSetupRoot(group.Root)
		if err != nil {
			return err
		}
		root, err := os.OpenRoot(name.dir(inst))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("open %s: %w", name, err)
		}
		for _, p := range group.Paths {
			if !strings.HasSuffix(p, ".cfg") && !installer.UserConfig(p) {
				continue
			}
			if err := modconfig.DropPending(root, filepath.FromSlash(p)); err != nil {
				_ = root.Close()
				return err
			}
		}
		_ = root.Close()
	}
	return nil
}

func setupStateRows(
	instanceID string,
	snap *SetupSnapshot,
) ([]store.InstanceMod, store.InstanceLaunch, store.BackupPolicy, error) {
	mods := make([]store.InstanceMod, 0, len(snap.Mods))
	for _, mod := range snap.Mods {
		src, ok := source.ByName(mod.Source)
		if !ok {
			return nil, store.InstanceLaunch{}, store.BackupPolicy{}, fmt.Errorf("unknown mod source %s", mod.Source)
		}
		if _, err := setupManifest(&mod); err != nil {
			return nil, store.InstanceLaunch{}, store.BackupPolicy{}, err
		}
		mods = append(mods, store.InstanceMod{
			InstanceID: instanceID, FullName: mod.FullName, Source: src,
			Version: mod.Version, InstalledAs: mod.InstalledAs, Side: mod.Side,
			Enabled: mod.Enabled, Locked: mod.Locked, FileManifest: mod.FileManifest,
			InstalledAt: store.Now(),
		})
	}
	var preset, extra, modifiers *string
	if snap.Instance.Preset != "" {
		preset = &snap.Instance.Preset
	}
	if snap.Instance.ExtraArgs != "" {
		extra = &snap.Instance.ExtraArgs
	}
	if len(snap.Instance.Modifiers) > 0 {
		raw, err := json.Marshal(snap.Instance.Modifiers)
		if err != nil {
			return nil, store.InstanceLaunch{}, store.BackupPolicy{}, fmt.Errorf("encode saved modifiers: %w", err)
		}
		value := string(raw)
		modifiers = &value
	}
	launch := store.InstanceLaunch{
		ServerName: snap.Instance.ServerName, Public: snap.Instance.Public,
		Crossplay: snap.Instance.Crossplay, Preset: preset, Modifiers: modifiers,
		ExtraArgs: extra, MemLimitMB: snap.Instance.MemLimitMB, CPULimit: snap.Instance.CPULimit,
	}
	// A setup missing its backup policy fails ValidateSettings before any restore that applies
	// settings, so only a mods-only restore, which discards these, reaches the zero value.
	var backup store.BackupPolicy
	if saved := snap.Instance; saved.BackupKeepCold != nil && saved.BackupKeepHot != nil &&
		saved.BackupOnRestart != nil {
		backup = store.BackupPolicy{
			KeepCold: *saved.BackupKeepCold, KeepHot: *saved.BackupKeepHot,
			OnRestart: *saved.BackupOnRestart,
		}
	}
	return mods, launch, backup, nil
}

type setupRestorePlan struct {
	Instance *store.Instance
	Snapshot SetupSnapshot
	// Current is the server's setup before the restore, for the automatic setup.
	Current SetupSnapshot
	// Managed is every file of the server's own setup that the version covers. The restore replaces CurrentPaths of
	// them with TargetPaths, and the rest belong to parts that stay.
	Managed      SetupFiles
	CurrentPaths SetupFiles
	TargetPaths  SetupFiles
	Journal      SetupJournal
	ModsChanged  bool
	// Changed is the parts whose state differs between the server and the version, without its game and world.
	Changed store.RollbackParts
	// Moves is the mods the restore puts in place, and Undone the names of those it lowers or removes.
	Moves  []store.ModMove
	Undone []string
}

// version decodes what sub brings back of its setup, without the parts it keeps.
func (sub *SetupRestoreSubmission) version() (SetupSnapshot, error) {
	snap, err := DecodeSetupSnapshot(sub.Setup)
	if err != nil {
		return SetupSnapshot{}, err
	}
	return sub.Keep.cut(&snap), nil
}

// planRestore reads what the restore sub changes on its stopped server. It refuses a server whose state is not the
// one sub's ETag names, unless that is "", and saved settings that no longer hold, and writes nothing.
func (s *SetupJobs) planRestore(ctx context.Context, sub *SetupRestoreSubmission) (setupRestorePlan, error) {
	inst, err := s.settledInstance(ctx, sub.Instance.ID, instance.StateStopped)
	if err != nil {
		return setupRestorePlan{}, err
	}
	current, now, err := (&SetupState{DB: s.DB}).Current(ctx, inst)
	if err != nil {
		return setupRestorePlan{}, err
	}
	if sub.ETag != "" && now != sub.ETag {
		return setupRestorePlan{}, errors.New("server state changed after the restore preview")
	}
	snap, err := sub.version()
	if err != nil {
		return setupRestorePlan{}, err
	}
	if !sub.Keep.Settings {
		if err := s.ValidateSettings(ctx, inst, &snap.Instance); err != nil {
			return setupRestorePlan{}, err
		}
	}
	scoped := current.ScopedTo(&snap)
	managed, err := SetupPaths(scoped.Mods, scoped.ConfigPaths())
	if err != nil {
		return setupRestorePlan{}, err
	}
	replaced := sub.Keep.cut(&scoped)
	currentPaths, err := SetupPaths(replaced.Mods, replaced.ConfigPaths())
	if err != nil {
		return setupRestorePlan{}, err
	}
	targetPaths, err := SetupPaths(snap.Mods, snap.ConfigPaths())
	if err != nil {
		return setupRestorePlan{}, err
	}
	if err := PreflightSetupTargets(inst, currentPaths, targetPaths); err != nil {
		return setupRestorePlan{}, err
	}
	return setupRestorePlan{
		Instance: inst, Snapshot: snap, Current: current, Managed: managed, CurrentPaths: currentPaths,
		TargetPaths: targetPaths, Journal: unionSetupPaths(currentPaths, targetPaths),
		ModsChanged: setupModsChanged(replaced.Mods, snap.Mods),
		Changed: store.RollbackParts{
			Mods:     !sameMods(replaced.Mods, snap.Mods),
			Configs:  !maps.Equal(replaced.configSums(), snap.configSums()),
			Settings: !sub.Keep.Settings && !sameSettings(&current.Instance, &snap.Instance),
		},
		Moves: RestoreMoves(replaced.Mods, snap.Mods), Undone: undoneMods(replaced.Mods, snap.Mods),
	}, nil
}

// txRestoreRows writes the mods of the restore plan unless keepMods, and its launch and backup settings unless they
// are nil, inside the restore job's finish transaction. The versions the restore lowers are skipped, and an install
// still queued for a mod it lowers or removes leaves the queue, so that neither brings back what it undid.
func txRestoreRows(
	ctx context.Context, tx *sql.Tx, plan *setupRestorePlan,
	mods []store.InstanceMod, settings *store.SetupSettings, keepMods bool,
) error {
	id := plan.Instance.ID
	if keepMods {
		return store.TxApplySetupSettings(ctx, tx, id, settings)
	}
	write := func() error { return store.TxApplySetupState(ctx, tx, id, mods, settings) }
	apply := write
	if !plan.ModsChanged {
		apply = func() error { return store.TxKeepingSetupsWaiting(ctx, tx, id, write) }
	}
	if err := apply(); err != nil {
		return err
	}
	if err := store.TxSettleModSkips(ctx, tx, id, plan.Moves); err != nil {
		return fmt.Errorf("record the skipped mod versions: %w", err)
	}
	if err := store.TxUnqueueInstalls(ctx, tx, id, plan.Undone); err != nil {
		return fmt.Errorf("drop the queued installs of undone mods: %w", err)
	}
	return nil
}

// logUnqueued names in the job log each queued install that the restore drops.
func (s *SetupJobs) logUnqueued(ctx context.Context, jh *jobs.Handle, plan *setupRestorePlan) {
	queued, err := s.DB.QueuedModInstalls(ctx, plan.Instance.ID)
	if err != nil {
		jh.Log(fmt.Sprintf("warning: could not read the queued mod changes: %v", err))
		return
	}
	for i := range queued {
		if queued[i].Action == store.ModQueueInstall && slices.Contains(plan.Undone, queued[i].FullName) {
			jh.Log(fmt.Sprintf("dropped the queued install of %s %s", queued[i].FullName, queued[i].Version))
		}
	}
}

// undoneMods names the mods that a restore from current to target lowers or removes.
func undoneMods(current, target []SetupMod) []string {
	next := make(map[string]string, len(target))
	for i := range target {
		next[target[i].FullName] = target[i].Version
	}
	var out []string
	for i := range current {
		version, kept := next[current[i].FullName]
		if !kept || manager.Newer(current[i].Version, version) {
			out = append(out, current[i].FullName)
		}
	}
	return out
}

// RestoreMoves is what a restore from the mods current to those of target puts in place. Every mod it lowers
// counts, a modpack's members too.
func RestoreMoves(current, target []SetupMod) []store.ModMove {
	have := make(map[string]string, len(current))
	for i := range current {
		have[current[i].FullName] = current[i].Version
	}
	out := make([]store.ModMove, 0, len(target))
	for i := range target {
		m := store.ModMove{FullName: target[i].FullName, Version: target[i].Version}
		if left := have[m.FullName]; manager.Newer(left, m.Version) {
			m.LoweredFrom = left
		}
		out = append(out, m)
	}
	return out
}

// trackReplacedConfigs records, in each file's history, the config files a restore is about to
// replace with other bytes or remove, reading the copies the rollback backup just saved, and
// returns the revisions of the files it writes, leaving out any too large to keep. A target file
// that does not exist yet is
// recorded empty, so its restored settings count as tweaks. targets are paths under the config
// directory, already staged.
func (s *SetupJobs) trackReplacedConfigs(
	ctx context.Context, inst *store.Instance, staging string, journal SetupJournal, targets []string,
) ([]store.ConfigRevision, error) {
	saved, err := savedSetupConfigs(staging, journal)
	if err != nil {
		return nil, err
	}
	stagedDir := filepath.Join(staging, "target", "server", filepath.FromSlash(instance.ConfigDir))
	var written []store.ConfigRevision
	for _, name := range targets {
		next, err := os.ReadFile(filepath.Join(stagedDir, filepath.FromSlash(name)))
		if err != nil {
			return nil, fmt.Errorf("read the staged %s: %w", name, err)
		}
		current, ok := saved[name]
		if ok && bytes.Equal(current, next) {
			delete(saved, name)
			continue
		}
		if !ok {
			saved[name] = []byte{}
		}
		if len(next) <= store.MaxConfigRevisionBytes {
			written = append(written, store.ConfigRevision{
				InstanceID: inst.ID, File: name, Source: store.ConfigSetup, Content: next,
			})
		}
	}
	if len(saved) == 0 {
		return written, nil
	}
	dir, err := instance.OpenConfigDir(inst.DataDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		dir = nil
	case err != nil:
		return nil, fmt.Errorf("open config directory: %w", err)
	default:
		defer func() { _ = dir.Close() }()
	}
	for name, raw := range saved {
		if err := trackBefore(ctx, s.DB, dir, inst.ID, name, raw); err != nil {
			return nil, err
		}
	}
	return written, nil
}

// savedSetupConfigs reads the config files the rollback backup saved from the server root, by
// name relative to the config directory.
func savedSetupConfigs(staging string, journal SetupJournal) (map[string][]byte, error) {
	saved := map[string][]byte{}
	for i, group := range journal.Roots {
		if group.Root != (SetupRoot{}).String() {
			continue
		}
		backup := filepath.Join(staging, "backup", fmt.Sprintf("%d", i))
		for _, p := range group.Paths {
			name, ok := strings.CutPrefix(p, instance.ConfigDir+"/")
			if !ok {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(backup, filepath.FromSlash(p)))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("read the saved %s: %w", name, err)
			}
			saved[name] = raw
		}
	}
	return saved, nil
}
