-- +goose Up
-- #5154: Loomarr cannot see what airs on a Tunarr channel, so an ad there wears out by the time it has
-- been on the channel's filler list. listed_seconds is that time and listed_seen the last look that
-- found it on one. Nothing is known about the time before, so every clip starts from none.
ALTER TABLE filler_clip_pipeline ADD COLUMN listed_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE filler_clip_pipeline ADD COLUMN listed_seen INTEGER NOT NULL DEFAULT 0;
-- The hourly pass reads the few clips that were on a list when it last looked.
CREATE INDEX idx_filler_clip_pipeline_listed ON filler_clip_pipeline (listed_seen) WHERE listed_seen > 0 AND files_deleted_at = 0;

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
