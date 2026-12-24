package store

import (
	"context"
	"fmt"
)

// heldBuilds selects, as instance_id and build_id, the older game builds each server keeps: the last ones
// it ran before the one it runs now, as many as its game_builds_kept.
const heldBuilds = `
	SELECT instance_id, build_id FROM (
		SELECT b.instance_id, b.build_id, i.game_builds_kept,
			ROW_NUMBER() OVER (PARTITION BY b.instance_id ORDER BY b.left_at DESC, b.build_id DESC) AS nth
		FROM instance_builds b JOIN instances i ON i.id = b.instance_id
		WHERE b.build_id IS NOT i.game_build_id
	) WHERE nth <= game_builds_kept`

// keptSetupBuilds selects, as instance_id and build_id, the game builds of the setups the operator keeps, but
// for the one the setup's server runs now.
const keptSetupBuilds = `
	SELECT s.instance_id, s.game_build_id AS build_id
	FROM saved_setups s JOIN instances i ON i.id = s.instance_id
	WHERE s.kept AND s.game_build_id <> '' AND s.game_build_id IS NOT i.game_build_id`

// heldSetups selects the ids of the setups kept with heldBuilds: on each build its server's newest one, and
// the newest one that links a world backup.
const heldSetups = `
	SELECT id FROM (
		SELECT s.id, s.backup_id,
			ROW_NUMBER() OVER (PARTITION BY s.instance_id, s.game_build_id
				ORDER BY s.created_at DESC, s.id DESC) AS nth,
			ROW_NUMBER() OVER (PARTITION BY s.instance_id, s.game_build_id, s.backup_id IS NULL
				ORDER BY s.created_at DESC, s.id DESC) AS nth_alike
		FROM saved_setups s JOIN (` + heldBuilds + `) h
			ON h.instance_id = s.instance_id AND h.build_id = s.game_build_id
	) WHERE nth = 1 OR (nth_alike = 1 AND backup_id IS NOT NULL)`

// noteBuildLeft records that instance id is leaving the game build on its row for next. A row without a
// Steam build id, as an old one can be, leaves nothing to record.
func noteBuildLeft(ctx context.Context, ex execer, id, next string) error {
	if _, err := ex.ExecContext(ctx, `
		INSERT INTO instance_builds (instance_id, build_id, left_at)
		SELECT id, game_build_id, ? FROM instances
		WHERE id = ? AND game_build_id GLOB '[0-9]*' AND game_build_id <> ?
		ON CONFLICT (instance_id, build_id) DO UPDATE SET left_at = excluded.left_at`,
		Now(), id, next); err != nil {
		return fmt.Errorf("record the game build instance %s leaves: %w", id, err)
	}
	return nil
}

// HeldGameBuilds maps each game build a server keeps besides the one it runs, as one of its older ones or for
// a kept setup, to the servers keeping it. A build absent from the map is kept by none, though one may run it.
func (db *DB) HeldGameBuilds(ctx context.Context) (map[string][]string, error) {
	rows, err := db.Reader.QueryContext(ctx, heldBuilds+` UNION `+keptSetupBuilds+` ORDER BY instance_id`)
	if err != nil {
		return nil, fmt.Errorf("list kept game builds: %w", err)
	}
	defer func() { _ = rows.Close() }()
	held := map[string][]string{}
	for rows.Next() {
		var instanceID, buildID string
		if err := rows.Scan(&instanceID, &buildID); err != nil {
			return nil, fmt.Errorf("scan kept game build: %w", err)
		}
		held[buildID] = append(held[buildID], instanceID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list kept game builds: %w", err)
	}
	return held, nil
}

// SetupName names a saved setup and its server.
type SetupName struct {
	ID         string
	Name       string
	InstanceID string
	// Kept is whether the operator keeps the setup, and its game build with it.
	Kept bool
}

// SetupsByGameBuild maps each game build to the setups saved on it, newest first.
func (db *DB) SetupsByGameBuild(ctx context.Context) (map[string][]SetupName, error) {
	rows, err := db.Reader.QueryContext(ctx, `
		SELECT game_build_id, id, name, instance_id, kept FROM saved_setups
		WHERE game_build_id <> '' ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list setups by game build: %w", err)
	}
	defer func() { _ = rows.Close() }()
	setups := map[string][]SetupName{}
	for rows.Next() {
		var buildID string
		var s SetupName
		if err := rows.Scan(&buildID, &s.ID, &s.Name, &s.InstanceID, &s.Kept); err != nil {
			return nil, fmt.Errorf("scan setup by game build: %w", err)
		}
		setups[buildID] = append(setups[buildID], s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list setups by game build: %w", err)
	}
	return setups, nil
}
