package progress_test

import (
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/library/scan/progress"
)

// clock is a settable clock for the Tracker's rate baseline.
type clock struct{ at time.Time }

func (c *clock) now() time.Time                    { return c.at }
func (c *clock) advance(d time.Duration) time.Time { c.at = c.at.Add(d); return c.at }

func newClockTracker() (*progress.Tracker, *clock) {
	c := &clock{at: time.Unix(1_900_000_000, 0)}
	return progress.NewTracker(c.now, nil), c
}

// A step counts what it was given to do, what grew and what is done, and names what it is on.
func TestTrackerCounts(t *testing.T) {
	tr, c := newClockTracker()
	if got := tr.Snapshot(c.now()); got != (progress.Snapshot{}) {
		t.Fatalf("idle snapshot = %+v, want zero", got)
	}
	tr.Begin(progress.StepReading, 10)
	tr.Grow(progress.StepReading, 5)
	tr.Grow(progress.StepReading, -2)
	tr.Advance(progress.StepReading, 4)
	tr.Current(progress.StepReading, "Night Ferry S02E03.mkv")
	got := tr.Snapshot(c.now())
	if got.Step != progress.StepReading || got.Number != 2 || got.Done != 4 || got.Total != 13 || got.Current != "Night Ferry S02E03.mkv" {
		t.Fatalf("snapshot = %+v", got)
	}
	// Due raises the total only so far that the given number remain.
	tr.Due(progress.StepReading, 20)
	if got := tr.Snapshot(c.now()); got.Total != 24 {
		t.Fatalf("total after due = %d, want 24", got.Total)
	}
	tr.Due(progress.StepReading, 1)
	if got := tr.Snapshot(c.now()); got.Total != 24 {
		t.Fatalf("total after a smaller due = %d, want it kept at 24", got.Total)
	}
	// A step that has not begun ignores reports.
	tr.Advance(progress.StepLookingUp, 3)
	tr.End(progress.StepReading)
	if got := tr.Snapshot(c.now()); got != (progress.Snapshot{}) {
		t.Fatalf("after end = %+v, want zero", got)
	}
	tr.Begin(progress.StepLookingUp, 2)
	if got := tr.Snapshot(c.now()); got.Done != 0 || got.Number != 3 {
		t.Fatalf("a report before the step began counted: %+v", got)
	}
}

// The snapshot shows the earliest step still running.
func TestTrackerShowsTheEarliestActiveStep(t *testing.T) {
	tr, c := newClockTracker()
	tr.Begin(progress.StepLookingUp, 5)
	tr.Begin(progress.StepReading, 7)
	if got := tr.Snapshot(c.now()); got.Step != progress.StepReading || got.Total != 7 {
		t.Fatalf("snapshot = %+v, want reading", got)
	}
	tr.Begin(progress.StepWalking, 3)
	if got := tr.Snapshot(c.now()); got.Step != progress.StepWalking || got.Number != 1 {
		t.Fatalf("snapshot = %+v, want walking", got)
	}
	tr.End(progress.StepWalking)
	tr.End(progress.StepReading)
	if got := tr.Snapshot(c.now()); got.Step != progress.StepLookingUp || got.Total != 5 {
		t.Fatalf("snapshot = %+v, want looking up", got)
	}
}

// A walk begun once reading has begun is a later pass's, behind a first import's reading: the strip
// stays on step 2 with its time left, and takes the walk again only once the reading ends.
func TestAWalkBegunDuringReadingDoesNotTakeTheStrip(t *testing.T) {
	tr, c := newClockTracker()
	tr.Begin(progress.StepReading, 400)
	c.advance(time.Minute)
	tr.Advance(progress.StepReading, 100)
	tr.Begin(progress.StepWalking, 3)
	if got := tr.Snapshot(c.now()); got.Step != progress.StepReading || got.Number != 2 || got.Done != 100 || !got.HasETA {
		t.Fatalf("snapshot = %+v, want reading, 100 of 400 with its time left", got)
	}
	tr.End(progress.StepReading)
	if got := tr.Snapshot(c.now()); got.Step != progress.StepWalking {
		t.Fatalf("snapshot = %+v, want the walk once the reading ends", got)
	}
}

// The time left is remaining × elapsed ÷ done, only once 30 s have passed and 2% is done.
func TestTrackerETA(t *testing.T) {
	tr, c := newClockTracker()
	tr.Begin(progress.StepWalking, 100)
	tr.Advance(progress.StepWalking, 10)
	if got := tr.Snapshot(c.advance(29 * time.Second)); got.HasETA {
		t.Fatalf("an ETA before 30 s: %+v", got)
	}
	got := tr.Snapshot(c.advance(11 * time.Second)) // 40 s for 10: 4 s each, 90 left
	if !got.HasETA || got.ETA != 360*time.Second {
		t.Fatalf("eta = %v %v, want 6m0s", got.ETA, got.HasETA)
	}

	// A step that begins again (a second folder added) tells its time by the rate it last
	// measured, 4 s each, until it has measured its own: never "working out" again.
	tr.Begin(progress.StepWalking, 1000)
	if got := tr.Snapshot(c.now()); !got.HasETA || got.ETA != 4000*time.Second {
		t.Fatalf("eta on beginning again = %v %v, want 1h6m40s from the last rate", got.ETA, got.HasETA)
	}
	tr.Advance(progress.StepWalking, 19)
	if got := tr.Snapshot(c.advance(time.Minute)); !got.HasETA || got.ETA != 3924*time.Second {
		t.Fatalf("eta under 2%% done = %v %v, want 1h5m24s, still the last rate", got.ETA, got.HasETA)
	}
	tr.Advance(progress.StepWalking, 1)
	if got := tr.Snapshot(c.now()); !got.HasETA || got.ETA != 49*time.Minute {
		t.Fatalf("eta at 2%% = %v %v, want 49m0s, its own", got.ETA, got.HasETA)
	}

	// A first step with no rate kept says nothing until it has measured one.
	fresh, fc := newClockTracker()
	fresh.Begin(progress.StepReading, 100)
	fresh.Advance(progress.StepReading, 50)
	if got := fresh.Snapshot(fc.advance(29 * time.Second)); got.HasETA {
		t.Fatalf("an ETA before 30 s with no rate kept: %+v", got)
	}
	// Rebase drops the kept rate: the work ahead goes at another.
	tr.Rebase(progress.StepWalking)
	tr.End(progress.StepWalking)
	tr.Begin(progress.StepWalking, 10)
	if got := tr.Snapshot(c.now()); got.HasETA {
		t.Fatalf("an ETA from a rate Rebase dropped: %+v", got)
	}
}

