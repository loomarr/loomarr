package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/testkit"
)

type readinessStoreFuncs struct {
	pipeline func(context.Context, time.Time) (pipelinestate.PipelineOverview, error)
	runs     func(context.Context, int, time.Time) ([]acquisition.AcquisitionRun, error)
	repairs  func(context.Context) (acquisition.RepairSummary, error)
}

func (readinessStoreFuncs) CountReadySplitProposals(context.Context) (int, error) { return 0, nil }

func (readinessStoreFuncs) CountIdleClips(context.Context) ([]pipelinestate.IdleCount, error) {
	return []pipelinestate.IdleCount{{Reason: "era", Clips: 3}}, nil
}

func (s readinessStoreFuncs) PipelineOverview(ctx context.Context, at time.Time) (pipelinestate.PipelineOverview, error) {
	return s.pipeline(ctx, at)
}

func (s readinessStoreFuncs) ListAcquisitionRuns(ctx context.Context, limit int, at time.Time) ([]acquisition.AcquisitionRun, error) {
	return s.runs(ctx, limit, at)
}

func (s readinessStoreFuncs) AcquisitionRepairSummary(ctx context.Context) (acquisition.RepairSummary, error) {
	return s.repairs(ctx)
}

func TestFillerReadinessComposesAuthoritativeServerFacts(t *testing.T) {
	poolAsked := false
	storageRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(storageRoot, "clip.mp4"), make([]byte, 256), 0o600); err != nil {
		t.Fatal(err)
	}
	governor, err := storagegovernor.NewFilesystem(
		[]storagegovernor.ManagedRoot{{Path: storageRoot, Domain: storagegovernor.DomainFiller}},
		func(storagegovernor.Domain) storagegovernor.Policy {
			return storagegovernor.Policy{SoftBudgetBytes: storagegovernor.GiB}
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	a := fillerServiceAdapter{
		readiness: readinessStoreFuncs{
			pipeline: func(context.Context, time.Time) (pipelinestate.PipelineOverview, error) {
				return pipelinestate.PipelineOverview{Rejected: 2, Recoverable: 2}, nil
			},
			runs: func(context.Context, int, time.Time) ([]acquisition.AcquisitionRun, error) { return nil, nil },
			repairs: func(context.Context) (acquisition.RepairSummary, error) {
				return acquisition.RepairSummary{}, nil
			},
		},
		pool: func(context.Context) (pod.PoolReport, error) {
			poolAsked = true
			return pod.PoolReport{Eligible: 12}, nil
		},
		now:              func() time.Time { return time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC) },
		storage:          governor,
		storagePath:      storageRoot,
		storageAutomatic: func() bool { return true },
	}

	got, err := a.Readiness(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// With no automatic fetcher configured, repairing acquisition is more important than the
	// rejected work behind it. This proves the adapter delegates the cross-domain priority rather
	// than exposing unrelated counters for a client to sort.
	if got.Next != filler.ReadinessEnableFetch {
		t.Fatalf("next = %q, want enable_fetch", got.Next)
	}
	if !poolAsked {
		t.Fatal("readiness did not include the live pool projection")
	}
	if !got.Storage.Automatic || got.Storage.ManagedBytes != 256 ||
		got.Storage.SoftBudgetBytes != storagegovernor.GiB || got.Storage.TotalBytes == 0 {
		t.Fatalf("storage projection = %+v", got.Storage)
	}
	if want := []pipelinestate.IdleCount{{Reason: "era", Clips: 3}}; !slices.Equal(got.Unused, want) {
		t.Fatalf("unused clips = %+v, want %+v", got.Unused, want)
	}
}

func TestFillerReadinessRetainsOlderRepairBeyondHistoryPage(t *testing.T) {
	ctx := t.Context()
	st, err := records.Open(ctx, testkit.MigratedSQLiteDSN(t), true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	testkit.SaveFillerSources(t, st, "source")
	for i := 0; i < 21; i++ {
		at := now.Add(time.Duration(-21+i) * time.Minute)
		run := acquisition.AcquisitionRun{ID: "acq-" + string(rune('a'+i)), Trigger: acquisition.TriggerSource, SourceID: "source", Status: acquisition.RunSuccess, StartedAt: at, CompletedAt: at, UpdatedAt: at}
		if err := st.UpsertAcquisitionRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			artifact := acquisition.Artifact{ID: "repair-old", AcquisitionID: run.ID, SourceID: run.SourceID, Provider: "youtube", SourceURL: "https://youtube.example/old", MediaPath: "old.mp4", MediaSHA256: strings.Repeat("a", 64), MediaBytes: 1, State: acquisition.ArtifactRepair, RepairReason: "old repair remains actionable", CompletedAt: at, UpdatedAt: at}
			if err := st.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{artifact}); err != nil {
				t.Fatal(err)
			}
		}
	}
	a := fillerServiceAdapter{readiness: st, pool: func(context.Context) (pod.PoolReport, error) { return pod.PoolReport{Eligible: 1}, nil }, now: func() time.Time { return now }}
	got, err := a.Readiness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 20 || got.Repairs.Count != 1 || got.Repairs.LatestReason != "old repair remains actionable" {
		t.Fatalf("readiness = %+v, want paged history and retained repair summary", got)
	}
}
