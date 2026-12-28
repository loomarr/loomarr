-- +goose Up
-- #5136: a piece cut from a reel Loomarr fetched is Loomarr's too, so its row names the reel's
-- download. A row without one is a clip added by hand, which is never let go. A piece of a reel that
-- names no download is left as it is: a person added the reel.
UPDATE filler_clip_pipeline SET acquisition_id = (
        SELECT reel.acquisition_id FROM clips piece
        JOIN filler_clip_pipeline reel ON reel.clip_hash = piece.parent_hash
        WHERE piece.hash = filler_clip_pipeline.clip_hash)
    WHERE acquisition_id IS NULL
      AND clip_hash IN (SELECT hash FROM clips WHERE parent_hash <> '');

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
