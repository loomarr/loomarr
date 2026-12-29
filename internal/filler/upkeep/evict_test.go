package upkeep

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/quarantine"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// budgetGovernor is the real governor over the clip folder with a library allowance of budget
// bytes, as an install whose operator set filler.storage.library_budget_gb.
func budgetGovernor(dir string, budget int64) *storagegovernor.Governor {
	return storagegovernor.NewFilesystemLive(
		func() []storagegovernor.ManagedRoot {
			return []storagegovernor.ManagedRoot{{Domain: storagegovernor.DomainFiller, Path: dir}}
		},
		func(storagegovernor.Domain) storagegovernor.Policy {
			return storagegovernor.Policy{SoftBudgetBytes: budget}
		})
}

// fill rewrites a clip's playback file to n bytes.
func (f *fixture) fill(t *testing.T, playback string, n int) string {
	t.Helper()
	f.writeContent(t, strings.TrimPrefix(strings.TrimPrefix(playback, f.dir), "/"), strings.Repeat("x", n))
	return playback
}

// A full library budget stops every fetch with library_limit. A fetched clip rejected two days ago
// is still on disk, and filler must get its room back from it without waiting out its week.
func TestAFullBudgetDoesNotStopFiller(t *testing.T) {
	const budget, clipBytes, ask = 10_000, 4_000, 3_000
	f := newFixture(t)
	airing := f.fill(t, f.ready(t, hashOf("airing"), "run-1", ""), clipBytes)
	f.fill(t, f.reject(t, hashOf("two days"), "run-2", "", t0.Add(-48*time.Hour)), clipBytes)
	f.fill(t, f.reject(t, hashOf("yesterday"), "run-3", "", t0.Add(-24*time.Hour)), clipBytes)
	ctx := context.Background()

	if lease, d := budgetGovernor(f.dir, budget).Reserve(ctx, storagegovernor.Request{
		Path: f.dir, EstimatedBytes: ask}); lease != nil || d.Snapshot.Reason != storagegovernor.ReasonLibraryLimit {
		t.Fatalf("setup: reserve = %v %+v, want a library_limit refusal", lease, d)
	}

	// A day of hourly passes: the first sets the rejects aside, the quarantine empties a day later.
	// Each pass reads the budget as the next fetch would, which asks again and measures the folder.
	clock := t0
	now := func() time.Time { return clock }
	job := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).WithRoom(Room{
		Shortfall: func(ctx context.Context) (Shortfall, error) {
			g := budgetGovernor(f.dir, budget)
			if lease, _ := g.Reserve(ctx, storagegovernor.Request{Path: f.dir, EstimatedBytes: ask}); lease != nil {
				lease.Release()
				return Shortfall{}, nil
			}
			return shortOf(g.LibraryShortfall(ctx, f.dir, storagegovernor.DomainFiller)), nil
		},
		Standing: func(context.Context) (Standing, error) { return Standing{}, nil },
		InBreak:  func(context.Context) (map[string]bool, error) { return nil, nil },
	})
	for range 26 {
		if _, err := job.Run(ctx); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(time.Hour)
	}

	// A fetch that comes after: the governor measures the folder afresh.
	if lease, d := budgetGovernor(f.dir, budget).Reserve(ctx, storagegovernor.Request{
		Path: f.dir, EstimatedBytes: ask}); lease == nil {
		t.Fatalf("a day after the refusal filler is still stopped: %+v", d.Snapshot)
	}
	if !exists(airing) {
		t.Fatal("room was made by evicting the clip on air, which no channel was done with")
	}
}

// roomFixture is a library with something to evict at every rung of the order. Every clip holds
// 1000 bytes of media.
type roomFixture struct {
	*fixture
	files    map[string]string // name -> playback file
	clipSize int64             // a clip's media and sidecar together
	idle     []string          // Standing.Idle
	surplus  []string          // Standing.Surplus
	inBreak  map[string]bool
	lists    map[string]bool // the clips on Tunarr channels' lists
	listsErr error
}

// listed is what the room says is on Tunarr channels' lists.
func (r *roomFixture) listed(context.Context) (map[string]bool, error) { return r.lists, r.listsErr }