// A large step tells its time left once it has read enough files to measure a steady rate, not
// after its first 2%: forty thousand files read a few a minute would otherwise say "working out"
// for most of an hour.
func TestTrackerETAOnALargeStep(t *testing.T) {
	tr, c := newClockTracker()
	tr.Begin(progress.StepReading, 40_000)
	tr.Advance(progress.StepReading, 19)
	if got := tr.Snapshot(c.advance(time.Minute)); got.HasETA {
		t.Fatalf("an ETA from 19 files: %+v", got)
	}
	tr.Advance(progress.StepReading, 1) // 20 in 60 s: 3 s each, 39,980 left
	if got := tr.Snapshot(c.now()); !got.HasETA || got.ETA != 39_980*3*time.Second {
		t.Fatalf("eta at 20 of 40,000 = %v %v, want %v", got.ETA, got.HasETA, 39_980*3*time.Second)
	}
}

// The time left follows the rate the step goes at now: a reading that crawls for its first ten
// minutes and then runs tells the fast rate within a few minutes, not an average weighed down by
// the crawl.
func TestTrackerETAFollowsTheRateNow(t *testing.T) {
	tr, c := newClockTracker()
	tr.Begin(progress.StepReading, 40_000)
	for range 10 { // 16 a minute for ten minutes
		c.advance(time.Minute)
		tr.Advance(progress.StepReading, 16)
	}
	slow := tr.Snapshot(c.now())
	if !slow.HasETA || slow.ETA < 24*time.Hour {
		t.Fatalf("eta while crawling = %v %v, want over a day", slow.ETA, slow.HasETA)
	}
	for range 4 { // then 1,600 a minute
		c.advance(time.Minute)
		tr.Advance(progress.StepReading, 1600)
	}
	// 33,440 left at 1,600 a minute is about 21 minutes; the whole step's average would say hours.
	if got := tr.Snapshot(c.now()); !got.HasETA || got.ETA > 30*time.Minute {
		t.Fatalf("eta four minutes after speeding up = %v %v, want about 21m from the rate now", got.ETA, got.HasETA)
	}
}

// A pause for watching hides the ETA and what the step is on; going again restarts the rate
// baseline, so the wait never counts against the rate, and tells the time left by the rate before
// the pause until it has measured a new one.
func TestTrackerPauseResetsTheRate(t *testing.T) {
	tr, c := newClockTracker()
	tr.Begin(progress.StepReading, 100)
	tr.Current(progress.StepReading, "a.mkv")
	tr.Advance(progress.StepReading, 50)
	c.advance(time.Minute)
	tr.Pause(progress.StepReading, true)
	got := tr.Snapshot(c.advance(time.Hour))
	if !got.Paused || got.HasETA || got.Current != "" {
		t.Fatalf("paused snapshot = %+v, want paused with no ETA or current", got)
	}
	tr.Pause(progress.StepReading, false)
	if got := tr.Snapshot(c.advance(time.Minute)); got.Paused || !got.HasETA || got.ETA != time.Minute {
		t.Fatalf("eta with nothing done since the pause = %+v, want 1m0s (50 left at the 1.2 s each before it)", got)
	}
	tr.Advance(progress.StepReading, 10)
	if got := tr.Snapshot(c.now()); !got.HasETA || got.ETA != 4*time.Minute {
		t.Fatalf("eta after the pause = %v %v, want 4m0s (40 left at 6 s each)", got.ETA, got.HasETA)
	}
}

// A pass nobody asked for is quiet until there is something to read or look up; an asked pass
// never is, and the ask lasts one pass.
func TestTrackerQuiet(t *testing.T) {
	tr, c := newClockTracker()
	tr.Begin(progress.StepWalking, 4)
	if !tr.Snapshot(c.now()).Quiet {
		t.Fatal("an unasked pass is not quiet")
	}
	tr.Begin(progress.StepReading, 2)
	if tr.Snapshot(c.now()).Quiet {
		t.Fatal("a pass with files to read is quiet")
	}
	tr.End(progress.StepReading)
	tr.Begin(progress.StepLookingUp, 2)
	if tr.Snapshot(c.now()).Quiet {
		t.Fatal("a pass with titles to look up is quiet")
	}
	tr.End(progress.StepLookingUp)
	tr.End(progress.StepWalking)

	tr.Ask()
	tr.Begin(progress.StepWalking, 4)
	if tr.Snapshot(c.now()).Quiet {
		t.Fatal("an asked pass is quiet")
	}
	tr.End(progress.StepWalking)
	tr.Begin(progress.StepWalking, 4)
	if !tr.Snapshot(c.now()).Quiet {
		t.Fatal("the ask outlived its pass")
	}
}
