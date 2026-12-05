-- Whether a schedule made this update-test copy. A scheduled run may replace a copy it made, and
-- never one a person made.
ALTER TABLE instances ADD COLUMN test_scheduled BOOLEAN NOT NULL DEFAULT FALSE;

-- Whether that scheduled test failed. A later run waits for something newer before replacing it.
ALTER TABLE instances ADD COLUMN test_failed BOOLEAN NOT NULL DEFAULT FALSE;
