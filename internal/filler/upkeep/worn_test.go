package upkeep

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// newWornFixture is a library with room in which a fresh clip has the place of every surplus one, and
// nothing is idle.
func newWornFixture(t *testing.T) *idleFixture {
	t.Helper()
	f := newIdleFixture(t)
	f.idle, f.store.fresh = nil, map[string]bool{}
	for _, hash := range f.surplus {
		fresh := hashOf("fresh for " + hash)
		f.store.fresh[fresh] = true
		f.replaced = append(f.replaced, Replacement{Worn: hash, Fresh: fresh})
	}
	return f
}

// A worn clip that has been replaced goes at the next pass, room or no room. One that is pinned or in a
// coming break stays.
func TestAWornClipGoesOnceItIsReplaced(t *testing.T) {
	f := newWornFixture(t)
	res := f.runAt(t, 0)
	if want := []string{"surplus, less aired", "surplus, most aired"}; !slices.Equal(f.onAirGone(), want) {
		t.Fatalf("%v went, want %v", f.onAirGone(), want)
	}
	if res.Worn != 2 || res.WornBytes != 2*f.clipSize || res.Idle != 0 || res.Evicted != 0 {
		t.Fatalf("Run = %+v, want 2 worn clips of %d bytes and nothing else on air", res, 2*f.clipSize)
	}
	f.inBreak = nil
	f.runAt(t, time.Hour)
	if gone := f.onAirGone(); !slices.Contains(gone, "in a break, surplus") || len(gone) != 3 {
		t.Fatalf("%v went, want the clip whose break has passed as well", gone)
	}
}

// A surplus clip that nothing has replaced costs nothing to keep while there is room.
func TestASurplusClipThatIsNotReplacedStays(t *testing.T) {
	f := newWornFixture(t)
	f.replaced = nil
	if res := f.runAt(t, 0); res.Worn != 0 || len(f.onAirGone()) != 0 {
		t.Fatalf("Run = %+v, gone %v; want nothing let go", res, f.onAirGone())
	}
}

// A fresh clip that filled an empty place lets no worn clip go, then or later.
func TestAClipThatFilledAnEmptyPlaceLetsNoneGo(t *testing.T) {
	f := newWornFixture(t)
	replaced := f.replaced
	f.replaced = nil
	for _, r := range replaced {
		f.placed = append(f.placed, r.Fresh)
	}
	f.runAt(t, 0)
	f.replaced, f.placed = replaced, nil
	if f.runAt(t, time.Hour); len(f.onAirGone()) != 0 {
		t.Fatalf("%v went for clips that had filled empty places", f.onAirGone())
	}
}

// A worn clip its set comes to need again while the pass runs stays.
func TestAWornClipNeededDuringThePassStays(t *testing.T) {
	f := newWornFixture(t)
	f.duringBreaks = func() { f.replaced = nil }
	if f.runAt(t, 0); len(f.onAirGone()) != 0 {
		t.Fatalf("%v went, want both kept", f.onAirGone())
	}
}

// A worn clip stays while a Tunarr channel has it on its list.
func TestAWornClipOnATunarrListStays(t *testing.T) {
	f := newWornFixture(t)
	f.lists = map[string]bool{hashOf("surplus, most aired"): true}
	if f.runAt(t, 0); !slices.Equal(f.onAirGone(), []string{"surplus, less aired"}) {
		t.Fatalf("%v went, want only the clip on no list", f.onAirGone())
	}
	f.lists = nil
	if f.runAt(t, time.Hour); len(f.onAirGone()) != 2 {
		t.Fatalf("%v went, want both once neither is on a list", f.onAirGone())
	}
}

// When the channels, the coming breaks or the Tunarr channels' lists cannot be read, no worn clip goes.
func TestNoWornClipGoesWhenTheChannelsCannotBeRead(t *testing.T) {
	down := errors.New("unavailable")
	for name, fail := range map[string]func(*idleFixture){
		"channels": func(f *idleFixture) { f.standingErr = down },
		"breaks":   func(f *idleFixture) { f.inBreakErr = down },
		"lists":    func(f *idleFixture) { f.listsErr = down },
	} {
		t.Run(name, func(t *testing.T) {
			f := newWornFixture(t)
			fail(f)
			if _, err := f.job.Run(context.Background()); !errors.Is(err, down) {
				t.Fatalf("Run error = %v, want it to report %v", err, down)
			}
			if gone := f.onAirGone(); len(gone) != 0 {
				t.Fatalf("%v went, want nothing", gone)
			}
		})
	}
}
