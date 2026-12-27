-- The job this one is a step of: the outermost one that ran when it was submitted. NULL for a job of its own. Not a
-- foreign key: the history may drop either of them first.
ALTER TABLE job_runs ADD COLUMN parent_job_id TEXT;
CREATE INDEX idx_job_runs_parent ON job_runs (parent_job_id);
