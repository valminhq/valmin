package control

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/gameversion"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// WorldTooNewError refuses to put a game build on a world it cannot read, which would start a new,
// empty world without saying so.
type WorldTooNewError struct {
	// World is the version the world was saved with, and Reads the highest the build opens.
	World, Reads int
	// WorldGame and Game are the game versions players see, of the world and the build, each empty when
	// it is not known.
	WorldGame, Game string
	// Remedy is a sentence on what to do instead.
	Remedy string
}

func (e *WorldTooNewError) Error() string {
	saved, runs := "a newer Valheim", "This game build"
	if e.WorldGame != "" {
		saved = "Valheim " + e.WorldGame
	}
	if e.Game != "" {
		runs = "Valheim " + e.Game
	}
	return fmt.Sprintf("This world was saved by %s (world version %d). %s reads up to %d and would start a new, "+
		"empty world. %s", saved, e.World, runs, e.Reads, e.Remedy)
}

// Anyway is what happens when the game is put on the world all the same.
func (e *WorldTooNewError) Anyway() string {
	game := "This game build"
	if e.Game != "" {
		game = "Valheim " + e.Game
	}
	return game + " cannot read this world and starts a new, empty one. What is played there can be lost at the next " +
		"start."
}

// Code is the error code the refusal is reported with.
func (e *WorldTooNewError) Code() errcode.Code { return errcode.WorldTooNew }

// GameNotRestorableError refuses to bring back the game of a saved version.
type GameNotRestorableError struct {
	Reason string
	// Risk is what may happen when the game is put on the server's world all the same, "" when that cannot be done.
	Risk string
}

// Anyway is what may happen when the game is brought back all the same.
func (e *GameNotRestorableError) Anyway() string { return cmp.Or(e.Risk, e.Reason) }

func (e *GameNotRestorableError) Error() string { return e.Reason }

// Code is the error code the refusal is reported with.
func (e *GameNotRestorableError) Code() errcode.Code { return errcode.InvalidState }

// Installed returns what the build in the server folder of dataDir states, the zero GameBuild when that
// is not known. The panel's own download is believed over the folder, which the server can change.
func (g *GameBuilds) Installed(ctx context.Context, dataDir string) store.GameBuild {
	id, err := instance.InstalledBuildID(dataDir)
	if err == nil && instance.KnownBuildID(id) {
		if b := g.recorded(ctx, id); b.Downloaded {
			return b
		}
	}
	facts, err := gameversion.Read(instance.ServerDir(dataDir))
	if err != nil {
		return store.GameBuild{}
	}
	return *gameBuild(id, &facts, false)
}

// Downloaded returns what the panel's own download of the build id states, the zero GameBuild when it
// has never read one.
func (g *GameBuilds) Downloaded(ctx context.Context, id string) store.GameBuild {
	if b := g.recorded(ctx, id); b.Downloaded {
		return b
	}
	if !instance.BuildCached(g.CacheDir, id) {
		return store.GameBuild{}
	}
	facts, err := gameversion.Read(filepath.Join(g.CacheDir, id))
	if err != nil {
		return store.GameBuild{}
	}
	return *gameBuild(id, &facts, true)
}

// SavedWorld returns the version of the world inst plays, 0 when it has none or it is not known.
func (g *GameBuilds) SavedWorld(ctx context.Context, inst *store.Instance) int {
	if version := savedWorldVersion(ctx, inst.ID, inst.DataDir, inst.WorldName); version != nil {
		return *version
	}
	return 0
}

// CheckStart returns a WorldTooNewError when the game installed for inst cannot read its world.
func (g *GameBuilds) CheckStart(ctx context.Context, inst *store.Instance) error {
	_, err := g.checkStart(ctx, inst)
	return err
}

// CheckBackup is CheckStart for a backup that stops the running inst and starts it again.
func (g *GameBuilds) CheckBackup(ctx context.Context, inst *store.Instance) error {
	build := g.Installed(ctx, inst.DataDir)
	return g.refuse(ctx, g.SavedWorld(ctx, inst), g.playedOn(ctx, inst), &build,
		"This backup would stop the server for good. Back up without stopping, or stop the server first.")
}

