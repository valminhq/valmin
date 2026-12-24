-- What each Steam build of the game states about itself, read from its own code. A row outlives the
-- build's files, so a backup of an older build can still name its version. Zero and the empty string
-- mean the build does not state the value. downloaded is 1 when the panel's own download was read and 0
-- for a server's files, which the server can change: such a row is only good for showing.
CREATE TABLE game_builds (
    build_id TEXT PRIMARY KEY,
    game_version TEXT NOT NULL DEFAULT '',
    world_version INTEGER NOT NULL,
    network_version INTEGER NOT NULL,
    item_version INTEGER NOT NULL DEFAULT 0,
    downloaded INTEGER NOT NULL CHECK (downloaded IN (0, 1)),
    recorded_at TEXT NOT NULL
);
