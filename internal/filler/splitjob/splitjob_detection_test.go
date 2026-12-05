package splitjob_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/splitstage"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/testkit"
)

func TestSplitStage_LongBoundaryScanResumesFromDurableChunkAfterRestartAndTimeout(t *testing.T) {
	st := newSplitMemStore()
	duration := int64((21 * time.Minute) / time.Millisecond)
	hash := seedCompilation(st, "comps/three-hour-shape.mp4", duration)
	var cancelSecondBoundary context.CancelFunc
	cancelDuringSecondBoundary := false
	tools := &fakeTools{boundaryFn: func(ctx context.Context, startMs, endMs int64) ([]tools.Interval, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if cancelDuringSecondBoundary {
			cancelDuringSecondBoundary = false
			cancelSecondBoundary()
			return nil, ctx.Err()
		}
		var gaps []tools.Interval
		for cut := startMs + 30_000; cut < endMs; cut += 30_000 {
			gaps = append(gaps, tools.Interval{StartMs: cut - 100, EndMs: cut + 100})
		}
		return gaps, nil
	}}
	clip := st.clips[hash]
	clip.IsComposite = true
	st.clips[hash] = clip
	newStage := func() *splitstage.Stage {
		// A fresh splitter/stage on every call simulates an application restart. The only state
		// allowed to carry progress is the proposal in the store.
		return splitstage.New(newSplitter(st, tools, nil, t.TempDir()), st)
	}

	if _, err := newStage().Run(context.Background(), clip); !errors.Is(err, filler.ErrDeferred) {
		t.Fatalf("first chunk = %v, want deliberate deferral", err)
	}
	props, _ := st.ListSplitProposals(context.Background())
	if len(props) != 1 || props[0].Ready() || props[0].Detection.ScannedThroughMs != 600_000 {
		t.Fatalf("first checkpoint = %+v, want a private draft through 10:00", props)
	}
	proposalID := props[0].ID

	preCanceled, cancel := context.WithCancel(context.Background())
	cancel()
	spansBeforePreCanceled := len(tools.boundarySpans)
	if _, err := newStage().Run(preCanceled, clip); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled second chunk = %v, want cancellation", err)
	}
	if len(tools.boundarySpans) != spansBeforePreCanceled {
		t.Fatalf("pre-canceled second chunk reached detector: spans = %v", tools.boundarySpans)
	}

	secondCtx, cancelSecond := context.WithCancel(context.Background())
	cancelSecondBoundary = cancelSecond
	cancelDuringSecondBoundary = true
	if _, err := newStage().Run(secondCtx, clip); !errors.Is(err, context.Canceled) {
		t.Fatalf("in-detector second chunk = %v, want cancellation", err)
	}
	props, _ = st.ListSplitProposals(context.Background())
	if props[0].Detection.ScannedThroughMs != 600_000 {
		t.Fatalf("timeout moved checkpoint to %d; an unfinished span must repeat", props[0].Detection.ScannedThroughMs)
	}

	for i := 0; i < 2; i++ {
		if _, err := newStage().Run(context.Background(), clip); !errors.Is(err, filler.ErrDeferred) {
			t.Fatalf("resume pass %d = %v, want deferral", i+1, err)
		}
	}
	out, err := newStage().Run(context.Background(), clip)
	if err != nil || out.Verdict != pipelinestate.VerdictReview {
		t.Fatalf("final pass = (%+v, %v), want completed proposal awaiting policy", out, err)
	}

	props, _ = st.ListSplitProposals(context.Background())
	if len(props) != 1 || !props[0].Ready() || props[0].ID != proposalID {
		t.Fatalf("completed proposal = %+v, want same durable id and a reviewable cut list", props)
	}
	wantSpans := [][2]int64{
		{0, 600_000},
		{600_000, 1_200_000}, // canceled attempt
		{600_000, 1_200_000}, // resumed after restart
		{1_200_000, duration},
	}
	if !reflect.DeepEqual(tools.boundarySpans, wantSpans) {
		t.Fatalf("boundary spans = %v, want %v", tools.boundarySpans, wantSpans)
	}
	if tools.chapterCalls != 1 {
		t.Errorf("chapters checked %d times; draft resume repeated triage", tools.chapterCalls)
	}
}

// A checkpoint crosses JSON before the next pass. The detector's private source bitmask cannot be
// the only copy of boundary evidence, or a restart turns corroborated black+silence cuts into
// confidence 0 and makes the default auto-split threshold impossible to clear.
func TestSplitStage_BoundaryConfidenceSurvivesDetectionCheckpoint(t *testing.T) {
	st := newSplitMemStore()
	st.roundTripProposals = true
	hash := seedCompilation(st, "comps/corroborated.mp4", 65_000)
	clip := st.clips[hash]
	clip.IsComposite = true
	st.clips[hash] = clip
	tools := &fakeTools{
		blacks: []tools.Interval{
			{StartMs: 20_000, EndMs: 21_000},
			{StartMs: 40_000, EndMs: 41_000},
		},
		silences: []tools.Interval{
			{StartMs: 20_000, EndMs: 21_000},
			{StartMs: 40_000, EndMs: 41_000},
		},
	}
	newStage := func() *splitstage.Stage {
		return splitstage.New(newSplitter(st, tools, nil, t.TempDir()), st)
	}

	if _, err := newStage().Run(context.Background(), clip); !errors.Is(err, filler.ErrDeferred) {
		t.Fatalf("checkpoint pass = %v, want deliberate deferral", err)
	}
	out, err := newStage().Run(context.Background(), clip)
	if err != nil || out.Verdict != pipelinestate.VerdictReview {
		t.Fatalf("resume pass = (%+v, %v), want completed proposal awaiting policy", out, err)
	}
	props, err := st.ListSplitProposals(context.Background())
	if err != nil || len(props) != 1 || !props[0].Ready() {
		t.Fatalf("completed proposals = %+v, %v", props, err)
	}
	for i, seg := range props[0].Segments {
		if seg.BoundaryConfidence != 90 || seg.StartEvidence == "" || seg.EndEvidence == "" {
			t.Errorf("segment %d boundary = %d (%q / %q), want persisted corroborated evidence at 90",
				i, seg.BoundaryConfidence, seg.StartEvidence, seg.EndEvidence)
		}
	}
}

