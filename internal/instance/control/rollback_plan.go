package control

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

// RollbackChoice is what a person chose to bring back from a saved version. The request, the preview, the stored job
// and the audit entry share it. The zero value restores mods, configs and settings.
type RollbackChoice struct {
	// World restores a world backup with the setup: WorldBackupID, or the one the setup links
	// when that is empty.
	World bool `json:"world,omitempty"`
	// WorldBackupID is the backup World restores, any of the server's.
	WorldBackupID string `json:"world_backup_id,omitempty"`
	// Game brings back the game build the setup was saved with.
	Game bool `json:"game,omitempty"`
	// Start starts the server once everything is restored.
	Start bool `json:"start,omitempty"`
	// ModsOnly keeps the current launch and backup settings.
	ModsOnly bool `json:"mods_only,omitempty"`
	// Mods and Configs restore the setup's mods and its config files, which they do when left out.
	Mods    *bool `json:"mods,omitempty"`
	Configs *bool `json:"configs,omitempty"`
	// AllowNewWorld accepts that the game the server then has may not read the world that stays, and starts a new, empty
	// one. The world is then backed up, and that backup is kept.
	AllowNewWorld bool `json:"allow_new_world,omitempty"`
}

// keeps is the parts of the setup that c leaves as the server has them.
func (c *RollbackChoice) keeps() KeptParts {
	off := func(part *bool) bool { return part != nil && !*part }
	return KeptParts{Mods: off(c.Mods), Configs: off(c.Configs), Settings: c.ModsOnly}
}

// Empty reports whether c brings nothing back.
func (c *RollbackChoice) Empty() bool {
	return c.keeps() == KeptParts{Mods: true, Configs: true, Settings: true} && !c.Game && !c.World
}

// NoticePart is the part of a rollback a notice is about.
type NoticePart string

// The parts a notice can be about. PartServer is the server as a whole, and PartUndo going back afterwards.
const (
	PartServer   NoticePart = "server"
	PartMods     NoticePart = "mods"
	PartConfigs  NoticePart = "configs"
	PartSettings NoticePart = "settings"
	PartGame     NoticePart = "game"
	PartWorld    NoticePart = "world"
	PartUndo     NoticePart = "undo"
)

// NoticeLevel is what a notice asks of a person.
type NoticeLevel string

const (
	// LevelNote is a consequence to know.
	LevelNote NoticeLevel = "note"
	// LevelConfirm is a consequence a person has to agree to.
	LevelConfirm NoticeLevel = "confirm"
	// LevelBlock keeps the rollback from running.
	LevelBlock NoticeLevel = "block"
)

// Notice tells a person one thing about a rollback before it runs.
type Notice struct {
	Part  NoticePart  `json:"part"`
	Level NoticeLevel `json:"level"`
	Text  string      `json:"text"`
	// err is the refusal behind the notice, nil for a note and for a block without an error code of its own.
	err error
}

// block is the notice of what keeps part from being restored.
func block(part NoticePart, format string, args ...any) Notice {
	return Notice{Part: part, Level: LevelBlock, Text: fmt.Sprintf(format, args...)}
}

// note is the notice of a consequence for part.
func note(part NoticePart, format string, args ...any) Notice {
	return Notice{Part: part, Level: LevelNote, Text: fmt.Sprintf(format, args...)}
}

// refusal turns err into a notice about part at level when it is one of the errors that refuse a rollback. Any other
// error is returned, since it says that nothing is known.
func refusal(part NoticePart, level NoticeLevel, err error) ([]Notice, error) {
	var (
		tooNew   *WorldTooNewError
		noGame   *GameNotRestorableError
		inTheWay *InTheWayError
		noSpace  *instance.NotEnoughSpaceError
	)
	switch {
	case err == nil:
		return nil, nil
	case errors.As(err, &tooNew), errors.As(err, &noGame), errors.As(err, &inTheWay), errors.As(err, &noSpace):
		return []Notice{{Part: part, Level: level, Text: err.Error(), err: err}}, nil
	}
	return nil, err
}

// consent is refusal for the world that stays on the server, which a person can agree to. The notice says what happens
// then.
func consent(err error) ([]Notice, error) {
	found, err := refusal(PartWorld, LevelConfirm, err)
	for i := range found {
		var risk interface{ Anyway() string }
		if errors.As(found[i].err, &risk) {
			found[i].Text = risk.Anyway() + " Your world is backed up first, and that backup is kept."
		}
	}
	return found, err
}

// refusalAt returns the first error behind notices at level, nil when there is none.
func refusalAt(notices []Notice, level NoticeLevel) error {
	for i := range notices {
		if notices[i].Level == level && notices[i].err != nil {
			return notices[i].err
		}
	}
	return nil
}

