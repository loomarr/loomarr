-- +goose Up
-- #5129: a file found where a let-go clip's was is either one Loomarr has still to move or one
-- somebody added back. `files_moved_at` says when the clip's own files had all gone to quarantine, so
-- anything there after it was added. `files_gone_at` says the same on the download that delivered
-- them, so it claims no later file even when the clip's own row has been replaced or deleted.
ALTER TABLE filler_clip_pipeline ADD COLUMN files_moved_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE filler_acquisition_artifacts ADD COLUMN files_gone_at INTEGER NOT NULL DEFAULT 0;

-- Every clip let go before this has had its files moved by the pass that let it go. One whose move
-- was cut short comes back as added by hand, which keeps the file; the other way round a file
-- somebody added back would be deleted.
UPDATE filler_clip_pipeline SET files_moved_at = files_deleted_at WHERE files_deleted_at > 0;
-- A download delivered a clip's files once it was consumed or its own was filed in the clip folder,
-- where a file is named by the 64-character hash of its bytes.
UPDATE filler_acquisition_artifacts SET
        files_gone_at = (
            SELECT p.files_deleted_at FROM filler_clip_pipeline p
            WHERE p.clip_hash = filler_acquisition_artifacts.clip_hash),
        state = CASE WHEN state = 'published' THEN 'consumed' ELSE state END
    WHERE (state = 'consumed'
        OR media_path LIKE '%__/__/________________________________________________________________.%')
      AND clip_hash IN (SELECT clip_hash FROM filler_clip_pipeline WHERE files_deleted_at > 0);

CREATE INDEX idx_filler_clip_pipeline_let_go
    ON filler_clip_pipeline (clip_hash, files_deleted_at, files_moved_at)
    WHERE files_deleted_at > 0;

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
