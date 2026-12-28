-- +goose Up
-- #5154: a clip that arrives is `fresh` until it has taken a place in an ad set, either an empty one
-- or that of a clip that has aired enough, which is then let go. Each arrival so lets at most one clip
-- go. The clips already in the library have their places, so none of them is fresh.
ALTER TABLE filler_clip_pipeline ADD COLUMN fresh BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
