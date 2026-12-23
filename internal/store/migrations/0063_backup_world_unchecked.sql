-- Why the world check did not read an archive's world files, in a few words the operator sees. NULL
-- when it read them, or when nothing says it did not.
ALTER TABLE backups ADD COLUMN world_unchecked TEXT;
UPDATE backups SET world_unchecked = CASE
	WHEN trigger IN ('pre_update', 'pre_restore', 'pre_import') THEN 'safety copy'
	ELSE 'made without a check' END
WHERE world_bytes IS NULL;

-- Whether the archive a remote copy was made from went unchecked, copied when the upload is queued
-- as world_flagged is.
ALTER TABLE remote_copies ADD COLUMN world_unchecked BOOLEAN NOT NULL DEFAULT FALSE;

-- The game build the world on disk was last played with, and the one an archive's world was. NULL
-- where it was never recorded.
ALTER TABLE instances ADD COLUMN world_game_build TEXT;
ALTER TABLE backups ADD COLUMN game_build TEXT;
