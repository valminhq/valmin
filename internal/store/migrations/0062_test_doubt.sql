-- Why the test that made this update-test copy, though it ran to the end, does not prove the
-- update works: not_ready, not_saved or world_shrunk. Null when nothing speaks against it.
ALTER TABLE instances ADD COLUMN test_doubt TEXT;
