-- The newest restore of a saved version as JSON: the version, the parts it changed, and what brings the server back
-- to how it was. It is set together with the version's mods and settings.
ALTER TABLE instances ADD COLUMN last_rollback TEXT;
