package filler_test

import (
	"context"
	"testing"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// The finish rung is the ready commit's anchor: it applies to every clip and always continues,
// whatever the optional classifiers did or did not ground. Enrollment is the runtime authority, so
// a clip nothing has looked at is never rejected here.
func TestFinishStage_AlwaysAppliesAndContinues(t *testing.T) {
	s := filler.NewFinishStage()
	if s.ID() != pipelinestate.StageFinish || pipelinestate.StageOrder[len(pipelinestate.StageOrder)-1] != pipelinestate.StageFinish {
		t.Fatalf("finish is not the terminal rung: id=%s order=%v", s.ID(), pipelinestate.StageOrder)
	}
	for _, clip := range []clips.Clip{
		{Hash: "c1", Path: "a3/f9/c1.mp4", Role: clips.Commercial, Held: true},
		{Hash: "c2", Path: "b4/e8/c2.mp4", Role: clips.Unclassified, Held: true, Transcript: clips.TranscriptNone},
	} {
		if ok, why := s.Applies(context.Background(), clipstore.Clip{Clip: clip}); !ok {
			t.Fatalf("finish skipped %s (%s) — the ready commit would never validate", clip.Hash, why)
		}
		out, err := s.Run(context.Background(), clipstore.Clip{Clip: clip})
		if err != nil || out.Verdict != pipelinestate.VerdictContinue || out.Reason != "" {
			t.Fatalf("finish on %s = %+v, %v; want a plain continue", clip.Hash, out, err)
		}
	}
}
