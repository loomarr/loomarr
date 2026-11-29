package visiongrounding_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/loomarr/loomarr/internal/filler/taxonomy"
	"github.com/loomarr/loomarr/internal/filler/visiongrounding"
)

func TestGround_KeepsOnlyWhatTheVisibleTextSupports(t *testing.T) {
	forest := taxonomy.New(taxonomy.SeedForest())
	var out visiongrounding.Output
	// A numeric sentinel in one string field must not discard the rest of the answer.
	if err := json.Unmarshal([]byte(`{"visibleText":"ACME Cola 1987","brand":"Acme Cola","era":1987,
		"tags":["burger"],"category":0,"eraDecade":1990,"eraConfidence":"High"}`), &out); err != nil {
		t.Fatal(err)
	}
	got := visiongrounding.Ground(out, forest)
	if got.Brand != "Acme Cola" || got.Era != 1987 || got.EstimatedDecade != 0 {
		t.Fatalf("grounded = %+v, want the visible brand and year and no estimate", got)
	}
	if !slices.Contains(got.Tags, "fast_food") {
		t.Fatalf("tags = %v, want burger resolved to fast_food", got.Tags)
	}

	out.Brand, out.Era = "Brightfizz", 1990
	got = visiongrounding.Ground(out, forest)
	if got.Brand != "" || got.Era != 0 || got.EstimatedDecade != 1990 {
		t.Fatalf("grounded = %+v, want the unseen brand and year dropped and the decade estimated", got)
	}
}

func TestSplitPrompt_AsksForTheTitleAndWholeCut(t *testing.T) {
	if strings.Contains(visiongrounding.Prompt(nil), "proposedTitle") {
		t.Fatal("the clip prompt must not ask for a proposed title")
	}
	split := visiongrounding.SplitPrompt(nil)
	if !strings.Contains(split, "proposedTitle") || !strings.Contains(split, `"whole"`) {
		t.Fatal("the split prompt must ask for the proposed title and the whole-cut judgement")
	}
}
