package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// SetupBeforeUpdate is what a mod update saves of a server's setup before it changes anything.
type SetupBeforeUpdate string

const (
	// SetupBeforeUpdateFull saves a setup that keeps every package file.
	SetupBeforeUpdateFull SetupBeforeUpdate = "full"
	// SetupBeforeUpdateLight saves a light setup, which downloads reproducible packages on restore.
	SetupBeforeUpdateLight SetupBeforeUpdate = "light"
	// SetupBeforeUpdateOff saves no setup; the update still backs up the world.
	SetupBeforeUpdateOff SetupBeforeUpdate = "off"
)

// ParseSetupBeforeUpdate resolves a stored or requested value to its constant.
func ParseSetupBeforeUpdate(s string) (SetupBeforeUpdate, bool) {
	switch v := SetupBeforeUpdate(s); v {
	case SetupBeforeUpdateFull, SetupBeforeUpdateLight, SetupBeforeUpdateOff:
		return v, true
	}
	return "", false
}

// Checkpoint is what a mod update saves before it moves any file: a pre-update archive of
// inst's world and, unless inst turns it off or name is empty, its current setup as an automatic
// setup named name, linked to that archive and recorded as caused by requestedBy. It returns the finish step
// that records both, nil when there is nothing to record. The archive is required; a setup that
// cannot be captured is logged on jh and left out. scratch is a directory the capture may use
// and the caller removes.
func (s *SetupJobs) Checkpoint(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, name, requestedBy, scratch string,
) (func(context.Context, *sql.Tx) error, error) {
	world, err := s.archiveWorld(ctx, jh, inst)
	if err != nil {
		return nil, err
	}
	if name == "" {
		return world.finish, nil
	}
	if inst.SetupBeforeUpdate != string(SetupBeforeUpdateOff) {
		jh.Progress(ctx, 66, "saving the current setup")
	}
	return joinFinish(world.finish, s.saveVersion(ctx, jh, inst, &automaticSetup{
		name: name, createdBy: requestedBy, staging: scratch, before: "update",
		world: world.row, linked: world.linked,
	})), nil
}

// archivedWorld is a pre-update archive of a server's world.
type archivedWorld struct {
	// row is the archive's catalogue row, nil for a server with no world yet.
	row *store.Backup
	// linked reports that finish links row to the setups waiting for a world backup.
	linked bool
	// finish records row and links it, nil when there is nothing to record.
	finish func(context.Context, *sql.Tx) error
}

// archiveWorld takes a pre-update archive of inst's world, to be linked to the setups waiting for
// one when its finish step runs.
func (s *SetupJobs) archiveWorld(ctx context.Context, jh *jobs.Handle, inst *store.Instance) (archivedWorld, error) {
	row, err := s.Worlds.snapshotRow(ctx, inst, store.TriggerPreUpdate)
	if err != nil {
		return archivedWorld{}, err
	}
	if row == nil {
		jh.Log("no world archive was taken: this server has no world yet")
		return archivedWorld{}, nil
	}
	record, link := keepArchive(ctx, jh, s.DB, inst, row), s.linkPending(ctx, jh, inst, row)
	return archivedWorld{row: row, linked: link != nil, finish: joinFinish(record, link)}, nil
}

// linkPending returns the finish step that links the world backup world, being taken before
// inst's mods or game change, to each of inst's setups waiting for one, naming them on jh; nil when none
// waits. It links world's ID as the finish steps before it leave it.
func (s *SetupJobs) linkPending(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, world *store.Backup,
) func(context.Context, *sql.Tx) error {
	pending, err := s.DB.PendingSetups(ctx, inst.ID)
	if err != nil {
		jh.Log(fmt.Sprintf("warning: setups waiting for a world backup were not linked: %v", err))
		return nil
	}
	if len(pending) == 0 {
		return nil
	}
	ids := make([]string, 0, len(pending))
	for i := range pending {
		ids = append(ids, pending[i].ID)
		jh.Log(fmt.Sprintf("setup %q is linked to this world backup", pending[i].Name))
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		return store.TxLinkPendingSetups(ctx, tx, inst.ID, world.ID, ids)
	}
}

