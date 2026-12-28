package splitjob

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/media/tools"
)

// Whatever gaps the detectors report, the cuts drawn from them must assess: an assessment that
// refuses its own detector's cuts costs the recording every ad in it (#5126). Gaps overlap, touch
// and nest, and reach the recording's edges, as they do in real recordings.
func TestEveryDetectionAssesses(t *testing.T) {
	const durationMs = 180_000
	source := assessedSource(durationMs)

	for seed := range uint64(3_000) {
		rng := rand.New(rand.NewPCG(seed, 5126))
		gaps := func() []tools.Interval {
			var out []tools.Interval
			// A detector's own runs never overlap each other, so each starts after the last.
			for from := rng.Int64N(20_000) - 5_000; from < durationMs; from += rng.Int64N(20_000) {
				to := from + 1 + rng.Int64N(5_000)
				out = append(out, tools.Interval{StartMs: max(from, 0), EndMs: min(max(to, 1), durationMs)})
				from = max(to, 0) + 1
			}
			return out
		}
		black, silence := gaps(), gaps()
		segments, dropped := segmentsFromBoundaries(durationMs, sourcedGaps(black, silence), newSegmentFloor(10*time.Second))
		if len(segments) == 0 {
			continue
		}
		assessment, err := split.AssessDetection(source, split.DetectionProgress{
			ScannedThroughMs: durationMs, Black: black, Silence: silence, Discarded: dropped.Spans,
		}, segments, assessedAt)
		if err != nil {
			t.Fatalf("seed %d: %v\nblack %v\nsilence %v\ndiscarded %v", seed, err, black, silence, dropped.Spans)
		}
		if got := plannedDiscardMs(assessment); got != dropped.Ms {
			t.Fatalf("seed %d: the plan discards %d ms, the detector dropped %d ms", seed, got, dropped.Ms)
		}
	}
}

// The same holds for the chapters a container declares, which need not agree with its probed
// duration, and every cut drawn from them must be one a confirmation accepts.
func TestEveryChapterListAssesses(t *testing.T) {
	const durationMs = 180_000
	floor := newSegmentFloor(10 * time.Second)
	source := assessedSource(durationMs)

	for seed := range uint64(3_000) {
		rng := rand.New(rand.NewPCG(seed, 5126))
		var chapters []tools.Chapter
		for from := int64(0); from < durationMs+10_000; {
			to := from + 1 + rng.Int64N(30_000)
			chapters = append(chapters, tools.Chapter{StartMs: from, EndMs: to})
			from = to
			if rng.IntN(4) == 0 {
				from += rng.Int64N(5_000)
			}
		}
		segments, dropped := segmentsFromChapters(chapters, durationMs, floor)
		if len(segments) == 0 {
			continue
		}
		if err := validateConfirmedSegments(segments, durationMs, floor); err != nil {
			t.Fatalf("seed %d: %v\nchapters %v", seed, err, chapters)
		}
		assessment, err := split.AssessDetection(source, split.DetectionProgress{
			ScannedThroughMs: durationMs, Chapters: true, ChapterEdges: split.ChapterEdges(chapters), Discarded: dropped.Spans,
		}, segments, assessedAt)
		if err != nil {
			t.Fatalf("seed %d: %v\nchapters %v\ndiscarded %v", seed, err, chapters, dropped.Spans)
		}
		if got := plannedDiscardMs(assessment); got != dropped.Ms {
			t.Fatalf("seed %d: the plan discards %d ms, the detector dropped %d ms", seed, got, dropped.Ms)
		}
	}
}

var assessedAt = time.Date(2026, time.December, 27, 12, 0, 0, 0, time.UTC)

func assessedSource(durationMs int64) split.SourceAsset {
	return split.SourceAsset{
		Role: split.SourceLegacyPlayback, SHA256: strings.Repeat("a", 64), Bytes: 1024,
		ClipHash: strings.Repeat("b", 64), Path: "aa/bb/source.mp4", DurationMs: durationMs,
	}
}

func plannedDiscardMs(assessment split.Assessment) int64 {
	var total int64
	for _, part := range assessment.Plan {
		if part.Disposition == split.DispositionDiscard {
			total += part.EndMs - part.StartMs
		}
	}
	return total
}
