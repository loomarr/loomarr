package splitjob_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/filler/splitstage"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/testkit"
)

// Coarse split: black/silence boundaries cut, slivers dropped, parts named.
func TestPropose_CoarseSplit(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/1987.mp4", 90_000)
	tools := &fakeTools{
		blacks:   []tools.Interval{{StartMs: 900, EndMs: 1100}, {StartMs: 29800, EndMs: 30200}},
		silences: []tools.Interval{{StartMs: 59900, EndMs: 60100}},
	}
	llmMock := testkit.NewLLM(t) // a coarse split names from the parent: any model call errors
	sp := newSplitter(st, tools, llmMock, t.TempDir())

	p, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	// The 1s head sliver is dropped; three boundaries → three kept segments.
	if len(p.Segments) != 3 {
		t.Fatalf("segments = %+v, want 3", p.Segments)
	}
	// ⚠ Name only. The `Era != 1987` half asserted `classify`, which no longer runs here (V51g) —
	// the era is settled on the segment's own `tag` rung, after `transcribe`, where there is
	// actually text to ground it in. Here the name is derived from the parent, and that IS
	// `Propose`'s job.
	if p.Segments[0].Name == "" {
		t.Errorf("segment naming wrong: %+v", p.Segments[0])
	}
	// ⚠ And the proposal must carry NO tags at all — a half-classified segment would be worse
	// than an untagged one, because the review screen would present a guess as a finding.
	if p.Segments[0].Era != 0 || p.Segments[0].SuggestedEra != 0 || len(p.Segments[0].Tags) != 0 {
		t.Errorf("Propose classified a segment; that belongs to the tag rung: %+v", p.Segments[0])
	}
	if p.Segments[0].StartMs != 1000 || p.Segments[2].EndMs != 90_000 {
		t.Errorf("cut positions wrong: %+v", p.Segments)
	}
	if p.Structure == nil || p.Structure.Kind != split.KindAmbiguous || p.Structure.Source != p.Source || p.Structure.Plan[0].StartMs != 0 || p.Structure.Plan[len(p.Structure.Plan)-1].EndMs != p.Source.DurationMs {
		t.Fatalf("proposal did not retain an exact-source complete shadow assessment: %+v", p.Structure)
	}
}

// ⚠ The rescue's reason to exist: a 149s block with NO A/V boundaries, holding
// three adverts that only the transcript can see (plan §6.4's measured case).
func TestPropose_RescueSplitsWhatDetectorsCouldNot(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/late-night.mp4", 149_000)
	tools := &fakeTools{ // no chapters, no black, no silence — the measured shape
		transcripts: map[string][]tools.TranscriptSegment{
			"0:149000": {
				{StartMs: 0, EndMs: 27000, Text: "The Dustwick sweeper picks up dust"},
				{StartMs: 27400, EndMs: 54000, Text: "Drip Orbs water your plants since 1987"},
				{StartMs: 54000, EndMs: 149000, Text: "Call now for the amazing knife set"},
			},
		},
	}
	llmMock := testkit.NewLLM(t,
		// The rescue is the only model call: three adverts, cut at 27.4s exactly (the measured cut).
		testkit.FinalResponse(`{"adverts":[
			{"start":"00:00","end":"00:27","product":"Dustwick"},
			{"start":"00:27","end":"00:54","product":"Drip Orbs"},
			{"start":"00:54","end":"02:29","product":"amazing knife set"}]}`),
	)
	sp := newSplitter(st, tools, llmMock, t.TempDir())

	p, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Segments) != 3 {
		t.Fatalf("rescue produced %+v, want 3 segments", p.Segments)
	}
	if p.Structure == nil || len(p.Structure.Boundaries) != 2 || p.Structure.Boundaries[0].Status != split.BoundaryUnresolved || p.Structure.Kind != split.KindAmbiguous {
		t.Fatalf("transcript rescue was treated as certifying structure: %+v", p.Structure)
	}
	if p.Segments[1].Name != "Drip Orbs" || p.Segments[1].StartMs != 27_000 {
		t.Errorf("rescued boundary wrong: %+v", p.Segments[1])
	}
	// ⚠ The era-grounding assertions that stood here MOVED, they were not dropped (§8 is not
	// negotiable). They exercised `Classify` through `Propose`'s `classify` call, which V51g
	// removed; the rule itself is unchanged and is tested at its own seam —
	// `TestClassify_EraGroundedBySourceText` (a year present in the text becomes `Era`) and
	// `TestClassify_UngroundedEraBecomesSuggestion` (an invented one becomes `SuggestedEra`,
	// never a tag). Every spawned segment reaches that code on its own `tag` rung.
	//
	// What `Propose` owes is the CUT, and that is what is asserted above: three segments, the
	// rescued boundary at the right millisecond, named from the parent. Tags are the tag rung's.
	for i, seg := range p.Segments {
		if seg.Era != 0 || seg.SuggestedEra != 0 || len(seg.Tags) != 0 {
			t.Errorf("segment %d arrived classified; Propose cuts, it does not describe: %+v", i, seg)
		}
	}
}

