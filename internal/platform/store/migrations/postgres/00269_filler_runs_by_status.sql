-- +goose Up
-- #5142: on every pass, fetching counts what the runs still queued or running have to download, by
-- the channel coverage gap each item was selected for, so it does not ask for the same clips twice.
-- Startup closes those same runs. Both find them by status.
ALTER TABLE filler_acquisition_runs ADD COLUMN planned_json jsonb NOT NULL DEFAULT '{}'::jsonb;
CREATE INDEX idx_filler_acquisition_runs_status ON filler_acquisition_runs (status);

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
