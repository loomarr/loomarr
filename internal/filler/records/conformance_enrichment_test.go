package records

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/enrichment"
)

func testFillerProgressiveEnrichment(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0).UTC()
	clip := sampleClip("enrichment-clip", "Brambly Sauce Advert", clips.Commercial, 0, "", "")
	clip.UpdatedAt = at
	if err := s.UpsertClip(ctx, clip); err != nil {
		t.Fatal(err)
	}
	evidence := func(kind enrichment.EvidenceKind, confidence int) enrichment.Evidence {
		return enrichment.Evidence{Kind: kind, Reference: "fixture", Confidence: confidence,
			Producer: "conformance", ProducerVersion: "1", ObservedAt: at}
	}
	item := enrichment.State{ClipHash: clip.Hash, Axis: enrichment.AxisEra,
		Status: enrichment.StatusComplete, Value: enrichment.Value{Year: 1999},
		Evidence: evidence(enrichment.EvidenceItem, 90)}
	accepted, changed, err := s.ApplyFillerEnrichment(ctx, item, at)
	if err != nil || !changed || accepted.Value.Year != 1999 {
		t.Fatalf("first apply = %+v, changed %v, err %v", accepted, changed, err)
	}
	if _, changed, err := s.ApplyFillerEnrichment(ctx, item, at.Add(time.Second)); err != nil || changed {
		t.Fatalf("idempotent apply changed = %v, err %v", changed, err)
	}
	weak := item
	weak.Value.Year = 1980
	weak.Evidence = evidence(enrichment.EvidenceInference, 100)
	accepted, changed, err = s.ApplyFillerEnrichment(ctx, weak, at.Add(2*time.Second))
	if err != nil || changed || accepted.Value.Year != 1999 {
		t.Fatalf("weak inference apply = %+v, changed %v, err %v", accepted, changed, err)
	}
	brand := enrichment.State{ClipHash: clip.Hash, Axis: enrichment.AxisBrand,
		Status: enrichment.StatusComplete, Value: enrichment.Value{Text: "Brambly Sauce"},
		Evidence: evidence(enrichment.EvidenceItem, 100)}
	if _, changed, err := s.ApplyFillerEnrichment(ctx, brand, at.Add(3*time.Second)); err != nil || !changed {
		t.Fatalf("brand apply changed = %v, err %v", changed, err)
	}
	candidates, err := s.ListFillerEnrichmentCandidates(ctx, "deterministic-metadata", "1", "seed-v2", 10)
	if err != nil || len(candidates) != 1 || candidates[0].Hash != clip.Hash {
		t.Fatalf("candidates before pass = %+v, err %v", candidates, err)
	}
	pass := enrichment.Pass{ClipHash: clip.Hash, Producer: "deterministic-metadata", ProducerVersion: "1",
		TaxonomyVersion: "seed-v2", CompletedAt: at.Add(4 * time.Second), States: []enrichment.State{item, brand, {
			ClipHash: clip.Hash, Axis: enrichment.AxisProduct, Status: enrichment.StatusComplete,
			Value: enrichment.Value{Tags: []string{"condiments"}}, Evidence: enrichment.Evidence{
				Kind: enrichment.EvidenceTrustedMap, Reference: "trusted.product_mapping:brambly sauce", Confidence: 100,
				Producer: "deterministic-metadata", ProducerVersion: "1", TaxonomyVersion: "seed-v2", ObservedAt: at,
			},
		}}}
	pass.States[0].Evidence.Producer = pass.Producer
	pass.States[0].Evidence.ProducerVersion = pass.ProducerVersion
	pass.States[1].Evidence.Producer = pass.Producer
	pass.States[1].Evidence.ProducerVersion = pass.ProducerVersion
	if changed, err := s.ApplyFillerEnrichmentPass(ctx, pass); err != nil || changed != 1 {
		t.Fatalf("pass changed = %d, err %v; only the new product axis should change", changed, err)
	}
	candidates, err = s.ListFillerEnrichmentCandidates(ctx, pass.Producer, pass.ProducerVersion, pass.TaxonomyVersion, 10)
	if err != nil || len(candidates) != 0 {
		t.Fatalf("candidates after pass = %+v, err %v", candidates, err)
	}
	rescanned, err := s.GetClip(ctx, clip.Hash)
	if err != nil {
		t.Fatal(err)
	}
	rescanned.UpdatedAt = at.Add(5 * time.Second)
	if err := s.UpsertClip(ctx, rescanned); err != nil {
		t.Fatal(err)
	}
	candidates, err = s.ListFillerEnrichmentCandidates(ctx, pass.Producer, pass.ProducerVersion, pass.TaxonomyVersion, 10)
	if err != nil || len(candidates) != 0 {
		t.Fatalf("candidates after a routine catalog rescan = %+v, err %v", candidates, err)
	}
	if err := s.SetClipTranscript(ctx, clip.Path, "Brambly makes everything taste better", at.Add(6*time.Second)); err != nil {
		t.Fatal(err)
	}
	candidates, err = s.ListFillerEnrichmentCandidates(ctx, pass.Producer, pass.ProducerVersion, pass.TaxonomyVersion, 10)
	if err != nil || len(candidates) != 1 || candidates[0].Hash != clip.Hash {
		t.Fatalf("candidates after a new transcript = %+v, err %v", candidates, err)
	}
	pass.CompletedAt = at.Add(7 * time.Second)
	if changed, err := s.ApplyFillerEnrichmentPass(ctx, pass); err != nil || changed != 0 {
		t.Fatalf("refreshed pass changed = %d, err %v", changed, err)
	}
	if err := s.SetClipTranscript(ctx, clip.Path, "Brambly makes everything taste better", at.Add(8*time.Second)); err != nil {
		t.Fatal(err)
	}
	candidates, err = s.ListFillerEnrichmentCandidates(ctx, pass.Producer, pass.ProducerVersion, pass.TaxonomyVersion, 10)
	if err != nil || len(candidates) != 0 {
		t.Fatalf("candidates after the same transcript = %+v, err %v", candidates, err)
	}
	if err := s.ApplyClipVision(ctx, clip.Hash, clip.Path, "", "BRAMBLY SAUCE", 0, nil, at.Add(9*time.Second)); err != nil {
		t.Fatal(err)
	}
	candidates, err = s.ListFillerEnrichmentCandidates(ctx, pass.Producer, pass.ProducerVersion, pass.TaxonomyVersion, 10)
	if err != nil || len(candidates) != 1 || candidates[0].Hash != clip.Hash {
		t.Fatalf("candidates after new frame text = %+v, err %v", candidates, err)
	}
	capabilityCandidates, err := s.ListFillerEnrichmentCapabilityCandidates(ctx,
		pass.Producer, pass.ProducerVersion, pass.TaxonomyVersion, 10)
	if err != nil || len(capabilityCandidates) != 0 {
		t.Fatalf("paid capability was selected again after another input changed = %+v, err %v", capabilityCandidates, err)
	}
	capabilityCandidates, err = s.ListFillerEnrichmentCapabilityCandidates(ctx,
		pass.Producer, "2", pass.TaxonomyVersion, 10)
	if err != nil || len(capabilityCandidates) != 1 || capabilityCandidates[0].Hash != clip.Hash {
		t.Fatalf("new paid capability identity candidates = %+v, err %v", capabilityCandidates, err)
	}
	candidates, err = s.ListFillerEnrichmentCandidates(ctx, pass.Producer, "2", pass.TaxonomyVersion, 10)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("new producer version candidates = %+v, err %v", candidates, err)
	}
	states, err := s.ListFillerEnrichment(ctx, clip.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 3 || states[0].Axis != enrichment.AxisBrand || states[1].Axis != enrichment.AxisEra || states[1].Value.Year != 1999 || states[2].Axis != enrichment.AxisProduct {
		t.Fatalf("states = %+v", states)
	}
	projected, err := s.GetClip(ctx, clip.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if projected.Era != 1999 || projected.Brand != "Brambly Sauce" || projected.Category != "condiments" ||
		len(projected.AssertedTags) != 1 || projected.AssertedTags[0] != "condiments" {
		t.Fatalf("projected clip = %+v", projected)
	}
	unworked := enrichment.State{ClipHash: clip.Hash, Axis: enrichment.AxisLanguage, Status: enrichment.StatusMissing}
	if _, _, err := s.ApplyFillerEnrichment(ctx, unworked, at); !errors.Is(err, enrichment.ErrInvalidState) {
		t.Fatalf("persist missing state error = %v, want ErrInvalidState", err)
	}
	missing := item
	missing.ClipHash = "missing-clip"
	if _, _, err := s.ApplyFillerEnrichment(ctx, missing, at); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing clip error = %v, want ErrNotFound", err)
	}
}

