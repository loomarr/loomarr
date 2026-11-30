package records

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/enrichment"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/research"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// An uncited era guess is a Context observation (#2323): shown only when nothing cited exists,
// never counted as research, never outranking a cited country, and skipped for a clip whose era
// is already verified.
func testFillerEraObservation(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_500, 0).UTC()
	guess := sampleClip("guess-clip", "Twirlpop Classic Commercial", clips.Commercial, 0, "", "")
	guess.Source = "archive:classic_tv_commercials"
	guess.UpdatedAt = at
	known := sampleClip("known-clip", "Known Commercial", clips.Commercial, 1992, "", "")
	known.UpdatedAt = at
	for _, c := range []Clip{guess, known} {
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.RecordFillerEraObservation(ctx, guess.Hash, 1985, research.ObservedByVision, at.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	observed, err := s.LatestFillerResearchReport(ctx, guess.Hash)
	if err != nil || !observed.IsObservation() || observed.Suggestion.Year != 1985 ||
		observed.Suggestion.Explanation == "" || len(observed.Cited()) != 0 {
		t.Fatalf("observation = %+v, err %v", observed, err)
	}
	if err := s.RecordFillerEraObservation(ctx, known.Hash, 1985, research.ObservedBySplit, at); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LatestFillerResearchReport(ctx, known.Hash); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a guess was kept beside a verified era: %+v, err %v", got, err)
	}

	// An observation is not research: the clip is still a research candidate.
	candidates, err := s.ListFillerResearchCandidates(ctx, "context-model:fixture", "prompt:model",
		"mediawiki", research.MediaWikiAdapterVersion, 3)
	if err != nil || len(candidates) != 1 || candidates[0].ClipHash != guess.Hash {
		t.Fatalf("candidates beside an observation = %+v, err %v", candidates, err)
	}
	cited := research.Report{ClipHash: guess.Hash, InputRevision: candidates[0].InputRevision,
		Producer: "context-model:fixture", ProducerVersion: "prompt:model", CompletedAt: at.Add(time.Second),
		Suggestion: research.Suggestion{CountryCode: "US", Country: "United States",
			Confidence: 70, Explanation: "Aired in the US.", CitationIDs: []int{1}},
		Packet: research.Packet{Query: guess.Name, Adapter: "mediawiki",
			AdapterVersion: research.MediaWikiAdapterVersion, RetrievedAt: at,
			Citations: []research.Citation{{ID: 1, Title: "Twirlpop",
				URL: "https://en.wikipedia.org/wiki/Twirlpop", Extract: "It aired on US television."}}}}
	if err := s.SaveFillerResearchReport(ctx, cited); err != nil {
		t.Fatal(err)
	}
	// Cited research outranks the NEWER uncited guess.
	if got, err := s.LatestFillerResearchReport(ctx, guess.Hash); err != nil || got.IsObservation() ||
		got.Suggestion.CountryCode != "US" {
		t.Fatalf("latest beside cited research = %+v, err %v", got, err)
	}
	// Nor may the newer guess hide the cited country from catch-up promotion.
	setClipGeography(t, s, guess.Hash, clipstore.ClipGeography{Scope: string(pod.GeographicUnknown)}, "", at.Add(6*time.Second))
	if promoted, err := s.PromoteStoredFillerResearchCountries(ctx, 3); err != nil || promoted != 1 {
		t.Fatalf("promotion beside a newer observation = %d, %v, want 1", promoted, err)
	}
}

