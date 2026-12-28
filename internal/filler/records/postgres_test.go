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
	t.Run("RetireWornClipAndMergeDoNotDeadlock", func(t *testing.T) { testRetireWornClipAndMergeDoNotDeadlock(t, newStore) })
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
	untilWaiting(t, db, 1, pass)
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

// untilWaiting returns once n calls, the last of which reports on done, wait for rows others have locked.
func untilWaiting(t *testing.T, db storedb.Querier, n int, done <-chan error) {
	t.Helper()
	for waiting := 0; waiting < n; {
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

// The identity job can merge a worn clip and the fresh one in its place, as two copies of one ad, while
// upkeep lets the worn one go for the fresh one. Whichever is first wins, and neither fails.
func testRetireWornClipAndMergeDoNotDeadlock(t *testing.T, newStore NewStoreFunc) {
	for name, wornLoses := range map[string]bool{"the worn copy loses": true, "the fresh copy loses": false} {
		t.Run(name, func(t *testing.T) {
			f := newTurnoverFixture(t, newStore)
			ctx := t.Context()
			worn := f.add("worn", "run-1", pipelinestate.DispositionReady, 5)
			fresh := f.add("fresh", "run-1", pipelinestate.DispositionReady, 0)
			pair := InferiorCopy{ClipHash: fresh, SourceHash: fresh, SurvivorHash: worn, DecidedAt: f.t0}
			if wornLoses {
				pair.ClipHash, pair.SourceHash, pair.SurvivorHash = worn, worn, fresh
			}
			db := f.Combined.(extended).db
			hold, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = hold.Rollback() }()
			if _, err := hold.ExecContext(ctx, `SELECT 1 FROM filler_clip_pipeline WHERE clip_hash = $1 FOR UPDATE`, pair.SurvivorHash); err != nil {
				t.Fatal(err)
			}
			merge, retire := make(chan error, 1), make(chan error, 1)
			go func() { merge <- f.MergeInferiorCopy(ctx, pair) }()
			untilWaiting(t, db, 1, merge)
			go func() {
				_, err := f.RetireWornClip(ctx, worn, fresh, f.t0)
				retire <- err
			}()
			untilWaiting(t, db, 2, retire)
			if err := hold.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-merge; err != nil {
				t.Errorf("merge: %v", err)
			}
			if err := <-retire; err != nil {
				t.Errorf("retire: %v", err)
			}
		})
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
	untilWaiting(t, db, 1, retire)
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