// ⚠ The load-bearing single-advert case: a 121s infomercial for ONE product
// must come back as ONE segment — never manufactured into clips (§6.4).
func TestPropose_SingleLongAdvertIsNotManufactured(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/infomercial.mp4", 121_000)
	tools := &fakeTools{
		transcripts: map[string][]tools.TranscriptSegment{
			"0:121000": {{StartMs: 0, EndMs: 121000, Text: "The amazing knife slices, dices, and juliennes"}},
		},
	}
	llmMock := testkit.NewLLM(t,
		testkit.FinalResponse(`{"adverts":[{"start":"00:00","end":"02:01","product":"amazing knife"}]}`),
	)
	sp := newSplitter(st, tools, llmMock, t.TempDir())

	p, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Segments) != 1 {
		t.Fatalf("single advert manufactured into %d clips: %+v", len(p.Segments), p.Segments)
	}
	if p.Segments[0].Unsplittable {
		t.Error("a successfully-rescued single advert is not 'unsplittable'")
	}
}

// No whisper (or a whisper failure) ⇒ Unsplittable, NEVER a guessed cut (§15).
func TestPropose_WhisperFailureMarksUnsplittable(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/late-night.mp4", 149_000)
	tools := &fakeTools{transcribeErr: fmt.Errorf("whisper not configured")}
	sp := newSplitter(st, tools, testkit.NewLLM(t), t.TempDir())

	p, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Segments) != 1 || !p.Segments[0].Unsplittable {
		t.Fatalf("whisper failure = %+v, want one Unsplittable segment", p.Segments)
	}
}

// No LLM at all: coarse split still works, over-long segments say Unsplittable,
// and nothing is classified — the honest degradation.
func TestPropose_NoLLMDegradesHonestly(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/1987.mp4", 160_000)
	tools := &fakeTools{blacks: []tools.Interval{{StartMs: 29800, EndMs: 30200}}}
	sp := newSplitter(st, tools, nil, t.TempDir())

	p, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Segments) != 2 {
		t.Fatalf("segments = %+v", p.Segments)
	}
	if !p.Segments[1].Unsplittable {
		t.Errorf("the over-long segment must say Unsplittable with no LLM: %+v", p.Segments[1])
	}
	for _, s := range p.Segments {
		if s.Era != 0 || s.Category != "" || s.Audience != "" {
			t.Errorf("classified without a provider: %+v", s)
		}
	}
}

