package upkeep

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/quarantine"
	"github.com/loomarr/loomarr/internal/media/tools"
)

// idleFixture is a roomFixture whose library has room, so a clip goes only by its week.
type idleFixture struct {
	*roomFixture
	replaced    []Replacement
	placed      []string
	now         time.Time
	job         *Job
	standingErr error
	inBreakErr  error
	// duringBreaks runs while a pass assembles the coming breaks.
	duringBreaks func()
}

func newIdleFixture(t *testing.T) *idleFixture {
	t.Helper()
	f := &idleFixture{roomFixture: newRoomFixture(t), now: t0, duringBreaks: func() {}}
	clock := func() time.Time { return f.now }
	f.job = New(f.store, quarantine.New(f.dir, clock), nil, f.dir, clock, nil).WithRoom(Room{
		Standing: func(context.Context) (Standing, error) {
			why := map[string]string{}
			for _, hash := range f.idle {
				why[hash] = "era"
			}
			return Standing{Idle: f.idle, Why: why, Surplus: f.surplus, Replaced: f.replaced, Placed: f.placed}, f.standingErr
		},
		InBreak: func(context.Context) (map[string]bool, error) {
			f.duringBreaks()
			return f.inBreak, f.inBreakErr
		},
		Listed: f.listed,
	})
	return f
}

