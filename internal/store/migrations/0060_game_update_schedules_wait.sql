-- A game update schedule now runs on a running server too, stopping it for the update. Every
-- existing one waits for players, at most the hour such a wait may take.
UPDATE scheduled_jobs
SET wait_for_empty = TRUE, max_deferral_seconds = MIN(max_deferral_seconds, 3600)
WHERE kind = 'game_update';