func newRoomFixture(t *testing.T) *roomFixture {
	t.Helper()
	r := &roomFixture{fixture: newFixture(t), files: map[string]string{}, inBreak: map[string]bool{}}
	add := func(name string, full string) { r.files[name] = r.fill(t, full, 1000) }
	// Fetched rejects, not yet a week old, and one added by hand that is older than both.
	add("reject, older", r.reject(t, hashOf("reject, older"), "run-1", "", t0.Add(-3*24*time.Hour)))
	add("reject, newer", r.reject(t, hashOf("reject, newer"), "run-1", "", t0.Add(-24*time.Hour)))
	add("reject by hand", r.reject(t, hashOf("reject by hand"), "", "", t0.Add(-5*24*time.Hour)))
	// Fetched reels this process gave up on splitting.
	add("uncut reel, older", r.uncutReel(t, hashOf("uncut reel, older"), "run-6", t0.Add(-2*time.Hour)))
	add("uncut reel, newer", r.uncutReel(t, hashOf("uncut reel, newer"), "run-7", t0.Add(-time.Hour)))
	// Reels that look the same and must stay: one added by hand, one an earlier process gave up on
	// that has not had this one's retry, one a piece of which is still being worked, and one whose
	// split finished with cuts left for a person.
	add("uncut reel by hand", r.uncutReel(t, hashOf("uncut reel by hand"), "", t0.Add(-3*time.Hour)))
	add("uncut reel, retry owed", r.uncutReel(t, hashOf("uncut reel, retry owed"), "run-8", processStart.Add(-time.Hour)))
	add("uncut reel, piece running", r.uncutReel(t, hashOf("uncut reel, piece running"), "run-9", t0.Add(-3*time.Hour)))
	r.piece(hashOf("running piece"), hashOf("uncut reel, piece running"), pipelinestate.DispositionRunning)
	add("split reel, cuts left", r.uncutReel(t, hashOf("split reel, cuts left"), "run-10", t0.Add(-3*time.Hour)))
	r.store.rows[hashOf("split reel, cuts left")].Stages[0].Status = pipelinestate.StatusDone
	// Fetched clips on air that no channel can use, most aired first.
	add("idle, most aired", r.ready(t, hashOf("idle, most aired"), "run-2", ""))
	add("idle, less aired", r.ready(t, hashOf("idle, less aired"), "run-2", ""))
	// Fetched clips on air that no channel needs for its evening, most aired first.
	add("surplus, most aired", r.ready(t, hashOf("surplus, most aired"), "run-3", ""))
	add("surplus, less aired", r.ready(t, hashOf("surplus, less aired"), "run-3", ""))
	// Clips that look evictable and must never be.
	add("hand-added, idle", r.ready(t, hashOf("hand-added, idle"), "", ""))
	add("pinned, surplus", r.ready(t, hashOf("pinned, surplus"), "run-4", ""))
	add("in a break, surplus", r.ready(t, hashOf("in a break, surplus"), "run-4", ""))
	add("needed", r.ready(t, hashOf("needed"), "run-5", ""))
	r.store.pinned[hashOf("pinned, surplus")] = true
	r.inBreak[hashOf("in a break, surplus")] = true
	r.idle = []string{hashOf("hand-added, idle"), hashOf("idle, most aired"), hashOf("idle, less aired")}
	r.surplus = []string{hashOf("pinned, surplus"), hashOf("in a break, surplus"), hashOf("surplus, most aired"), hashOf("surplus, less aired")}
	media, err := os.Stat(r.files["needed"])
	if err != nil {
		t.Fatal(err)
	}
	side, err := os.Stat(tools.SidecarPathFor(r.files["needed"]))
	if err != nil {
		t.Fatal(err)
	}
	r.clipSize = media.Size() + side.Size()
	return r
}

// processStart is when the process that built a roomFixture's job started.
var processStart = t0.Add(-6 * time.Hour)

// shortOf is a budget short of this many bytes that any clip may go for.
func shortOf(bytes int64) Shortfall { return Shortfall{Bytes: bytes, OnAir: bytes} }

// job is a pass that finds the budget short by short bytes, in a process running since processStart.
func (r *roomFixture) job(short int64, now func() time.Time) *Job {
	clock := func() time.Time { return processStart }
	job := New(r.store, quarantine.New(r.dir, now), nil, r.dir, func() time.Time { return clock() }, nil)
	clock = now
	return job.WithRoom(Room{
		Shortfall: func(context.Context) (Shortfall, error) { return shortOf(short), nil },
		Standing:  func(context.Context) (Standing, error) { return Standing{Idle: r.idle, Surplus: r.surplus}, nil },
		InBreak:   func(context.Context) (map[string]bool, error) { return r.inBreak, nil },
		Listed:    r.listed,
	})
}

