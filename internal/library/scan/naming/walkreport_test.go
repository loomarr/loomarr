package naming

import (
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/library/scan/progress"
	"github.com/loomarr/loomarr/internal/testkit"
)

// A top-level entry is finished in two halves: listed by the walk, then written. The time left is
// worked out from when the writes begin, so a quick walk promises no quick finish.
func TestStepOneCountsAnEntryHalfListedAndHalfWritten(t *testing.T) {
	c := testkit.NewClock(time.Unix(1_900_000_000, 0))
	tr := progress.NewTracker(c.Now, nil)
	tr.Begin(progress.StepWalking, 4)
	r := &WalkReport{tracker: tr, name: "TV", entries: 4}
	done := func() int { return tr.Snapshot(c.Now()).Done }

	c.Advance(10 * time.Second)
	r.listed(4)
	if got := done(); got != 2 {
		t.Fatalf("every entry listed and none written = %d of 4 done, want 2", got)
	}
	r.Writing()
	c.Advance(time.Minute)
	r.Wrote(2)
	if got := done(); got != 3 {
		t.Fatalf("two entries written = %d of 4 done, want 3", got)
	}
	// One entry in the minute since the writes began, one left: a minute, not the 35 s that the
	// 70 s since the step began would give for three.
	if s := tr.Snapshot(c.Now()); !s.HasETA || s.ETA != time.Minute {
		t.Fatalf("time left = %v (known %v), want 1m from the writes' rate", s.ETA, s.HasETA)
	}
	r.Close()
	if got := done(); got != 4 {
		t.Fatalf("closed = %d of 4 done, want 4", got)
	}
	r.Wrote(4) // a closed report tells nothing more
	if got := done(); got != 4 {
		t.Fatalf("after close = %d done", got)
	}
}
