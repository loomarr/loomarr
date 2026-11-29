package operator

import (
	"context"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/filler/source/archive"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
)

type preparingFetcher struct{ prepared []fetch.Source }

func (f *preparingFetcher) Prepare(_ context.Context, sources []fetch.Source, _ storagegovernor.Mode) (fetch.AcquisitionPlan, error) {
	f.prepared = sources
	return idlePlan{}, nil
}

type idlePlan struct{}

func (idlePlan) Run(context.Context) fetch.Result { return fetch.Result{} }
func (idlePlan) Release()                         {}

type recordingRuns struct{ runs []acquisition.AcquisitionRun }

func (r *recordingRuns) UpsertAcquisitionRun(_ context.Context, run acquisition.AcquisitionRun) error {
	r.runs = append(r.runs, run)
	return nil
}

// Each origin keeps its own trigger and targets, only an asked URL is remembered as a source, and a
// pull queues its run through the approval commit alone.
func TestIngestPerOrigin(t *testing.T) {
	t.Parallel()
	const url = "https://archive.org/details/classic_tv_commercials"

	tests := []struct {
		name       string
		req        acquisition.IngestRequest
		trigger    acquisition.Trigger
		sourceID   string
		remoteID   string
		pullID     string
		remembered int
	}{
		{name: "manual", req: acquisition.IngestRequest{Origin: acquisition.OriginManual, URLs: []string{url}}, trigger: acquisition.TriggerManual},
		{name: "asked", req: acquisition.IngestRequest{Origin: acquisition.OriginAsked, URLs: []string{url}}, trigger: acquisition.TriggerManual, remembered: 1},
		{
			name:    "source urls",
			req:     acquisition.IngestRequest{Origin: acquisition.OriginSource, SourceID: "s", SourceKind: "archive", URLs: []string{url}},
			trigger: acquisition.TriggerSource, sourceID: "s",
		},
		{
			name: "source items",
			req: acquisition.IngestRequest{
				Origin: acquisition.OriginSource, SourceID: "s", SourceKind: "archive",
				Items: []source.Item{{ID: "remote", URL: url}},
			},
			trigger: acquisition.TriggerSource, sourceID: "s", remoteID: "remote",
		},
		{
			name: "pull",
			req: acquisition.IngestRequest{
				Origin: acquisition.OriginPull, PullID: "p",
				Targets: []acquisition.AcquisitionTarget{{SourceID: "s", Kind: "archive", URL: url}},
			},
			trigger: acquisition.TriggerPull, sourceID: "s", pullID: "p",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fetcher, runs, registry := &preparingFetcher{}, &recordingRuns{}, &recordingSources{}
			launched := false
			providers, err := source.NewRegistry(archive.New(archive.Config{}))
			if err != nil {
				t.Fatal(err)
			}
			op := New(Config{
				Fetcher: fetcher, Acquisitions: runs, Sources: registry,
				Providers: providers, NewID: func() string { return "job" }, Now: time.Now,
				Start: func(time.Duration, func(context.Context) error, func(context.Context, error)) error {
					launched = true
					return nil
				},
			})
			var committed []acquisition.AcquisitionRun
			req := tt.req
			if req.Origin == acquisition.OriginPull {
				req.Commit = func(_ context.Context, run acquisition.AcquisitionRun) error {
					if launched {
						t.Error("the downloader launched before the pull was committed")
					}
					committed = append(committed, run)
					return nil
				}
			}

			jobID, err := op.Ingest(t.Context(), req)
			if err != nil || jobID != "job" || !launched {
				t.Fatalf("Ingest() = %q, %v, launched=%v", jobID, err, launched)
			}
			queued := runs.runs
			if req.Origin == acquisition.OriginPull {
				if len(runs.runs) != 0 {
					t.Errorf("a pull queued its run outside the commit: %+v", runs.runs)
				}
				queued = committed
			}
			if len(queued) != 1 || queued[0].Trigger != tt.trigger || queued[0].SourceID != tt.sourceID || queued[0].PullID != tt.pullID {
				t.Errorf("queued run = %+v, want trigger %q source %q pull %q", queued, tt.trigger, tt.sourceID, tt.pullID)
			}
			if len(fetcher.prepared) != 1 || fetcher.prepared[0].URL != url ||
				fetcher.prepared[0].ID != tt.sourceID || fetcher.prepared[0].RemoteID != tt.remoteID {
				t.Errorf("prepared = %+v", fetcher.prepared)
			}
			if len(registry.upserted) != tt.remembered {
				t.Errorf("remembered %d sources, want %d", len(registry.upserted), tt.remembered)
			}
		})
	}
}

func TestIngestRejectsAnInvalidRequestBeforeAnyWork(t *testing.T) {
	t.Parallel()
	fetcher, registry := &preparingFetcher{}, &recordingSources{}
	op := New(Config{Fetcher: fetcher, Sources: registry})
	_, err := op.Ingest(t.Context(), acquisition.IngestRequest{
		Origin: acquisition.OriginAsked, PullID: "p", URLs: []string{"https://archive.org/details/one"},
	})
	if err == nil {
		t.Fatal("Ingest accepted an asked request carrying a pull id")
	}
	if len(fetcher.prepared) != 0 || len(registry.upserted) != 0 {
		t.Errorf("an invalid request reached work: prepared=%+v remembered=%+v", fetcher.prepared, registry.upserted)
	}
}
