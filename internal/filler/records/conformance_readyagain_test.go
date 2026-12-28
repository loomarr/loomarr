package records

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

// testFillerReadyAgain pins that a clip published before can be published again after something its
// Ready event records has changed (#5136), and that there is then one event, the new one. A clip that
// is still on air is not published over.
func testFillerReadyAgain(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	const source = "test-folder"
	at := time.Unix(1_900_000_000, 0).UTC()
	later := at.Add(time.Hour)
	for name, tc := range map[string]struct {
		run       string // the download the clip's row names the second time
		placement clips.Placement
		reencoded bool
		onAir     bool
	}{
		"put back by hand after a download":   {run: "", placement: clips.PlacementBreakBody},
		"cut from a reel found to be fetched": {run: "run-2", placement: clips.PlacementBreakBody},
		"in another place in the break":       {run: "run-1", placement: clips.PlacementBookend},
		"as a re-encode with a new hash":      {run: "run-1", placement: clips.PlacementBreakBody, reencoded: true},
		"still on air":                        {run: "", placement: clips.PlacementBreakBody, onAir: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, s := context.Background(), newStore(t)
			saveAcquisitionRun(t, s, "run-1")
			saveAcquisitionRun(t, s, "run-2")
			// publish takes the clip through the last rung with its row naming run.
			publish := func(hash, run string, placement clips.Placement, when time.Time) error {
				t.Helper()
				row := pipelinestate.ClipPipeline{
					ClipHash: hash, AcquisitionID: run, Stage: pipelinestate.StageFinish,
					Status: pipelinestate.StatusRunning, Progress: 100, Disposition: pipelinestate.DispositionRunning,
					EnrolledAt: at, UpdatedAt: when,
				}
				for _, stage := range pipelinestate.StageOrder[:len(pipelinestate.StageOrder)-1] {
					row.Stages = append(row.Stages, pipelinestate.StageRecord{Stage: stage, Status: pipelinestate.StatusDone, At: when})
				}
				if err := s.UpsertClipPipeline(ctx, row); err != nil {
					t.Fatal(err)
				}
				row.Status, row.Disposition = pipelinestate.StatusDone, pipelinestate.DispositionReady
				row.Stages = append(row.Stages, pipelinestate.StageRecord{Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone, At: when})
				event := filler.ReadyEvent{ID: "ready:" + hash, ClipHash: hash, AcquisitionID: run, Placement: placement, CreatedAt: when,
					Enrollment: filler.Enrollment{Kind: filler.EnrollmentAcquisition, Reference: run}}
				if run == "" {
					event.Enrollment = filler.Enrollment{Kind: filler.EnrollmentSource, Reference: source}
				}
				return s.CommitFillerReady(ctx, filler.ReadyCommit{Event: event, Pipeline: row})
			}

			clip := Clip{Clip: clipAt("ready-again/clip.mp4", "clip", clips.Commercial, 30_000), UpdatedAt: at}
			clip.Source, clip.Held = source, true
			if err := s.UpsertClip(ctx, clip); err != nil {
				t.Fatal(err)
			}
			if err := publish(clip.Hash, "run-1", clips.PlacementBreakBody, at); err != nil {
				t.Fatal(err)
			}
			if tc.reencoded {
				encoded, err := s.GetClip(ctx, clip.Hash)
				if err != nil {
					t.Fatal(err)
				}
				encoded.Clip.Hash = clipAt("ready-again/encoded.mp4", "clip", clips.Commercial, 30_000).Hash
				encoded.Path = "ready-again/encoded.mp4"
				if err := s.ReplaceClipIdentity(ctx, clip.Hash, encoded); err != nil {
					t.Fatal(err)
				}
				clip = encoded
			}
			if !tc.onAir {
				if n, err := s.HoldClips(ctx, []string{clip.Path}, later); err != nil || n != 1 {
					t.Fatalf("HoldClips = %d, %v", n, err)
				}
			}

			err := publish(clip.Hash, tc.run, tc.placement, later)
			event, found, getErr := s.GetFillerReadyEvent(ctx, clip.Hash)
			if getErr != nil || !found {
				t.Fatalf("ready event found=%v, %v", found, getErr)
			}
			if tc.onAir {
				if !errors.Is(err, filler.ErrReadyStale) || event.AcquisitionID != "run-1" {
					t.Fatalf("publishing over a clip on air = %v, event %+v; want it refused and the event kept", err, event)
				}
				return
			}
			if err != nil {
				t.Fatalf("publish again: %v", err)
			}
			if event.AcquisitionID != tc.run || event.Placement != tc.placement {
				t.Fatalf("ready event = %+v, want it to name download %q and placement %q", event, tc.run, tc.placement)
			}
			if got, err := s.GetClip(ctx, clip.Hash); err != nil || got.Held || got.Placement != tc.placement {
				t.Fatalf("clip = %+v, %v; want it on air as %q", got, err, tc.placement)
			}
			if !tc.reencoded {
				return
			}
			// The file it was encoded from is added again, under the hash the re-encode left.
			original := Clip{Clip: clipAt("ready-again/clip.mp4", "clip", clips.Commercial, 30_000), UpdatedAt: later}
			original.Source, original.Held = source, true
			if err := s.UpsertClip(ctx, original); err != nil {
				t.Fatal(err)
			}
			if err := publish(original.Hash, "run-2", clips.PlacementBreakBody, later); err != nil {
				t.Fatalf("publish the original beside its re-encode: %v", err)
			}
			for hash, run := range map[string]string{clip.Hash: tc.run, original.Hash: "run-2"} {
				if event, found, err := s.GetFillerReadyEvent(ctx, hash); err != nil || !found || event.AcquisitionID != run {
					t.Errorf("ready event of %s = %+v, %v, %v; want it kept and naming %q", hash, event, found, err, run)
				}
			}
		})
	}
}
