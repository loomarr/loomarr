package splitjob_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/language"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/filler/splitstage"
	"github.com/loomarr/loomarr/internal/media/tools"
)

func TestPropose_ExcludesConfidentLanguageMismatchBeforeReview(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/mixed-language.mp4", 60_000)
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 20_000, Title: "English advert"},
		{StartMs: 20_000, EndMs: 40_000, Title: "Spanish advert"},
		{StartMs: 40_000, EndMs: 60_000, Title: "Wordless advert"},
	}}
	detector := &spanLanguageDetector{answers: map[[2]int64]string{
		{0, 20_000}:      "en",
		{20_000, 40_000}: "es",
		{40_000, 60_000}: language.None,
	}}
	sp := newSplitter(st, tools, nil, t.TempDir()).WithSegmentLanguage(splitjob.SegmentLanguagePolicy{
		Detector: detector,
		Want:     func(context.Context) (string, error) { return "en", nil },
		Budget:   func() int { return 10 },
	})

	proposal, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if proposal.LanguagePreference != "en" {
		t.Fatalf("proposal language preference = %q, want en", proposal.LanguagePreference)
	}
	if len(proposal.LanguageExclusions) != 1 {
		t.Fatalf("language exclusions = %+v, want one exact receipt", proposal.LanguageExclusions)
	}
	excluded := proposal.LanguageExclusions[0]
	if excluded.StartMs != 20_000 || excluded.EndMs != 40_000 || excluded.Name != "Spanish advert" || excluded.DetectedLanguage != "es" || excluded.ExpectedLanguage != "en" || excluded.Reason != splitjob.SplitExclusionLanguageMismatch {
		t.Fatalf("language exclusion = %+v, want the omitted interval and reason", excluded)
	}
	if len(proposal.Segments) != 2 {
		t.Fatalf("review segments = %+v, want English and wordless only", proposal.Segments)
	}
	if proposal.Segments[0].Name != "English advert" || proposal.Segments[0].Language != "en" || !proposal.Segments[0].LanguageChecked {
		t.Errorf("English segment = %+v", proposal.Segments[0])
	}
	if proposal.Segments[1].Name != "Wordless advert" || proposal.Segments[1].Language != language.None || !proposal.Segments[1].LanguageChecked {
		t.Errorf("wordless segment = %+v", proposal.Segments[1])
	}
	wantSpans := [][2]int64{{0, 20_000}, {20_000, 40_000}, {40_000, 60_000}}
	if !reflect.DeepEqual(detector.spans, wantSpans) {
		t.Errorf("language spans = %v, want %v", detector.spans, wantSpans)
	}

	persisted, err := st.GetSplitProposal(context.Background(), proposal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(persisted.Segments, proposal.Segments) || persisted.LanguagePreference != "en" || !reflect.DeepEqual(persisted.LanguageExclusions, proposal.LanguageExclusions) {
		t.Fatalf("persisted proposal lost the pre-review language decision: %+v", persisted)
	}
}

// #2030 decision 13: a compilation keeps every segment in a language some channel airs, and the
// proposal records the whole set it was checked against.
func TestPropose_KeepsEveryLanguageAChannelAirs(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/three-languages.mp4", 60_000)
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 20_000, Title: "English advert"},
		{StartMs: 20_000, EndMs: 40_000, Title: "Spanish advert"},
		{StartMs: 40_000, EndMs: 60_000, Title: "French advert"},
	}}
	detector := &spanLanguageDetector{answers: map[[2]int64]string{
		{0, 20_000}: "en", {20_000, 40_000}: "es", {40_000, 60_000}: "fr",
	}}
	sp := newSplitter(st, tools, nil, t.TempDir()).WithSegmentLanguage(splitjob.SegmentLanguagePolicy{
		Detector: detector,
		Want:     func(context.Context) (string, error) { return "spa, EN", nil },
		Budget:   func() int { return 10 },
	})

	proposal, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if proposal.LanguagePreference != "en,es" {
		t.Errorf("language preference = %q, want the normalized set en,es", proposal.LanguagePreference)
	}
	if len(proposal.Segments) != 2 || len(proposal.LanguageExclusions) != 1 ||
		proposal.LanguageExclusions[0].DetectedLanguage != "fr" {
		t.Fatalf("segments %+v exclusions %+v, want English and Spanish kept and French excluded",
			proposal.Segments, proposal.LanguageExclusions)
	}
}

