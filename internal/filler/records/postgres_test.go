//go:build integration

package records

import (
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/platform/store/storetest"
)

// TestPostgresConformance runs the SAME filler suite as SQLite (AGENTS.md: one suite, two
// backends — never forked). Requires Docker; run via `make test-pg`.
func TestPostgresConformance(t *testing.T) {
	dsn, _ := storetest.StartPostgres(t)
	newStore := storetest.PostgresClones(t, dsn, openExtended)
	RunConformance(t, newStore)
	t.Run("CuratedSwitchWaitsForAnOperatorsEdit", func(t *testing.T) { testCuratedSwitchWaitsForAnOperatorsEdit(t, newStore) })
}

// A pass that meets an operator's edit half done waits for it and then leaves the switch theirs.
// SQLite lets one writer in at a time, so only Postgres can interleave the two.
func testCuratedSwitchWaitsForAnOperatorsEdit(t *testing.T, newStore NewStoreFunc) {
	ctx := t.Context()
	s := newStore(t)
	offered := filler.CuratedSource{Kind: "archive", Target: "nineties_ads", Label: "Nineties", Notes: "n"}
	id := offered.SourceID()
	if _, err := s.OfferCuratedSources(ctx, filler.CuratedList{Version: "v1", Sources: []filler.CuratedSource{offered}}, time.Unix(1_800_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	db := s.(extended).db
	edit, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = edit.Rollback() }()
	for _, stmt := range []string{
		`UPDATE filler_curated_offers SET switch_reason = 'operator' WHERE source_id = $1`,
		`UPDATE filler_sources SET enabled = TRUE WHERE id = $1`,
	} {
		if _, err := edit.ExecContext(ctx, stmt, id); err != nil {
			t.Fatal(err)
		}
	}

	pass := make(chan error, 1)
	go func() {
		_, _, err := s.SwitchCuratedSources(ctx, nil, map[string]bool{id: true})
		pass <- err
	}()
	for waiting := 0; waiting == 0; {
		select {
		case err := <-pass:
			t.Fatalf("the pass finished (%v) while the edit held the row, want it to wait", err)
		case <-time.After(5 * time.Millisecond):
		}
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if err := edit.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-pass; err != nil {
		t.Fatal(err)
	}
	if got, ok := findSource(t, s, id); !ok || !got.Enabled || got.SwitchedOnFor != "" {
		t.Fatalf("after both = %+v (listed %v), want it on and the operator's", got, ok)
	}
}
