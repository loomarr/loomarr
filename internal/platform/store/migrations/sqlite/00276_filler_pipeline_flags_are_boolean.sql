-- +goose Up
-- A flag is BOOLEAN NOT NULL CHECK (col IN (0, 1)) in SQLite, the twin of Postgres boolean (#2793,
-- 00191). 00273 declares fresh and compared INTEGER. SQLite cannot change a column's type, so each is
-- added again under another name, filled, and takes the name of the one it replaces.
ALTER TABLE filler_clip_pipeline ADD COLUMN fresh_flag BOOLEAN NOT NULL DEFAULT FALSE CHECK (fresh_flag IN (0, 1));
ALTER TABLE filler_clip_pipeline ADD COLUMN compared_flag BOOLEAN NOT NULL DEFAULT FALSE CHECK (compared_flag IN (0, 1));
UPDATE filler_clip_pipeline SET fresh_flag = (fresh <> 0), compared_flag = (compared <> 0)
WHERE fresh <> 0 OR compared <> 0;
ALTER TABLE filler_clip_pipeline DROP COLUMN fresh;
ALTER TABLE filler_clip_pipeline DROP COLUMN compared;
ALTER TABLE filler_clip_pipeline RENAME COLUMN fresh_flag TO fresh;
ALTER TABLE filler_clip_pipeline RENAME COLUMN compared_flag TO compared;

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