// ⚠ The wanted set is read from the channels; a failed read must not be taken as "no language", or
// the proposal would skip the check and present every segment as reviewable under no policy.
func TestPropose_AFailedChannelReadFailsThePass(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/unread.mp4", 40_000)
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 20_000, Title: "One"}, {StartMs: 20_000, EndMs: 40_000, Title: "Two"},
	}}
	sp := newSplitter(st, tools, nil, t.TempDir()).WithSegmentLanguage(splitjob.SegmentLanguagePolicy{
		Detector: &spanLanguageDetector{answers: map[[2]int64]string{}},
		Want:     func(context.Context) (string, error) { return "", errors.New("db down") },
		Budget:   func() int { return 10 },
	})
	if proposal, err := sp.Propose(context.Background(), hash); err == nil {
		t.Fatalf("proposal %+v made without the wanted languages; want the read failure surfaced", proposal)
	}
}

func TestPropose_KeepsUnknownAndFailedLanguageChecksReviewable(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/uncertain-language.mp4", 40_000)
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 20_000, Title: "Unknown advert"},
		{StartMs: 20_000, EndMs: 40_000, Title: "Temporarily unavailable advert"},
	}}
	detector := &spanLanguageDetector{
		answers: map[[2]int64]string{{0, 20_000}: ""},
		errors:  map[[2]int64]error{{20_000, 40_000}: errors.New("detector timed out")},
	}
	sp := newSplitter(st, tools, nil, t.TempDir()).WithSegmentLanguage(splitjob.SegmentLanguagePolicy{
		Detector: detector,
		Want:     func(context.Context) (string, error) { return "en", nil },
		Budget:   func() int { return 10 },
	})

	proposal, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(proposal.LanguageExclusions) != 0 || len(proposal.Segments) != 2 {
		t.Fatalf("uncertain checks removed reviewable clips: %+v", proposal)
	}
	if !proposal.Segments[0].LanguageChecked || proposal.Segments[0].Language != "" {
		t.Errorf("unknown language was not recorded honestly: %+v", proposal.Segments[0])
	}
	if proposal.Segments[0].LanguageReason != splitjob.SplitLanguageInconclusive {
		t.Errorf("unknown language reason = %q, want inconclusive", proposal.Segments[0].LanguageReason)
	}
	if !proposal.Segments[1].LanguageChecked || proposal.Segments[1].LanguageNote != "Language could not be checked" {
		t.Errorf("failed check was not retained for review: %+v", proposal.Segments[1])
	}
	if proposal.Segments[1].LanguageReason != splitjob.SplitLanguageFailed {
		t.Errorf("failed language reason = %q, want failed", proposal.Segments[1].LanguageReason)
	}
}

func TestPropose_UnavailableLanguageBackendLeavesCandidatesReviewable(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/unavailable-language.mp4", 40_000)
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 20_000, Title: "First advert"},
		{StartMs: 20_000, EndMs: 40_000, Title: "Second advert"},
	}}
	detector := &spanLanguageDetector{unavailable: "the language model is not installed"}
	sp := newSplitter(st, tools, nil, t.TempDir()).WithSegmentLanguage(splitjob.SegmentLanguagePolicy{
		Detector: detector,
		Want:     func(context.Context) (string, error) { return "en", nil },
		Budget:   func() int { return 10 },
	})

	proposal, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(proposal.LanguageExclusions) != 0 || len(proposal.Segments) != 2 {
		t.Fatalf("unavailable backend removed reviewable clips: %+v", proposal)
	}
	if len(detector.spans) != 0 {
		t.Fatalf("unavailable detector was still called for %v", detector.spans)
	}
	for _, segment := range proposal.Segments {
		if !segment.LanguageChecked || segment.Language != "" || segment.LanguageNote != detector.unavailable {
			t.Errorf("unavailable outcome was not explained on %+v", segment)
		}
		if segment.LanguageReason != splitjob.SplitLanguageUnavailable {
			t.Errorf("unavailable language reason = %q, want unavailable", segment.LanguageReason)
		}
	}
}