// checkStart is CheckStart, which also reports whether inst has a world but its build states nothing to
// check it against.
func (g *GameBuilds) checkStart(ctx context.Context, inst *store.Instance) (unchecked bool, err error) {
	world, build := g.SavedWorld(ctx, inst), g.Installed(ctx, inst.DataDir)
	return world > 0 && build.WorldVersion == 0, g.refuse(ctx, world, g.playedOn(ctx, inst), &build,
		"Install a newer game version, or restore an older backup.")
}

// ToInstall returns what the build id states, which an update would install for inst, the zero GameBuild
// when that is not known. The panel's own download is believed over the copy inst runs.
func (g *GameBuilds) ToInstall(ctx context.Context, inst *store.Instance, id string) store.GameBuild {
	if build := g.Downloaded(ctx, id); build.WorldVersion != 0 {
		return build
	}
	if installed, err := instance.InstalledBuildID(inst.DataDir); err == nil && installed == id {
		return g.Installed(ctx, inst.DataDir)
	}
	return store.GameBuild{}
}

// CheckUpdate returns a WorldTooNewError when the build id, once installed for inst, could not read its
// world. A build that is neither downloaded nor the one inst runs passes.
func (g *GameBuilds) CheckUpdate(ctx context.Context, inst *store.Instance, id string) error {
	build := g.ToInstall(ctx, inst, id)
	return g.refuse(ctx, g.SavedWorld(ctx, inst), g.playedOn(ctx, inst), &build, "The server keeps the build it has.")
}

// CheckRestore returns a WorldTooNewError when the game installed for inst cannot read the world in b.
// It reads the archive when the version of its world was never recorded.
func (g *GameBuilds) CheckRestore(ctx context.Context, inst *store.Instance, b *store.Backup) error {
	build := g.Installed(ctx, inst.DataDir)
	return g.refuse(ctx, backupWorldVersion(ctx, inst, b), b.GameBuild, &build, "Update the game first.")
}

// backupWorldVersion is the version of the world in b, a backup of inst, 0 when it is not known.
func backupWorldVersion(ctx context.Context, inst *store.Instance, b *store.Backup) int {
	if b.WorldVersion != nil {
		return *b.WorldVersion
	}
	version, err := backup.ArchiveWorldVersion(ctx, b.Path, b.WorldName)
	if err != nil {
		// The restore reads the archive itself and says what is wrong with it.
		slog.WarnContext(ctx, "backup's world version not read before a restore",
			slog.String("instance_id", inst.ID), slog.String("backup_id", b.ID), slog.Any("error", err))
		return 0
	}
	return version
}

// playedWorld is what is known of a world: the version it was saved with and the build it was last played on.
type playedWorld struct {
	version int
	build   store.GameBuild
}

// CheckRollback returns an error when the build id, once put on inst, may not read the world it finds: the one in
// b or, with a nil b, the server's own. A world whose version or build is not known is refused too, unless it was
// last played on that very build.
func (g *GameBuilds) CheckRollback(ctx context.Context, inst *store.Instance, id string, b *store.Backup) error {
	build := g.Downloaded(ctx, id)
	build.BuildID = id
	if b != nil {
		return g.checkPlayed(ctx, &build, &playedWorld{
			version: backupWorldVersion(ctx, inst, b), build: g.builtFrom(ctx, b.GameBuild),
		}, true)
	}
	running := inst.State != string(instance.StateStopped)
	if !running {
		played, err := instance.HasWorldFiles(inst.DataDir)
		if err != nil {
			return fmt.Errorf("look for a world: %w", err)
		}
		if !played {
			return nil
		}
	}
	world := playedWorld{version: g.SavedWorld(ctx, inst), build: g.builtFrom(ctx, g.playedOn(ctx, inst))}
	if installed, err := instance.InstalledBuildID(inst.DataDir); running && err == nil {
		// The game saves the world once more when it stops.
		world.build = g.Installed(ctx, inst.DataDir)
		world.build.BuildID = installed
		world.version = world.build.WorldVersion
	}
	return g.checkPlayed(ctx, &build, &world, false)
}

// branchFor is the Steam branch inst follows once it runs build: the one it follows now when that serves
// build, and otherwise the one the panel downloaded build from.
func (g *GameBuilds) branchFor(ctx context.Context, inst *store.Instance, build string) (string, error) {
	status, err := ObserveGame(ctx, g.DB, inst)
	if err != nil {
		return "", err
	}
	if status.Head == build {
		return inst.GameBranch, nil
	}
	branch, err := instance.ServerBranch(filepath.Join(g.CacheDir, build))
	if err != nil {
		return "", fmt.Errorf("read the branch of the restored game: %w", err)
	}
	return branch, nil
}

