package records

import (
	"context"
	"fmt"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/platform/store"
)

// MarkFillerSourceFetched stamps a successful fetch. Returns store.ErrNotFound for an unknown id
// rather than silently doing nothing, so a caller cannot believe it recorded something.
func (s *sqlStore) MarkFillerSourceFetched(ctx context.Context, id string, at time.Time) error {
	res, err := s.db.ExecContext(ctx,
		s.ph(`UPDATE filler_sources SET last_fetched_at = ? WHERE id = ?`), epoch(at), id)
	if err != nil {
		return fmt.Errorf("mark filler source fetched %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark filler source fetched %s: %w", id, err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// ClaimFillerSourceCheck atomically leases one source against the last-check snapshot the planner
// observed. The CAS closes both scheduled-vs-manual overlap and stale-planner races.
func (s *sqlStore) ClaimFillerSourceCheck(
	ctx context.Context, id string, observedLastCheck, now, leaseUntil time.Time,
) (bool, error) {
	res, err := s.db.ExecContext(ctx, s.ph(`UPDATE filler_sources SET check_lease_until = ?
		WHERE id = ? AND check_lease_until <= ? AND last_checked_at = ?`),
		epoch(leaseUntil), id, epoch(now), epoch(observedLastCheck))
	if err != nil {
		return false, fmt.Errorf("claim filler source check %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("claim filler source check rows %s: %w", id, err)
	}
	return n == 1, nil
}

// CompleteFillerSourceCheck commits a successful check only for the lease that performed it.
// The guarded completion prevents a timed-out stale worker from clearing a newer worker's claim.
func (s *sqlStore) CompleteFillerSourceCheck(
	ctx context.Context, id string, leaseUntil time.Time, completion acquisition.SourceCheckCompletion,
) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin filler source check completion %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_sources
		SET last_checked_at = ?, check_failure_count = 0, check_retry_at = 0, check_lease_until = 0,
			scan_cursor = ?, scan_watermark = ?, scan_pending_watermark = ?
		WHERE id = ? AND check_lease_until = ?`), epoch(completion.CheckedAt),
		completion.Checkpoint.Cursor, completion.Checkpoint.Watermark,
		completion.Checkpoint.PendingWatermark, id, epoch(leaseUntil))
	if err != nil {
		return fmt.Errorf("complete filler source check %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("complete filler source check rows %s: %w", id, err)
	}
	if n != 1 {
		return acquisition.ErrSourceCheckClaimLost
	}
	if completion.ReplaceOutcomes {
		if _, err := tx.ExecContext(ctx, s.ph(`DELETE FROM filler_source_check_outcomes WHERE source_id = ?`), id); err != nil {
			return fmt.Errorf("replace filler source check outcomes %s: %w", id, err)
		}
	}
	for disposition, count := range completion.Outcomes {
		if count <= 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, s.ph(`INSERT INTO filler_source_check_outcomes
			(source_id, disposition, item_count) VALUES (?, ?, ?)
			ON CONFLICT(source_id, disposition) DO UPDATE SET
			item_count = filler_source_check_outcomes.item_count + excluded.item_count`),
			id, disposition, count); err != nil {
			return fmt.Errorf("record filler source check outcome %s/%s: %w", id, disposition, err)
		}
	}
	for _, remoteID := range completion.Settled {
		if _, err := tx.ExecContext(ctx, s.ph(`DELETE FROM filler_source_listings
			WHERE source_id = ? AND remote_id = ?`), id, remoteID); err != nil {
			return fmt.Errorf("drop filler source listing %s/%s: %w", id, remoteID, err)
		}
	}
	for _, item := range completion.Waiting {
		if _, err := tx.ExecContext(ctx, s.ph(`INSERT INTO filler_source_listings
			(source_id, remote_id, url, title, description, license, observed_year, published_at,
			 duration_ms, height, station)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(source_id, remote_id) DO UPDATE SET
			 url = excluded.url, title = excluded.title, description = excluded.description,
			 license = excluded.license, observed_year = excluded.observed_year,
			 published_at = excluded.published_at, duration_ms = excluded.duration_ms,
			 height = excluded.height, station = excluded.station`),
			id, item.ID, item.URL, item.Title, item.Description, item.License, item.ObservedYear,
			item.PublishedAt, item.DurationMS, item.Height, item.Station); err != nil {
			return fmt.Errorf("record filler source listing %s/%s: %w", id, item.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit filler source check completion %s: %w", id, err)
	}
	return nil
}

// ListFillerSourceWaiting returns the items the checks of a source left, by remote id.
func (s *sqlStore) ListFillerSourceWaiting(ctx context.Context, id string) ([]source.Item, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT remote_id, url, title, description, license,
		observed_year, published_at, duration_ms, height, station
		FROM filler_source_listings WHERE source_id = ? ORDER BY remote_id`), id)
	if err != nil {
		return nil, fmt.Errorf("list filler source listings %s: %w", id, err)
	}
	defer func() { _ = rows.Close() }()
	var out []source.Item
	for rows.Next() {
		var item source.Item
		if err := rows.Scan(&item.ID, &item.URL, &item.Title, &item.Description, &item.License,
			&item.ObservedYear, &item.PublishedAt, &item.DurationMS, &item.Height, &item.Station); err != nil {
			return nil, fmt.Errorf("scan filler source listing %s: %w", id, err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list filler source listings %s: %w", id, err)
	}
	return out, nil
}

// FailFillerSourceCheck records provider-listing backoff and releases only the matching lease.
func (s *sqlStore) FailFillerSourceCheck(
	ctx context.Context, id string, leaseUntil, retryAt time.Time,
) error {
	res, err := s.db.ExecContext(ctx, s.ph(`UPDATE filler_sources
		SET check_failure_count = check_failure_count + 1, check_retry_at = ?, check_lease_until = 0
		WHERE id = ? AND check_lease_until = ?`), epoch(retryAt), id, epoch(leaseUntil))
	if err != nil {
		return fmt.Errorf("fail filler source check %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("fail filler source check rows %s: %w", id, err)
	}
	if n != 1 {
		return acquisition.ErrSourceCheckClaimLost
	}
	return nil
}