func TestSplitStage_ResumesBoundedLanguageChecksBeforeReview(t *testing.T) {
	st := newSplitMemStore()
	st.roundTripProposals = true
	hash := seedCompilation(st, "comps/resumable-language.mp4", 60_000)
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 20_000, Title: "English advert"},
		{StartMs: 20_000, EndMs: 40_000, Title: "Spanish advert"},
		{StartMs: 40_000, EndMs: 60_000, Title: "Wordless advert"},
	}}
	detector := &spanLanguageDetector{answers: map[[2]int64]string{
		{0, 20_000}:      "en",
		{20_000, 40_000}: "es",
		{40_000, 60_000}: language.None,
	}}
	splitter := newSplitter(st, tools, nil, t.TempDir()).WithSegmentLanguage(splitjob.SegmentLanguagePolicy{
		Detector: detector,
		Want:     func(context.Context) (string, error) { return "en", nil },
		Budget:   func() int { return 1 },
	})
	stage := splitstage.New(splitter, st)

	deferred := 0
	for attempt := 0; attempt < 10; attempt++ {
		result, err := stage.Run(context.Background(), st.clips[hash])
		if errors.Is(err, filler.ErrDeferred) {
			deferred++
			proposals, listErr := st.ListSplitProposals(context.Background())
			if listErr != nil || len(proposals) != 1 {
				t.Fatalf("pending proposal after pass %d = %+v, %v", attempt+1, proposals, listErr)
			}
			if proposals[0].Ready() {
				t.Fatalf("proposal became reviewable after pass %d with language work still pending: %+v", attempt+1, proposals[0])
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if result.Verdict != pipelinestate.VerdictReview {
			t.Fatalf("final result = %+v, want review", result)
		}
		proposals, listErr := st.ListSplitProposals(context.Background())
		if listErr != nil || len(proposals) != 1 {
			t.Fatalf("final proposal = %+v, %v", proposals, listErr)
		}
		proposal := proposals[0]
		if !proposal.Ready() || len(proposal.LanguageExclusions) != 1 || len(proposal.Segments) != 2 {
			t.Fatalf("final proposal = %+v", proposal)
		}
		for _, segment := range proposal.Segments {
			if !segment.LanguageChecked {
				t.Fatalf("unchecked segment reached review: %+v", segment)
			}
		}
		if deferred < 4 {
			t.Fatalf("only %d passes deferred; one-item budget did not bound three language checks", deferred)
		}
		return
	}
	t.Fatal("split proposal never became reviewable")
}

func TestSplitStage_ResolvesAnEntirelyMismatchedCompilationWithoutAskingForReview(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/polish-only.mp4", 40_000)
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 20_000, Title: "First Polish advert"},
		{StartMs: 20_000, EndMs: 40_000, Title: "Second Polish advert"},
	}}
	detector := &spanLanguageDetector{answers: map[[2]int64]string{
		{0, 20_000}:      "pl",
		{20_000, 40_000}: "pl",
	}}
	splitter := newSplitter(st, tools, nil, t.TempDir()).WithSegmentLanguage(splitjob.SegmentLanguagePolicy{
		Detector: detector,
		Want:     func(context.Context) (string, error) { return "en", nil },
		Budget:   func() int { return 10 },
	})
	stage := splitstage.New(splitter, st)
	proposal, err := splitter.Propose(context.Background(), hash)
	if err != nil || len(proposal.Segments) != 0 || len(proposal.LanguageExclusions) != 2 {
		t.Fatalf("language-only proposal = %+v, %v", proposal, err)
	}

	result, err := stage.Run(context.Background(), st.clips[hash])
	if err != nil {
		t.Fatal(err)
	}
	if result.Verdict != pipelinestate.VerdictContinue || result.Note != "left out 2 clips spoken in another language" {
		t.Fatalf("result = %+v, want a quiet language resolution", result)
	}
	proposals, err := st.ListSplitProposals(context.Background())
	if err != nil || len(proposals) != 0 {
		t.Fatalf("empty review proposal survived: %+v, %v", proposals, err)
	}
	parent, found, err := st.GetClip(context.Background(), hash)
	if err != nil || !found || !parent.IsComposite || parent.Held {
		t.Fatalf("resolved parent = %+v, found=%v err=%v", parent, found, err)
	}
}
