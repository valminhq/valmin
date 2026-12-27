-- The job of a restored version whose files may still have to be put in place. It is set together with the
-- version's mods and settings, and cleared once the files are done.
ALTER TABLE instances ADD COLUMN unfinished_rollback TEXT;
