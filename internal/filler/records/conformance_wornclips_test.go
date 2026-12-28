package records

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

// testWornClips pins which clips have aired enough to make way (#5154): the fetched ones on air, by
// every airing the household watched on any channel, long ago ones included.
func testWornClips(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	t0 := time.Unix(1_900_000_000, 0).UTC()
	saveAcquisitionRun(t, s, "run-1")
	add := func(name, run string, d pipelinestate.Disposition, airings int) string {
		t.Helper()
		c := clipAt("worn/"+name+".mp4", name, clips.Commercial, 30_000)
		if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: t0}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
			ClipHash: c.Hash, AcquisitionID: run, Stage: pipelinestate.StageFinish,
			Status: pipelinestate.StatusDone, Disposition: d, EnrolledAt: t0, UpdatedAt: t0,
		}); err != nil {
			t.Fatal(err)
		}
		// Thirty days apart, so most of the airing rows are past the age they are kept for.
		for i := range airings {
			at := t0.Add(time.Duration(i) * 30 * 24 * time.Hour)
			if _, err := s.RecordClipPlay(ctx, []string{"channel-a", "channel-b"}[i%2], c.Hash, at, at); err != nil {
				t.Fatal(err)
			}
		}
		return c.Hash
	}
	often := add("often", "run-1", pipelinestate.DispositionReady, 10)
	enough := add("enough", "run-1", pipelinestate.DispositionReady, 5)
	add("not yet", "run-1", pipelinestate.DispositionReady, 4)
	add("by hand", "", pipelinestate.DispositionReady, 10)
	add("rejected", "run-1", pipelinestate.DispositionRejected, 10)

	worn := func(airings int, want ...string) {
		t.Helper()
		got, err := s.WornClips(ctx, airings)
		if err != nil {
			t.Fatal(err)
		}
		wanted := map[string]bool{}
		for _, hash := range want {
			wanted[hash] = true
		}
		if !maps.Equal(got, wanted) {
			t.Fatalf("worn after %d airings = %v, want %v", airings, got, wanted)
		}
	}
	worn(5, often, enough)
	worn(10, often)

	if retired, err := s.RetireReadyClip(ctx, often, t0); err != nil || !retired {
		t.Fatalf("RetireReadyClip = %v, %v; want it retired", retired, err)
	}
	worn(5, enough)
}
