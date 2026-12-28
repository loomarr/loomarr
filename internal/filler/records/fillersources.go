package records

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
)

const fillerSourceSelect = `SELECT s.id, s.kind, s.uri, s.label, s.license, s.last_fetched_at, s.last_checked_at,
	s.check_failure_count, s.check_retry_at, s.check_lease_until, s.created_at, s.enabled,
	s.fetch_every_seconds, s.fetch_max_per_run, s.country,
	s.scan_cursor,
	CASE WHEN s.kind IN ('archive', 'youtube') THEN COALESCE(p.enabled, FALSE) ELSE TRUE END,
	CASE WHEN o.switch_reason IN ('place', 'channels') THEN o.switch_reason ELSE '' END,
	(SELECT COUNT(*) FROM filler_source_listings l WHERE l.source_id = s.id)
	FROM filler_sources s LEFT JOIN filler_providers p ON p.kind = s.kind
	LEFT JOIN filler_curated_offers o ON o.source_id = s.id`

// ListFillerSources returns every source, OLDEST FIRST. Ordering is explicit rather than
// left to the engine: an unordered list reshuffles between reads on Postgres, and a Sources
// tab whose rows move under the pointer is its own small bug.
func (s *sqlStore) ListFillerSources(ctx context.Context) ([]FillerSource, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(fillerSourceSelect+` ORDER BY created_at, id`))
	if err != nil {
		return nil, fmt.Errorf("list filler sources: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []FillerSource
	for rows.Next() {
		var (
			src        FillerSource
			fetchedAt  int64
			checkedAt  int64
			retryAt    int64
			leaseUntil int64
			createdAt  int64
			// ⚠ sql.NullInt64, because NULL is MEANINGFUL here: it is "inherit the global",
			// distinct from 0 = "never fetch this source" (§10 V38c). Scanning into a plain int
			// would collapse the two and read every unset source as switched off.
			every  sql.NullInt64
			perRun sql.NullInt64
		)
		if err := rows.Scan(&src.ID, &src.Kind, &src.URI, &src.Label, &src.License,
			&fetchedAt, &checkedAt, &src.CheckFailureCount, &retryAt, &leaseUntil,
			&createdAt, &src.Enabled, &every, &perRun,
			&src.Geography.Country,
			&src.ScanCheckpoint.Cursor, &src.ProviderEnabled, &src.SwitchedOnFor, &src.Waiting); err != nil {
			return nil, fmt.Errorf("scan filler source: %w", err)
		}
		src.LastFetchedAt = fromEpoch(fetchedAt)
		src.LastCheckedAt = fromEpoch(checkedAt)
		src.CheckRetryAt = fromEpoch(retryAt)
		src.CheckLeaseUntil = fromEpoch(leaseUntil)
		src.CreatedAt = fromEpoch(createdAt)
		if every.Valid {
			v := int(every.Int64)
			src.FetchEverySeconds = &v
		}
		if perRun.Valid {
			v := int(perRun.Int64)
			src.FetchMaxPerRun = &v
		}
		out = append(out, src)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close filler source rows: %w", err)
	}
	if err := s.loadFillerSourceCheckSummaries(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *sqlStore) loadFillerSourceCheckSummaries(ctx context.Context, sources []FillerSource) error {
	if len(sources) == 0 {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT source_id, disposition, item_count
		FROM filler_source_check_outcomes`)
	if err != nil {
		return fmt.Errorf("list filler source check outcomes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	byID := make(map[string]*FillerSource, len(sources))
	for i := range sources {
		byID[sources[i].ID] = &sources[i]
	}
	for rows.Next() {
		var id string
		var disposition source.Outcome
		var count int
		if err := rows.Scan(&id, &disposition, &count); err != nil {
			return fmt.Errorf("scan filler source check outcome: %w", err)
		}
		if src := byID[id]; src != nil {
			if src.LastCheckSummary == nil {
				src.LastCheckSummary = source.Outcomes{}
			}
			src.LastCheckSummary[disposition] = count
		}
	}
	return rows.Err()
}

// ListFillerProviders returns the two built-in remote providers in a stable UI order.
func (s *sqlStore) ListFillerProviders(ctx context.Context) ([]FillerProvider, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT kind, enabled FROM filler_providers
		ORDER BY CASE kind WHEN 'archive' THEN 0 WHEN 'youtube' THEN 1 ELSE 2 END, kind`))
	if err != nil {
		return nil, fmt.Errorf("list filler providers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []FillerProvider
	for rows.Next() {
		var provider FillerProvider
		if err := rows.Scan(&provider.Kind, &provider.Enabled); err != nil {
			return nil, fmt.Errorf("scan filler provider: %w", err)
		}
		out = append(out, provider)
	}
	return out, rows.Err()
}

// SetFillerProviderEnabled is the only provider-policy writer.
func (s *sqlStore) SetFillerProviderEnabled(ctx context.Context, kind string, enabled bool) error {
	res, err := s.db.ExecContext(ctx, s.ph(`UPDATE filler_providers SET enabled = ? WHERE kind = ?`), enabled, kind)
	if err != nil {
		return fmt.Errorf("set filler provider enabled: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set filler provider enabled rows: %w", err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// UpsertFillerSource adds or updates a source by id.
//
// ⚠ `last_fetched_at` is INSERTed but never in the DO UPDATE list — the same shape as clips'
// play counters, and for the same reason. Re-registering a source (an operator fixing its
// label) knows nothing about fetches, so writing excluded.last_fetched_at would silently reset
// "last fetched" to zero and make a working source look like it had never run.
// MarkFillerSourceFetched is its only writer.
//
// ⚠ **`enabled` is the same shape, and V35 nearly got it wrong.** The first version of this
// change added `enabled=excluded.enabled` to the DO UPDATE list, which is worse than the reset
// above: Go's zero value for a bool is `false`, so ANY existing caller that re-registered a
// source without knowing about the new field would have silently switched it OFF — a source
// that stops fetching with nothing in the UI to explain why. It is INSERTed (so a new row
// carries the caller's choice, and `NewFillerSource` makes that choice `true`) and thereafter
// only `SetFillerSourceEnabled` writes it.
func (s *sqlStore) UpsertFillerSource(ctx context.Context, src FillerSource) error {
	_, err := s.db.ExecContext(ctx, s.ph(
		// ⚠ The two override columns follow `enabled` exactly: INSERTed so a new row carries the
		// caller's choice, and absent from DO UPDATE so a caller that knows nothing about them
		// cannot blank them. A Go nil pointer writes NULL — which is "inherit" — so including
		// them in the update list would silently reset every operator's per-source tuning on the
		// next re-register. Same failure V35 nearly shipped with `enabled`, one column over.
		// SetFillerSourceFetchPolicy is their only writer.
		`INSERT INTO filler_sources (id, kind, uri, label, license, last_fetched_at, last_checked_at,
		   check_failure_count, check_retry_at, check_lease_until, created_at, enabled,
		   fetch_every_seconds, fetch_max_per_run, country)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   kind=excluded.kind, uri=excluded.uri, label=excluded.label, license=excluded.license`),
		src.ID, src.Kind, src.URI, src.Label, src.License,
		epoch(src.LastFetchedAt), epoch(src.LastCheckedAt), src.CheckFailureCount,
		epoch(src.CheckRetryAt), epoch(src.CheckLeaseUntil), epoch(src.CreatedAt), src.Enabled,
		nullableInt(src.FetchEverySeconds), nullableInt(src.FetchMaxPerRun),
		src.Geography.Normalize().Country)
	if err != nil {
		return fmt.Errorf("upsert filler source %s: %w", src.ID, err)
	}
	return nil
}

// OfferCuratedSources records each new offer and inserts its source switched off, in one
// transaction, so a crash cannot leave an offer without the row it promised.
//
// ⚠ Never an upsert of the source. A row that exists, added by hand or offered before, is the
// operator's: its label, switch and geography are left exactly as they are. The bare ON CONFLICT
// also covers the unique (kind, uri) index, so a row holding the same target under another id is
// kept rather than failing the whole offer on every boot.
func (s *sqlStore) OfferCuratedSources(ctx context.Context, list filler.CuratedList, now time.Time) (int, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("offer curated sources: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	added := 0
	for _, c := range list.Sources {
		res, err := tx.ExecContext(ctx, s.ph(`INSERT INTO filler_curated_offers (source_id, list_version, offered_at)
			VALUES (?, ?, ?) ON CONFLICT(source_id) DO NOTHING`), c.SourceID(), list.Version, epoch(now))
		if err != nil {
			return 0, fmt.Errorf("offer curated source %s: %w", c.SourceID(), err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("offer curated source %s: %w", c.SourceID(), err)
		}
		// The covered stations are the shipped list's, not the operator's: every version refreshes
		// them, an earlier offer's included (#2059 decision 10).
		if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_curated_offers SET stations = ? WHERE source_id = ?`),
			strings.Join(c.Stations, ","), c.SourceID()); err != nil {
			return 0, fmt.Errorf("tag curated source %s: %w", c.SourceID(), err)
		}
		if n == 0 {
			continue
		}
		geography := pod.Geography{Country: c.Country}.Normalize()
		res, err = tx.ExecContext(ctx, s.ph(`INSERT INTO filler_sources (id, kind, uri, label, license,
			  last_fetched_at, created_at, enabled, country)
			VALUES (?, ?, ?, ?, '', 0, ?, ?, ?) ON CONFLICT DO NOTHING`),
			c.SourceID(), c.Kind, c.Target, c.Label, epoch(now), false, geography.Country)
		if err != nil {
			return 0, fmt.Errorf("add curated source %s: %w", c.SourceID(), err)
		}
		n, err = res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("add curated source %s: %w", c.SourceID(), err)
		}
		added += int(n)
		if n > 0 {
			continue
		}
		// The operator had the source before the list did, so its switch is theirs, on or off.
		if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_curated_offers SET switch_reason = ? WHERE source_id = ?`),
			switchedByOperator, c.SourceID()); err != nil {
			return 0, fmt.Errorf("record why curated source %s is switched: %w", c.SourceID(), err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("offer curated sources: %w", err)
	}
	return added, nil
}

// SwitchCuratedSources switches curated sources on and off for the stations near the current places
// (#2059 decision 10: setting a place is the consent for its local sources) and for the channels
// they suit (#5142: the household's setting is the consent), and returns the ids it switched on and
// off. It records why a source is on, so one that is no longer nearby stays on while it suits the
// channels. The rows stay locked for the whole pass, so an operator's edit lands wholly before it or
// wholly after it.
func (s *sqlStore) SwitchCuratedSources(ctx context.Context, near, suited map[string]bool) (on, off []string, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("switch curated sources: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, s.ph(storedb.LockRows(s.dialect, `SELECT o.source_id, o.stations, o.switch_reason, s.enabled
		FROM filler_curated_offers o JOIN filler_sources s ON s.id = o.source_id
		WHERE o.switch_reason <> ? ORDER BY o.source_id`)), switchedByOperator)
	if err != nil {
		return nil, nil, fmt.Errorf("list curated sources: %w", err)
	}
	type offer struct {
		id, stations string
		reason       SwitchReason
		enabled      bool
	}
	var offers []offer
	for rows.Next() {
		var o offer
		if err := rows.Scan(&o.id, &o.stations, &o.reason, &o.enabled); err != nil {
			_ = rows.Close()
			return nil, nil, fmt.Errorf("scan curated source: %w", err)
		}
		offers = append(offers, o)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, nil, fmt.Errorf("list curated sources: %w", err)
	}
	for _, o := range offers {
		var reason SwitchReason
		switch {
		case slices.ContainsFunc(strings.Split(o.stations, ","), func(id string) bool { return near[id] }):
			reason = SwitchedForPlace
		case suited[o.id]:
			reason = SwitchedForChannels
		}
		if reason == o.reason {
			continue
		}
		if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_curated_offers SET switch_reason = ? WHERE source_id = ?`), reason, o.id); err != nil {
			return nil, nil, fmt.Errorf("record why curated source %s is switched: %w", o.id, err)
		}
		enabled := reason != ""
		if enabled == o.enabled {
			continue
		}
		if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_sources SET enabled = ? WHERE id = ?`), enabled, o.id); err != nil {
			return nil, nil, fmt.Errorf("switch curated source %s: %w", o.id, err)
		}
		if enabled {
			on = append(on, o.id)
		} else {
			off = append(off, o.id)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("switch curated sources: %w", err)
	}
	return on, off, nil
}

// DeleteFillerSource forgets a source.
//
// ⚠ Clips it brought in are deliberately NOT deleted. They are real files in the drop-folder,
// already tagged and possibly pinned into a channel; forgetting where something came from is
// not a reason to throw it away. Removing the files is the operator's call, in the folder.
//
// A curated source's switch becomes the operator's, so one they add again by hand stays as they
// set it (SwitchCuratedSources).
func (s *sqlStore) DeleteFillerSource(ctx context.Context, id string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("delete filler source %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_curated_offers SET switch_reason = ? WHERE source_id = ?`),
		switchedByOperator, id); err != nil {
		return fmt.Errorf("record who switched filler source %s: %w", id, err)
	}
	res, err := tx.ExecContext(ctx, s.ph(`DELETE FROM filler_sources WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("delete filler source %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete filler source %s: %w", id, err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("delete filler source %s: %w", id, err)
	}
	return nil
}
