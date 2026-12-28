-- +goose Up
-- SQLite declares filler_clip_pipeline.fresh and compared as flags (see the SQLite twin). Postgres
-- declares them boolean in 00273; nothing to change.
SELECT 1;

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