// SaveVersion saves inst's current setup as an automatic setup named name, recorded as caused by
// requestedBy, before a mod change that archives no world, unless inst turns it off. It returns
// the finish step that records it, nil when nothing was saved; a setup that cannot be captured
// is logged on jh. scratch is a directory the capture may use and the caller removes.
func (s *SetupJobs) SaveVersion(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, name, requestedBy, scratch string,
) func(context.Context, *sql.Tx) error {
	setup := automaticSetup{name: name, createdBy: requestedBy, staging: scratch, before: "change"}
	return s.saveVersion(ctx, jh, inst, &setup)
}

// saveVersion captures inst's current setup as the automatic setup a describes, light or full as
// inst asks, and returns the finish step that saves it; nil when inst turns it off or the capture
// fails, which is logged on jh.
func (s *SetupJobs) saveVersion(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, a *automaticSetup,
) func(context.Context, *sql.Tx) error {
	mode, _ := ParseSetupBeforeUpdate(inst.SetupBeforeUpdate)
	if mode == SetupBeforeUpdateOff {
		return nil
	}
	snap, err := (&SetupState{DB: s.DB}).Capture(ctx, inst)
	if err != nil {
		a.warn(ctx, jh, inst, err)
		return nil
	}
	snap.Light = mode == SetupBeforeUpdateLight
	saved, err := s.saveAutomatic(ctx, jh, inst, &snap, a)
	if err != nil {
		a.warn(ctx, jh, inst, err)
	}
	return saved.finish
}

// automaticSetup is a setup the panel saves on its own before it changes a server.
type automaticSetup struct {
	name string
	// createdBy is the user whose action the setup comes before, "" for the panel's own.
	createdBy string
	// world is the world backup the setup links, nil for none. Its ID names the backup kept for
	// the world once the finish has recorded it.
	world *store.Backup
	// linked reports that the same finish links world to the setups waiting for one.
	linked bool
	// spare is an automatic setup pruning keeps whatever its age: the one being restored.
	spare string
	// prunesLater reports that the caller applies the server's setup retention itself, once it is known which
	// build the server ends on.
	prunesLater bool
	// staging is a scratch directory for the capture.
	staging string
	// before names what is about to happen, for the job log: "restore", "update" or "change".
	before string
}

// savedVersion is the setup that holds a server as it is before a change.
type savedVersion struct {
	// id and name are that setup's: the new one's, or the newest one's when it already holds the same.
	id, name string
	// mods are the server's mods with the hashes of their files as they are now.
	mods []SetupMod
	// finish publishes the new setup, nil when none is needed.
	finish func(context.Context, *sql.Tx) error
}

// worldID is the ID of the world backup a links, "" for none.
func (a *automaticSetup) worldID() string {
	if a.world == nil {
		return ""
	}
	return a.world.ID
}

// warn records on jh and in the log that the automatic setup was not saved.
func (a *automaticSetup) warn(ctx context.Context, jh *jobs.Handle, inst *store.Instance, err error) {
	jh.Log(fmt.Sprintf("warning: the setup before this %s was not saved: %v", a.before, err))
	slog.WarnContext(ctx, "automatic setup not saved", slog.String("instance_id", inst.ID),
		slog.String("before", a.before), slog.Any("error", err))
}

// saveAutomatic retains current's package and config files as the automatic setup a describes,
// and returns it with the finish step that publishes it and, unless a.prunesLater, applies inst's
// setup retention, sparing a.spare. There is no finish step when inst's newest setup already holds
// the same setup and world.
func (s *SetupJobs) saveAutomatic(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, current *SetupSnapshot, a *automaticSetup,
) (savedVersion, error) {
	row, refs, mods, err := s.captureAutomatic(ctx, inst, current, a)
	if err != nil {
		return savedVersion{}, err
	}
	if same := s.coveredByNewest(ctx, row, a.linked); same != nil {
		jh.Log(fmt.Sprintf("the setup before this %s is unchanged since setup %q; no new one was saved",
			a.before, same.Name))
		return savedVersion{id: same.ID, name: same.Name, mods: mods}, nil
	}
	return savedVersion{id: row.ID, name: row.Name, mods: mods, finish: func(ctx context.Context, tx *sql.Tx) error {
		row.BackupID = a.worldID()
		if err := store.TxSaveSetup(ctx, tx, row, refs); err != nil {
			return err
		}
		if a.prunesLater {
			return nil
		}
		return store.TxPruneAutomaticSetups(ctx, tx, inst.ID, a.spare)
	}}, nil
}

