-- +goose Up
-- #5154: an ad that was let go can be fetched again after its rest, with the airings it had. It wears
-- out by the airings since it came back, so its row keeps how many it had by then.
ALTER TABLE filler_clip_pipeline ADD COLUMN plays_before INTEGER NOT NULL DEFAULT 0;

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