// gone is the clips whose playback file has left the clip folder.
func (r *roomFixture) gone() map[string]bool {
	out := map[string]bool{}
	for name, file := range r.files {
		if !exists(file) {
			out[name] = true
		}
	}
	return out
}

// A refused fetch frees space from leftovers, then rejects, then reels no split could be made of, then
// clips that fit no channel, then surplus beyond the evening target, most aired first; each rung only
// when the one before is not enough, and never a clip a channel needs, one in a coming break, a
// hand-added or a pinned clip.
func TestRoomIsMadeInOrderAndStopsWhenItIsEnough(t *testing.T) {
	order := []string{"reject, older", "reject, newer", "uncut reel, older", "uncut reel, newer", "idle, most aired", "idle, less aired", "surplus, most aired", "surplus, less aired"}
	now := func() time.Time { return t0 }
	for n := 1; n <= len(order); n++ {
		t.Run(order[n-1], func(t *testing.T) {
			r := newRoomFixture(t)
			// One byte past what n-1 clips free, so exactly n clips are needed.
			res, err := r.job(int64(n-1)*r.clipSize+1, now).Run(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{}
			for _, name := range order[:n] {
				want[name] = true
			}
			got := r.gone()
			for name := range want {
				if !got[name] {
					t.Errorf("%q is still in place, want it evicted", name)
				}
			}
			for name := range got {
				if !want[name] {
					t.Errorf("%q was evicted, want it kept", name)
				}
			}
			if res.Evicted != n || res.EvictedBytes != int64(n)*r.clipSize {
				t.Errorf("Run = %+v, want %d clips and %d bytes evicted", res, n, int64(n)*r.clipSize)
			}
		})
	}
}

// While fetching rests, clips on air go only for the room other work lacks (#5172). Rejects and reels go
// for fetching's as well, and what they free counts toward both. The room fetching still lacks then is no
// shortage a person can mend.
func TestClipsOnAirMakeNoRoomForFetchingThatRests(t *testing.T) {
	onAir := []string{"idle, most aired", "idle, less aired", "surplus, most aired", "surplus, less aired"}
	offAir := []string{"reject, older", "reject, newer", "uncut reel, older", "uncut reel, newer"}
	for _, tc := range []struct {
		name        string
		all, others int // clips' worth of disk that is lacked, and that other work than fetching lacks
		want        []string
		stillShort  int
	}{
		{name: "fetching alone, and rejects are enough", all: 2, want: offAir[:2]},
		{name: "fetching alone, and they are not", all: 7, want: offAir},
		{name: "other work lacks less than they free", all: 7, others: 3, want: offAir},
		{name: "other work lacks more than they free", all: 9, others: 6, want: slices.Concat(offAir, onAir[:2])},
		{name: "other work lacks more than there is", all: 10, others: 9, want: slices.Concat(offAir, onAir), stillShort: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRoomFixture(t)
			job := r.job(0, func() time.Time { return t0 })
			job.room.Shortfall = func(context.Context) (Shortfall, error) {
				return Shortfall{Bytes: int64(tc.all) * r.clipSize, OnAir: int64(tc.others) * r.clipSize}, nil
			}
			res, err := job.Run(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if gone := slices.Sorted(maps.Keys(r.gone())); !slices.Equal(gone, slices.Sorted(slices.Values(tc.want))) {
				t.Errorf("%v went, want %v", gone, tc.want)
			}
			if want := int64(tc.stillShort) * r.clipSize; res.StillShort != want {
				t.Errorf("still short of %d bytes, want %d", res.StillShort, want)
			}
		})
	}
}

// Places in a full catalog are made by clips on air alone, in the same order, since rejects and reels
// don't count toward its limit (#5152). With disk short as well, a clip that makes a place counts toward
// both. Fetching is told how many places too few clips may go for.
//
// None goes when all four that may would only bring the catalog back to its limit, since fetching would
// still be stopped, nor while more of the same would be fetched. The disk's room is made all the same.
func TestPlacesAreMadeByClipsOnAir(t *testing.T) {
	onAir := []string{"idle, most aired", "idle, less aired", "surplus, most aired", "surplus, less aired"}
	offAir := []string{"reject, older", "reject, newer", "uncut reel, older", "uncut reel, newer"}
	for _, tc := range []struct {
		name    string
		places  acquisition.Places
		short   int // clips' worth of disk
		want    []string
		missing int
	}{
		{name: "one place", places: acquisition.Places{Leave: 1}, want: onAir[:1]},
		{name: "three places", places: acquisition.Places{Leave: 3}, want: onAir[:3]},
		{name: "more places than clips that may go", places: acquisition.Places{Leave: 9}, want: onAir, missing: 5},
		{name: "a place, and disk that rejects free", places: acquisition.Places{Leave: 1}, short: 2, want: slices.Concat(offAir[:2], onAir[:1])},
		{name: "a place and more disk", places: acquisition.Places{Leave: 1}, short: 6, want: slices.Concat(offAir, onAir[:2])},
		{name: "two places and less disk", places: acquisition.Places{Leave: 2}, short: 5, want: slices.Concat(offAir, onAir[:2])},
		{name: "over the limit by less than may go", places: acquisition.Places{Leave: 6, Over: 3}, want: onAir, missing: 2},
		{name: "over the limit by all that may go", places: acquisition.Places{Leave: 6, Over: 4}, missing: 6},
		{name: "over the limit by all that may go, and disk", places: acquisition.Places{Leave: 6, Over: 4}, short: 5, want: slices.Concat(offAir, onAir[:1]), missing: 6},
		{name: "resting", places: acquisition.Places{Leave: 3, Rest: true}},
		{name: "resting, with too few that may go", places: acquisition.Places{Leave: 9, Rest: true}, missing: 5},
		{name: "resting, and disk", places: acquisition.Places{Leave: 3, Rest: true}, short: 5, want: slices.Concat(offAir, onAir[:1])},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRoomFixture(t)
			r.surplus = r.surplus[1:] // no channel Loomarr keeps has a clip it pinned to spare
			job := r.job(int64(tc.short)*r.clipSize, func() time.Time { return t0 })
			told := -1
			job.room.Places = func(context.Context) (acquisition.Places, error) { return tc.places, nil }
			job.room.PlacesMissing = func(n int) { told = n }
			res, err := job.Run(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if gone := slices.Sorted(maps.Keys(r.gone())); !slices.Equal(gone, slices.Sorted(slices.Values(tc.want))) {
				t.Errorf("%v went, want %v", gone, tc.want)
			}
			if res.Evicted != len(tc.want) || res.PlacesMissing != tc.missing || told != tc.missing || res.StillShort != 0 {
				t.Errorf("Run = %+v and fetching told of %d, want %d evicted and %d places missing", res, told, len(tc.want), tc.missing)
			}
		})
	}
}