// refuse returns why a rollback with notices must not run: an error with a code of its own before others, and last what
// a person has to agree to, unless they have, which agreed says. It is nil when nothing speaks against it.
func refuse(notices []Notice, agreed bool) error {
	if err := refusalAt(notices, LevelBlock); err != nil {
		return err
	}
	for i := range notices {
		if notices[i].Level == LevelBlock {
			return errors.New(notices[i].Text)
		}
	}
	if agreed {
		return nil
	}
	return refusalAt(notices, LevelConfirm)
}

// RollbackPlan is everything known about restoring a saved version on a server before anything is unpacked.
type RollbackPlan struct {
	// Restore is what would be restored. Its ETag is the fingerprint of the server the plan was made for.
	Restore SetupRestoreSubmission
	// Snapshot is what the version brings back of itself. Current is the server's own setup with the config files that
	// the version covers, parts that stay included.
	Snapshot, Current SetupSnapshot
	Notices           []Notice
	// agreed is whether the person has agreed to what the notices ask.
	agreed bool
}

// Problems is what keeps the plan from running, for a person.
func (p *RollbackPlan) Problems() []string {
	problems := []string{}
	for i := range p.Notices {
		if p.Notices[i].Level == LevelBlock {
			problems = append(problems, p.Notices[i].Text)
		}
	}
	return problems
}

// Refusal is the error with a code of its own that keeps part from being restored, nil when there is none.
func (p *RollbackPlan) Refusal(part NoticePart) error {
	return refusalAt(
		slices.DeleteFunc(slices.Clone(p.Notices), func(n Notice) bool { return n.Part != part }),
		LevelBlock,
	)
}

// blocked reports whether something keeps part from being restored.
func (p *RollbackPlan) blocked(part NoticePart) bool {
	return slices.ContainsFunc(p.Notices, func(n Notice) bool { return n.Part == part && n.Level == LevelBlock })
}

// Unconfirmed is the first consequence of the plan that a person still has to agree to, nil when there is none.
func (p *RollbackPlan) Unconfirmed() error {
	if p.agreed {
		return nil
	}
	return refusalAt(p.Notices, LevelConfirm)
}

// Plan works out what restoring choice of the version row, with its package references refs, on inst means. It reads
// only, and what speaks against it is in the plan's notices.
func (r *SetupRollback) Plan(
	ctx context.Context, inst *store.Instance, row *store.SavedSetup, refs []store.SetupArtifactRef,
	choice *RollbackChoice,
) (*RollbackPlan, error) {
	p, err := r.planVersion(ctx, inst, row, refs, choice)
	if err != nil {
		return nil, err
	}
	current, etag, err := (&SetupState{DB: r.Setups.DB}).Current(ctx, inst)
	if err != nil {
		return nil, err
	}
	p.Restore.ETag, p.Current = etag, current.ScopedTo(&p.Snapshot)
	for _, check := range []func(context.Context, *RollbackPlan) ([]Notice, error){
		r.serverNotices, r.fileNotices, r.modsNotices, r.gameNotices,
	} {
		found, err := check(ctx, p)
		if err != nil {
			return nil, err
		}
		p.Notices = append(p.Notices, found...)
	}
	if broken := undoNotices(inst, &current); len(broken) > 0 {
		p.Notices = slices.DeleteFunc(p.Notices, func(n Notice) bool { return n.Part == PartUndo })
		p.Notices = append(p.Notices, broken...)
	}
	return p, nil
}

// planVersion is the part of Plan that holds whatever another job is doing to the server's files and container. It
// leaves out Current and the ETag.
func (r *SetupRollback) planVersion(
	ctx context.Context, inst *store.Instance, row *store.SavedSetup, refs []store.SetupArtifactRef,
	choice *RollbackChoice,
) (*RollbackPlan, error) {
	snap, err := DecodeSetupSnapshot(row)
	if err != nil {
		return nil, err
	}
	keep := choice.keeps()
	if keep.Mods {
		refs = nil
	}
	p := &RollbackPlan{
		Snapshot: keep.cut(&snap), agreed: choice.AllowNewWorld,
		Restore: SetupRestoreSubmission{
			Instance: inst, Setup: row, Refs: refs, Keep: keep, KeepWorld: choice.AllowNewWorld,
		},
	}
	if choice.Game {
		p.Restore.Game = GameToRestore(inst, row)
	}
	if choice.World {
		if p.Restore.World, err = r.world(ctx, row, choice); err != nil {
			return nil, err
		}
	}
	if !keep.Settings {
		if err := r.Setups.ValidateSettings(ctx, inst, &snap.Instance); err != nil {
			p.Notices = append(p.Notices, block(PartSettings, "%v", err))
		}
	}
	packages, err := r.packageNotices(ctx, p)
	if err != nil {
		return nil, err
	}
	refusals, err := r.refusals(ctx, inst, &p.Restore, choice)
	if err != nil {
		return nil, err
	}
	space, err := refusal(PartServer, LevelBlock, r.Setups.CheckSpace(&p.Restore, &p.Snapshot))
	if err != nil {
		return nil, err
	}
	p.Notices = slices.Concat(p.Notices, packages, refusals, space)
	return p, nil
}

