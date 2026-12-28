-- +goose Up
-- #5142: a check moves a source's place past every item it reads, so an item it left is remembered
-- here, for the day a channel is short of it. Its text is kept rather than what it was read as, so it
-- is read afresh each time.
CREATE TABLE filler_source_listings (
    source_id     TEXT    NOT NULL REFERENCES filler_sources(id) ON DELETE CASCADE,
    remote_id     TEXT    NOT NULL,
    url           TEXT    NOT NULL,
    title         TEXT    NOT NULL,
    description   TEXT    NOT NULL,
    license       TEXT    NOT NULL,
    observed_year INTEGER NOT NULL,
    published_at  TEXT    NOT NULL,
    duration_ms   INTEGER NOT NULL,
    height        INTEGER NOT NULL,
    station       TEXT    NOT NULL,
    PRIMARY KEY (source_id, remote_id)
);

ALTER TABLE filler_source_check_outcomes RENAME TO filler_source_check_outcomes_old;
CREATE TABLE filler_source_check_outcomes (
    source_id   TEXT    NOT NULL REFERENCES filler_sources(id) ON DELETE CASCADE,
    disposition TEXT    NOT NULL CHECK (disposition IN (
        'queued', 'waiting', 'already_known', 'too_short', 'too_long', 'live', 'upcoming',
        'private', 'unavailable', 'metadata_incomplete'
    )),
    item_count  INTEGER NOT NULL CHECK (item_count >= 0),
    PRIMARY KEY (source_id, disposition)
);
INSERT INTO filler_source_check_outcomes (source_id, disposition, item_count)
SELECT source_id, disposition, item_count FROM filler_source_check_outcomes_old;
DROP TABLE filler_source_check_outcomes_old;

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