func TestSplitStage_UntitledChapterEvidenceSurvivesDetectionCheckpoint(t *testing.T) {
	st := newSplitMemStore()
	st.roundTripProposals = true
	hash := seedCompilation(st, "comps/untitled-chapter.mp4", 60_000)
	clip := st.clips[hash]
	clip.IsComposite = true
	st.clips[hash] = clip
	tools := &fakeTools{chapters: []tools.Chapter{{StartMs: 0, EndMs: 60_000}}}
	newStage := func() *splitstage.Stage {
		return splitstage.New(newSplitter(st, tools, nil, t.TempDir()), st)
	}

	if _, err := newStage().Run(context.Background(), clip); !errors.Is(err, filler.ErrDeferred) {
		t.Fatalf("checkpoint pass = %v, want deliberate deferral", err)
	}
	if _, err := newStage().Run(context.Background(), clip); err != nil {
		t.Fatalf("resume pass: %v", err)
	}
	props, _ := st.ListSplitProposals(context.Background())
	if len(props) != 1 || len(props[0].Segments) != 1 {
		t.Fatalf("completed proposals = %+v", props)
	}
	seg := props[0].Segments[0]
	if seg.BoundaryConfidence != 100 || seg.StartEvidence != "chapter" || seg.EndEvidence != "chapter" {
		t.Errorf("chapter boundary = %d (%q / %q), want durable chapter evidence at 100",
			seg.BoundaryConfidence, seg.StartEvidence, seg.EndEvidence)
	}
}

// Chapters split for free: no black/silence pass runs, and titles become names.
func TestPropose_ChaptersShortCircuitDetection(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/1987.mp4", 61_000)
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 30000, Title: "Burger Barn"},
		{StartMs: 30000, EndMs: 61000, Title: "Brickle"},
	}}
	llmMock := testkit.NewLLM(t) // chapters name the segments: any model call errors
	drop := t.TempDir()
	sp := newSplitter(st, tools, llmMock, drop)

	p, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if tools.blackSilenceCall != 0 {
		t.Error("chapters present, but the coarse detector still ran")
	}
	// ⚠ Names come from the CHAPTERS, not from a model. The `Category` assertion that stood here
	// was checking `classify`, which V51g removed from `Propose` — 51 LLM turns inside a 120s pass,
	// on segments whose only input was a generated name. Tagging happens on each spawned segment's
	// own `tag` rung now, and the grounding rule it must obey is tested at `Classify` itself
	// (`TestClassify_UngroundedEraBecomesSuggestion`, `TestClassify_EraGroundedBySourceText`).
	if len(p.Segments) != 2 || p.Segments[0].Name != "Burger Barn" || p.Segments[1].Name != "Brickle" {
		t.Errorf("proposal = %+v", p.Segments)
	}
	// Persisted — review happens later, possibly after a restart.
	if _, err := st.GetSplitProposal(context.Background(), p.ID); err != nil {
		t.Errorf("proposal not persisted: %v", err)
	}
	// The catalog is UNTOUCHED: propose never writes clips.
	if len(st.clips) != 1 {
		t.Errorf("propose wrote to the catalog: %+v", st.clips)
	}
}

func TestPropose_PreparesRepresentativeArtworkForEachExactSpan(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/with-artwork.mp4", 61_000)
	tools := &fakeTools{
		chapters: []tools.Chapter{
			{StartMs: 0, EndMs: 30_000, Title: "First"},
			{StartMs: 30_000, EndMs: 61_000, Title: "Second"},
		},
		keyframes: map[string][][]byte{"with-artwork.mp4": {[]byte("representative-jpeg")}},
	}
	capture := &splitArtworkCapture{}
	splitter := newSplitter(st, tools, nil, t.TempDir()).WithSplitArtwork(capture)

	proposal, err := splitter.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if !proposal.ArtworkPrepared || len(proposal.Segments) != 2 {
		t.Fatalf("proposal artwork = prepared %v, segments %+v", proposal.ArtworkPrepared, proposal.Segments)
	}
	wantSpans := [][2]int64{{0, 30_000}, {30_000, 61_000}}
	if !reflect.DeepEqual(tools.keyframeSpans, wantSpans) {
		t.Fatalf("representative frame spans = %v, want %v", tools.keyframeSpans, wantSpans)
	}
	if len(capture.segments) != 2 || capture.proposalIDs[0] != proposal.ID || capture.proposalIDs[1] != proposal.ID {
		t.Fatalf("artwork sink calls = ids %v segments %+v", capture.proposalIDs, capture.segments)
	}
	for i, segment := range proposal.Segments {
		if !segment.ArtworkChecked || segment.ArtworkImageHash == "" {
			t.Errorf("segment %d artwork = checked %v hash %q", i, segment.ArtworkChecked, segment.ArtworkImageHash)
		}
	}
	persisted, err := st.GetSplitProposal(context.Background(), proposal.ID)
	if err != nil || !reflect.DeepEqual(persisted.Segments, proposal.Segments) || !persisted.ArtworkPrepared {
		t.Fatalf("persisted artwork proposal = (%+v, %v)", persisted, err)
	}
}
