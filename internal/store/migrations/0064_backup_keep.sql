-- Whether the operator keeps this backup: retention neither counts nor removes it, and it cannot be
-- deleted until it is no longer kept.
ALTER TABLE backups ADD COLUMN kept BOOLEAN NOT NULL DEFAULT FALSE;

-- For how many earlier days and weeks retention also keeps one consistent backup. 0 turns either off.
ALTER TABLE instances ADD COLUMN backup_keep_daily INTEGER NOT NULL DEFAULT 7;
ALTER TABLE instances ADD COLUMN backup_keep_weekly INTEGER NOT NULL DEFAULT 4;