// recheck refuses the restore sub of choice on inst, the server as the restore finds it, for what can have changed
// since it was planned, apart from what the restore checks by itself.
func (r *SetupRollback) recheck(
	ctx context.Context, inst *store.Instance, sub *SetupRestoreSubmission, choice *RollbackChoice,
) error {
	if choice.Game && sub.Game == "" && GameToRestore(inst, sub.Setup) != "" {
		return errors.New("the server's game was changed while the version was unpacked")
	}
	refusals, err := r.refusals(ctx, inst, sub, choice)
	if err != nil {
		return err
	}
	return refuse(refusals, choice.AllowNewWorld)
}

// serverNotices refuses a server that runs in Docker although it is recorded as stopped.
func (r *SetupRollback) serverNotices(ctx context.Context, p *RollbackPlan) ([]Notice, error) {
	inst := p.Restore.Instance
	if inst.State != string(instance.StateStopped) {
		return nil, nil
	}
	err := AssertStopped(ctx, r.Setups.Runtime, inst)
	if errors.Is(err, instance.ErrServerRunning) {
		return []Notice{block(PartServer, "The game container is running. Stop it before restoring.")}, nil
	}
	return nil, err
}

// fileNotices refuses a version whose files cannot take the place of the server's.
func (r *SetupRollback) fileNotices(_ context.Context, p *RollbackPlan) ([]Notice, error) {
	target, err := SetupPaths(p.Snapshot.Mods, p.Snapshot.ConfigPaths())
	if err != nil {
		return nil, nil //nolint:nilerr // packageNotices refuses such a version
	}
	current, err := SetupPaths(p.Current.Mods, p.Current.ConfigPaths())
	if err != nil {
		return nil, err
	}
	if err := PreflightSetupTargets(p.Restore.Instance, current, target); err != nil {
		return []Notice{block(PartMods, "Restore target conflicts with current files: %v", err)}, nil
	}
	return nil, nil
}

// packageNotices refuses a version that is invalid, or of which the panel no longer has a package or a config file and
// cannot get it.
func (r *SetupRollback) packageNotices(ctx context.Context, p *RollbackPlan) ([]Notice, error) {
	var notices []Notice
	if _, err := SetupPaths(p.Snapshot.Mods, p.Snapshot.ConfigPaths()); err != nil {
		notices = append(notices, block(PartMods, "This version's files or configuration are invalid: %v", err))
	}
	if err := ValidateSetupRefs(&p.Snapshot, p.Restore.Refs); err != nil {
		notices = append(notices, block(PartMods, "A saved package payload is missing or invalid."))
	}
	missing, err := r.Setups.UnavailableArchives(ctx, &p.Snapshot, p.Restore.Refs)
	if err != nil {
		return nil, err
	}
	for _, name := range missing {
		notices = append(notices, block(PartMods, "%s is not in the download cache and no enabled "+
			"registry lists it, so this light setup cannot restore it.", name))
	}
	blobs := setupblob.New(r.Setups.DataRoot)
	for _, ref := range p.Restore.Refs {
		if _, err := blobs.Verify(ref.SHA256); err != nil {
			notices = append(notices, block(PartMods, "Package files for %s are unavailable.", ref.FullName))
		}
	}
	for _, c := range p.Snapshot.ConfigFiles {
		if _, err := blobs.Verify(c.SHA256); err != nil {
			notices = append(notices, block(PartConfigs, "The saved %s is unavailable.", c.File))
		}
	}
	return notices, nil
}

// refusals says what speaks against bringing back the game on inst, or against the world it then has.
func (r *SetupRollback) refusals(
	ctx context.Context, inst *store.Instance, sub *SetupRestoreSubmission, choice *RollbackChoice,
) ([]Notice, error) {
	if choice.Game {
		found, err := refusal(PartGame, LevelBlock, r.checkGame(ctx, inst, sub.Setup))
		if err != nil || len(found) > 0 {
			return found, err
		}
	}
	return r.worldNotices(ctx, inst, sub, choice.Start)
}