// runAt is one pass at a time after t0.
func (f *idleFixture) runAt(t *testing.T, after time.Duration) Result {
	t.Helper()
	f.now = t0.Add(after)
	res, err := f.job.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// runFrom is a pass every twelve hours from one time after t0 up to and including another.
func (f *idleFixture) runFrom(t *testing.T, from, to time.Duration) Result {
	t.Helper()
	for at := from; at < to; at += day / 2 {
		f.runAt(t, at)
	}
	return f.runAt(t, to)
}

// onAirGone is the clips on air whose files have gone. Rejects also go, by their own week.
func (f *idleFixture) onAirGone() []string {
	gone := f.gone()
	maps.DeleteFunc(gone, func(name string, _ bool) bool { return name == "reject, older" || name == "reject, newer" })
	return slices.Sorted(maps.Keys(gone))
}

const day = 24 * time.Hour

// A fetched clip that fits no channel is let go once it has fitted none for a week, and not an hour
// before. Surplus is not idle, and a hand-added clip is never let go however long it fits nothing.
func TestAClipNoChannelCanAirGoesAfterAWeek(t *testing.T) {
	f := newIdleFixture(t)
	if res := f.runFrom(t, 0, 7*day-time.Hour); res.Idle != 0 || res.IdleWaiting != 2 || len(f.onAirGone()) != 0 {
		t.Fatalf("an hour short of a week: Run = %+v, gone %v; want both unused clips waiting", res, f.onAirGone())
	}
	res := f.runAt(t, 7*day)
	if want := []string{"idle, less aired", "idle, most aired"}; !slices.Equal(f.onAirGone(), want) {
		t.Fatalf("after a week %v went, want %v", f.onAirGone(), want)
	}
	if res.Idle != 2 || res.IdleBytes != 2*f.clipSize || res.IdleWaiting != 0 || res.Evicted != 0 {
		t.Fatalf("Run = %+v, want 2 unused clips of %d bytes and nothing evicted for room", res, 2*f.clipSize)
	}
}

// The week is of fitting no channel all along: one pass that finds a channel able to air the clip
// starts it over.
func TestAClipAChannelCanAirAgainStartsItsWeekOver(t *testing.T) {
	f := newIdleFixture(t)
	idle := f.idle
	f.runFrom(t, 0, 5*day)
	f.idle = nil
	f.runAt(t, 6*day-time.Hour)
	f.idle = idle
	f.runFrom(t, 6*day, 13*day-time.Hour)
	if gone := f.onAirGone(); len(gone) != 0 {
		t.Fatalf("%v went a week after they were first idle, want the week counted from day 6", gone)
	}
	f.runAt(t, 13*day)
	if gone := f.onAirGone(); len(gone) != 2 {
		t.Fatalf("%v went, want both clips once a full week passed", gone)
	}
}

// Two looks far apart are not a week of fitting nothing: Loomarr was off in between, or the clock was
// moved, forwards or back.
func TestAWeekNobodyWatchedDoesNotCount(t *testing.T) {
	for name, next := range map[string]time.Duration{
		"switched off for a month": 30 * day,
		"the clock went back":      -30 * day,
	} {
		t.Run(name, func(t *testing.T) {
			f := newIdleFixture(t)
			f.runAt(t, 0)
			f.runFrom(t, next, next+7*day-time.Hour)
			if gone := f.onAirGone(); len(gone) != 0 {
				t.Fatalf("%v went, want a full week from the first look after the jump", gone)
			}
			f.runAt(t, next+7*day)
			if gone := f.onAirGone(); len(gone) != 2 {
				t.Fatalf("%v went, want both clips a week after the jump", gone)
			}
		})
	}
}

// A machine switched on once a day, in the morning one day and late the next, still gets through a week.
func TestAMachineOnOnceADayGetsThroughAWeek(t *testing.T) {
	f := newIdleFixture(t)
	for at := time.Duration(0); at < 7*day; at += 38 * time.Hour {
		f.runAt(t, at)
	}
	f.runAt(t, 7*day+20*time.Hour)
	if gone := f.onAirGone(); len(gone) != 2 {
		t.Fatalf("%v went, want both clips once a week has passed", gone)
	}
}

// A pinned clip and one in a coming break stay past their week. The one in a break goes once it is in
// none; the pin holds.
func TestAPinnedClipAndOneInABreakOutstayTheirWeek(t *testing.T) {
	f := newIdleFixture(t)
	f.idle = []string{hashOf("pinned, surplus"), hashOf("in a break, surplus")}
	f.runFrom(t, 0, 8*day)
	if gone := f.onAirGone(); len(gone) != 0 {
		t.Fatalf("%v went, want both kept", gone)
	}
	f.inBreak = nil
	f.runAt(t, 8*day+time.Hour)
	if gone := f.onAirGone(); !slices.Equal(gone, []string{"in a break, surplus"}) {
		t.Fatalf("%v went, want only the clip whose break has passed", gone)
	}
}

// Somebody who changes a channel while a pass is under way, so that it can air a clip whose week is
// up, keeps the clip, and its week starts over if the change is undone.
func TestAChannelChangedDuringThePassKeepsItsClip(t *testing.T) {
	f := newIdleFixture(t)
	f.runFrom(t, 0, 7*day-time.Hour)
	f.duringBreaks = func() { f.idle = []string{hashOf("idle, less aired")} }
	f.runAt(t, 7*day)
	if gone := f.onAirGone(); !slices.Equal(gone, []string{"idle, less aired"}) {
		t.Fatalf("%v went, want only the clip that still fits no channel", gone)
	}
	f.duringBreaks = func() {}
	f.idle = []string{hashOf("idle, most aired")}
	f.runAt(t, 7*day+time.Hour)
	if gone := f.onAirGone(); len(gone) != 1 {
		t.Fatalf("%v went an hour after a channel could air one of them, want its week to start over", gone)
	}
}

// A clip that joins a Tunarr channel's list while a pass is under way, during its last slow read too,
// stays past its week, and goes once it has left the list.
func TestAClipListedDuringThePassStays(t *testing.T) {
	f := newIdleFixture(t)
	f.runFrom(t, 0, 7*day-time.Hour)
	standing, asked := f.job.room.Standing, 0
	f.job.room.Standing = func(ctx context.Context) (Standing, error) {
		if asked++; asked == 2 {
			f.lists = map[string]bool{hashOf("idle, most aired"): true}
		}
		return standing(ctx)
	}
	f.runAt(t, 7*day)
	if gone := f.onAirGone(); !slices.Equal(gone, []string{"idle, less aired"}) {
		t.Fatalf("%v went, want only the clip on no list", gone)
	}
	f.lists = nil
	f.runAt(t, 7*day+time.Hour)
	if gone := f.onAirGone(); len(gone) != 2 {
		t.Fatalf("%v went, want both once neither is on a list", gone)
	}
}

// What cannot be read is no evidence: a pass that cannot read the channels, the coming breaks or the
// Tunarr channels' lists lets nothing on air go and says so, and one bad pass does not start anybody's
// week over.
func TestNothingOnAirGoesWhenTheChannelsCannotBeRead(t *testing.T) {
	for name, fail := range map[string]func(*idleFixture, error){
		"channels": func(f *idleFixture, err error) { f.standingErr = err },
		"breaks":   func(f *idleFixture, err error) { f.inBreakErr = err },
		"lists":    func(f *idleFixture, err error) { f.listsErr = err },
	} {
		t.Run(name, func(t *testing.T) {
			f := newIdleFixture(t)
			f.runFrom(t, 0, 7*day-time.Hour)
			down := errors.New("unavailable")
			fail(f, down)
			f.now = t0.Add(7 * day)
			if _, err := f.job.Run(context.Background()); !errors.Is(err, down) {
				t.Fatalf("Run error = %v, want it to report %v", err, down)
			}
			if gone := f.onAirGone(); len(gone) != 0 {
				t.Fatalf("%v went, want nothing", gone)
			}
			fail(f, nil)
			f.runAt(t, 7*day+time.Hour)
			if gone := f.onAirGone(); len(gone) != 2 {
				t.Fatalf("%v went on the next good pass, want both: their week was not lost", gone)
			}
		})
	}
}

// Each pass adds up the time clips spend on Tunarr channels' lists before it asks which are worn, so an
// ad goes the hour it is (#5154). A pass that cannot read the lists says nothing about them and succeeds
// while no clip waits on the answer, and one that cannot store the time fails.
func TestAPassCountsTheTimeOnTunarrLists(t *testing.T) {
	f := newIdleFixture(t)
	f.lists = map[string]bool{"ad-2": true, "ad-1": true}
	standing := f.job.room.Standing
	asked := 0
	f.job.room.Standing = func(ctx context.Context) (Standing, error) {
		if asked++; asked == 1 && len(f.store.listed) != 1 {
			t.Error("the pass asked how the channels stand before it added the time up")
		}
		return standing(ctx)
	}
	f.runAt(t, 0)
	if len(f.store.listed) != 1 {
		t.Fatalf("%d marks, want one a pass", len(f.store.listed))
	}
	if got := f.store.listed[0]; !slices.Equal(got.hashes, []string{"ad-1", "ad-2"}) || !got.at.Equal(t0) || got.gap != IdleGap {
		t.Fatalf("marked %+v, want both ads at %v", got, t0)
	}

	f.listsErr = errors.New("Tunarr down")
	if f.runAt(t, time.Hour); len(f.store.listed) != 1 {
		t.Errorf("a pass that could not read the lists marked %+v", f.store.listed[1:])
	}

	f.listsErr, f.store.listErr = nil, errors.New("store down")
	if _, err := f.job.Run(t.Context()); !errors.Is(err, f.store.listErr) {
		t.Errorf("Run error = %v, want %v", err, f.store.listErr)
	}
}

// With no way to tell which clips are in a coming break nothing on air can ever go, so no clip is
// left marked as if it would.
func TestNoClipIsMarkedWhenNoneCanGo(t *testing.T) {
	f := newIdleFixture(t)
	f.runAt(t, 0)
	if len(f.store.idle) != 2 {
		t.Fatalf("%d clips marked, want the two unused ones", len(f.store.idle))
	}
	f.job.room.InBreak = nil
	if f.runFrom(t, day/2, 8*day); len(f.store.idle) != 0 || len(f.onAirGone()) != 0 {
		t.Fatalf("%d clips marked and %v gone, want neither", len(f.store.idle), f.onAirGone())
	}
}

// A clip whose files could not be set aside is not taken off the air: it would be lost and free
// nothing.
func TestAnUnusedClipWhoseFilesCannotMoveStaysOnAir(t *testing.T) {
	f := newIdleFixture(t)
	if err := os.WriteFile(tools.SidecarPathFor(f.files["idle, most aired"]), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.runFrom(t, 0, 7*day)
	if gone := f.onAirGone(); !slices.Equal(gone, []string{"idle, less aired"}) {
		t.Fatalf("%v went, want only the clip with a readable sidecar", gone)
	}
	if c := f.store.clips[hashOf("idle, most aired")]; !c.RemovedAt.IsZero() {
		t.Fatal("the clip whose files stay was taken off the air")
	}
}
