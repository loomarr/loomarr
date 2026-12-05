package splitjob_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"

	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/tools"
)

// fakeTools scripts MediaTools per test (§19 — unit tests never exec a binary).
type fakeTools struct {
	chapters      []tools.Chapter
	blacks        []tools.Interval
	silences      []tools.Interval
	transcripts   map[string][]tools.TranscriptSegment // "start:end" → utterances
	transcribeErr error
	spans         map[string]creative.Fingerprint // "path|start|end" → creative
	keyframes     map[string][][]byte             // basename → JPEG frames (V44 vision/heuristic input)

	chapterCalls     int
	blackSilenceCall int
	boundarySpans    [][2]int64
	boundaryFn       func(context.Context, int64, int64) ([]tools.Interval, error)
	cutCalls         []string
	fingerprintCalls []string
	keyframeSpans    [][2]int64
	fingerprintHook  func(string, int64, int64)
	cutFn            func(string, int64, int64, string) error
}

type spanLanguageDetector struct {
	answers     map[[2]int64]string
	errors      map[[2]int64]error
	unavailable string
	spans       [][2]int64
}

func (d *spanLanguageDetector) UnavailableReason() string { return d.unavailable }

func (d *spanLanguageDetector) DetectLanguage(_ context.Context, _ string, startMs, endMs int64) (string, error) {
	d.spans = append(d.spans, [2]int64{startMs, endMs})
	if err := d.errors[[2]int64{startMs, endMs}]; err != nil {
		return "", err
	}
	return d.answers[[2]int64{startMs, endMs}], nil
}

func key3(path string, start, end int64) string { return fmt.Sprintf("%s|%d|%d", path, start, end) }

func (f *fakeTools) Chapters(context.Context, string) ([]tools.Chapter, error) {
	f.chapterCalls++
	return f.chapters, nil
}

func (f *fakeTools) Boundaries(ctx context.Context, _ string, startMs, endMs int64) ([]tools.Interval, []tools.Interval, error) {
	f.blackSilenceCall++
	f.boundarySpans = append(f.boundarySpans, [2]int64{startMs, endMs})
	if f.boundaryFn != nil {
		gaps, err := f.boundaryFn(ctx, startMs, endMs)
		return gaps, nil, err
	}
	return append([]tools.Interval(nil), f.blacks...), append([]tools.Interval(nil), f.silences...), nil
}

func (f *fakeTools) Transcribe(_ context.Context, _ string, start, end int64) ([]tools.TranscriptSegment, error) {
	if f.transcribeErr != nil {
		return nil, f.transcribeErr
	}
	return f.transcripts[fmt.Sprintf("%d:%d", start, end)], nil
}

func (f *fakeTools) Fingerprint(_ context.Context, path string, start, end int64) (creative.Fingerprint, error) {
	// The splitter passes drop-dir-joined paths; tests key on the basename.
	if f.fingerprintHook != nil {
		f.fingerprintHook(filepath.Base(path), start, end)
	}
	f.fingerprintCalls = append(f.fingerprintCalls, key3(filepath.Base(path), start, end))
	fp, ok := f.spans[key3(filepath.Base(path), start, end)]
	if !ok {
		return creative.Fingerprint{}, fmt.Errorf("no fingerprint for %s", key3(path, start, end))
	}
	return fp, nil
}

// spot is a 30 s advert's creative: one distinct picture per 2.5 s shot. The same seed is the same
// advert, so two spans given one seed are copies and spans given different seeds are strangers.
func spot(seed uint64) creative.Fingerprint {
	r := rand.New(rand.NewPCG(seed, 2033))
	var video []uint64
	for range 12 {
		shot := r.Uint64() | 1<<63 | 0xff // never near-solid
		for range 10 {
			video = append(video, shot)
		}
	}
	return creative.Fingerprint{DurationMs: 30_000, Video: video}
}

func (f *fakeTools) KeyframesIn(ctx context.Context, path string, start, end int64, n int) ([][]byte, error) {
	f.keyframeSpans = append(f.keyframeSpans, [2]int64{start, end})
	return f.Keyframes(ctx, path, n)
}

type splitArtworkCapture struct {
	proposalIDs []string
	segments    []split.Segment
	frames      [][]byte
}

func (c *splitArtworkCapture) IngestSplitArtwork(_ context.Context, proposalID string, segment split.Segment, jpeg []byte) (string, error) {
	c.proposalIDs = append(c.proposalIDs, proposalID)
	c.segments = append(c.segments, segment)
	c.frames = append(c.frames, append([]byte(nil), jpeg...))
	return fmt.Sprintf("artwork-%d-%d", segment.StartMs, segment.EndMs), nil
}

func (f *fakeTools) Keyframes(_ context.Context, path string, _ int) ([][]byte, error) {
	// Scripted per basename (the vision/heuristic tiers pass drop-dir-joined paths),
	// so a unit test never shells ffmpeg for real JPEGs.
	return f.keyframes[filepath.Base(path)], nil
}

// ⚠ The written bytes are DERIVED FROM THE SPAN, and that is load-bearing rather than decorative.
// A segment's identity is the hash of its contents (§10 V38c), so a fake that wrote the same bytes
// for every cut would make every segment of a reel hash identically — they would collapse into one
// catalog row, correctly, and the test could not tell that outcome apart from the empty-hash bug
// V51a fixes. Real cuts of different spans differ; the fake has to as well.
func (f *fakeTools) Cut(_ context.Context, in string, start, end int64, out string) error {
	f.cutCalls = append(f.cutCalls, fmt.Sprintf("%d-%d→%s", start, end, filepath.Base(out)))
	if f.cutFn != nil {
		return f.cutFn(in, start, end, out)
	}
	return os.WriteFile(out, []byte(fmt.Sprintf("cut %d-%d", start, end)), 0o644)
}

func (f *fakeTools) VisionKeyframesIn(ctx context.Context, path string, start, end int64, n int) ([][]byte, error) {
	return f.KeyframesIn(ctx, path, start, end, n)
}

func (f *fakeTools) FrameHintsIn(context.Context, string, int64, int64, int) (tools.FrameHint, error) {
	return tools.FrameHint{}, nil
}