// captureAutomatic stores current's package and config bytes and builds the automatic setup row
// a describes. It returns that row's mods too, hashed as their files are now.
func (s *SetupJobs) captureAutomatic(
	ctx context.Context, inst *store.Instance, current *SetupSnapshot, a *automaticSetup,
) (*store.SavedSetup, []store.SetupArtifactRef, []SetupMod, error) {
	if err := os.MkdirAll(a.staging, 0o750); err != nil {
		return nil, nil, nil, fmt.Errorf("create staging for the automatic setup: %w", err)
	}
	snap := *current
	snap.Mods = slices.Clone(current.Mods)
	refs, err := s.retainSetup(ctx, inst, &snap, a.staging)
	if err != nil {
		return nil, nil, nil, err
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("encode the automatic setup: %w", err)
	}
	return &store.SavedSetup{
		ID: store.NewID(), InstanceID: inst.ID, Name: setupName(a.name), CreatedBy: a.createdBy,
		GameBuildID: deref(inst.GameBuildID), WorldName: inst.WorldName, SnapshotJSON: string(raw),
		BackupID: a.worldID(), Automatic: true, Configs: snap.ConfigFiles,
		ConfigsTruncated: snap.ConfigsTruncated, ModsFingerprint: ModsFingerprint(snap.Mods),
	}, refs, snap.Mods, nil
}

// coveredByNewest returns the instance's newest setup when it holds what row holds and row links
// no world backup, the newest setup links the same one, or linked reports the same finish links it to the
// newest setup, which waits for one; nil otherwise or when it cannot be read.
func (s *SetupJobs) coveredByNewest(ctx context.Context, row *store.SavedSetup, linked bool) *store.SavedSetup {
	newest, _, err := s.DB.NewestSetup(ctx, row.InstanceID)
	if err != nil || newest == nil {
		return nil
	}
	if row.BackupID != "" && row.BackupID != newest.BackupID && (!linked || !newest.WorldPending) {
		return nil
	}
	if !sameSetup(row, newest) {
		return nil
	}
	return newest
}

// sameSetup reports whether b holds what a holds: the same game build, launch settings, mods with
// their files, and config files, and every package a keeps unless b is light only when a is. A
// setup saved before setups covered the config tree is never the same.
func sameSetup(a, b *store.SavedSetup) bool {
	if a.GameBuildID != b.GameBuildID {
		return false
	}
	snapA, errA := DecodeSetupSnapshot(a)
	snapB, errB := DecodeSetupSnapshot(b)
	if errA != nil || errB != nil || !snapA.ConfigTree || !snapB.ConfigTree || (snapB.Light && !snapA.Light) {
		return false
	}
	launchA, errA := json.Marshal(snapA.Instance)
	launchB, errB := json.Marshal(snapB.Instance)
	if errA != nil || errB != nil || !bytes.Equal(launchA, launchB) {
		return false
	}
	return sameMods(snapA.Mods, snapB.Mods) && slices.Equal(snapA.ConfigFiles, snapB.ConfigFiles)
}

// sameMods reports whether a and b are the same mods with the same files and marks, in any order.
func sameMods(a, b []SetupMod) bool {
	byName := func(x, y SetupMod) int { return strings.Compare(x.FullName, y.FullName) }
	return slices.Equal(slices.SortedFunc(slices.Values(a), byName), slices.SortedFunc(slices.Values(b), byName))
}

// sameSettings reports whether a and b are the same launch and backup settings. The name of the world, which a
// restore leaves alone, does not count.
func sameSettings(a, b *ManifestLaunch) bool {
	x, y := *a, *b
	x.WorldName, y.WorldName = "", ""
	rawX, errX := json.Marshal(x)
	rawY, errY := json.Marshal(y)
	return errX == nil && errY == nil && bytes.Equal(rawX, rawY)
}

// setupName is name cut to MaxSetupNameBytes without splitting a character.
func setupName(name string) string {
	for len(name) > MaxSetupNameBytes {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

// joinFinish runs the finish steps that are not nil in order, and is nil when all are.
func joinFinish(steps ...func(context.Context, *sql.Tx) error) func(context.Context, *sql.Tx) error {
	steps = slices.DeleteFunc(steps, func(f func(context.Context, *sql.Tx) error) bool { return f == nil })
	if len(steps) == 0 {
		return nil
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		for _, step := range steps {
			if err := step(ctx, tx); err != nil {
				return err
			}
		}
		return nil
	}
}
