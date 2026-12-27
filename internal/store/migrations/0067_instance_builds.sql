-- The game builds each server ran before the one it runs now, by when it last left each.
CREATE TABLE instance_builds (
    instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    build_id TEXT NOT NULL,
    left_at TEXT NOT NULL,
    PRIMARY KEY (instance_id, build_id)
);

-- Servers that already changed builds: a saved setup, a backup or a finished game update can name a build its
-- server ran.
INSERT INTO instance_builds (instance_id, build_id, left_at)
SELECT ran.instance_id, ran.build_id, MAX(ran.at)
FROM (
    SELECT instance_id, game_build_id AS build_id, created_at AS at FROM saved_setups
    UNION ALL
    SELECT instance_id, game_build, created_at FROM backups
    UNION ALL
    SELECT instance_id, CAST(CAST(substr(message, length('game updated to build ') + 1) AS INTEGER) AS TEXT), finished_at
    FROM job_runs
    WHERE kind = 'game_update' AND status = 'succeeded' AND message GLOB 'game updated to build [1-9]*'
) ran
JOIN instances i ON i.id = ran.instance_id
WHERE ran.build_id GLOB '[0-9]*' AND ran.build_id <> COALESCE(i.game_build_id, '')
GROUP BY ran.instance_id, ran.build_id;

-- How many of those builds, the last ones a server ran, the panel keeps with their setups.
ALTER TABLE instances ADD COLUMN game_builds_kept INTEGER NOT NULL DEFAULT 2
    CHECK (game_builds_kept BETWEEN 0 AND 10);

-- A copy made to test an update keeps none.
UPDATE instances SET game_builds_kept = 0 WHERE test_of IS NOT NULL;
