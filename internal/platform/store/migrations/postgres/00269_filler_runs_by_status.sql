-- +goose Up
-- #5142: fetching counts the clips that runs still queued or running have to download, on every pass,
-- and startup closes those same runs. Both find them by status.
CREATE INDEX idx_filler_acquisition_runs_status ON filler_acquisition_runs (status);

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