// worldNotices says whether the game that sub leaves on inst reads the world it leaves there. start is whether the
// server is started on it.
func (r *SetupRollback) worldNotices(
	ctx context.Context, inst *store.Instance, sub *SetupRestoreSubmission, start bool,
) ([]Notice, error) {
	builds := r.Setups.GameBuilds
	switch {
	case sub.World != nil && sub.Game != "":
		err := builds.CheckRollback(ctx, inst, sub.Game, sub.World)
		if err == nil {
			err = checkNotSetAside(inst, worldsLocalDir(inst))
		}
		return refusal(PartWorld, LevelBlock, err)
	case sub.World != nil:
		return refusal(PartWorld, LevelBlock, r.Restorer.Check(ctx, inst, sub.World))
	case sub.Game != "":
		if err := builds.CheckRollback(ctx, inst, sub.Game, nil); err != nil {
			return consent(err)
		}
		played, err := instance.HasWorldFiles(inst.DataDir)
		if err != nil {
			return nil, fmt.Errorf("look for a world: %w", err)
		}
		change := r.gameChange(ctx, inst, sub.Game)
		if !played || !change.goesBack() || builds.playedOn(ctx, inst) == sub.Game {
			return nil, nil
		}
		return []Notice{note(PartWorld, "It is not tested whether things built or stored on %s survive on %s. "+
			"The world is backed up first.", gameName(&change.from), gameName(&change.to))}, nil
	case start:
		return consent(builds.CheckStart(ctx, inst))
	}
	return nil, nil
}

// gameChange is the change from inst's game to the build game.
func (r *SetupRollback) gameChange(ctx context.Context, inst *store.Instance, game string) *gameChange {
	builds := r.Setups.GameBuilds
	return &gameChange{from: builds.builtFrom(ctx, installedBuild(inst)), to: builds.builtFrom(ctx, game)}
}

// installedBuild is the build in inst's server folder, or the one recorded for it when the folder does not say.
func installedBuild(inst *store.Instance) string {
	if id, err := instance.InstalledBuildID(inst.DataDir); err == nil {
		return id
	}
	return deref(inst.GameBuildID)
}

// modsNotices says when mods that differ from the version's meet its game, or the version's own meet another game than
// they were saved with.
func (r *SetupRollback) modsNotices(ctx context.Context, p *RollbackPlan) ([]Notice, error) {
	inst, builds := p.Restore.Instance, r.Setups.GameBuilds
	version, err := DecodeSetupSnapshot(p.Restore.Setup)
	if err != nil || !setupModsChanged(p.Current.Mods, version.Mods) {
		return nil, err
	}
	saved, runs := p.Restore.Setup.GameBuildID, cmp.Or(p.Restore.Game, installedBuild(inst))
	before, after := builds.builtFrom(ctx, saved), builds.builtFrom(ctx, runs)
	switch {
	case p.Restore.Keep.Mods:
		if p.Restore.Game != "" && len(p.Current.Mods) > 0 {
			return []Notice{note(PartMods, "The installed mods stay and may not work on %s.", gameName(&after))}, nil
		}
	case instance.KnownBuildID(saved) && instance.KnownBuildID(runs) && saved != runs && len(version.Mods) > 0:
		return []Notice{note(PartMods, "These mods were used with %s and may not work on %s.",
			gameName(&before), gameName(&after))}, nil
	}
	return nil, nil
}

// gameNotices says what putting p's game in place changes besides the game itself. It says nothing when that game
// stays or cannot come back.
func (r *SetupRollback) gameNotices(ctx context.Context, p *RollbackPlan) ([]Notice, error) {
	inst, game := p.Restore.Instance, p.Restore.Game
	if game == "" || p.blocked(PartGame) {
		return nil, nil
	}
	var notices []Notice
	change := r.gameChange(ctx, inst, game)
	from, to := gameName(&change.from), gameName(&change.to)
	switch {
	case !instance.KnownBuildID(change.from.BuildID):
		notices = append(notices, note(PartGame,
			"Valmin does not know which game this server runs now, so it may not be able to bring it back."))
	case !instance.BuildCached(instance.CacheDir(r.Setups.DataRoot), change.from.BuildID):
		notices = append(notices, note(PartGame,
			"Valmin has no copy of %s. You can get it back only while Steam offers it.", from))
	}
	if change.goesBack() {
		notices = append(notices, note(PartGame, "Updates will skip %s until a newer one is out.", from))
	}
	branch, err := r.Setups.GameBuilds.branchFor(ctx, inst, game)
	if err != nil {
		return nil, err
	}
	if branch != inst.GameBranch {
		notices = append(notices, note(PartGame, "The server will follow the Steam branch %s. If a password is "+
			"saved for the branch it follows now, it is deleted.", branch))
	}
	players, err := r.playersNotice(ctx, change, to)
	if err != nil {
		return nil, err
	}
	added, err := r.addedNotices(ctx, inst, p.Current.ConfigPaths())
	return slices.Concat(notices, players, added), err
}