// Only geography no later pass can change is grounds for removal: a settled national or local
// answer on an active clip, never an inference or unknown (#2064).
func testSettledGeographyClips(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	at := time.Unix(1_700_000_900, 0).UTC()
	apply := func(id string, geography enrichment.Geography, kind enrichment.EvidenceKind) string {
		clip := sampleClip(id, id, clips.Commercial, 1990, "", "")
		if err := s.UpsertClip(ctx, clip); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.ApplyFillerEnrichment(ctx, enrichment.State{
			ClipHash: clip.Hash, Axis: enrichment.AxisGeography, Status: enrichment.StatusComplete,
			Value: enrichment.Value{Geography: geography},
			Evidence: enrichment.Evidence{Kind: kind, Reference: "test:" + id, Confidence: 90,
				Producer: "test", ProducerVersion: "1", ObservedAt: at},
		}, at); err != nil {
			t.Fatal(err)
		}
		return clip.Hash
	}
	declared := apply("declared-foreign", enrichment.Geography{Scope: "national", Country: "GB"}, enrichment.EvidenceSourceDefault)
	station := apply("station-local", enrichment.Geography{Scope: "local", Country: "US", Station: "fcc:7"}, enrichment.EvidenceTrustedMap)
	apply("inferred-foreign", enrichment.Geography{Scope: "national", Country: "GB"}, enrichment.EvidenceInference)
	if err := s.UpsertClip(ctx, sampleClip("unknown", "unknown", clips.Commercial, 1990, "", "")); err != nil {
		t.Fatal(err)
	}
	removed := apply("removed-local", enrichment.Geography{Scope: "local", Country: "US", Station: "fcc:8"}, enrichment.EvidenceTrustedMap)
	removedClip, err := s.GetClip(ctx, removed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetClipsRemoved(ctx, []string{removedClip.Path}, at); err != nil {
		t.Fatal(err)
	}

	settled, err := s.ListSettledGeographyClips(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]SettledGeographyClip{}
	for _, c := range settled {
		got[c.Hash] = c
	}
	if len(got) != 2 || got[declared].Country != "GB" || got[declared].Scope != "national" ||
		got[station].Station != "fcc:7" || got[station].Scope != "local" || got[station].Path == "" {
		t.Fatalf("settled geography clips = %+v; want the declared foreign and the station-local clip only", settled)
	}
}
