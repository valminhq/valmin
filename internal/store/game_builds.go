package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// GameBuild is what one Steam build of the game states about itself. GameVersion is empty and
// ItemVersion 0 when the build does not state them.
type GameBuild struct {
	BuildID        string
	GameVersion    string
	WorldVersion   int
	NetworkVersion int
	ItemVersion    int
	// Downloaded is whether the panel's own download was read. The files of a server, which it can
	// change, are read otherwise, so nothing about another server may be decided from them.
	Downloaded bool
}

// SaveGameBuild records b, replacing what was recorded for its build id. A reading of a server's files
// never replaces one of a download.
func (db *DB) SaveGameBuild(ctx context.Context, b *GameBuild) error {
	if _, err := db.Writer.ExecContext(ctx, `
		INSERT INTO game_builds (
			build_id, game_version, world_version, network_version, item_version, downloaded, recorded_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (build_id) DO UPDATE SET
			game_version = excluded.game_version, world_version = excluded.world_version,
			network_version = excluded.network_version, item_version = excluded.item_version,
			downloaded = excluded.downloaded, recorded_at = excluded.recorded_at
		WHERE excluded.downloaded >= game_builds.downloaded`,
		b.BuildID, b.GameVersion, b.WorldVersion, b.NetworkVersion, b.ItemVersion, b.Downloaded, Now()); err != nil {
		return fmt.Errorf("record game build %s: %w", b.BuildID, err)
	}
	return nil
}

// GameBuild returns what was recorded for the build id, the zero GameBuild when nothing was.
func (db *DB) GameBuild(ctx context.Context, id string) (GameBuild, error) {
	b := GameBuild{BuildID: id}
	err := db.Reader.QueryRowContext(ctx, `
		SELECT game_version, world_version, network_version, item_version, downloaded
		FROM game_builds WHERE build_id = ?`, id,
	).Scan(&b.GameVersion, &b.WorldVersion, &b.NetworkVersion, &b.ItemVersion, &b.Downloaded)
	if errors.Is(err, sql.ErrNoRows) {
		return GameBuild{}, nil
	}
	if err != nil {
		return GameBuild{}, fmt.Errorf("read game build %s: %w", id, err)
	}
	return b, nil
}

// GameBuilds returns every recorded build by its id.
func (db *DB) GameBuilds(ctx context.Context) (map[string]GameBuild, error) {
	rows, err := db.Reader.QueryContext(ctx, `
		SELECT build_id, game_version, world_version, network_version, item_version, downloaded
		FROM game_builds`)
	if err != nil {
		return nil, fmt.Errorf("read game builds: %w", err)
	}
	defer func() { _ = rows.Close() }()
	builds := map[string]GameBuild{}
	for rows.Next() {
		var b GameBuild
		if err := rows.Scan(
			&b.BuildID, &b.GameVersion, &b.WorldVersion, &b.NetworkVersion, &b.ItemVersion, &b.Downloaded,
		); err != nil {
			return nil, fmt.Errorf("scan game build: %w", err)
		}
		builds[b.BuildID] = b
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read game builds: %w", err)
	}
	return builds, nil
}