// playersNotice says where players get the game of change, named to, unless both games are known to speak the same
// network version.
func (r *SetupRollback) playersNotice(ctx context.Context, change *gameChange, to string) ([]Notice, error) {
	if v := change.to.NetworkVersion; v != 0 && v == change.from.NetworkVersion {
		return nil, nil
	}
	observed, err := lastObservedBuild(ctx, r.Setups.DB)
	if err != nil {
		return nil, err
	}
	where := "Valmin does not know whether Steam still offers it."
	if observed != nil {
		if len(observed.Branches) > 0 {
			where = "Steam did not offer it when Valmin last looked for updates."
		}
		var branches []string
		for branch, build := range observed.BranchBuilds() {
			if build == change.to.BuildID {
				branches = append(branches, branch)
			}
		}
		if len(branches) > 0 {
			slices.Sort(branches)
			where = "Steam offers it on the branch " + strings.Join(branches, " or ") + "."
		}
	}
	return []Notice{note(PartGame, "Players may need %s too. %s", to, where)}, nil
}

// exceptAdded says that a rollback which removes files a person added does not bring them back when it is undone.
var exceptAdded = note(PartUndo, "You can undo this, except for the files you added that are removed.")

// addedNotices names the files a person added to inst that another game's folder does not get, as far as they can be
// told. Links are among them, except those to the config files configs, whose content is kept or saved.
func (r *SetupRollback) addedNotices(ctx context.Context, inst *store.Instance, configs []string) ([]Notice, error) {
	const lost = "outside the mods folder, other than config files and those of a mod loader, are removed and not saved."
	mods, err := r.Setups.DB.InstanceMods(ctx, inst.ID)
	if err != nil {
		return nil, fmt.Errorf("read the installed mods: %w", err)
	}
	added, err := instance.FindAddedFiles(inst.DataDir, instance.CacheDir(r.Setups.DataRoot), mods)
	links, linksErr := instance.ConfigLinks(inst.DataDir)
	if err := errors.Join(err, linksErr); err != nil {
		slog.WarnContext(ctx, "the files added to a server were not listed for a rollback",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
		return []Notice{note(PartGame, "Valmin could not look for files you added. Those "+lost), exceptAdded}, nil
	}
	var files []string
	for _, group := range added.Removed {
		files = append(files, group.Files...)
	}
	links = slices.DeleteFunc(links, func(link string) bool { return slices.Contains(configs, link) })
	var notices []Notice
	if len(links) > 0 {
		notices = append(
			notices,
			note(PartGame, "These links among the config files are removed: %s.", listFiles(links)),
		)
	}
	if len(files) > 0 {
		notices = append(
			notices,
			note(PartGame, "These files you added are removed and not saved: %s.", listFiles(files)),
		)
	}
	if !added.RemovedKnown {
		notices = append(notices, note(PartGame, "Files you added "+lost+
			" Valmin cannot list them without a copy of the installed game."))
	}
	if len(notices) > 0 {
		notices = append(notices, exceptAdded)
	}
	return notices, nil
}

// undoNotices says when the server as it is cannot be saved to go back to, because files of its mods are missing.
func undoNotices(inst *store.Instance, current *SetupSnapshot) []Notice {
	var broken []string
	for i := range current.Mods {
		if mod := &current.Mods[i]; !modFilesPresent(inst, mod) {
			broken = append(broken, mod.FullName)
		}
	}
	if len(broken) == 0 {
		return nil
	}
	return []Notice{note(PartUndo, "This cannot be undone: files of %s are missing.", listFiles(broken))}
}

// modFilesPresent reports whether every file a version has to hold of mod can be read on inst.
func modFilesPresent(inst *store.Instance, mod *SetupMod) bool {
	entries, err := setupManifest(mod)
	if err != nil {
		return false
	}
	return !slices.ContainsFunc(entries, func(e installer.ManifestEntry) bool {
		if installer.UserConfig(e.Path) {
			return false
		}
		f, err := openManagedSetupFile(inst, mod.FullName, e)
		if err != nil {
			return true
		}
		return f.Close() != nil
	})
}