func testFillerContextResearch(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_500, 0).UTC()
	clip := sampleClip("context-clip", "Twirlpop Classic Commercial", clips.Commercial, 0, "", "")
	clip.Source = "archive:classic_tv_commercials"
	clip.UpdatedAt = at
	if err := s.UpsertClip(ctx, clip); err != nil {
		t.Fatal(err)
	}
	candidates, err := s.ListFillerResearchCandidates(ctx, "context-model:fixture", "prompt:model",
		"mediawiki", research.MediaWikiAdapterVersion, 3)
	if err != nil || len(candidates) != 1 || candidates[0].ClipHash != clip.Hash || candidates[0].InputRevision < 1 {
		t.Fatalf("candidates = %+v, err %v", candidates, err)
	}
	report := research.Report{ClipHash: clip.Hash, InputRevision: candidates[0].InputRevision,
		Producer: "context-model:fixture", ProducerVersion: "prompt:model", CompletedAt: at.Add(time.Second),
		Suggestion: research.Suggestion{Decade: 1970, CountryCode: "US", Country: "United States",
			Confidence: 70, Explanation: "Likely campaign context; the exact cut is not proven.", CitationIDs: []int{1}},
		Packet: research.Packet{Query: clip.Name, Adapter: "mediawiki",
			AdapterVersion: research.MediaWikiAdapterVersion, RetrievedAt: at,
			Citations: []research.Citation{{ID: 1, Title: "Twirlpop",
				URL:     "https://en.wikipedia.org/wiki/Twirlpop",
				Extract: "The animated commercial debuted on US television in 1970."}}}}
	if err := s.SaveFillerResearchReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	projected, err := s.GetClip(ctx, clip.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if projected.GeographicScope != pod.GeographicNational || projected.Country != "US" ||
		projected.Station != "" || !strings.HasPrefix(projected.GeoEvidence, "context.report:mediawiki:citations:") {
		t.Fatalf("cited country projection = %+v", projected.Clip)
	}
	states, err := s.ListFillerEnrichment(ctx, clip.Hash)
	if err != nil {
		t.Fatal(err)
	}
	var geography enrichment.State
	for _, state := range states {
		if state.Axis == enrichment.AxisGeography {
			geography = state
		}
	}
	if geography.Value.Geography.Country != "US" || geography.Evidence.Kind != enrichment.EvidenceInference ||
		geography.Evidence.Confidence != 70 {
		t.Fatalf("cited geography state = %+v", geography)
	}
	got, err := s.LatestFillerResearchReport(ctx, clip.Hash)
	if err != nil || !reflect.DeepEqual(got, report) {
		t.Fatalf("latest report = %+v, err %v, want %+v", got, err, report)
	}
	candidates, err = s.ListFillerResearchCandidates(ctx, report.Producer, report.ProducerVersion,
		report.Packet.Adapter, report.Packet.AdapterVersion, 3)
	if err != nil || len(candidates) != 0 {
		t.Fatalf("same identity candidates after save = %+v, err %v", candidates, err)
	}
	// Simulate a pre-projection database: the cited report and accepted state exist, but the clip
	// projection is absent. The bounded catch-up must repair it without another retrieval.
	setClipGeography(t, s, clip.Hash, clipstore.ClipGeography{Scope: string(pod.GeographicUnknown)}, "", at.Add(2*time.Second))
	promoted, err := s.PromoteStoredFillerResearchCountries(ctx, 3)
	if err != nil || promoted != 1 {
		t.Fatalf("PromoteStoredFillerResearchCountries() = %d, %v", promoted, err)
	}
	projected, err = s.GetClip(ctx, clip.Hash)
	if err != nil || projected.Country != "US" || projected.GeographicScope != pod.GeographicNational {
		t.Fatalf("caught-up country = %+v, err %v", projected.Clip, err)
	}
	// A newer report that abstains supersedes an older confident suggestion for catch-up. Do not
	// resurrect stale context just because it is the newest report that happens to qualify.
	setClipGeography(t, s, clip.Hash, clipstore.ClipGeography{Scope: string(pod.GeographicUnknown)}, "", at.Add(3*time.Second))
	abstained := report
	abstained.ProducerVersion = "prompt:newer"
	abstained.CompletedAt = at.Add(4 * time.Second)
	abstained.Suggestion = research.Suggestion{Confidence: 10, Explanation: "The cited page does not identify a country."}
	if err := s.SaveFillerResearchReport(ctx, abstained); err != nil {
		t.Fatal(err)
	}
	if promoted, err := s.PromoteStoredFillerResearchCountries(ctx, 3); err != nil || promoted != 0 {
		t.Fatalf("promotion after newer abstention = %d, %v, want 0", promoted, err)
	}
	// A station's own material, named and resolved, is local to that station (#2063).
	local := report
	local.ProducerVersion = "prompt:local"
	local.CompletedAt = at.Add(4500 * time.Millisecond)
	local.Suggestion.Scope, local.Suggestion.CallSign, local.Suggestion.Station = "local", "WQXT", "fcc:7"
	if err := s.SaveFillerResearchReport(ctx, local); err != nil {
		t.Fatal(err)
	}
	projected, err = s.GetClip(ctx, clip.Hash)
	if err != nil || projected.GeographicScope != pod.GeographicLocal || projected.Country != "US" ||
		projected.Station != "fcc:7" {
		t.Fatalf("local research projection = %+v, err %v", projected.Clip, err)
	}
	// An explicit operator clear is terminal even when an older report was confident.
	if _, _, err := s.ApplyFillerEnrichment(ctx, enrichment.State{
		ClipHash: clip.Hash, Axis: enrichment.AxisGeography, Status: enrichment.StatusComplete,
		Evidence: enrichment.Evidence{Kind: enrichment.EvidenceOperator,
			Reference: "operator.clip_edit", Confidence: 100, Producer: "operator",
			ProducerVersion: "1", ObservedAt: at.Add(5 * time.Second)},
	}, at.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if promoted, err := s.PromoteStoredFillerResearchCountries(ctx, 3); err != nil || promoted != 0 {
		t.Fatalf("promotion after operator clear = %d, %v, want 0", promoted, err)
	}
	candidates, err = s.ListFillerResearchCandidates(ctx, report.Producer, "prompt:new-model",
		report.Packet.Adapter, report.Packet.AdapterVersion, 3)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("changed model candidates = %+v, err %v", candidates, err)
	}
	if err := s.SetClipTranscript(ctx, clip.Path, "How many licks?", at.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveFillerResearchReport(ctx, report); !errors.Is(err, ErrFillerResearchStale) {
		t.Fatalf("save stale report error = %v, want ErrFillerResearchStale", err)
	}
	candidates, err = s.ListFillerResearchCandidates(ctx, report.Producer, report.ProducerVersion,
		report.Packet.Adapter, report.Packet.AdapterVersion, 3)
	if err != nil || len(candidates) != 1 || candidates[0].InputRevision == report.InputRevision {
		t.Fatalf("changed-input candidates = %+v, err %v", candidates, err)
	}
	verified := clip
	verified.Hash = "known-context"
	verified.Path = clipPathFor(verified.Hash)
	verified.Era = 1999
	verified.Country = "GB"
	if err := s.UpsertClip(ctx, verified); err != nil {
		t.Fatal(err)
	}
	candidates, err = s.ListFillerResearchCandidates(ctx, report.Producer, report.ProducerVersion,
		report.Packet.Adapter, report.Packet.AdapterVersion, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range candidates {
		if candidate.ClipHash == verified.Hash {
			t.Fatalf("fully verified clip was selected: %+v", candidate)
		}
	}
}

func testFillerResearchWebUsage(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	month := "2026-09"
	at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	usage, err := s.FillerResearchWebUsage(ctx, month)
	if err != nil || usage.Month != month || usage.RequestCount != 0 {
		t.Fatalf("empty usage = %+v, err %v", usage, err)
	}
	usage, err = s.ReserveFillerResearchWebRequest(ctx, month, research.WebProviderBrave, 2, research.WebAttempt{})
	if err != nil || usage.RequestCount != 1 || usage.LastProvider != research.WebProviderBrave {
		t.Fatalf("first reservation = %+v, err %v", usage, err)
	}
	if err := s.CompleteFillerResearchWebRequest(ctx, month, true, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveFillerResearchWebRequest(ctx, month, research.WebProviderSearXNG, 2, research.WebAttempt{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveFillerResearchWebRequest(ctx, month, research.WebProviderBrave, 2, research.WebAttempt{}); !errors.Is(err, research.ErrWebSearchLimit) {
		t.Fatalf("third reservation error = %v, want limit", err)
	}
	usage, err = s.FillerResearchWebUsage(ctx, month)
	if err != nil || usage.RequestCount != 2 || usage.LastSuccessAt != at || usage.LastProvider != research.WebProviderSearXNG {
		t.Fatalf("bounded usage = %+v, err %v", usage, err)
	}
	next, err := s.FillerResearchWebUsage(ctx, "2026-10")
	if err != nil || next.RequestCount != 0 || next.Month != "2026-10" {
		t.Fatalf("next month usage = %+v, err %v", next, err)
	}
	clip := sampleClip("web-attempt", "Web attempt", clips.Commercial, 0, "", "")
	if err := s.UpsertClip(ctx, clip); err != nil {
		t.Fatal(err)
	}
	attempt := research.WebAttempt{ClipHash: clip.Hash, InputRevision: 2,
		AdapterVersion: "web-v1:brave", ReservedAt: at}
	if _, err := s.ReserveFillerResearchWebRequest(ctx, "2026-10", research.WebProviderBrave, 2, attempt); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveFillerResearchWebRequest(ctx, "2026-10", research.WebProviderBrave, 2, attempt); !errors.Is(err, research.ErrWebSearchAttempted) {
		t.Fatalf("duplicate attempt error = %v, want already attempted", err)
	}
	next, err = s.FillerResearchWebUsage(ctx, "2026-10")
	if err != nil || next.RequestCount != 1 {
		t.Fatalf("deduplicated usage = %+v, err %v", next, err)
	}
}
