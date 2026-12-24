-- Whether the operator keeps this setup: the automatic setup counts neither count nor change it, its game
-- build is kept with it, and it cannot be deleted until it is no longer kept.
ALTER TABLE saved_setups ADD COLUMN kept BOOLEAN NOT NULL DEFAULT FALSE;
