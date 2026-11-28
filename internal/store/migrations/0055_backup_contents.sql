-- A hash over the name and bytes of every entry an archive holds, so an archive of a world that
-- is already archived is told from a new one. NULL for archives taken before it was recorded.
ALTER TABLE backups ADD COLUMN contents_sha256 TEXT;
-- When a later archive last found the server's world holding exactly this archive's files. NULL
-- until one did.
ALTER TABLE backups ADD COLUMN confirmed_at TEXT;
CREATE INDEX idx_backups_contents ON backups (instance_id, contents_sha256);
-- When the panel last archived the world before changing it on purpose. The world check compares
-- sizes only with archives found current after it.
ALTER TABLE instances ADD COLUMN world_snapshot_at TEXT;
UPDATE instances SET world_snapshot_at = (SELECT MAX(created_at) FROM backups
	WHERE backups.instance_id = instances.id AND trigger IN ('pre_update', 'pre_restore', 'pre_import'));
