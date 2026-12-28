package filler_test

import (
	"context"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// namingSplitStage is a split stage that says it can improve every reel it is told to name.
type namingSplitStage struct {
	fakeStage
	names []string
}

func (s *namingSplitStage) ResumableReviewHashes(context.Context) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	for _, name := range s.names {
		out[name] = struct{}{}
	}
	return out, nil
}

func (s *namingSplitStage) UncheckedReviewHashes(context.Context) (map[string]struct{}, error) {
	return nil, nil
}

// A finished reel is taken back at the start only when its split was given up on and the recording is
// still Loomarr's to cut. The stage names every reel here, so what is left alone is the pipeline's
// own judgement.
func TestPipelineStart_TakesBackOnlyAReelItCanStillCut(t *testing.T) {
	t.Parallel()
	at := time.Unix(1_700_000_000, 0).UTC()
	gaveUp := []pipelinestate.StageRecord{{Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusSkipped}}
	for _, tc := range []struct {
		name  string
		clip  func(*clipstore.Clip)
		row   func(*pipelinestate.ClipPipeline)
		taken bool
	}{
		{name: "given up on", taken: true},
		{name: "recording let go", row: func(r *pipelinestate.ClipPipeline) { r.FilesDeletedAt = at }},
		{name: "removed by an operator", clip: func(c *clipstore.Clip) { c.RemovedAt = at }},
		{name: "already released", clip: func(c *clipstore.Clip) { c.Held = false }},
		{name: "split resolved", row: func(r *pipelinestate.ClipPipeline) {
			r.Stages = []pipelinestate.StageRecord{{Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusDone}}
		}},
		{name: "refused", row: func(r *pipelinestate.ClipPipeline) { r.Disposition = pipelinestate.DispositionRejected }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newPipeMemStore()
			clip := clipstore.Clip{Clip: clips.Clip{Hash: "reel", Path: "reels/reel.mp4", Name: "reel", IsComposite: true, Held: true}}
			if tc.clip != nil {
				tc.clip(&clip)
			}
			st.put(clip)
			row := pipelinestate.ClipPipeline{
				ClipHash: "reel", Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone,
				Disposition: pipelinestate.DispositionComplete, Stages: gaveUp,
			}
			if tc.row != nil {
				tc.row(&row)
			}
			st.rows["reel"] = row
			stage := &namingSplitStage{names: []string{"reel"}, fakeStage: fakeStage{
				id: pipelinestate.StageSplit, applies: true, result: filler.StageResult{Verdict: pipelinestate.VerdictContinue},
			}}

			if _, err := newPipe(st, []filler.Stage{stage}, filler.DefaultBudget()).RunOnce(context.Background()); err != nil {
				t.Fatal(err)
			}

			if taken := stage.runs > 0; taken != tc.taken {
				t.Errorf("the split ran = %v, want %v", taken, tc.taken)
			}
			if got := st.rows["reel"].Disposition; !tc.taken && got != row.Disposition {
				t.Errorf("a reel left alone went from %q to %q", row.Disposition, got)
			}
		})
	}
}
