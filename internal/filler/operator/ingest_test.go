package operator

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/filler/source/archive"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
)

type preparingFetcher struct {
	prepared []fetch.Source
	mode     storagegovernor.Mode
}

func (f *preparingFetcher) Prepare(_ context.Context, sources []fetch.Source, mode storagegovernor.Mode) (fetch.AcquisitionPlan, error) {
	f.prepared, f.mode = sources, mode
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
		req        func(commit func(context.Context, acquisition.AcquisitionRun) error) acquisition.IngestRequest
		pull       bool
		trigger    acquisition.Trigger
		sourceID   string
		remoteID   string
		pullID     string
		gap        string
		again      bool
		retry      bool
		mode       storagegovernor.Mode // Automatic unless set
		remembered int
	}{
		{
			name: "asked",
			req: func(func(context.Context, acquisition.AcquisitionRun) error) acquisition.IngestRequest {
				return acquisition.NewAskedIngest([]string{url})
			},
			trigger: acquisition.TriggerManual, remembered: 1,
		},
		{
			name: "source items",
			req: func(func(context.Context, acquisition.AcquisitionRun) error) acquisition.IngestRequest {
				return acquisition.NewSourceIngest("s", "archive", []source.Item{{ID: "remote", URL: url, Gap: "era:1994"}})
			},
			trigger: acquisition.TriggerSource, sourceID: "s", remoteID: "remote", gap: "era:1994",
		},
		{
			name: "a source item wanted again",
			req: func(func(context.Context, acquisition.AcquisitionRun) error) acquisition.IngestRequest {
				return acquisition.NewSourceIngest("s", "archive", []source.Item{{ID: "remote", URL: url, Again: true}})
			},
			trigger: acquisition.TriggerSource, sourceID: "s", remoteID: "remote", again: true,
		},
		{
			name: "source items whose room fetching asks for",
			req: func(func(context.Context, acquisition.AcquisitionRun) error) acquisition.IngestRequest {
				return acquisition.NewSourceIngest("s", "archive", []source.Item{{ID: "remote", URL: url}}).AskingForRoom()
			},
			trigger: acquisition.TriggerSource, sourceID: "s", remoteID: "remote", mode: storagegovernor.Asking,
		},
		{
			name: "a source item retried",
			req: func(func(context.Context, acquisition.AcquisitionRun) error) acquisition.IngestRequest {
				return acquisition.NewSourceIngest("s", "archive", []source.Item{{ID: "remote", URL: url, Retry: true}})
			},
			trigger: acquisition.TriggerSource, sourceID: "s", remoteID: "remote", retry: true,
		},
		{
			name: "pull",
			req: func(commit func(context.Context, acquisition.AcquisitionRun) error) acquisition.IngestRequest {
				return acquisition.NewPullIngest("p", []acquisition.AcquisitionTarget{{SourceID: "s", Kind: "archive", URL: url}}, commit)
			},
			pull:    true,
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
			req := tt.req(func(_ context.Context, run acquisition.AcquisitionRun) error {
				if launched {
					t.Error("the downloader launched before the pull was committed")
				}
				committed = append(committed, run)
				return nil
			})

			jobID, err := op.Ingest(t.Context(), req)
			if err != nil || jobID != "job" || !launched {
				t.Fatalf("Ingest() = %q, %v, launched=%v", jobID, err, launched)
			}
			queued := runs.runs
			if tt.pull {
				if len(runs.runs) != 0 {
					t.Errorf("a pull queued its run outside the commit: %+v", runs.runs)
				}
				queued = committed
			}
			if len(queued) != 1 || queued[0].Trigger != tt.trigger || queued[0].SourceID != tt.sourceID || queued[0].PullID != tt.pullID {
				t.Errorf("queued run = %+v, want trigger %q source %q pull %q", queued, tt.trigger, tt.sourceID, tt.pullID)
			}
			if want := map[string]int{tt.gap: 1}; !maps.Equal(queued[0].Planned, want) {
				t.Errorf("run was queued with %v, want %v", queued[0].Planned, want)
			}
			if len(fetcher.prepared) != 1 || fetcher.prepared[0].URL != url ||
				fetcher.prepared[0].ID != tt.sourceID || fetcher.prepared[0].RemoteID != tt.remoteID ||
				fetcher.prepared[0].Again != tt.again || fetcher.prepared[0].Retry != tt.retry || fetcher.mode != tt.mode {
				t.Errorf("prepared = %+v in mode %d", fetcher.prepared, fetcher.mode)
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
	targets := []acquisition.AcquisitionTarget{{SourceID: "s", Kind: "archive", URL: "https://archive.org/details/one"}}
	for name, req := range map[string]acquisition.IngestRequest{
		"zero value":          {},
		"pull without commit": acquisition.NewPullIngest("p", targets, nil),
	} {
		if _, err := op.Ingest(t.Context(), req); err == nil {
			t.Errorf("Ingest accepted a %s request", name)
		}
	}
	if len(fetcher.prepared) != 0 || len(registry.upserted) != 0 {
		t.Errorf("an invalid request reached work: prepared=%+v remembered=%+v", fetcher.prepared, registry.upserted)
	}
}
