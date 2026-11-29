package splitjob_test

import (
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
)

func policy(on bool, minConf int, maxDur time.Duration) *splitjob.AutoSplitPolicy {
	return &splitjob.AutoSplitPolicy{
		Enabled:       func() bool { return on },
		MinConfidence: func() int { return minConf },
		MaxDuration:   func() time.Duration { return maxDur },
	}
}

const floor = 10 * time.Second

// oneSpot is a cut the look saw as one whole advert, with a clean sound, on edges a single
// detector found (65): only the boundary threshold decides it.
func oneSpot() split.Segment {
	return split.Segment{
		StartMs: 0, EndMs: 30_000, Looked: true, BoundaryConfidence: 65,
		Whole: split.WholeOne, LookedRole: split.RoleCommercial,
		Sound: &split.CutSound{MedianDb: -22, StartDb: -40, EndDb: -40, InsideDb: -6},
	}
}

// `filler.autosplit.min_confidence` is the boundary threshold of the unattended cut: lowering it
// admits a single-detector edge, raising it holds the same cut back.
func TestAutoCuttable_ThresholdChangesTheAnswer(t *testing.T) {
	p := splitjob.SplitProposal{Segments: []split.Segment{oneSpot()}}

	if got := splitjob.AutoCuttable(p, policy(true, 60, 120*time.Second), floor); len(got.Confirm) != 1 {
		t.Errorf("min=60 dropped a 65-confidence cut: %+v", got)
	}
	got := splitjob.AutoCuttable(p, policy(true, 85, 120*time.Second), floor)
	if len(got.Confirm) != 0 || len(got.Hold) != 1 || got.Hold[0].HoldReason != string(splitjob.RejectBoundaryUncertain) {
		t.Errorf("min=85 = %+v, want the cut held as %q", got, splitjob.RejectBoundaryUncertain)
	}
}

// A threshold the policy cannot read is the registry's 85, and one out of range is the strictest.
func TestAutoCuttable_ThresholdDefaultsAndClamps(t *testing.T) {
	cut := oneSpot()
	cut.BoundaryConfidence = 90
	p := splitjob.SplitProposal{Segments: []split.Segment{cut}}

	unread := &splitjob.AutoSplitPolicy{Enabled: func() bool { return true }}
	if got := splitjob.AutoCuttable(p, unread, floor); len(got.Confirm) != 1 {
		t.Errorf("no threshold reader dropped a 90-confidence cut: %+v", got)
	}
	for _, minConf := range []int{0, 101} {
		if got := splitjob.AutoCuttable(p, policy(true, minConf, 120*time.Second), floor); len(got.Confirm) != 0 {
			t.Errorf("min=%d cut a 90-confidence edge; an out-of-range threshold is the strictest (95)", minConf)
		}
	}
}

func TestAutoCuttable_RefusesAnEmptyProposal(t *testing.T) {
	if got := splitjob.AutoCuttable(splitjob.SplitProposal{}, policy(true, 85, 120*time.Second), floor); got.Reject != splitjob.RejectNoSegments {
		t.Errorf("an empty proposal = %+v, want %q", got, splitjob.RejectNoSegments)
	}
}

// ⚠ A summary that reads only `Hold[0].HoldReason` lets a single doubtful-boundary segment
// sorting first speak for 36 dropped for another reason, and sends the operator to a threshold
// that was never consulted.
func TestHoldSummary_ReportsTheMajorityReasonNotTheFirst(t *testing.T) {
	hold := []split.Segment{{HoldReason: string(splitjob.RejectBoundaryUncertain)}}
	for range 36 {
		hold = append(hold, split.Segment{HoldReason: string(splitjob.RejectNotOneSpot)})
	}
	part := splitjob.SplitPartition{Hold: hold}

	reason, shared, total := part.HoldSummary()
	if reason != splitjob.RejectNotOneSpot || shared != 36 || total != 37 {
		t.Errorf("HoldSummary = (%q, %d, %d), want (%q, 36, 37)", reason, shared, total, splitjob.RejectNotOneSpot)
	}
	// The note must show the SHARE, so the majority reason is visibly not the whole story.
	note := splitjob.HoldNote(part)
	if !strings.Contains(note, "36 of 37 cuts") {
		t.Errorf("note = %q, want it to state the share", note)
	}
	if !strings.Contains(note, string(splitjob.RejectNotOneSpot)) {
		t.Errorf("note = %q, want the majority reason", note)
	}
}

// When every held segment agrees there is no share to state — "37 cuts: …" reads better than
// "37 of 37".
func TestHoldNote_OmitsTheShareWhenUnanimous(t *testing.T) {
	var hold []split.Segment
	for range 3 {
		hold = append(hold, split.Segment{HoldReason: string(splitjob.RejectNotOneSpot)})
	}
	if note := splitjob.HoldNote(splitjob.SplitPartition{Hold: hold}); note != "3 cuts: "+string(splitjob.RejectNotOneSpot) {
		t.Errorf("note = %q", note)
	}
}
