package control

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/valminhq/valmin/internal/gameversion"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// GameBuilds records what each build of the game states about itself. A build that states nothing
// stays unknown, which is logged and stops nothing.
type GameBuilds struct {
	DB *store.DB
	// CacheDir holds the downloaded builds, one folder per build id.
	CacheDir string
}

// NewGameBuilds returns the GameBuilds of the panel with its data under dataRoot.
func NewGameBuilds(db *store.DB, dataRoot string) *GameBuilds {
	return &GameBuilds{DB: db, CacheDir: instance.CacheDir(dataRoot)}
}

// Record reads the downloaded build id and records it, replacing an earlier reading.
func (g *GameBuilds) Record(ctx context.Context, id string) {
	facts, err := gameversion.Read(filepath.Join(g.CacheDir, id))
	if err != nil {
		logUnknownBuild(ctx, id, err)
		return
	}
	g.save(ctx, id, &facts, true)
}

// Run records the builds not recorded yet: the downloaded ones, then those only a server still has. A
// download also replaces what was read from a server's files. It returns when it has read them all or
// ctx ends.
func (g *GameBuilds) Run(ctx context.Context) {
	// A cache that does not exist yet lists nothing.
	cached, _ := os.ReadDir(g.CacheDir)
	for _, e := range cached {
		if ctx.Err() != nil {
			return
		}
		id := e.Name()
		if instance.BuildCached(g.CacheDir, id) && !g.recorded(ctx, id).Downloaded {
			g.Record(ctx, id)
		}
	}
	instances, err := g.DB.ListInstances(ctx, nil)
	if err != nil {
		slog.WarnContext(ctx, "servers' game builds not read", slog.Any("error", err))
		return
	}
	for i := range instances {
		if ctx.Err() != nil {
			return
		}
		g.RecordInstalled(ctx, instances[i].DataDir)
	}
}

// RecordInstalled records the build installed in the server folder of dataDir unless it is recorded
// already.
func (g *GameBuilds) RecordInstalled(ctx context.Context, dataDir string) {
	id, err := instance.InstalledBuildID(dataDir)
	if err != nil || !instance.KnownBuildID(id) || g.recorded(ctx, id).BuildID != "" {
		return
	}
	facts, err := readInstalled(dataDir, id, gameversion.Read)
	if err != nil {
		logUnknownBuild(ctx, id, err)
		return
	}
	g.save(ctx, id, &facts, false)
}

// readInstalled reads with read what the build id installed under dataDir states. It is an error when an
// update replaced the build meanwhile: the number and the code would be of two builds.
func readInstalled(
	dataDir, id string, read func(serverDir string) (gameversion.Facts, error),
) (gameversion.Facts, error) {
	facts, err := read(instance.ServerDir(dataDir))
	if err != nil {
		return gameversion.Facts{}, err
	}
	after, err := instance.InstalledBuildID(dataDir)
	if err != nil {
		return gameversion.Facts{}, fmt.Errorf("read the build id again: %w", err)
	}
	if after != id {
		return gameversion.Facts{}, fmt.Errorf("build %s replaced it during the reading", after)
	}
	return facts, nil
}

// recorded returns what is recorded for the build id, the zero GameBuild when nothing is or it cannot
// be read.
func (g *GameBuilds) recorded(ctx context.Context, id string) store.GameBuild {
	b, err := g.DB.GameBuild(ctx, id)
	if err != nil {
		slog.WarnContext(ctx, "recorded game build not read", slog.String("build_id", id), slog.Any("error", err))
	}
	return b
}

// save records what the build id states, read from the panel's download or from a server's files.
func (g *GameBuilds) save(ctx context.Context, id string, facts *gameversion.Facts, downloaded bool) {
	if err := g.DB.SaveGameBuild(ctx, gameBuild(id, facts, downloaded)); err != nil {
		slog.WarnContext(ctx, "game build not recorded", slog.String("build_id", id), slog.Any("error", err))
	}
}

// gameBuild is the row of the build id that states facts.
func gameBuild(id string, facts *gameversion.Facts, downloaded bool) *store.GameBuild {
	return &store.GameBuild{
		BuildID: id, GameVersion: facts.Game, WorldVersion: facts.World,
		NetworkVersion: facts.Network, ItemVersion: facts.Item, Downloaded: downloaded,
	}
}

// logUnknownBuild logs that the build id does not state its versions.
func logUnknownBuild(ctx context.Context, id string, err error) {
	slog.InfoContext(ctx, "game build's version unknown", slog.String("build_id", id), slog.Any("error", err))
}