// FitsRollback says whether the build id reads the world in b, going by what is recorded, nil when that is not
// known.
func (g *GameBuilds) FitsRollback(ctx context.Context, id string, b *store.Backup) *bool {
	build, played := g.Downloaded(ctx, id), g.builtFrom(ctx, b.GameBuild)
	world := 0
	if b.WorldVersion != nil {
		world = *b.WorldVersion
	}
	fit := instance.FitWorld(world, build.WorldVersion)
	if b.GameBuild == id && id != "" && fit != instance.WorldTooNew {
		return new(true)
	}
	fits := fit.Known()
	if fits != nil && played.ItemVersion > build.ItemVersion && build.ItemVersion > 0 {
		*fits = false
	}
	return fits
}

// builtFrom is what is recorded for the build id, with that id even when nothing is.
func (g *GameBuilds) builtFrom(ctx context.Context, id string) store.GameBuild {
	build := g.recorded(ctx, id)
	build.BuildID = id
	return build
}

// checkPlayed is CheckRollback for world. The items in a world whose build is not known pass when a person chose it,
// which chosen says.
func (g *GameBuilds) checkPlayed(ctx context.Context, build *store.GameBuild, world *playedWorld, chosen bool) error {
	const remedy = "Choose a world backup made with that game, or roll back without the game."
	if err := g.refuse(ctx, world.version, world.build.BuildID, build, remedy); err != nil {
		return err
	}
	if world.build.BuildID == build.BuildID {
		return nil
	}
	name := gameName(build)
	if instance.FitWorld(world.version, build.WorldVersion) == instance.WorldFitUnknown {
		risk := "Valmin does not know whether " + name + " can read this world. If it cannot, it starts a new, empty one."
		if build.WorldVersion == 0 {
			risk += " Valmin cannot warn you at later starts either."
		}
		return &GameNotRestorableError{
			Reason: "It is not known whether " + name + " can read this world, and a game that cannot starts a new, " +
				"empty one. " + remedy,
			Risk: risk,
		}
	}
	switch items := world.build.ItemVersion; {
	case items > build.ItemVersion && build.ItemVersion > 0:
		return &GameNotRestorableError{
			Reason: "This world was last played on " + gameName(&world.build) + ", whose items " + name +
				" may not read. " + remedy,
			Risk: name + " may not read items saved by " + gameName(&world.build) + ".",
		}
	case !chosen && (items == 0 || build.ItemVersion == 0):
		return &GameNotRestorableError{
			Reason: "It is not known whether " + name + " can read the items in this world. " + remedy,
			Risk:   "Valmin does not know whether " + name + " can read the items in this world.",
		}
	}
	return nil
}

// gameName names a build as players know it, or by its number.
func gameName(b *store.GameBuild) string {
	if b.GameVersion == "" {
		return "game build " + b.BuildID
	}
	return "Valheim " + b.GameVersion
}

// CheckImport returns a WorldTooNewError when the game installed for inst cannot read a world saved
// with version.
func (g *GameBuilds) CheckImport(ctx context.Context, inst *store.Instance, version int) error {
	build := g.Installed(ctx, inst.DataDir)
	return g.refuse(ctx, version, "", &build, "Update the game first.")
}

// refuse returns a WorldTooNewError with remedy when build cannot read a world of version world, last
// played on the build playedOn, "" for unknown.
func (g *GameBuilds) refuse(
	ctx context.Context, world int, playedOn string, build *store.GameBuild, remedy string,
) error {
	if instance.FitWorld(world, build.WorldVersion) != instance.WorldTooNew {
		return nil
	}
	e := &WorldTooNewError{World: world, Reads: build.WorldVersion, Game: build.GameVersion, Remedy: remedy}
	// A build that cannot read the world did not save it: it was started on it all the same.
	if saved := g.recorded(ctx, playedOn); saved.WorldVersion >= world {
		e.WorldGame = saved.GameVersion
	}
	return e
}

// playedOn returns the build inst's world was last played with, "" when it is not known.
func (g *GameBuilds) playedOn(ctx context.Context, inst *store.Instance) string {
	played, err := g.DB.WorldPlayed(ctx, inst.ID)
	if err != nil {
		slog.WarnContext(ctx, "the build a world was played with was not read",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
	}
	return played.GameBuild
}