// A clip whose files can't be moved stays, so it isn't counted on for a place: with it the other three
// would only bring the catalog back to its limit.
func TestAClipThatCannotBeMovedMakesNoPlace(t *testing.T) {
	r := newRoomFixture(t)
	r.surplus = r.surplus[1:]
	if err := os.WriteFile(tools.SidecarPathFor(r.files["surplus, less aired"]), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	job := r.job(0, func() time.Time { return t0 })
	job.room.Places = func(context.Context) (acquisition.Places, error) { return acquisition.Places{Leave: 6, Over: 3}, nil }
	if res, err := job.Run(t.Context()); err != nil || len(r.gone()) != 0 || res.PlacesMissing != 6 {
		t.Errorf("Run = %+v, %v with %v gone, want nothing gone and all six places missing", res, err, r.gone())
	}
}

// Fetching hears nothing from a pass that wasn't asked for a place, and nothing from one that could not
// tell what may go: a failed read is no evidence that the limit is too small. Nothing on air goes then.
func TestFetchingIsOnlyToldOfPlacesAPassLookedFor(t *testing.T) {
	down := errors.New("unavailable")
	for name, tc := range map[string]struct {
		edit func(*roomFixture, *Room)
		want error
	}{
		"none asked for": {edit: func(_ *roomFixture, room *Room) {
			room.Places = func(context.Context) (acquisition.Places, error) { return acquisition.Places{}, nil }
		}},
		"the catalog cannot be counted": {edit: func(_ *roomFixture, room *Room) {
			room.Places = func(context.Context) (acquisition.Places, error) { return acquisition.Places{Leave: 2}, down }
		}, want: down},
		"the channels cannot be read": {edit: func(_ *roomFixture, room *Room) {
			room.Standing = func(context.Context) (Standing, error) { return Standing{}, down }
		}, want: down},
		"the coming breaks cannot be read": {edit: func(_ *roomFixture, room *Room) {
			room.InBreak = func(context.Context) (map[string]bool, error) { return nil, down }
		}, want: down},
		"the Tunarr lists cannot be read": {edit: func(r *roomFixture, _ *Room) { r.listsErr = down }, want: down},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRoomFixture(t)
			job := r.job(0, func() time.Time { return t0 })
			job.room.Places = func(context.Context) (acquisition.Places, error) { return acquisition.Places{Leave: 2}, nil }
			job.room.PlacesMissing = func(n int) { t.Errorf("told that %d places are missing", n) }
			tc.edit(r, &job.room)
			res, err := job.Run(t.Context())
			if !errors.Is(err, tc.want) || len(r.gone()) != 0 || res.PlacesMissing != 0 {
				t.Errorf("Run = %+v, %v with %v gone, want %v and nothing gone", res, err, r.gone(), tc.want)
			}
		})
	}
}

