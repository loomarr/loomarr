-- +goose Up
-- #5135: a fetched clip on air that fits no channel for 7 days in a row is let go. `idle_since` is
-- when upkeep first found it fitting none, 0 while some channel can air it; `idle_seen` is when it was
-- last found so, which shows a gap nobody looked in; `idle_reason` is why (pod.FitReason). They are on
-- the pipeline row so they follow the clip through a re-key.
ALTER TABLE filler_clip_pipeline ADD COLUMN idle_since INTEGER NOT NULL DEFAULT 0;
ALTER TABLE filler_clip_pipeline ADD COLUMN idle_seen INTEGER NOT NULL DEFAULT 0;
ALTER TABLE filler_clip_pipeline ADD COLUMN idle_reason TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_filler_clip_pipeline_idle ON filler_clip_pipeline (idle_since) WHERE idle_since > 0 AND files_deleted_at = 0;

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
