package records

import (
	"context"
	"fmt"
	"strings"

	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/platform/store"
)

// SetFillerSourceGeography is the sole writer for an existing source's asserted coverage.
func (s *sqlStore) SetFillerSourceGeography(ctx context.Context, id string, geography pod.Geography) error {
	geography = geography.Normalize()
	res, err := s.db.ExecContext(ctx, s.ph(
		`UPDATE filler_sources SET country = ? WHERE id = ?`),
		geography.Country, id)
	if err != nil {
		return fmt.Errorf("set filler source geography %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set filler source geography %s: %w", id, err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// nullableInt turns an optional override into a driver value: nil → NULL (inherit the global).
//
// ⚠ Not `int64(0)` for nil. NULL and 0 are DIFFERENT states here — inherit vs never — and
// collapsing them is the whole hazard the nullable column exists to avoid (§10 V38c).
func nullableInt(v *int) any {
	if v == nil {
		return nil
	}
	return int64(*v)
}

// SetFillerSourceFetchPolicy writes one source's per-source overrides (§10 V38c).
//
// ⚠ **The ONLY writer of those two columns**, exactly as SetFillerSourceEnabled owns `enabled`
// and MarkFillerSourceFetched owns the fetch stamp — `UpsertFillerSource` deliberately omits all
// of them from its DO UPDATE list, so a re-register cannot silently reset an operator's tuning.
//
// nil clears an override back to "inherit the global", which is a real operator action ("stop
// treating this source specially") and must be expressible.
func (s *sqlStore) SetFillerSourceFetchPolicy(ctx context.Context, id string, everySeconds, maxPerRun *int) error {
	res, err := s.db.ExecContext(ctx, s.ph(
		`UPDATE filler_sources SET fetch_every_seconds = ?, fetch_max_per_run = ? WHERE id = ?`),
		nullableInt(everySeconds), nullableInt(maxPerRun), id)
	if err != nil {
		return fmt.Errorf("set filler source fetch policy %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set filler source fetch policy %s: %w", id, err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// FillerSourceChange is one operator edit of a registered source: the switch, the asserted coverage
// and the automatic-download tuning, each only when the edit names it.
type FillerSourceChange struct {
	// Enabled sets the switch, and makes it the operator's even when it was already there; nil leaves
	// it alone.
	Enabled *bool
	// Geography replaces the source's asserted coverage; nil leaves it alone.
	Geography *pod.Geography
	// FetchPolicy replaces both fetch overrides; nil leaves them alone.
	FetchPolicy *FillerFetchPolicy
}

// FillerFetchPolicy is a source's two fetch overrides. A nil field is "inherit the global", which
// is a real operator choice and so is written as NULL, never as zero (0 means never fetch).
type FillerFetchPolicy struct {
	EverySeconds *int
	MaxPerRun    *int
}

// ChangeFillerSource applies one edit of a registered source in one transaction, so the switch, the
// coverage and the tuning land together or not at all. It returns store.ErrNotFound for an unknown
// id. The three narrower setters remain for callers that change one thing.
//
// Setting the switch makes it the operator's, which SwitchCuratedSources leaves alone. The offer is
// written before the source, the order that pass locks them in.
func (s *sqlStore) ChangeFillerSource(ctx context.Context, id string, change FillerSourceChange) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("change filler source %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	var set []string
	var args []any
	if change.Enabled != nil {
		if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_curated_offers SET switch_reason = ? WHERE source_id = ?`),
			switchedByOperator, id); err != nil {
			return fmt.Errorf("record why filler source %s is switched: %w", id, err)
		}
		set, args = append(set, "enabled = ?"), append(args, *change.Enabled)
	}
	if change.Geography != nil {
		set, args = append(set, "country = ?"), append(args, change.Geography.Normalize().Country)
	}
	if change.FetchPolicy != nil {
		set = append(set, "fetch_every_seconds = ?", "fetch_max_per_run = ?")
		args = append(args, nullableInt(change.FetchPolicy.EverySeconds), nullableInt(change.FetchPolicy.MaxPerRun))
	}
	if len(set) == 0 {
		return nil
	}
	res, err := tx.ExecContext(ctx,
		s.ph(`UPDATE filler_sources SET `+strings.Join(set, ", ")+` WHERE id = ?`), append(args, id)...)
	if err != nil {
		return fmt.Errorf("change filler source %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("change filler source %s: %w", id, err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("change filler source %s: %w", id, err)
	}
	return nil
}

// SetFillerSourceEnabled switches a source on or off. Returns store.ErrNotFound for an unknown id
// rather than silently doing nothing, so a caller cannot believe it recorded something.
//
// It is ChangeFillerSource naming only the switch, so there is one operator write of it.
func (s *sqlStore) SetFillerSourceEnabled(ctx context.Context, id string, enabled bool) error {
	return s.ChangeFillerSource(ctx, id, FillerSourceChange{Enabled: &enabled})
}
