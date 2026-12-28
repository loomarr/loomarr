-- +goose Up
-- An offer says why its source's switch is as it is (#5142): on for a nearby station, on because
-- it suits the channels, or set by the operator, whose choice Loomarr leaves alone. A source nobody
-- has touched is off, never checked and as old as its offer. Any other may carry the operator's
-- choice, so it becomes theirs.
ALTER TABLE filler_curated_offers RENAME TO filler_curated_offers_old;
CREATE TABLE filler_curated_offers (
    source_id     TEXT    PRIMARY KEY,
    list_version  TEXT    NOT NULL,
    offered_at    INTEGER NOT NULL,
    stations      TEXT    NOT NULL DEFAULT '',
    switch_reason TEXT    NOT NULL DEFAULT '' CHECK (switch_reason IN ('', 'place', 'channels', 'operator'))
);
INSERT INTO filler_curated_offers (source_id, list_version, offered_at, stations, switch_reason)
SELECT o.source_id, o.list_version, o.offered_at, o.stations, CASE
    WHEN o.local_state = 'on' AND s.enabled THEN 'place'
    WHEN o.local_state = '' AND NOT s.enabled AND s.last_checked_at = 0 AND s.check_failure_count = 0
        AND s.created_at = o.offered_at THEN ''
    ELSE 'operator' END
FROM filler_curated_offers_old o LEFT JOIN filler_sources s ON s.id = o.source_id;
DROP TABLE filler_curated_offers_old;

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
