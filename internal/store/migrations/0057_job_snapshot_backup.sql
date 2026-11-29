-- The backup a job took of the world before it changed it, so the job's result can offer to put
-- the world back. NULL for a job that took none. Not a foreign key: retention may remove it.
ALTER TABLE job_runs ADD COLUMN snapshot_backup_id TEXT;
