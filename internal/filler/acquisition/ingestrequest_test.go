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
		{"manual", acquisition.NewManualIngest(urls), true},
		{"asked", acquisition.NewAskedIngest(urls), true},
		{"source items", acquisition.NewSourceIngest("s", "archive", items), true},
		{"pull", acquisition.NewPullIngest("p", targets, commit), true},

		{"no origin", acquisition.IngestRequest{}, false},
		{"pull without commit", acquisition.NewPullIngest("p", targets, nil), false},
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

// Each constructor yields its own origin, and carries only the fields that origin owns.
func TestIngestRequestConstructorsCarryOnlyTheirOrigin(t *testing.T) {
	t.Parallel()
	commit := func(context.Context, acquisition.AcquisitionRun) error { return nil }
	urls := []string{"u1"}
	items := []source.Item{{ID: "r", URL: "u1"}}
	targets := []acquisition.AcquisitionTarget{{URL: "u1"}}

	tests := []struct {
		name       string
		req        acquisition.IngestRequest
		origin     acquisition.Origin
		urls       []string
		pullID     string
		hasCommit  bool
		targetsLen int
	}{
		{"manual", acquisition.NewManualIngest(urls), acquisition.OriginManual, urls, "", false, 1},
		{"asked", acquisition.NewAskedIngest(urls), acquisition.OriginAsked, urls, "", false, 1},
		{"source", acquisition.NewSourceIngest("s", "archive", items), acquisition.OriginSource, nil, "", false, 1},
		{"pull", acquisition.NewPullIngest("p", targets, commit), acquisition.OriginPull, nil, "p", true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.req.Origin(); got != tt.origin {
				t.Errorf("Origin() = %q, want %q", got, tt.origin)
			}
			if got := tt.req.URLs(); !reflect.DeepEqual(got, tt.urls) {
				t.Errorf("URLs() = %v, want %v", got, tt.urls)
			}
			if got := tt.req.PullID(); got != tt.pullID {
				t.Errorf("PullID() = %q, want %q", got, tt.pullID)
			}
			if got := tt.req.Commit() != nil; got != tt.hasCommit {
				t.Errorf("Commit() set = %v, want %v", got, tt.hasCommit)
			}
			if got := len(tt.req.AcquisitionTargets()); got != tt.targetsLen {
				t.Errorf("AcquisitionTargets() has %d targets, want %d", got, tt.targetsLen)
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
		{"manual", acquisition.NewManualIngest(urls), acquisition.TriggerManual, plain},
		{"asked", acquisition.NewAskedIngest(urls), acquisition.TriggerManual, plain},
		{
			"source items",
			acquisition.NewSourceIngest("s", "archive", []source.Item{
				{ID: "r", URL: "u1", DurationMS: 30_000, Height: 480, Gap: "toys"},
			}),
			acquisition.TriggerSource,
			[]acquisition.AcquisitionTarget{{SourceID: "s", RemoteID: "r", Kind: "archive", URL: "u1", DurationMS: 30_000, Height: 480, Gap: "toys"}},
		},
		{"pull", acquisition.NewPullIngest("p", pulled, nil), acquisition.TriggerPull, pulled},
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
