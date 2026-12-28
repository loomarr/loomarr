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
		chained   bool // whether a third clip was published under the re-encode's hash and has left it
		onAir     bool
	}{
		"put back by hand after a download":            {run: "", placement: clips.PlacementBreakBody},
		"cut from a reel found to be fetched":          {run: "run-2", placement: clips.PlacementBreakBody},
		"in another place in the break":                {run: "run-1", placement: clips.PlacementBookend},
		"as a re-encode with a new hash":               {run: "run-1", placement: clips.PlacementBreakBody, reencoded: true},
		"as a re-encode onto a hash another clip left": {run: "run-1", placement: clips.PlacementBreakBody, reencoded: true, chained: true},
		"still on air": {run: "", placement: clips.PlacementBreakBody, onAir: true},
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

			// published files a clip at path and publishes it.
			published := func(path string) Clip {
				t.Helper()
				c := Clip{Clip: clipAt(path, "clip", clips.Commercial, 30_000), UpdatedAt: at}
				c.Source, c.Held = source, true
				if err := s.UpsertClip(ctx, c); err != nil {
					t.Fatal(err)
				}
				if err := publish(c.Hash, "run-1", clips.PlacementBreakBody, at); err != nil {
					t.Fatal(err)
				}
				return c
			}
			reencode := func(hash, path string) Clip {
				t.Helper()
				encoded, err := s.GetClip(ctx, hash)
				if err != nil {
					t.Fatal(err)
				}
				encoded.Clip.Hash, encoded.Path = clipAt(path, "clip", clips.Commercial, 30_000).Hash, path
				if err := s.ReplaceClipIdentity(ctx, hash, encoded); err != nil {
					t.Fatal(err)
				}
				return encoded
			}
			if tc.chained {
				reencode(published("ready-again/encoded.mp4").Hash, "ready-again/third.mp4")
			}
			clip := published("ready-again/clip.mp4")
			if tc.reencoded {
				clip = reencode(clip.Hash, "ready-again/encoded.mp4")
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
			events := map[string]string{original.Hash: "run-2"}
			if !tc.chained {
				events[clip.Hash] = tc.run // its event takes its own hash's id, which nothing else holds
			}
			for hash, run := range events {
				if event, found, err := s.GetFillerReadyEvent(ctx, hash); err != nil || !found || event.AcquisitionID != run {
					t.Errorf("ready event of %s = %+v, %v, %v; want it kept and naming %q", hash, event, found, err, run)
				}
			}
		})
	}
}
