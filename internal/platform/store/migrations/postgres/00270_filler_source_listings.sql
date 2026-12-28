-- +goose Up
-- #5142: a check moves a source's place past every item it reads, so an item it left is remembered
-- here, for the day a channel is short of it. Its text is kept rather than what it was read as, so it
-- is read afresh each time.
CREATE TABLE filler_source_listings (
    source_id     TEXT   NOT NULL REFERENCES filler_sources(id) ON DELETE CASCADE,
    remote_id     TEXT   NOT NULL,
    url           TEXT   NOT NULL,
    title         TEXT   NOT NULL,
    description   TEXT   NOT NULL,
    license       TEXT   NOT NULL,
    observed_year BIGINT NOT NULL,
    published_at  TEXT   NOT NULL,
    duration_ms   BIGINT NOT NULL,
    height        BIGINT NOT NULL,
    station       TEXT   NOT NULL,
    PRIMARY KEY (source_id, remote_id)
);

ALTER TABLE filler_source_check_outcomes
    DROP CONSTRAINT filler_source_check_outcomes_disposition_check,
    ADD CONSTRAINT filler_source_check_outcomes_disposition_check CHECK (disposition IN (
        'queued', 'waiting', 'already_known', 'too_short', 'too_long', 'live', 'upcoming',
        'private', 'unavailable', 'metadata_incomplete'
    ));

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;
