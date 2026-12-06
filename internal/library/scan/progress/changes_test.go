package progress_test

import (
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/library/scan/progress"
)

// OnChange hears every change, urgently when a step begins or ends or its pause changes.
func TestTrackerTellsOfChanges(t *testing.T) {
	var urgent, plain int
	tr := progress.NewTracker(nil, func(u bool) {
		if u {
			urgent++
		} else {
			plain++
		}
	})
	tr.Begin(progress.StepReading, 3)
	tr.Advance(progress.StepReading, 1)
	tr.Current(progress.StepReading, "a.mkv")
	tr.Pause(progress.StepReading, true)
	tr.Pause(progress.StepReading, true) // no change
	tr.Pause(progress.StepReading, false)
	tr.End(progress.StepReading)
	if urgent != 4 || plain != 2 {
		t.Fatalf("urgent %d plain %d, want 4 and 2", urgent, plain)
	}
	var none *progress.Tracker
	none.Begin(progress.StepWalking, 1)
	none.Pause(progress.StepWalking, true)
	if none.Active(progress.StepWalking) || none.Snapshot(time.Now()) != (progress.Snapshot{}) {
		t.Fatal("a nil Tracker recorded something")
	}
}
