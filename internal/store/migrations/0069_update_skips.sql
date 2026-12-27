-- The game builds and mod versions each server leaves alone: nothing offers or installs them on its own.
-- full_name is empty for the game, whose version is the Steam build; a build is skipped alone, since the
-- numbers of two branches say nothing about each other. A mod version stands for every older one too. The rows
-- are apart from the installed mods, which a rollback writes again.
CREATE TABLE update_skips (
    instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    full_name TEXT NOT NULL,
    version TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (instance_id, full_name, version)
);
