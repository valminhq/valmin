-- The highest version the world's files in the archive state, 0 when they state none. NULL when the
-- archive was never read for it, which the panel does in the background.
ALTER TABLE backups ADD COLUMN world_version INTEGER;
