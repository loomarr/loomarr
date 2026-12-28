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
	now         time.Time
	job         *Job
	standingErr error
	inBreakErr  error
}

func newIdleFixture(t *testing.T) *idleFixture {
	t.Helper()
	f := &idleFixture{roomFixture: newRoomFixture(t), now: t0}
	clock := func() time.Time { return f.now }
	f.job = New(f.store, quarantine.New(f.dir, clock), nil, f.dir, clock, nil).WithRoom(Room{
		Standing: func(context.Context) (Standing, error) {
			why := map[string]string{}
			for _, hash := range f.idle {
				why[hash] = "era"
			}
			return Standing{Idle: f.idle, Why: why, Surplus: f.surplus}, f.standingErr
		},
		InBreak: func(context.Context) (map[string]bool, error) { return f.inBreak, f.inBreakErr },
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
	for _, after := range []time.Duration{0, 3 * day, 7*day - time.Hour} {
		if res := f.runAt(t, after); res.Idle != 0 || res.IdleWaiting != 2 || len(f.onAirGone()) != 0 {
			t.Fatalf("after %v: Run = %+v, gone %v; want both unused clips waiting", after, res, f.onAirGone())
		}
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
	f.runAt(t, 0)
	f.idle = nil
	f.runAt(t, 6*day)
	f.idle = idle
	f.runAt(t, 6*day+time.Hour)
	f.runAt(t, 13*day)
	if gone := f.onAirGone(); len(gone) != 0 {
		t.Fatalf("%v went a week after they were first idle, want the week counted from day 6", gone)
	}
	f.runAt(t, 13*day+time.Hour)
	if gone := f.onAirGone(); len(gone) != 2 {
		t.Fatalf("%v went, want both clips once a full week passed", gone)
	}
}

// A pinned clip and one in a coming break stay past their week. The one in a break goes once it is in
// none; the pin holds.
func TestAPinnedClipAndOneInABreakOutstayTheirWeek(t *testing.T) {
	f := newIdleFixture(t)
	f.idle = []string{hashOf("pinned, surplus"), hashOf("in a break, surplus")}
	f.runAt(t, 0)
	f.runAt(t, 8*day)
	if gone := f.onAirGone(); len(gone) != 0 {
		t.Fatalf("%v went, want both kept", gone)
	}
	f.inBreak = nil
	f.runAt(t, 8*day+time.Hour)
	if gone := f.onAirGone(); !slices.Equal(gone, []string{"in a break, surplus"}) {
		t.Fatalf("%v went, want only the clip whose break has passed", gone)
	}
}

// What cannot be read is no evidence: a pass that cannot read the channels or the coming breaks lets
// nothing on air go, says so, and does not start anybody's week over.
func TestNothingOnAirGoesWhenTheChannelsCannotBeRead(t *testing.T) {
	for name, fail := range map[string]func(*idleFixture, error){
		"channels": func(f *idleFixture, err error) { f.standingErr = err },
		"breaks":   func(f *idleFixture, err error) { f.inBreakErr = err },
	} {
		t.Run(name, func(t *testing.T) {
			f := newIdleFixture(t)
			f.runAt(t, 0)
			down := errors.New("unavailable")
			fail(f, down)
			f.now = t0.Add(8 * day)
			if _, err := f.job.Run(context.Background()); !errors.Is(err, down) {
				t.Fatalf("Run error = %v, want it to report %v", err, down)
			}
			if gone := f.onAirGone(); len(gone) != 0 {
				t.Fatalf("%v went, want nothing", gone)
			}
			fail(f, nil)
			f.runAt(t, 8*day+time.Hour)
			if gone := f.onAirGone(); len(gone) != 2 {
				t.Fatalf("%v went on the next good pass, want both: their week was not lost", gone)
			}
		})
	}
}

// A clip whose files could not be set aside is not taken off the air: it would be lost and free
// nothing.
func TestAnUnusedClipWhoseFilesCannotMoveStaysOnAir(t *testing.T) {
	f := newIdleFixture(t)
	if err := os.WriteFile(tools.SidecarPathFor(f.files["idle, most aired"]), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.runAt(t, 0)
	f.runAt(t, 7*day)
	if gone := f.onAirGone(); !slices.Equal(gone, []string{"idle, less aired"}) {
		t.Fatalf("%v went, want only the clip with a readable sidecar", gone)
	}
	if c := f.store.clips[hashOf("idle, most aired")]; !c.RemovedAt.IsZero() {
		t.Fatal("the clip whose files stay was taken off the air")
	}
}