// With no timeline wired no clip on air ever goes, so a full catalog stays full, and fetching is told.
func TestNoPlaceIsMadeWithoutATimeline(t *testing.T) {
	r := newRoomFixture(t)
	job := r.job(0, func() time.Time { return t0 })
	job.room.InBreak = nil
	told := 0
	job.room.Places = func(context.Context) (acquisition.Places, error) { return acquisition.Places{Leave: 2}, nil }
	job.room.PlacesMissing = func(n int) { told = n }
	if res, err := job.Run(t.Context()); err != nil || told != 2 || res.PlacesMissing != 2 || len(r.gone()) != 0 {
		t.Errorf("Run = %+v, %v, fetching told of %d, want both places missing", res, err, told)
	}
}

// A catalog too small for the channels is warned about once a day, and again once it has been large
// enough in between.
func TestACatalogLimitTooSmallIsWarnedAboutOnceADay(t *testing.T) {
	r := newRoomFixture(t)
	clock, places := t0, 9
	job := r.job(0, func() time.Time { return clock })
	var logs bytes.Buffer
	job.log = slog.New(slog.NewTextHandler(&logs, nil))
	job.room.Places = func(context.Context) (acquisition.Places, error) { return acquisition.Places{Leave: places}, nil }
	for _, step := range []struct {
		after        time.Duration
		places, want int
	}{{0, 9, 1}, {time.Hour, 9, 1}, {25 * time.Hour, 9, 2}, {26 * time.Hour, 0, 2}, {27 * time.Hour, 9, 3}} {
		clock, places = t0.Add(step.after), step.places
		if _, err := job.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(logs.String(), "the catalog is at its clip limit"); n != step.want {
			t.Errorf("after %v: %d warnings, want %d", step.after, n, step.want)
		}
	}
}

// Nothing on the list is permitted to go, however large the shortfall.
func TestNothingProtectedIsEvictedWhateverTheShortfall(t *testing.T) {
	r := newRoomFixture(t)
	now := func() time.Time { return t0 }
	if _, err := r.job(1<<40, now).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"reject by hand", "uncut reel by hand", "uncut reel, retry owed", "uncut reel, piece running",
		"split reel, cuts left", "hand-added, idle", "pinned, surplus", "in a break, surplus", "needed"} {
		if r.gone()[name] {
			t.Errorf("%q was evicted", name)
		}
	}
	if got := len(r.gone()); got != 8 {
		t.Errorf("%d clips evicted, want all eight that may be", got)
	}
	// A reel that stays keeps the cut list its next retry resumes from.
	for _, name := range []string{"uncut reel by hand", "uncut reel, retry owed", "uncut reel, piece running", "split reel, cuts left"} {
		if !r.store.proposals[hashOf(name)] {
			t.Errorf("%q lost its split proposal", name)
		}
	}
}

// Somebody who changes a channel during the slow reads of a pass, so that a channel needs a clip that
// fitted none, keeps the clip however short the room.
func TestAChannelChangedWhileRoomIsMadeKeepsItsClip(t *testing.T) {
	for name, during := range map[string]func(r *roomFixture, change func()){
		"while the coming breaks are assembled": func(_ *roomFixture, change func()) { change() },
		"while the sidecars are read":           func(r *roomFixture, change func()) { r.store.onPaths = change },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRoomFixture(t)
			// With a reject or a reel to let go first, the sidecars are read before the breaks are.
			for hash, row := range r.store.rows {
				if row.Disposition != pipelinestate.DispositionReady {
					delete(r.store.rows, hash)
				}
			}
			job := r.job(1<<40, func() time.Time { return t0 })
			inBreak := job.room.InBreak
			job.room.InBreak = func(ctx context.Context) (map[string]bool, error) {
				during(r, func() { r.idle = []string{hashOf("idle, less aired")} })
				return inBreak(ctx)
			}
			if _, err := job.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			if gone := r.gone(); gone["idle, most aired"] || !gone["idle, less aired"] {
				t.Fatalf("%v went, want the clip a channel needs again kept", gone)
			}
		})
	}
}