// Without a vision model no cut can be judged one whole spot, so a reel is settled with nothing cut
// and nothing held for a person: no AI, no compilations (#3838 decision 11, #4409).
func TestSplitStage_WithoutVisionCutsNothingAndHoldsNothing(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/1987.mp4", 70_000)
	parent := st.clips[hash]
	parent.Held = true
	st.clips[hash] = parent
	drop := t.TempDir()
	if err := os.MkdirAll(filepath.Join(drop, "comps"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(drop, "comps/1987.mp4"), []byte("compilation"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash = bindCompilationIdentity(t, st, hash, filepath.Join(drop, "comps/1987.mp4"))
	stageParentForSplitReview(st, hash)
	p := splitjob.SplitProposal{
		ID: "sp_existing", ClipHash: hash, CreatedAt: time.Now(),
		Segments: []split.Segment{
			{Index: 0, StartMs: 0, EndMs: 30_000, Name: "already have it", DupOf: "old/ad.mp4"},
			{Index: 1, StartMs: 30_000, EndMs: 34_000, Name: "boundary fragment"},
			{Index: 2, StartMs: 34_000, EndMs: 70_000, Name: "new advert", Category: "toys", Looked: true,
				BoundaryConfidence: 100, StartEvidence: "reel edge", EndEvidence: "reel edge"},
		},
	}
	if err := st.UpsertSplitProposal(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	tools := &fakeTools{}
	stage := splitstage.New(newSplitter(st, tools, nil, drop), st).WithAutoConfirm(
		splitjob.AutoSplitPolicy{
			Enabled:       func() bool { return true },
			MinConfidence: func() int { return 85 },
			MaxDuration:   func() time.Duration { return 2 * time.Minute },
		},
		func() time.Duration { return 10 * time.Second },
	)

	out, err := stage.Run(context.Background(), st.clips[hash])
	if err != nil {
		t.Fatal(err)
	}
	if out.Verdict != pipelinestate.VerdictContinue || len(out.Spawned) != 0 || len(tools.cutCalls) != 0 {
		t.Fatalf("result = %+v, cuts = %v; want the reel settled with nothing cut", out, tools.cutCalls)
	}
	if !strings.Contains(out.Note, "dropped 1 cut") {
		t.Errorf("note = %q, want the dropped cut recorded", out.Note)
	}
	if _, ok := st.proposals[p.ID]; ok {
		t.Error("the proposal was left for a person to review")
	}
	if !st.clips[hash].IsComposite || st.clips[hash].Held {
		t.Errorf("parent = %+v, want a visible, non-airable compilation", st.clips[hash])
	}
}

func TestSplitStage_AllDiscardedFinishesWithoutAnEmptyReview(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/repeats.mp4", 30_000)
	parent := st.clips[hash]
	parent.Held = true
	st.clips[hash] = parent
	p := splitjob.SplitProposal{
		ID: "sp_duplicates", ClipHash: hash, CreatedAt: time.Now(),
		Segments: []split.Segment{{StartMs: 0, EndMs: 30_000, DupOf: "old/ad.mp4"}},
	}
	if err := st.UpsertSplitProposal(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	stage := splitstage.New(newSplitter(st, &fakeTools{}, nil, t.TempDir()), st).
		WithAutoConfirm(splitjob.AutoSplitPolicy{Enabled: func() bool { return true }}, func() time.Duration { return 10 * time.Second })

	out, err := stage.Run(context.Background(), st.clips[hash])
	if err != nil {
		t.Fatal(err)
	}
	if out.Verdict != pipelinestate.VerdictContinue || len(out.Spawned) != 0 {
		t.Fatalf("result = %+v", out)
	}
	if !st.clips[hash].IsComposite {
		t.Error("all-duplicate parent can still air")
	}
	if st.clips[hash].Held {
		t.Error("resolved all-duplicate parent remained held and invisible in the catalog")
	}
	if _, ok := st.proposals[p.ID]; ok {
		t.Error("an empty proposal was left in the review queue")
	}
}

// A cut the look judged part of a spot, or several, is dropped with its reason on the ladder; it
// is never held for a person (#4409).
func TestSplitStage_DropsACutThatIsNotOneWholeSpot(t *testing.T) {
	for _, whole := range []split.WholeCut{split.WholePart, split.WholeSeveral, split.WholeUnsure} {
		t.Run(string(whole), func(t *testing.T) { dropsCutJudged(t, whole) })
	}
}

func dropsCutJudged(t *testing.T, whole split.WholeCut) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/unclassified.mp4", 30_000)
	p := splitjob.SplitProposal{
		ID: "sp_unclassified", ClipHash: hash, CreatedAt: time.Now(),
		Segments: []split.Segment{{
			Index: 0, StartMs: 0, EndMs: 30_000, Name: "a cut", Looked: true,
			Whole: whole, LookedRole: split.RoleCommercial,
			// Clean sound, so the look's answer is the one that drops it.
			Sound:              &split.CutSound{MedianDb: -22, StartDb: -40, EndDb: -40, InsideDb: -6},
			BoundaryConfidence: 90, StartEvidence: "reel edge", EndEvidence: "black + silence",
		}},
	}
	if err := st.UpsertSplitProposal(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	stage := splitstage.New(newSplitter(st, &fakeTools{}, nil, t.TempDir()), st).WithAutoConfirm(
		splitjob.AutoSplitPolicy{
			Enabled:       func() bool { return true },
			MinConfidence: func() int { return 85 },
			MaxDuration:   func() time.Duration { return 2 * time.Minute },
		},
		func() time.Duration { return 10 * time.Second },
	)

	out, err := stage.Run(context.Background(), st.clips[hash])
	if err != nil {
		t.Fatal(err)
	}
	if out.Verdict != pipelinestate.VerdictContinue || len(out.Spawned) != 0 {
		t.Fatalf("result = %+v, want the cut dropped and the reel settled", out)
	}
	if !strings.Contains(out.Note, string(splitjob.RejectNotOneSpot)) {
		t.Errorf("note = %q, want %q", out.Note, splitjob.RejectNotOneSpot)
	}
	if _, ok := st.proposals[p.ID]; ok {
		t.Error("the proposal was left for a person to review")
	}
}
