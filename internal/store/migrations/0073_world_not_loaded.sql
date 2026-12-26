-- Since when the server's world is known to have a save: its last start that found one, or the first save or load its
-- log showed. NULL when none is known.
ALTER TABLE instances ADD COLUMN world_saved_at TEXT;

-- When the server opened a new, empty world although it had a saved one. It stays until another world takes that
-- one's place or someone keeps it.
ALTER TABLE instances ADD COLUMN world_not_loaded_at TEXT;