// A clip on a Tunarr channel's list is not evicted, a rejected one included, however short the room. One
// on air may join a list while the pass runs, during its last slow read too.
func TestAClipOnATunarrListIsNotEvicted(t *testing.T) {
	r := newRoomFixture(t)
	reject, idle, surplus := hashOf("reject, older"), hashOf("idle, most aired"), hashOf("surplus, most aired")
	r.lists = map[string]bool{reject: true}
	job := r.job(1<<40, func() time.Time { return t0 })
	standing := job.room.Standing
	job.room.Standing = func(ctx context.Context) (Standing, error) {
		if len(r.gone()) > 0 { // the rejects and the reels have gone, so this is the read that evicts
			r.lists = map[string]bool{reject: true, idle: true, surplus: true}
		}
		return standing(ctx)
	}
	if _, err := job.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{"idle, less aired", "reject, newer", "surplus, less aired", "uncut reel, newer", "uncut reel, older"}
	if gone := slices.Sorted(maps.Keys(r.gone())); !slices.Equal(gone, want) {
		t.Fatalf("%v went, want %v", gone, want)
	}
}

// A clip listed and then rejected while the pass runs is still on the list, so it is not evicted.
func TestAClipListedAndRejectedDuringThePassStays(t *testing.T) {
	r := newRoomFixture(t)
	job := r.job(1<<40, func() time.Time { return t0 })
	shortfall := job.room.Shortfall
	job.room.Shortfall = func(ctx context.Context) (Shortfall, error) { // the last read before room is made
		r.lists = map[string]bool{hashOf("listed, then rejected"): true}
		r.files["listed, then rejected"] = r.fill(t, r.reject(t, hashOf("listed, then rejected"), "run-1", "", t0), 1000)
		return shortfall(ctx)
	}
	if _, err := job.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if gone := r.gone(); gone["listed, then rejected"] || !gone["reject, newer"] {
		t.Fatalf("%v went, want the listed clip kept and the other rejects gone", gone)
	}
}

// While the lists cannot be read only the reels no split could be made of go: no channel airs one, and
// any other clip may be on a list. The pass doesn't say that nothing else may go, and with the lists read
// again the rest does.
func TestOnlyReelsAreEvictedWhileTheListsCannotBeRead(t *testing.T) {
	r := newRoomFixture(t)
	r.listsErr = errors.New("Tunarr down")
	job := r.job(1<<40, func() time.Time { return t0 })
	var logs bytes.Buffer
	job.log = slog.New(slog.NewTextHandler(&logs, nil))
	reels := []string{"uncut reel, newer", "uncut reel, older"}
	check := func(what string) {
		t.Helper()
		logs.Reset()
		res, err := job.Run(t.Context())
		if n := strings.Count(logs.String(), "filler lists in Tunarr could not be read"); n != 1 {
			t.Errorf("%s: %d warnings about the lists, want one a pass", what, n)
		}
		if !errors.Is(err, r.listsErr) || res.StillShort != 0 {
			t.Errorf("%s: Run = %+v, %v; want %v and nothing said of being short", what, res, err, r.listsErr)
		}
		if gone := slices.Sorted(maps.Keys(r.gone())); !slices.Equal(gone, reels) {
			t.Errorf("%s: %v went, want %v", what, gone, reels)
		}
	}
	check("with rejects")
	rows := maps.Clone(r.store.rows)
	maps.DeleteFunc(r.store.rows, func(_ string, row pipelinestate.ClipPipeline) bool {
		return row.Disposition == pipelinestate.DispositionRejected
	})
	check("with only clips on air")

	// Tunarr answers again once the rejects have been passed over: they still go before any clip on air,
	// so the pass takes nothing.
	r.store.rows = rows
	reads := 0
	job.room.Listed = func(context.Context) (map[string]bool, error) {
		if reads++; reads > 2 { // the reads as the pass begins and for the rejects
			return nil, nil
		}
		return nil, r.listsErr
	}
	check("with Tunarr back during the pass")

	r.listsErr = nil
	if _, err := job.Run(t.Context()); err != nil || len(r.gone()) != 8 {
		t.Fatalf("%v went, %v; want all eight that may once the lists are read", r.gone(), err)
	}
}

