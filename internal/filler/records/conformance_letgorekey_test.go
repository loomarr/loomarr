package records

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/enrichment"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/research"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/media/defects"
)

// An ad added back as its original encodes to the bytes it aired as before Loomarr let it go, so its
// re-key lands on the hash the old row still holds (#5129). The live clip takes it over, with every
// kind of record that is unique to a clip on both sides, whichever way the re-key is made.
func testClipIdentityReplacementOntoLetGoClip(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	now := time.Unix(1_900_000_000, 0).UTC()
	const letGoRun, secondRun = "let-go-run", "second-run"
	measured := func(hash string) defects.Record {
		r := defects.Readings{Version: defects.MeasurementVersion, Width: 640, Height: 480, Frames: 40, BlurMean: 4}
		a := defects.Assess(r, 1991)
		verdict, reason := defects.Decide(a, nil)
		return defects.Record{ClipHash: hash, Readings: r, Era: 1991, Assessment: a,
			Verdict: verdict, VerdictReason: reason, MeasuredAt: now}
	}
	replace := map[string]func(context.Context, Combined, string, Clip) error{
		"re-encoded": func(ctx context.Context, s Combined, old string, c Clip) error {
			return s.ReplaceClipIdentity(ctx, old, c)
		},
		"re-encoded on air": func(ctx context.Context, s Combined, old string, c Clip) error {
			return s.ReplaceAiringClip(ctx, old, c, measured(c.Hash))
		},
		"conditioned piece": func(ctx context.Context, s Combined, old string, c Clip) error {
			return s.CommitConditioningPublication(ctx, asset.ConditioningPublication{
				State: "pending", Owner: strings.Repeat("a", 32), SourceHash: old, TargetHash: c.Hash,
			}, c)
		},
	}
	t.Run("a split reel keeps its row", func(t *testing.T) {
		s := newStore(t)
		ctx := context.Background()
		saveAcquisitionRun(t, s, letGoRun)
		reel := clipAt("reel.mp4", "Reel", clips.Commercial, 900_000)
		reel.IsComposite = true
		live := clipAt("live.mp4", "Live", clips.Commercial, 900_000)
		for _, c := range []clips.Clip{reel, live} {
			if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
			ClipHash: reel.Hash, AcquisitionID: letGoRun, Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone,
			Disposition: pipelinestate.DispositionComplete, EnrolledAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		if retired, err := s.RetireSettledReel(ctx, reel.Hash, now); err != nil || !retired {
			t.Fatalf("RetireSettledReel = %v, %v", retired, err)
		}
		if err := s.MarkFilesMoved(ctx, reel.Hash, now); err != nil {
			t.Fatal(err)
		}
		encoded := Clip{Clip: live, UpdatedAt: now}
		encoded.Hash, encoded.Path = reel.Hash, reel.Path
		if err := s.ReplaceClipIdentity(ctx, live.Hash, encoded); err == nil {
			t.Fatal("a re-key took the hash of a split reel, whose pieces name it")
		}
		if got, err := s.GetClip(ctx, reel.Hash); err != nil || !got.IsComposite {
			t.Fatalf("reel = %+v, %v; want it as it was", got.Clip, err)
		}
	})
	for how, rekey := range replace {
		for _, run := range []string{"", secondRun} {
			name := how + ", added by hand"
			if run != "" {
				name = how + ", downloaded again"
			}
			t.Run(name, func(t *testing.T) {
				s := newStore(t)
				ctx := context.Background()
				saveAcquisitionRun(t, s, letGoRun)
				saveAcquisitionRun(t, s, secondRun)

				// add catalogues a clip with a row in every table that keeps one set of rows per clip.
				add := func(hash, run string, d pipelinestate.Disposition, tag string) Clip {
					t.Helper()
					c := sampleClip(hash, "Soda Splash 1991", clips.Commercial, 1991, clips.Kids, tag)
					c.Hash, c.Path, c.UpdatedAt = hash, clipPathFor(hash), now
					if err := s.UpsertClip(ctx, c); err != nil {
						t.Fatal(err)
					}
					if err := s.SetClipTags(ctx, hash, []string{tag}); err != nil {
						t.Fatal(err)
					}
					if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
						ClipHash: hash, AcquisitionID: run, Stage: pipelinestate.StageTranscode,
						Status: pipelinestate.StatusRunning, Disposition: d, EnrolledAt: now, UpdatedAt: now,
					}); err != nil {
						t.Fatal(err)
					}
					if err := s.UpsertClipFingerprint(ctx, hash, "creative-test", frames(1, 2, 3)); err != nil {
						t.Fatal(err)
					}
					if err := s.UpsertClipDefects(ctx, measured(hash)); err != nil {
						t.Fatal(err)
					}
					if err := s.UpsertSplitProposal(ctx, splitjob.SplitProposal{ID: "p-" + hash, ClipHash: hash, CreatedAt: now}); err != nil {
						t.Fatal(err)
					}
					if _, _, err := s.ApplyFillerEnrichment(ctx, enrichment.State{
						ClipHash: hash, Axis: enrichment.AxisRole, Status: enrichment.StatusComplete,
						Value: enrichment.Value{Text: "commercial"},
						Evidence: enrichment.Evidence{Kind: enrichment.EvidenceItem, Reference: "item.title", Confidence: 100,
							Producer: enrichment.DeterministicProducer, ProducerVersion: enrichment.DeterministicProducerVersion,
							ObservedAt: now},
					}, now); err != nil {
						t.Fatal(err)
					}
					if _, err := s.ReserveFillerResearchWebRequest(ctx, "2026-11", research.WebProviderBrave, 50, research.WebAttempt{
						ClipHash: hash, InputRevision: 2, AdapterVersion: "web-v1:brave", ReservedAt: now,
					}); err != nil {
						t.Fatal(err)
					}
					if _, err := s.RecordClipPlay(ctx, "ch-"+hash, hash, now.Add(-time.Hour), now); err != nil {
						t.Fatal(err)
					}
					return c
				}
				gone := add("encoded-bytes", letGoRun, pipelinestate.DispositionReady, "cereal")
				firstRun, err := s.GetAcquisitionRun(ctx, letGoRun, now)
				if err != nil {
					t.Fatal(err)
				}
				download := acquisition.Artifact{
					ID: "first-download", AcquisitionID: letGoRun, SourceID: firstRun.SourceID, Provider: "archive",
					SourceURL: "https://archive.example/details/one", RemoteID: "one", MediaPath: "one.mp4",
					MediaSHA256: strings.Repeat("a", 64), MediaBytes: 42, ClipHash: gone.Hash,
					State: acquisition.ArtifactConsumed, CompletedAt: now, UpdatedAt: now,
				}
				if err := s.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{download}); err != nil {
					t.Fatal(err)
				}
				if retired, err := s.RetireReadyClip(ctx, gone.Hash, now); err != nil || !retired {
					t.Fatalf("RetireReadyClip = %v, %v", retired, err)
				}
				live := add("original-bytes", run, pipelinestate.DispositionRunning, "toys")
				encoded := live
				encoded.Hash, encoded.Path, encoded.UpdatedAt = gone.Hash, gone.Path, now.Add(time.Hour)

				// Upkeep has still to move the old files, and the live clip's would go with them.
				if err := rekey(ctx, s, live.Hash, encoded); err == nil {
					t.Fatal("a re-key took the hash of a clip whose files are still to be moved")
				}
				if _, err := s.GetClip(ctx, live.Hash); err != nil {
					t.Fatalf("a refused re-key moved the clip: %v", err)
				}
				if row, found, err := s.GetClipPipeline(ctx, gone.Hash); err != nil || !found || !row.OwesFileMove() {
					t.Fatalf("a refused re-key changed the clip let go: %+v, found=%v err=%v", row, found, err)
				}

				if err := s.MarkFilesMoved(ctx, gone.Hash, now); err != nil {
					t.Fatal(err)
				}
				if err := rekey(ctx, s, live.Hash, encoded); err != nil {
					t.Fatalf("re-key onto a clip let go: %v", err)
				}

				if _, err := s.GetClip(ctx, live.Hash); err == nil {
					t.Error("the clip is still under its old identity too")
				}
				got, err := s.GetClip(ctx, encoded.Hash)
				if err != nil {
					t.Fatal(err)
				}
				if !got.RemovedAt.IsZero() || got.Path != encoded.Path || got.PlayCount != 2 {
					t.Errorf("clip = %+v; want it present with both clips' plays", got.Clip)
				}
				if paths, err := s.LiveClipPaths(ctx); err != nil || paths[encoded.Hash] == "" {
					t.Errorf("LiveClipPaths = %v, %v; want the clip in it", paths, err)
				}
				row, found, err := s.GetClipPipeline(ctx, encoded.Hash)
				if err != nil || !found || row.AcquisitionID != run || !row.FilesDeletedAt.IsZero() ||
					row.Disposition != pipelinestate.DispositionRunning {
					t.Errorf("pipeline row = %+v, found=%v err=%v; want the live clip's", row, found, err)
				}
				if proposals, err := s.ListSplitProposals(ctx); err != nil || len(proposals) != 1 || proposals[0].ID != "p-"+live.Hash {
					t.Errorf("split proposals = %+v, %v; want only the live clip's", proposals, err)
				}
				// The first download still blocks fetching the ad again, and only a clip nobody
				// downloaded is out of its reach.
				if after, found, err := s.AcquisitionArtifactForClip(ctx, "", encoded.Hash); err != nil || !found || after.ID != download.ID {
					t.Errorf("artifact = %+v, found=%v err=%v; want the first download kept", after, found, err)
				}
				standing, err := s.ListLetGoClips(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if back := standing[encoded.Hash].State == pipelinestate.LetGoAddedBack; back != (run == "") || (run != "" && len(standing) != 0) {
					t.Errorf("standing = %v; want the clip marked as added back only when nobody downloaded it", standing)
				}

				// The mark follows the clip through a later re-encode.
				again := encoded
				again.Hash, again.Path = "encoded-again", clipPathFor("encoded-again")
				if err := s.ReplaceClipIdentity(ctx, encoded.Hash, again); err != nil {
					t.Fatal(err)
				}
				if standing, err = s.ListLetGoClips(ctx); err != nil || (standing[again.Hash].State == pipelinestate.LetGoAddedBack) != (run == "") {
					t.Errorf("standing after a later re-key = %v, %v", standing, err)
				}
			})
		}
	}
}
