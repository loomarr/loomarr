package acquisition_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/source"
)

func TestIngestRequestValidate(t *testing.T) {
	t.Parallel()
	commit := func(context.Context, acquisition.AcquisitionRun) error { return nil }
	urls := []string{"https://archive.org/details/one"}
	items := []source.Item{{ID: "one", URL: urls[0]}}
	targets := []acquisition.AcquisitionTarget{{URL: urls[0]}}

	tests := []struct {
		name string
		req  acquisition.IngestRequest
		ok   bool
	}{
		{"manual", acquisition.IngestRequest{Origin: acquisition.OriginManual, URLs: urls}, true},
		{"asked", acquisition.IngestRequest{Origin: acquisition.OriginAsked, URLs: urls}, true},
		{"source urls", acquisition.IngestRequest{Origin: acquisition.OriginSource, SourceID: "s", SourceKind: "archive", URLs: urls}, true},
		{"source items", acquisition.IngestRequest{Origin: acquisition.OriginSource, SourceID: "s", SourceKind: "archive", Items: items}, true},
		{"pull", acquisition.IngestRequest{Origin: acquisition.OriginPull, PullID: "p", Targets: targets, Commit: commit}, true},

		{"no origin", acquisition.IngestRequest{URLs: urls}, false},
		{"unknown origin", acquisition.IngestRequest{Origin: "scheduled", URLs: urls}, false},
		{"pull without commit", acquisition.IngestRequest{Origin: acquisition.OriginPull, PullID: "p", Targets: targets}, false},
		{"pull with urls", acquisition.IngestRequest{Origin: acquisition.OriginPull, URLs: urls, Commit: commit}, false},
		{"pull with items", acquisition.IngestRequest{Origin: acquisition.OriginPull, Items: items, Commit: commit}, false},
		{"pull with a source", acquisition.IngestRequest{Origin: acquisition.OriginPull, SourceID: "s", Targets: targets, Commit: commit}, false},
		{"manual with a source", acquisition.IngestRequest{Origin: acquisition.OriginManual, SourceID: "s", URLs: urls}, false},
		{"manual with a source kind", acquisition.IngestRequest{Origin: acquisition.OriginManual, SourceKind: "archive", URLs: urls}, false},
		{"manual with a commit", acquisition.IngestRequest{Origin: acquisition.OriginManual, URLs: urls, Commit: commit}, false},
		{"asked with items", acquisition.IngestRequest{Origin: acquisition.OriginAsked, Items: items}, false},
		{"asked with targets", acquisition.IngestRequest{Origin: acquisition.OriginAsked, Targets: targets}, false},
		{"asked with a pull id", acquisition.IngestRequest{Origin: acquisition.OriginAsked, PullID: "p", URLs: urls}, false},
		{"source with targets", acquisition.IngestRequest{Origin: acquisition.OriginSource, Targets: targets}, false},
		{"source with a pull id", acquisition.IngestRequest{Origin: acquisition.OriginSource, PullID: "p", URLs: urls}, false},
		{"source with a commit", acquisition.IngestRequest{Origin: acquisition.OriginSource, URLs: urls, Commit: commit}, false},
		{"source with urls and items", acquisition.IngestRequest{Origin: acquisition.OriginSource, URLs: urls, Items: items}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := tt.req.Validate(); (err == nil) != tt.ok {
				t.Fatalf("Validate() = %v, want ok=%v", err, tt.ok)
			}
		})
	}
}

func TestIngestRequestTriggerAndTargets(t *testing.T) {
	t.Parallel()
	urls := []string{"u1", "u2"}
	plain := []acquisition.AcquisitionTarget{{URL: "u1"}, {URL: "u2"}}
	pulled := []acquisition.AcquisitionTarget{{SourceID: "s", RemoteID: "r", Kind: "archive", URL: "u1"}}

	tests := []struct {
		name    string
		req     acquisition.IngestRequest
		trigger acquisition.Trigger
		targets []acquisition.AcquisitionTarget
	}{
		{"manual", acquisition.IngestRequest{Origin: acquisition.OriginManual, URLs: urls}, acquisition.TriggerManual, plain},
		{"asked", acquisition.IngestRequest{Origin: acquisition.OriginAsked, URLs: urls}, acquisition.TriggerManual, plain},
		{
			"source urls",
			acquisition.IngestRequest{Origin: acquisition.OriginSource, SourceID: "s", SourceKind: "archive", URLs: []string{"u1"}},
			acquisition.TriggerSource,
			[]acquisition.AcquisitionTarget{{SourceID: "s", Kind: "archive", URL: "u1"}},
		},
		{
			"source items",
			acquisition.IngestRequest{Origin: acquisition.OriginSource, SourceID: "s", SourceKind: "archive", Items: []source.Item{
				{ID: "r", URL: "u1", DurationMS: 30_000, Height: 480, Gap: "toys"},
			}},
			acquisition.TriggerSource,
			[]acquisition.AcquisitionTarget{{SourceID: "s", RemoteID: "r", Kind: "archive", URL: "u1", DurationMS: 30_000, Height: 480, Gap: "toys"}},
		},
		{"pull", acquisition.IngestRequest{Origin: acquisition.OriginPull, PullID: "p", Targets: pulled}, acquisition.TriggerPull, pulled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.req.Trigger(); got != tt.trigger {
				t.Errorf("Trigger() = %q, want %q", got, tt.trigger)
			}
			if got := tt.req.AcquisitionTargets(); !reflect.DeepEqual(got, tt.targets) {
				t.Errorf("AcquisitionTargets() = %+v, want %+v", got, tt.targets)
			}
		})
	}
}