// A reel no split could be made of costs nothing but its bytes, so a library with room keeps it.
func TestAnUncutReelStaysUntilRoomIsAskedFor(t *testing.T) {
	f := newFixture(t)
	reel := f.uncutReel(t, hashOf("uncut"), "run-1", t0.Add(time.Hour))
	now := t0
	job := New(f.store, quarantine.New(f.dir, func() time.Time { return now }), nil, f.dir, func() time.Time { return now }, nil).
		WithRoom(Room{Shortfall: func(context.Context) (Shortfall, error) { return Shortfall{}, nil }})
	now = t0.Add(30 * 24 * time.Hour)
	if res, err := job.Run(context.Background()); err != nil || res.Evicted != 0 || !exists(reel) {
		t.Fatalf("Run = %+v, %v; want the reel kept", res, err)
	}
}

// A pass that cannot tell what the library is short of lets nothing go for room, and says why.
func TestNothingIsEvictedWhileTheShortfallCannotBeRead(t *testing.T) {
	r := newRoomFixture(t)
	down := errors.New("channels down")
	job := r.job(0, func() time.Time { return t0 })
	job.room.Shortfall = func(context.Context) (Shortfall, error) { return shortOf(1 << 40), down }
	if res, err := job.Run(context.Background()); !errors.Is(err, down) || res.Evicted != 0 {
		t.Fatalf("Run = %+v, %v; want nothing evicted and the reason", res, err)
	}
}

// A reel whose files quarantine could not account for keeps its cut list: dropping it would lose the
// next retry and free nothing.
func TestAnUncutReelWhoseFilesCannotMoveKeepsItsCutList(t *testing.T) {
	r := newRoomFixture(t)
	hash := hashOf("uncut reel, older")
	if err := os.WriteFile(tools.SidecarPathFor(r.files["uncut reel, older"]), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.job(1<<40, func() time.Time { return t0 }).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !r.store.proposals[hash] || r.store.reaped[hash] || !exists(r.files["uncut reel, older"]) {
		t.Fatalf("proposal %v, reaped %v; want the reel left as it was", r.store.proposals[hash], r.store.reaped[hash])
	}
	if !r.gone()["uncut reel, newer"] {
		t.Error("the next reel was not evicted in its place")
	}
}

// Files let go wait a day in quarantine and still count against the budget, so a refusal that
// outlasts the pass that answered it must not evict a second time for the same room.
func TestRoomAlreadyOnItsWayIsNotAskedForTwice(t *testing.T) {
	r := newRoomFixture(t)
	clock := t0
	now := func() time.Time { return clock }
	short := r.clipSize // one clip's worth, still refused on every pass until the bytes are gone
	job := r.job(short, now)
	ctx := context.Background()

	if res, err := job.Run(ctx); err != nil || res.Evicted != 1 {
		t.Fatalf("first pass = %+v, %v; want one clip evicted", res, err)
	}
	clock = clock.Add(time.Hour)
	if res, err := job.Run(ctx); err != nil || res.Evicted != 0 {
		t.Fatalf("an hour later = %+v, %v; want the clip in quarantine to count as room on its way", res, err)
	}
	// The quarantine empties; the governor still counts the bytes until it measures again, so the
	// pass that deleted them has not seen the room yet either.
	clock = t0.Add(quarantine.Hold + time.Second)
	if res, err := job.Run(ctx); err != nil || res.Emptied != 1 || res.Evicted != 0 {
		t.Fatalf("the pass that emptied the quarantine = %+v, %v; want the bytes it deleted counted as room", res, err)
	}
	// Still refused after the governor measured: the room was not enough, and the next one goes.
	clock = clock.Add(time.Hour)
	if res, err := job.Run(ctx); err != nil || res.Evicted != 1 {
		t.Fatalf("a pass still refused with nothing on its way = %+v, %v; want one more clip evicted", res, err)
	}
}

// Without a refusal there is nothing to make room for: a library with surplus is left alone.
func TestNothingIsEvictedWithoutARefusal(t *testing.T) {
	r := newRoomFixture(t)
	now := func() time.Time { return t0 }
	if res, err := r.job(0, now).Run(context.Background()); err != nil || res.Evicted != 0 || len(r.gone()) != 0 {
		t.Fatalf("Run = %+v, %v, gone %v; want nothing evicted", res, err, r.gone())
	}
}

// A pass that cannot say how the channels stand, or which clips are in coming breaks, evicts no clip
// on air: it cannot tell the ones it may take from the ones it may not. Rejects and uncut reels, which
// no channel airs, go regardless.
func TestAClipOnAirIsOnlyEvictedWhenTheChannelsAreKnown(t *testing.T) {
	now := func() time.Time { return t0 }
	for name, tc := range map[string]func(*Room){
		"how the channels stand cannot be read": func(room *Room) {
			room.Standing = func(context.Context) (Standing, error) { return Standing{}, errors.New("channels unavailable") }
		},
		"the coming breaks cannot be read": func(room *Room) {
			room.InBreak = func(context.Context) (map[string]bool, error) { return nil, errors.New("timeline unavailable") }
		},
		"no timeline is wired": func(room *Room) { room.InBreak = nil },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRoomFixture(t)
			job := r.job(1<<40, now)
			tc(&job.room)
			_, err := job.Run(context.Background())
			if name != "no timeline is wired" && err == nil {
				t.Error("Run reported no error for a read that failed")
			}
			if got := r.gone(); len(got) != 4 || !got["reject, older"] || !got["reject, newer"] ||
				!got["uncut reel, older"] || !got["uncut reel, newer"] {
				t.Fatalf("evicted %v, want the two rejects and the two uncut reels only", got)
			}
		})
	}
}

