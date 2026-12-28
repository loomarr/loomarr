-- +goose Up
-- A check reads on from scan_cursor and looks at the front of its source for new uploads, so nothing
-- needs the newest item a sweep saw (#5142).
ALTER TABLE filler_sources DROP COLUMN scan_watermark;
ALTER TABLE filler_sources DROP COLUMN scan_pending_watermark;

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
