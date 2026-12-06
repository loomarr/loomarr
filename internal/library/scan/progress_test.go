package scan

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/library/inventory"
	"github.com/loomarr/loomarr/internal/library/scan/progress"
	"github.com/loomarr/loomarr/internal/library/tmdb"
	"github.com/loomarr/loomarr/internal/testkit"
)

// recordSnapshots makes the harness's Tracker keep a snapshot of every change.
func recordSnapshots(h *harness) func() []progress.Snapshot {
	var mu sync.Mutex
	var seen []progress.Snapshot
	h.im.Tracker.OnChange = func(bool) {
		s := h.im.Tracker.Snapshot(time.Now())
		mu.Lock()
		seen = append(seen, s)
		mu.Unlock()
	}
	return func() []progress.Snapshot {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

// The walk is step 1: its total is the root's top-level entries, each is done once walked, and it
// names each folder it lists from the root's own folder name down. Then the header reads are
// step 2, naming each file read.
func TestImportReportsTheWalkAndTheReads(t *testing.T) {
	h := newHarness(t)
	h.file("Alpha (2001)/Alpha.mkv", 10)
	h.file("Bravo (2002)/Bravo.mkv", 10)
	h.file("Show/Season 2/Show S02E01.mkv", 10)
	seen := recordSnapshots(h)
	h.run()

	name := filepath.Base(h.root)
	var walking, reading []progress.Snapshot
	for _, s := range seen() {
		switch s.Step {
		case progress.StepWalking:
			walking = append(walking, s)
		case progress.StepReading:
			reading = append(reading, s)
		}
	}
	if len(walking) == 0 || len(reading) == 0 {
		t.Fatalf("walking %d reading %d snapshots, want both", len(walking), len(reading))
	}
	last := walking[len(walking)-1]
	if last.Total != 3 || last.Done != 3 || last.Number != 1 {
		t.Fatalf("last walk snapshot = %+v, want 3 of 3", last)
	}
	currents := map[string]bool{}
	for _, s := range walking {
		currents[s.Current] = true
		if s.Done > s.Total {
			t.Errorf("walk done %d past its total %d", s.Done, s.Total)
		}
	}
	for _, want := range []string{name, name + " / Alpha (2001)", name + " / Show / Season 2"} {
		if !currents[want] {
			t.Errorf("the walk never named %q; named %v", want, currents)
		}
	}
	if last := reading[len(reading)-1]; last.Total != 3 || last.Done != 3 || last.Number != 2 {
		t.Fatalf("last read snapshot = %+v, want 3 of 3", last)
	}
	// Reads run side by side, so which file each snapshot names is a race; each is one of them.
	named := 0
	for _, s := range reading {
		switch s.Current {
		case "":
		case "Alpha.mkv", "Bravo.mkv", "Show S02E01.mkv":
			named++
		default:
			t.Errorf("a read named %q, not a file's name", s.Current)
		}
	}
	if named == 0 {
		t.Error("the reads never named a file")
	}
	if got := h.im.Tracker.Snapshot(time.Now()); got.Step != "" {
		t.Fatalf("after the pass = %+v, want idle", got)
	}
	if !h.im.Settled() {
		t.Fatal("a completed pass is not settled")
	}
}

// A top-level entry is finished in two halves: listed by the walk, then written. The time left is
// worked out from when the writes begin, so a quick walk promises no quick finish.
func TestStepOneCountsAnEntryHalfListedAndHalfWritten(t *testing.T) {
	c := testkit.NewClock(time.Unix(1_900_000_000, 0))
	tr := progress.NewTracker(c.Now, nil)
	tr.Begin(progress.StepWalking, 4)
	r := &walkReport{tracker: tr, name: "TV", entries: 4}
	done := func() int { return tr.Snapshot(c.Now()).Done }

	c.Advance(10 * time.Second)
	r.listed(4)
	if got := done(); got != 2 {
		t.Fatalf("every entry listed and none written = %d of 4 done, want 2", got)
	}
	r.writing()
	c.Advance(time.Minute)
	r.wrote(2)
	if got := done(); got != 3 {
		t.Fatalf("two entries written = %d of 4 done, want 3", got)
	}
	// One entry in the minute since the writes began, one left: a minute, not the 35 s that the
	// 70 s since the step began would give for three.
	if s := tr.Snapshot(c.Now()); !s.HasETA || s.ETA != time.Minute {
		t.Fatalf("time left = %v (known %v), want 1m from the writes' rate", s.ETA, s.HasETA)
	}
	r.close()
	if got := done(); got != 4 {
		t.Fatalf("closed = %d of 4 done, want 4", got)
	}
	r.wrote(4) // a closed report tells nothing more
	if got := done(); got != 4 {
		t.Fatalf("after close = %d done", got)
	}
}

// applySpy hears each write to the inventory just before it is made.
type applySpy struct {
	inventory.Service
	before func()
}

func (s applySpy) ApplySnapshot(ctx context.Context, snap inventory.Snapshot) (inventory.ItemID, error) {
	s.before()
	return s.Service.ApplySnapshot(ctx, snap)
}

// The writes after the walk are the other half of step 1: at the first write half the entries are
// done, the count has moved on by the last, and the step names the folder being written.
func TestImportCountsTheWritesInStepOne(t *testing.T) {
	h := newHarness(t)
	h.file("Alpha (2001)/Alpha.mkv", 10)
	h.file("Bravo (2002)/Bravo.mkv", 10)
	h.file("Charlie (2003)/Charlie.mkv", 10)
	h.file("Delta (2004)/Delta.mkv", 10)
	var writes []progress.Snapshot
	h.im.Inventory = applySpy{Service: h.im.Inventory, before: func() {
		if s := h.im.Tracker.Snapshot(time.Now()); s.Step == progress.StepWalking {
			writes = append(writes, s)
		}
	}}
	h.run()

	if len(writes) != 4 {
		t.Fatalf("%d writes seen during step 1, want one per file: %+v", len(writes), writes)
	}
	name := filepath.Base(h.root)
	first, last := writes[0], writes[3]
	if first.Done != 2 || first.Total != 4 || first.Current != name+" / Alpha (2001)" {
		t.Errorf("at the first write = %+v, want 2 of 4 on Alpha (2001)", first)
	}
	if last.Done != 3 || last.Current != name+" / Delta (2004)" {
		t.Errorf("at the last write = %+v, want 3 of 4 on Delta (2004)", last)
	}
}

// Fetching titles new to the catalog cache is step 3: its total is every key due as new, each
// fetched is done, and it names the title by the Library's name for it.
func TestEnricherReportsTheLookups(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.im.Catalog = h.st
	h.file("Golf (2013) {tmdb-90000201}/Golf (2013) {tmdb-90000201}.mkv", 10)
	h.file("Hotel (2014) {tmdb-90000202}/Hotel (2014) {tmdb-90000202}.mkv", 10)
	h.run()

	seen := recordSnapshots(h)
	e := &Enricher{Store: h.st, Provider: &fakeCatalog{}, Tracker: h.im.Tracker,
		Sleep: func(context.Context, time.Duration) error { return nil }}
	if err := e.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var looking []progress.Snapshot
	for _, s := range seen() {
		if s.Step == progress.StepLookingUp {
			looking = append(looking, s)
		}
	}
	if len(looking) == 0 {
		t.Fatal("the lookups were never shown")
	}
	if first := looking[0]; first.Total != 2 || first.Done != 0 || first.Number != 3 {
		t.Fatalf("first lookup snapshot = %+v, want 0 of 2", first)
	}
	if last := looking[len(looking)-1]; last.Done != 2 {
		t.Fatalf("last lookup snapshot = %+v, want 2 done", last)
	}
	names := map[string]bool{}
	for _, s := range looking {
		names[s.Current] = true
	}
	if !names["Golf (2013)"] {
		t.Errorf("the lookup never named Golf (2013); named %v", names)
	}
	// Nothing is left due: the step ended.
	if h.im.Tracker.Active(progress.StepLookingUp) {
		t.Fatal("the lookups still run with nothing due")
	}
}

// A catalog without a key, or one that can't be reached, moves nothing, so step 3 never shows:
// it would otherwise sit at 0 of N for as long as the catalog is down.
func TestEnricherShowsNoLookupsItCannotMake(t *testing.T) {
	for name, err := range map[string]error{
		"no key":      tmdb.ErrAPIKeyRequired,
		"unreachable": errors.New("catalog down"),
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.im.Catalog = h.st
			h.file("Golf (2013) {tmdb-90000201}/Golf (2013) {tmdb-90000201}.mkv", 10)
			h.file("Hotel (2014) {tmdb-90000202}/Hotel (2014) {tmdb-90000202}.mkv", 10)
			h.run()

			seen := recordSnapshots(h)
			e := &Enricher{Store: h.st, Provider: &fakeCatalog{err: err}, Tracker: h.im.Tracker,
				Sleep: func(context.Context, time.Duration) error { return nil }}
			if err := e.Tick(context.Background()); err != nil {
				t.Fatal(err)
			}
			for _, s := range seen() {
				if s.Step == progress.StepLookingUp {
					t.Fatalf("the lookups were shown: %+v", s)
				}
			}
		})
	}
}