// Crash injection at each step of an eviction. The retire commits before any file moves, so a crash
// leaves bytes on disk that the next pass moves, on every pass whether or not a fetch is refused.
func TestAnEvictionInterruptedAtAnyStepIsFinishedByTheNextPass(t *testing.T) {
	ctx := context.Background()
	now := func() time.Time { return t0 }
	master := masterRel("evicted")
	for name, tc := range map[string]struct {
		bin func(quarantine.Bin) Bin
		// stays is what the interrupted pass leaves in place.
		stays func(playback string) []string
	}{
		"before any file moves": {
			bin: func(b quarantine.Bin) Bin { return failingBin{b} },
			stays: func(playback string) []string {
				return []string{playback, tools.SidecarPathFor(playback)}
			},
		},
		"between the media and its sidecar": {
			bin:   func(b quarantine.Bin) Bin { return sidecarStuckBin{b} },
			stays: func(playback string) []string { return []string{tools.SidecarPathFor(playback)} },
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			playback := f.ready(t, hashOf("evicted"), "run-1", master)
			standing := Standing{Idle: []string{hashOf("evicted")}}
			room := Room{
				Shortfall: func(context.Context) (Shortfall, error) { return shortOf(1), nil },
				Standing:  func(context.Context) (Standing, error) { return standing, nil },
				InBreak:   func(context.Context) (map[string]bool, error) { return nil, nil },
			}
			bin := quarantine.New(f.dir, now)

			// The library re-encode still needs the original, so only the eviction moves it.
			keepOriginal := func(clipstore.Clip) bool { return true }
			encoderSettled := func() bool { return true }
			interrupted := New(f.store, tc.bin(bin), nil, f.dir, now, nil).WithReencode(keepOriginal, encoderSettled).WithRoom(room)
			if _, err := interrupted.Run(ctx); err != nil {
				t.Fatal(err)
			}
			if f.store.retires != 1 {
				t.Fatalf("retires = %d after the interrupted pass, want the clip retired once", f.store.retires)
			}
			for _, file := range tc.stays(playback) {
				if !exists(file) {
					t.Fatalf("%s moved in the interrupted pass, want it left for the next", file)
				}
			}

			// A new process, and a fetch that is still refused: the retired clip is not retired again,
			// and the files it left behind are moved.
			next := New(f.store, bin, nil, f.dir, now, nil).WithReencode(keepOriginal, encoderSettled).WithRoom(room)
			res, err := next.Run(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if f.store.retires != 1 || res.Quarantined != 1 {
				t.Fatalf("next pass = %+v, retires = %d; want the files moved without retiring again", res, f.store.retires)
			}
			for _, file := range []string{playback, tools.SidecarPathFor(playback), filepath.Join(f.dir, master)} {
				if exists(file) {
					t.Errorf("%s is still in place after the next pass", file)
				}
			}
		})
	}
}

// The same crash, found by a process that has no refusal to answer: the files of a clip let go are
// moved on every pass, not only on one that needs room.
func TestAnEvictedClipsFilesAreMovedWithoutARefusal(t *testing.T) {
	f := newFixture(t)
	now := func() time.Time { return t0 }
	playback := f.ready(t, hashOf("evicted"), "run-1", "")
	row := f.store.rows[hashOf("evicted")]
	row.FilesDeletedAt = t0
	f.store.rows[hashOf("evicted")] = row

	res, err := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Quarantined != 1 || exists(playback) || exists(tools.SidecarPathFor(playback)) {
		t.Fatalf("Run = %+v; want the let-go clip's files moved to quarantine", res)
	}
}
