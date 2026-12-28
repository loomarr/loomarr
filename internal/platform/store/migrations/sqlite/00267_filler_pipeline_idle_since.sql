-- +goose Up
-- #5135: a fetched clip on air that fits no channel for 7 days in a row is let go. `idle_since` is
-- when upkeep first found it fitting none, 0 while some channel can air it, and `idle_reason` is why
-- (pod.FitReason). They are on the pipeline row so they follow the clip through a re-key.
ALTER TABLE filler_clip_pipeline ADD COLUMN idle_since INTEGER NOT NULL DEFAULT 0;
ALTER TABLE filler_clip_pipeline ADD COLUMN idle_reason TEXT NOT NULL DEFAULT '';

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
