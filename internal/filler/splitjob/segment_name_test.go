package splitjob

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/loomarr/loomarr/internal/filler/split"
)

func TestGroundSegmentNameRequiresExactContentEvidence(t *testing.T) {
	tests := []struct {
		name, candidate, evidence, wantName string
		wantOK                              bool
	}{
		{
			name: "grounded visible product", candidate: "Toyburrow commercial",
			evidence: "TOYBURROW — THE WORLD'S BIGGEST TOY STORE", wantName: "Toyburrow commercial", wantOK: true,
		},
		{
			name: "grounded non-English product", candidate: "Café La Brisa advert",
			evidence: "CAFÉ LA BRISA — el sabor de nuestra tradición", wantName: "Café La Brisa advert", wantOK: true,
		},
		{name: "unsupported identity", candidate: "Sparkra-Cola holiday commercial", evidence: "ENJOY THE HOLIDAYS"},
		{name: "generic label", candidate: "commercial", evidence: "COMMERCIAL"},
		{name: "wordless", candidate: "Acme advert", evidence: ""},
		{name: "malformed control", candidate: "Acme\u0007 advert", evidence: "ACME"},
		{name: "too many words", candidate: "one two three four five six seven eight nine ten eleven", evidence: "one two three four five six seven eight nine ten eleven"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotName, gotEvidence, ok := GroundSegmentName(tt.candidate, tt.evidence)
			if ok != tt.wantOK || gotName != tt.wantName {
				t.Fatalf("GroundSegmentName(%q, %q) = %q, %q, %v; want %q, _, %v",
					tt.candidate, tt.evidence, gotName, gotEvidence, ok, tt.wantName, tt.wantOK)
			}
			if ok && (gotEvidence == "" || len([]rune(gotEvidence)) > maxSegmentNameEvidenceRunes) {
				t.Fatalf("accepted evidence = %q; want non-empty and bounded", gotEvidence)
			}
		})
	}
}

func TestSplitNameProvenanceSurvivesProposalJSON(t *testing.T) {
	want := SplitProposal{Segments: []split.Segment{{
		Index: 0, StartMs: 0, EndMs: 30_000, Name: "Acme commercial",
		NameOrigin: SplitNameModelProposed, NameEvidence: "ACME",
	}}}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got SplitProposal
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Segments) != 1 || got.Segments[0].NameOrigin != SplitNameModelProposed || got.Segments[0].NameEvidence != "ACME" {
		t.Fatalf("round trip = %+v", got.Segments)
	}
}

func TestMergeGroundingCopiesANameOnlyOntoTheExactFallbackSpan(t *testing.T) {
	onto := []split.Segment{
		{StartMs: 0, EndMs: 30_000, Name: "Clip 1 from reel", NameOrigin: SplitNameFallback},
		{StartMs: 30_000, EndMs: 60_000, Name: "Chapter title", NameOrigin: SplitNameSourceAuthored},
	}
	from := []split.Segment{
		{StartMs: 0, EndMs: 30_000, Name: "Acme commercial", NameOrigin: SplitNameModelProposed, NameEvidence: "ACME"},
		{StartMs: 30_000, EndMs: 60_000, Name: "Wrong overwrite", NameOrigin: SplitNameModelProposed, NameEvidence: "WRONG"},
		{StartMs: 60_000, EndMs: 90_000, Name: "Wrong span", NameOrigin: SplitNameModelProposed, NameEvidence: "WRONG"},
	}

	got := mergeGrounding(onto, from)
	if got[0].Name != "Acme commercial" || got[0].NameOrigin != SplitNameModelProposed || got[0].NameEvidence != "ACME" {
		t.Fatalf("fallback name was not grounded: %+v", got[0])
	}
	if got[1].Name != "Chapter title" || got[1].NameOrigin != SplitNameSourceAuthored {
		t.Fatalf("source title was overwritten: %+v", got[1])
	}
}

func TestBindSplitNameEvidenceMakesTheServerAuthoritative(t *testing.T) {
	persisted := []split.Segment{{
		StartMs: 0, EndMs: 30_000, Name: "Toyburrow commercial",
		NameOrigin: SplitNameModelProposed, NameEvidence: "TOYBURROW",
	}}
	submitted := []split.Segment{
		{StartMs: 0, EndMs: 30_000, Name: "Toyburrow commercial", NameOrigin: SplitNameSourceAuthored, NameEvidence: "forged"},
		{StartMs: 0, EndMs: 30_000, Name: "My toy advert", NameOrigin: SplitNameModelProposed, NameEvidence: "forged"},
		{StartMs: 1_000, EndMs: 30_000, Name: "Toyburrow commercial", NameOrigin: SplitNameModelProposed, NameEvidence: "forged"},
	}

	got := bindSplitNameEvidence(submitted, persisted)
	if got[0].NameOrigin != SplitNameModelProposed || got[0].NameEvidence != "TOYBURROW" {
		t.Fatalf("unchanged name did not recover persisted evidence: %+v", got[0])
	}
	for _, edited := range got[1:] {
		if edited.NameOrigin != SplitNameOperatorEdited || edited.NameEvidence != "" {
			t.Fatalf("edited name/span retained machine evidence: %+v", edited)
		}
	}
}

func TestFallbackSegmentNameIsFriendlyAndBounded(t *testing.T) {
	if got := FallbackSegmentName("TV_Lato-commercial-break.mp4", 3); got != "Clip 3 from TV Lato commercial break" {
		t.Fatalf("friendly fallback = %q", got)
	}
	for _, source := range []string{
		strings.Repeat("a", 80) + ".mp4",
		"209e320a22cf99cfbdbe5ed968691ba1.mp4",
		"550e8400-e29b-41d4-a716-446655440000.mp4",
	} {
		if got := FallbackSegmentName(source, 1); got != "Clip 1 from this recording" {
			t.Errorf("opaque fallback for %q = %q", source, got)
		}
	}
}

func TestProposedSegmentNameFallsBackWhenTranscriptDoesNotSupportProduct(t *testing.T) {
	tests := []struct {
		candidate, evidence, wantName, wantOrigin string
	}{
		{"Dustwick", "[00:02] Dustwick cleans your floor fast.", "Dustwick", SplitNameModelProposed},
		{"Sparkra-Cola", "[00:02] Enjoy the holidays.", "Clip 2 from holiday reel", SplitNameFallback},
		{"unknown", "[00:02] Music plays.", "Clip 2 from holiday reel", SplitNameFallback},
	}
	for _, tt := range tests {
		name, origin, evidence := proposedSegmentName(tt.candidate, tt.evidence, "holiday-reel.mp4", 2)
		if name != tt.wantName || origin != tt.wantOrigin {
			t.Errorf("proposal %q from %q = %q / %q / %q; want %q / %q",
				tt.candidate, tt.evidence, name, origin, evidence, tt.wantName, tt.wantOrigin)
		}
		if origin == SplitNameFallback && evidence != "" {
			t.Errorf("fallback carried synthetic evidence %q", evidence)
		}
	}
}
