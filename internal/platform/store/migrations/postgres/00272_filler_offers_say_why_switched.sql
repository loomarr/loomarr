-- +goose Up
-- An offer says why its source's switch is as it is (#5142): on for a nearby station, on because
-- it suits the channels, or set by the operator, whose choice Loomarr leaves alone. A source nobody
-- has touched is off, never checked and as old as its offer. Any other may carry the operator's
-- choice, so it becomes theirs.
ALTER TABLE filler_curated_offers DROP CONSTRAINT filler_curated_offers_local_state_check;
ALTER TABLE filler_curated_offers RENAME COLUMN local_state TO switch_reason;
UPDATE filler_curated_offers o SET switch_reason = CASE
    WHEN o.switch_reason = 'on' AND EXISTS (SELECT 1 FROM filler_sources s WHERE s.id = o.source_id AND s.enabled) THEN 'place'
    WHEN o.switch_reason = '' AND EXISTS (SELECT 1 FROM filler_sources s WHERE s.id = o.source_id
        AND NOT s.enabled AND s.last_checked_at = 0 AND s.check_failure_count = 0
        AND s.created_at = o.offered_at) THEN ''
    ELSE 'operator' END;
ALTER TABLE filler_curated_offers ADD CONSTRAINT filler_curated_offers_switch_reason_check
    CHECK (switch_reason IN ('', 'place', 'channels', 'operator'));

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
