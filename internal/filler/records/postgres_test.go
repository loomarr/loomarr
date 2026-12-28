//go:build integration

package records

import (
	"errors"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
	"github.com/loomarr/loomarr/internal/platform/store/storetest"
)

// TestPostgresConformance runs the SAME filler suite as SQLite (AGENTS.md: one suite, two
// backends — never forked). Requires Docker; run via `make test-pg`.
func TestPostgresConformance(t *testing.T) {
	dsn, _ := storetest.StartPostgres(t)
	newStore := storetest.PostgresClones(t, dsn, openExtended)
	RunConformance(t, newStore)
	t.Run("CuratedSwitchWaitsForAnOperatorsEdit", func(t *testing.T) { testCuratedSwitchWaitsForAnOperatorsEdit(t, newStore) })
	t.Run("RetireWornClipWaitsWithoutTheChannels", func(t *testing.T) { testRetireWornClipWaitsWithoutTheChannels(t, newStore) })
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
	untilItWaits(t, db, pass)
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

// untilItWaits returns once the call that reports on done waits for a row somebody else has locked.
func untilItWaits(t *testing.T, db storedb.Querier, done <-chan error) {
	t.Helper()
	for waiting := 0; waiting == 0; {
		select {
		case err := <-done:
			t.Fatalf("the call finished (%v) while its row was locked, want it to wait", err)
		case <-time.After(5 * time.Millisecond):
		}
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
}

// A re-key locks its clip's pipeline row and then the channels. Letting a worn clip go locks the fresh
// clip's row, so it must wait for that row before it holds the channels, or the two wait on each other.
func testRetireWornClipWaitsWithoutTheChannels(t *testing.T, newStore NewStoreFunc) {
	f := newTurnoverFixture(t, newStore)
	ctx := t.Context()
	mustSaveChannel(t, f.Combined, sampleChannel("channel-z", 9, time.Time{}))
	worn := f.add("worn", "run-1", pipelinestate.DispositionReady, 5)
	fresh := f.add("fresh", "run-1", pipelinestate.DispositionReady, 0)
	db := f.Combined.(extended).db
	rekey, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rekey.Rollback() }()
	if _, err := rekey.ExecContext(ctx, `SELECT 1 FROM filler_clip_pipeline WHERE clip_hash = $1 FOR UPDATE`, fresh); err != nil {
		t.Fatal(err)
	}

	retire := make(chan error, 1)
	go func() {
		retired, err := f.RetireWornClip(ctx, worn, fresh, f.t0)
		if err == nil && !retired {
			err = errors.New("the worn clip was not let go")
		}
		retire <- err
	}()
	untilItWaits(t, db, retire)
	if _, err := rekey.ExecContext(ctx, `SELECT 1 FROM channels FOR UPDATE NOWAIT`); err != nil {
		t.Fatalf("the channels are locked while the fresh clip's row is waited for: %v", err)
	}
	if err := rekey.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-retire; err != nil {
		t.Fatal(err)
	}
}
