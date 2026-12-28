package records

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// A pending conditioned target may be reconstructed by Sync before the source row is re-keyed.
// The store adopts that exact held row and moves the source-owned graph in one transaction; the
// same operation then recognizes the target-only post-rekey state after a process restart.
func testConditioningPublicationCommit(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_634_000, 0).UTC()

	source := sampleClip("conditioning-source", "Reviewed child", clips.Commercial, 1993, clips.Kids, "food")
	source.ParentHash = "retained-parent"
	source.Transcript = "source-owned transcript"
	source.UpdatedAt = now
	if err := s.UpsertClip(ctx, source); err != nil {
		t.Fatal(err)
	}
	saveFillerSources(t, s, "youtube:ads")
	run := acquisition.AcquisitionRun{
		ID: "conditioning-acquisition", Trigger: acquisition.TriggerSource, SourceID: "youtube:ads",
		Status: acquisition.RunSuccess, Requested: 1, Fetched: 1,
		StartedAt: now, CompletedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertAcquisitionRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	artifact := acquisition.Artifact{
		ID: "conditioning-artifact", AcquisitionID: run.ID, SourceID: run.SourceID,
		Provider: "youtube", SourceURL: "https://www.youtube.com/watch?v=conditioning-artifact",
		RemoteID: "conditioning-artifact", MediaPath: source.Path,
		MediaSHA256: strings.Repeat("b", 64), MediaBytes: 84, ClipHash: source.Hash,
		State: acquisition.ArtifactConsumed, CompletedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{artifact}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
		ClipHash: source.Hash, Stage: pipelinestate.StageTranscode, Status: pipelinestate.StatusRunning,
		Disposition: pipelinestate.DispositionRunning, EnrolledAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	target := source
	target.Hash = "conditioning-target"
	target.Path = clipPathFor(target.Hash)
	target.DurationMs = 30_033
	target.Quality = "480p"
	target.TunarrProgramID = ""
	reconstructed := target
	reconstructed.Name = "reconstructed from sidecar"
	reconstructed.Held = true
	reconstructed.Transcript = ""
	if err := s.UpsertClip(ctx, reconstructed); err != nil {
		t.Fatal(err)
	}
	publication := asset.ConditioningPublication{
		State: "pending", Owner: "0123456789abcdef0123456789abcdef",
		SourceHash: source.Hash, TargetHash: target.Hash,
	}
	if err := s.CommitConditioningPublication(ctx, publication, target); err != nil {
		t.Fatalf("adopt reconstructed target: %v", err)
	}
	if _, err := s.GetClip(ctx, source.Hash); !errors.Is(err, ErrNotFound) {
		t.Fatalf("source identity survived adoption: %v", err)
	}
	got, err := s.GetClip(ctx, target.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != source.Name || got.Transcript != source.Transcript || got.Held != source.Held {
		t.Fatalf("adopted target did not inherit source ownership: %+v", got)
	}
	if got.Path != target.Path || got.DurationMs != target.DurationMs || got.Quality != target.Quality {
		t.Fatalf("adopted target lost transformed facts: %+v", got)
	}
	if pipeline, found, err := s.GetClipPipeline(ctx, target.Hash); err != nil || !found || pipeline.Stage != pipelinestate.StageTranscode {
		t.Fatalf("adopted target pipeline = %+v, found=%v err=%v", pipeline, found, err)
	}
	gotArtifact, found, err := s.AcquisitionArtifactForClip(ctx, target.Path, target.Hash)
	if err != nil || !found || gotArtifact.ID != artifact.ID || gotArtifact.ClipHash != target.Hash {
		t.Fatalf("adopted target provenance = %+v, found=%v err=%v", gotArtifact, found, err)
	}
	if err := s.CommitConditioningPublication(ctx, publication, got); err != nil {
		t.Fatalf("recognize post-rekey target: %v", err)
	}
}

// A sidecar's pending publication owns exactly one source/target pair. Any malformed marker or
// catalog shape outside the three recovery states must leave both the source graph and any
// reconstructed target untouched for review; guessing which row to retire would lose evidence.
func testConditioningPublicationFailsClosed(t *testing.T, newStore NewStoreFunc) {
	for _, tc := range []struct {
		name          string
		mutateMarker  func(*asset.ConditioningPublication, *Clip)
		mutateSource  func(*Clip)
		mutateTarget  func(*Clip)
		withTargetRow bool
		heldTarget    bool
	}{
		{
			name: "owner is absent",
			mutateMarker: func(publication *asset.ConditioningPublication, _ *Clip) {
				publication.Owner = ""
			},
		},
		{
			name: "marker target differs from staged target",
			mutateMarker: func(publication *asset.ConditioningPublication, _ *Clip) {
				publication.TargetHash = "other-conditioned-target"
			},
		},
		{
			name: "marker collapses source and target ownership",
			mutateMarker: func(publication *asset.ConditioningPublication, _ *Clip) {
				publication.TargetHash = publication.SourceHash
			},
		},
		{
			name: "source no longer matches staged lineage",
			mutateSource: func(source *Clip) {
				source.ParentHash = "different-retained-parent"
			},
		},
		{
			name:          "target exists without Sync quarantine",
			withTargetRow: true,
		},
		{
			name:          "held target does not match pending evidence",
			withTargetRow: true,
			heldTarget:    true,
			mutateTarget: func(target *Clip) {
				target.Path = "wrong/conditioned-target.mp4"
			},
		},
		{
			name:          "target-only state is not exact",
			withTargetRow: true,
			heldTarget:    true,
			mutateSource: func(source *Clip) {
				source.Hash = "absent-conditioning-source"
			},
			mutateTarget: func(target *Clip) {
				target.Held = true
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			ctx := context.Background()
			now := time.Unix(1_900_634_100, 0).UTC()

			source := sampleClip("conditioning-ambiguous-source", "Reviewed child", clips.Commercial, 1993, clips.Kids, "food")
			source.ParentHash = "retained-parent"
			source.UpdatedAt = now
			target := source
			target.Hash = "conditioning-ambiguous-target"
			target.Path = clipPathFor(target.Hash)
			target.DurationMs = 30_033
			target.Quality = "480p"
			publication := asset.ConditioningPublication{
				State: "pending", Owner: "0123456789abcdef0123456789abcdef",
				SourceHash: source.Hash, TargetHash: target.Hash,
			}
			if tc.mutateMarker != nil {
				tc.mutateMarker(&publication, &target)
			}
			if tc.mutateSource != nil {
				tc.mutateSource(&source)
			}
			if source.Hash != publication.SourceHash {
				// The target-only state deliberately does not install a source catalog row.
			} else if err := s.UpsertClip(ctx, source); err != nil {
				t.Fatal(err)
			}
			if source.Hash == publication.SourceHash {
				if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
					ClipHash: publication.SourceHash, Stage: pipelinestate.StageTranscode, Status: pipelinestate.StatusRunning,
					Disposition: pipelinestate.DispositionRunning, EnrolledAt: now, UpdatedAt: now,
				}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.withTargetRow {
				reconstructed := target
				reconstructed.Held = tc.heldTarget
				if tc.mutateTarget != nil {
					tc.mutateTarget(&reconstructed)
				}
				if err := s.UpsertClip(ctx, reconstructed); err != nil {
					t.Fatal(err)
				}
			}

			if err := s.CommitConditioningPublication(ctx, publication, target); !errors.Is(err, ErrConditioningPublicationMismatch) {
				t.Fatalf("CommitConditioningPublication error = %v, want ErrConditioningPublicationMismatch", err)
			}
			if source.Hash == publication.SourceHash {
				got, err := s.GetClip(ctx, publication.SourceHash)
				if err != nil || got.Hash != source.Hash || got.ParentHash != source.ParentHash || got.Path != source.Path {
					t.Fatalf("ambiguous publication changed source evidence: %+v, %v", got, err)
				}
				if pipeline, found, err := s.GetClipPipeline(ctx, publication.SourceHash); err != nil || !found || pipeline.Stage != pipelinestate.StageTranscode {
					t.Fatalf("ambiguous publication lost source reference: %+v, found=%v, err=%v", pipeline, found, err)
				}
			}
			if tc.withTargetRow {
				got, err := s.GetClip(ctx, target.Hash)
				if err != nil || got.Held != tc.heldTarget {
					t.Fatalf("ambiguous publication changed reconstructed target: %+v, %v", got, err)
				}
			}
		})
	}
}

func testClipPipelineOverview(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	rows := []pipelinestate.ClipPipeline{
		{ClipHash: "due", Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusQueued,
			Disposition: pipelinestate.DispositionRunning, NextRun: now.Add(-time.Minute)},
		{ClipHash: "active", Stage: pipelinestate.StageTranscode, Status: pipelinestate.StatusRunning,
			Disposition: pipelinestate.DispositionRunning},
		{ClipHash: "backoff", Stage: pipelinestate.StageVision, Status: pipelinestate.StatusFailed,
			Disposition: pipelinestate.DispositionRunning, NextRun: now.Add(time.Hour)},
		{ClipHash: "deferred", Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
			Disposition: pipelinestate.DispositionRunning, NextRun: now.Add(time.Hour)},
		{ClipHash: "review", Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone,
			Disposition: pipelinestate.DispositionReview},
		{ClipHash: "ready", Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone,
			Disposition: pipelinestate.DispositionReady},
		{ClipHash: "complete", Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone,
			Disposition: pipelinestate.DispositionComplete},
		{ClipHash: "rejected", Stage: pipelinestate.StageTranscode, Status: pipelinestate.StatusFailed,
			Disposition: pipelinestate.DispositionRejected, RejectReason: pipelinestate.ReasonUnplayable},
		{ClipHash: "dismissed", Stage: pipelinestate.StageVision, Status: pipelinestate.StatusDone,
			Disposition: pipelinestate.DispositionDismissed},
	}
	for i := range rows {
		rows[i].EnrolledAt, rows[i].UpdatedAt = now, now
		if err := s.UpsertClipPipeline(ctx, rows[i]); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.PipelineOverview(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	want := pipelinestate.PipelineOverview{
		Runnable: 1, InProgress: 1, Scheduled: 2, NeedsDecision: 1,
		Ready: 1, Complete: 1, Rejected: 1, Dismissed: 1, Recoverable: 1,
	}
	if got != want {
		t.Fatalf("PipelineOverview() = %+v, want %+v", got, want)
	}
}

func testClipPipelineRetry(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	clip := clipAt("retry/failed.mp4", "Failed encode", clips.Commercial, 30_000)
	if err := s.UpsertClip(ctx, Clip{Clip: clip, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetClipsRemoved(ctx, []string{clip.Path}, now); err != nil {
		t.Fatal(err)
	}
	failed := pipelinestate.ClipPipeline{
		ClipHash: clip.Hash, Stage: pipelinestate.StageTranscode, Status: pipelinestate.StatusFailed,
		Disposition: pipelinestate.DispositionRejected, RejectReason: pipelinestate.ReasonUnplayable,
		Attempts: filler.MaxAttempts, EnrolledAt: now, UpdatedAt: now,
	}
	if err := s.UpsertClipPipeline(ctx, failed); err != nil {
		t.Fatal(err)
	}
	retry := failed
	retry.Status, retry.Disposition, retry.Attempts = pipelinestate.StatusQueued, pipelinestate.DispositionRunning, 0
	retry.RejectReason, retry.ForceRun, retry.UpdatedAt = "", true, now.Add(time.Minute)
	if err := s.RetryClipPipeline(ctx, failed, retry, true); err != nil {
		t.Fatal(err)
	}
	if err := s.RetryClipPipeline(ctx, failed, retry, true); !errors.Is(err, filler.ErrPipelineNotRetryable) {
		t.Fatalf("stale retry = %v, want ErrPipelineNotRetryable", err)
	}
	got, err := s.GetClip(ctx, clip.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if !got.RemovedAt.IsZero() || !got.Held {
		t.Fatalf("restored clip = removed:%v held:%v, want present and held", got.RemovedAt, got.Held)
	}
	row, found, err := s.GetClipPipeline(ctx, clip.Hash)
	if err != nil || !found || row.Status != pipelinestate.StatusQueued || row.Disposition != pipelinestate.DispositionRunning || !row.ForceRun {
		t.Fatalf("retry row = %+v found=%v err=%v", row, found, err)
	}
}

// testClipPipelineRetireRejected pins decision 12 of #3838 (#3855): a clip Loomarr fetched and
// rejected a week ago is reaped and its row marked files-deleted in one transaction, and nothing
// else is: a recent reject, a hand-added clip and a pinned clip all stay.
func testClipPipelineRetireRejected(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	week := now.Add(-7 * 24 * time.Hour)
	reject := func(name, acquisition string, rejectedAt time.Time) Clip {
		t.Helper()
		c := clipAt("reject/"+name+".mp4", name, clips.Commercial, 30_000)
		c.Held = true
		if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: rejectedAt}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
			ClipHash: c.Hash, AcquisitionID: acquisition, Stage: pipelinestate.StageTranscode,
			Status: pipelinestate.StatusFailed, Disposition: pipelinestate.DispositionRejected,
			RejectReason: pipelinestate.ReasonUnplayable, Attempts: filler.MaxAttempts,
			EnrolledAt: rejectedAt, UpdatedAt: rejectedAt,
		}); err != nil {
			t.Fatal(err)
		}
		return Clip{Clip: c}
	}
	saveAcquisitionRun(t, s, "run-1")
	old := reject("old", "run-1", week.Add(-time.Hour))
	recent := reject("recent", "run-1", week.Add(time.Hour))
	byHand := reject("by-hand", "", week.Add(-time.Hour))
	pinned := reject("pinned", "run-1", week.Add(-time.Hour))
	// Rejected long ago, but its clip row changed since (a restore writes it): that write wins.
	touched := reject("touched", "run-1", week.Add(-time.Hour))
	touched.Name = "touched, renamed"
	if err := s.UpsertClip(ctx, Clip{Clip: touched.Clip, UpdatedAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	channel := sampleChannel("pins-a-reject", 712, now)
	channel.Policy.Filler = &schedule.FillerSelection{Pinned: []string{pinned.Hash}}
	if _, err := s.SaveChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		clip Clip
		want bool
	}{{old, true}, {recent, false}, {byHand, false}, {pinned, false}, {touched, false}, {old, false}} {
		got, err := s.RetireRejectedClip(ctx, tc.clip.Hash, week, now)
		if err != nil || got != tc.want {
			t.Fatalf("RetireRejectedClip(%s) = %v, %v; want %v", tc.clip.Name, got, err, tc.want)
		}
	}

	got, err := s.GetClip(ctx, old.Hash)
	if err != nil {
		t.Fatal(err)
	}
	live, err := s.LiveClipPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, stillLive := live[old.Hash]; got.RemovedAt.IsZero() || stillLive {
		t.Fatalf("retired clip removed=%v live=%v, want removed and reaped", got.RemovedAt, stillLive)
	}
	if _, kept := live[recent.Hash]; !kept {
		t.Fatal("a recent reject was reaped")
	}
	row, _, err := s.GetClipPipeline(ctx, old.Hash)
	if err != nil || !row.FilesDeletedAt.Equal(now) || row.RejectReason != pipelinestate.ReasonUnplayable {
		t.Fatalf("retired row = %+v, %v; want files deleted at %v with its reason kept", row, err, now)
	}
	// A runner write carrying the row as it was read before the retire cannot clear the mark.
	stale := row
	stale.FilesDeletedAt, stale.UpdatedAt = time.Time{}, now.Add(time.Minute)
	if err := s.UpsertClipPipeline(ctx, stale); err != nil {
		t.Fatal(err)
	}
	if row, _, _ = s.GetClipPipeline(ctx, old.Hash); !row.FilesDeletedAt.Equal(now) {
		t.Fatalf("files_deleted_at after a stale runner write = %v, want %v", row.FilesDeletedAt, now)
	}
	retry := row
	retry.Status, retry.Disposition, retry.RejectReason = pipelinestate.StatusQueued, pipelinestate.DispositionRunning, ""
	if err := s.RetryClipPipeline(ctx, row, retry, true); err == nil {
		t.Fatal("a retry restored a clip whose files were deleted")
	}
	overview, err := s.PipelineOverview(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	// Five rejects remain in the audit count; the retired one is no longer recoverable.
	if overview.Rejected != 5 || overview.Recoverable != 4 {
		t.Fatalf("overview = %+v, want 5 rejected and 4 recoverable", overview)
	}
}

// testClipPipelineRetireReady pins decision 13 of #3838 (#3855): a full budget may evict a clip
// Loomarr fetched that is on air, taking it off the catalog and marking its row files-deleted in one
// transaction, and may evict nothing else: a hand-added clip, a pinned one, a held one, a composite
// and one already let go all stay.
func testClipPipelineRetireReady(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	ready := func(name, acquisition string, mutate func(*clips.Clip)) Clip {
		t.Helper()
		c := clipAt("ready/"+name+".mp4", name, clips.Commercial, 30_000)
		if mutate != nil {
			mutate(&c)
		}
		if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: now.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
			ClipHash: c.Hash, AcquisitionID: acquisition, Stage: pipelinestate.StageFinish,
			Status: pipelinestate.StatusDone, Disposition: pipelinestate.DispositionReady,
			EnrolledAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		return Clip{Clip: c}
	}
	saveAcquisitionRun(t, s, "run-1")
	fetched := ready("fetched", "run-1", nil)
	byHand := ready("by-hand", "", nil)
	pinned := ready("pinned", "run-1", nil)
	held := ready("held", "run-1", func(c *clips.Clip) { c.Held = true })
	composite := ready("composite", "run-1", func(c *clips.Clip) { c.IsComposite = true })
	channel := sampleChannel("pins-a-ready-clip", 713, now)
	channel.Policy.Filler = &schedule.FillerSelection{Pinned: []string{pinned.Hash}}
	if _, err := s.SaveChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		clip Clip
		want bool
	}{{fetched, true}, {byHand, false}, {pinned, false}, {held, false}, {composite, false}, {fetched, false}} {
		got, err := s.RetireReadyClip(ctx, tc.clip.Hash, now)
		if err != nil || got != tc.want {
			t.Fatalf("RetireReadyClip(%s) = %v, %v; want %v", tc.clip.Name, got, err, tc.want)
		}
	}
	if got, err := s.RetireReadyClip(ctx, "no-such-clip", now); err != nil || got {
		t.Fatalf("RetireReadyClip(unknown) = %v, %v; want false", got, err)
	}

	got, err := s.GetClip(ctx, fetched.Hash)
	if err != nil {
		t.Fatal(err)
	}
	live, err := s.LiveClipPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, stillLive := live[fetched.Hash]; got.RemovedAt.IsZero() || stillLive {
		t.Fatalf("evicted clip removed=%v live=%v, want removed and reaped", got.RemovedAt, stillLive)
	}
	for _, kept := range []Clip{byHand, pinned, held, composite} {
		if _, ok := live[kept.Hash]; !ok {
			t.Errorf("%s was reaped", kept.Name)
		}
	}
	row, _, err := s.GetClipPipeline(ctx, fetched.Hash)
	if err != nil || !row.FilesDeletedAt.Equal(now) || row.Disposition != pipelinestate.DispositionReady {
		t.Fatalf("evicted row = %+v, %v; want files deleted at %v and the row otherwise as it was", row, err, now)
	}
	// A runner write carrying the row as it was read before the eviction cannot clear the mark.
	stale := row
	stale.FilesDeletedAt, stale.UpdatedAt = time.Time{}, now.Add(time.Minute)
	if err := s.UpsertClipPipeline(ctx, stale); err != nil {
		t.Fatal(err)
	}
	if row, _, _ = s.GetClipPipeline(ctx, fetched.Hash); !row.FilesDeletedAt.Equal(now) {
		t.Fatalf("files_deleted_at after a stale runner write = %v, want %v", row.FilesDeletedAt, now)
	}
	// The on-air list no longer holds it.
	onAir, err := s.ListClips(ctx, clipstore.ClipFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range onAir {
		if c.Hash == fetched.Hash {
			t.Fatal("the evicted clip is still in the on-air catalog")
		}
	}
}

// testClipPipeline covers the per-clip ingest pipeline's state (§10 V51b) on BOTH backends: the
// ladder round-trip, the work-list's due/terminal filtering and total order, lazy enrolment, and —
// the property the whole table exists for — that a folder re-scan cannot touch it.
func testClipPipeline(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	ctx := context.Background()
	s := newStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	clip := clipAt("a/b/one.mp4", "One", clips.Commercial, 30_000)
	if err := s.UpsertClip(ctx, Clip{Clip: clip, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	// --- Lazy enrolment: a catalogued clip with no row is work waiting to be picked up. ---
	missing, err := s.ListClipsWithoutPipeline(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 1 || missing[0].Hash != clip.Hash {
		t.Fatalf("ListClipsWithoutPipeline = %+v, want just %s", missing, clip.Hash)
	}

	p := pipelinestate.ClipPipeline{
		ClipHash: clip.Hash, Stage: pipelinestate.StageVision, Status: pipelinestate.StatusRunning,
		Progress: 40, Disposition: pipelinestate.DispositionRunning,
		Attempts: 1, ForceRun: true, NextRun: now, EnrolledAt: now, UpdatedAt: now,
		PreparationAttempt: 2, PreparationStartedAt: now.Add(-5 * time.Minute),
		PreparationStartReason: pipelinestate.PreparationStartedByRestart, PreparationProgress: 61,
		StageQueuedAt: now.Add(-2 * time.Minute), StageStartedAt: now.Add(-time.Minute),
		Stages: []pipelinestate.StageRecord{
			{Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusDone, StartedAt: now.Add(-4 * time.Minute), At: now},
			{Stage: pipelinestate.StageTranscribe, Status: pipelinestate.StatusSkipped, Note: "the description already says enough", At: now},
		},
	}
	if err := s.UpsertClipPipeline(ctx, p); err != nil {
		t.Fatal(err)
	}

	// Enrolled clips drop out of the enrolment list — otherwise every pass would re-enrol
	// everything and reset the catalog to the start of the pipeline.
	if again, aerr := s.ListClipsWithoutPipeline(ctx, 10); aerr != nil || len(again) != 0 {
		t.Fatalf("an enrolled clip is still listed as missing: %+v (%v)", again, aerr)
	}

	got, found, err := s.GetClipPipeline(ctx, clip.Hash)
	if err != nil || !found {
		t.Fatalf("GetClipPipeline = (%+v, %v, %v)", got, found, err)
	}
	if got.Stage != pipelinestate.StageVision || got.Status != pipelinestate.StatusRunning || got.Progress != 40 || got.Attempts != 1 {
		t.Errorf("header round-trip lost fields: %+v", got)
	}
	if !got.ForceRun {
		t.Error("pipeline round-trip lost the explicit rerun marker")
	}
	if got.PreparationAttempt != 2 || got.PreparationProgress != 61 ||
		got.PreparationStartReason != pipelinestate.PreparationStartedByRestart ||
		!got.PreparationStartedAt.Equal(p.PreparationStartedAt) || !got.StageQueuedAt.Equal(p.StageQueuedAt) ||
		!got.StageStartedAt.Equal(p.StageStartedAt) || !got.Stages[0].StartedAt.Equal(p.Stages[0].StartedAt) {
		t.Errorf("preparation evidence round-trip lost fields: %+v", got)
	}
	// The LADDER is what the Incoming tab renders as history — including WHY a stage was skipped.
	// A skip with no note reads as "nothing happened", which is a different and false claim.
	if len(got.Stages) != 2 || got.Stages[1].Status != pipelinestate.StatusSkipped ||
		got.Stages[1].Note != "the description already says enough" {
		t.Errorf("ladder round-trip = %+v", got.Stages)
	}
	preparation, err := s.ListPreparationWork(ctx, pipelinestate.PipelineFilter{Dispositions: []pipelinestate.Disposition{pipelinestate.DispositionRunning}, Limit: 1})
	if err != nil || len(preparation) != 1 || preparation[0].Pipeline.ClipHash != clip.Hash || preparation[0].DurationMs != 30_000 {
		t.Fatalf("ListPreparationWork = %+v, err=%v", preparation, err)
	}

	// --- An absent row is ordinary, not an error. An un-enrolled clip is the common case. ---
	if _, ok, gerr := s.GetClipPipeline(ctx, "no-such-clip"); gerr != nil || ok {
		t.Errorf("GetClipPipeline(missing) = (%v, %v), want (false, nil)", ok, gerr)
	}

	// --- The work list: due, non-terminal, oldest first. ---
	work, err := s.ListPipelineWork(ctx, now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(work) != 1 || work[0].ClipHash != clip.Hash {
		t.Fatalf("work list = %+v, want the running clip", work)
	}
	// ⚠ A row backing off is NOT due. Without this the retry schedule is decorative: a failing
	// stage would be re-run on the very next pass, which is the "retried at full cost forever"
	// behaviour the backoff was added to stop.
	future := p
	future.NextRun = now.Add(time.Hour)
	if err := s.UpsertClipPipeline(ctx, future); err != nil {
		t.Fatal(err)
	}
	if backed, berr := s.ListPipelineWork(ctx, now, 10); berr != nil || len(backed) != 0 {
		t.Errorf("a backing-off row was returned as due: %+v (%v)", backed, berr)
	}

	// ⚠ A TERMINAL row is never work again, whatever its schedule says. `review` counts as
	// terminal here: the pipeline has done all it can and is waiting on a person, so re-running
	// the ladder would burn Whisper and vision calls on a clip whose only missing input is a
	// human decision.
	for _, d := range []pipelinestate.Disposition{
		pipelinestate.DispositionReview, pipelinestate.DispositionReady, pipelinestate.DispositionComplete, pipelinestate.DispositionRejected,
	} {
		term := p
		term.Disposition = d
		term.NextRun = now.Add(-time.Hour) // overdue on purpose
		if err := s.UpsertClipPipeline(ctx, term); err != nil {
			t.Fatal(err)
		}
		if w, werr := s.ListPipelineWork(ctx, now, 10); werr != nil || len(w) != 0 {
			t.Errorf("disposition %q was returned as work: %+v (%v)", d, w, werr)
		}
	}

	// --- The rejected read model carries the CODE and the measured detail. ---
	rej := p
	rej.Disposition = pipelinestate.DispositionRejected
	rej.RejectReason = pipelinestate.ReasonTooShort
	rej.RejectDetail = "8.2s; floor is 10s"
	if err := s.UpsertClipPipeline(ctx, rej); err != nil {
		t.Fatal(err)
	}
	rejected, err := s.ListClipPipelines(ctx, pipelinestate.PipelineFilter{
		Dispositions: []pipelinestate.Disposition{pipelinestate.DispositionRejected},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rejected) != 1 || rejected[0].RejectReason != pipelinestate.ReasonTooShort ||
		rejected[0].RejectDetail != "8.2s; floor is 10s" {
		t.Fatalf("rejected read model = %+v — the code AND the measured fact must both survive", rejected)
	}

	// --- ⚠ THE property this table exists for. ---
	//
	// `clips` is a synced CACHE: the folder scan re-upserts every file it finds. Pipeline state
	// records that ~341s of Whisper and a paid vision call have ALREADY been spent. If a re-scan
	// could touch these rows, one sync would re-run the whole catalog through the whole pipeline
	// and re-spend the money — which is precisely the class of failure `UpsertClip`'s DO UPDATE
	// omission list defends against by hand, one table over. Here it is structural: the scan does
	// not know this table exists.
	rescan := Clip{Clip: clip, UpdatedAt: now.Add(time.Minute)}
	if err := s.UpsertClip(ctx, rescan); err != nil {
		t.Fatal(err)
	}
	after, found, err := s.GetClipPipeline(ctx, clip.Hash)
	if err != nil || !found {
		t.Fatalf("a re-scan DELETED the pipeline row (%v, %v)", found, err)
	}
	if after.Stage != rej.Stage || after.Disposition != rej.Disposition ||
		after.RejectReason != rej.RejectReason || len(after.Stages) != len(rej.Stages) {
		t.Errorf("a re-scan altered pipeline state: %+v, want %+v", after, rej)
	}

	// --- ⚠ The other side of that independence: the PRUNE must take the rows with it. ---
	//
	// The sibling table has no foreign key, deliberately, so it survives a `clips` rebuild. The
	// price is that nothing else will ever clean it up — and an orphan row is not inert. It stays
	// in the work list, `advance` cannot find its clip, and it is re-tombstoned as "no longer in
	// the catalog" on every pass, forever. `DeleteClipsNotIn` is the one place clips disappear in
	// bulk, so it is the one place that has to prune them.
	//
	// A second clip is enrolled first, so the assertion distinguishes "pruned the orphan" from
	// "emptied the table".
	keeper := clipAt("c/d/two.mp4", "Two", clips.Commercial, 30_000)
	if err := s.UpsertClip(ctx, Clip{Clip: keeper, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	kept := pipelinestate.ClipPipeline{
		ClipHash: keeper.Hash, Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionRunning, EnrolledAt: now, UpdatedAt: now,
	}
	if err := s.UpsertClipPipeline(ctx, kept); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteClipsNotIn(ctx, []string{keeper.Hash}); err != nil {
		t.Fatal(err)
	}
	if _, orphan, oerr := s.GetClipPipeline(ctx, clip.Hash); oerr != nil || orphan {
		t.Errorf("the pruned clip's pipeline row survived (found=%v, %v) — it would be worked forever", orphan, oerr)
	}
	if _, stillThere, kerr := s.GetClipPipeline(ctx, keeper.Hash); kerr != nil || !stillThere {
		t.Errorf("the prune took a LIVE clip's pipeline row with it (found=%v, %v)", stillThere, kerr)
	}
}

// The ordinary scan upsert cannot release a hold, even when its caller supplies held=false. An
// unknown role is not rejected at this boundary; terminal readiness owns its Placement. A released
// composite of an unknown role stays out of playback.
func testFillerHeldClipUpsertAndCompositeRelease(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 9, 13, 2, 0, 0, 0, time.UTC)
	hash := strings.Repeat("8", 64)
	if err := s.UpsertClip(ctx, Clip{Clip: clips.Clip{
		Hash: hash, Path: "88/88/" + hash + ".mp4", Name: "Held candidate", Role: clips.Unclassified,
		DurationMs: 30_000, Held: true,
	}, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	clip, err := s.GetClip(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	unheld := clip
	unheld.Held = false
	if err := s.UpsertClip(ctx, unheld); err != nil {
		t.Fatalf("ordinary upsert rejected descriptive unclassified state: %v", err)
	}
	clip, err = s.GetClip(ctx, hash)
	if err != nil || !clip.Held {
		t.Fatalf("ordinary upsert released hold = %+v, err = %v", clip, err)
	}
	if err := s.SetClipComposite(ctx, hash, true, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReleaseCompositeHolds(ctx, []string{clip.Path}, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	playable, err := s.ListClips(ctx, ClipFilter{Hashes: []string{hash}, IncludeComposites: true})
	if err != nil || len(playable) != 0 {
		t.Fatalf("released composite became playable despite not_playable placement: %+v, err=%v", playable, err)
	}
}

func testFillerTerminalReadyTransaction(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, time.September, 13, 18, 0, 0, 0, time.UTC)
	hash := strings.Repeat("7", 64)
	if err := s.UpsertClip(ctx, Clip{Clip: clips.Clip{
		Hash: hash, Path: "77/77/" + hash + ".mp4", Name: "Unknown enrolled clip",
		Role: clips.Unclassified, Source: "archive:classic_tv_commercials", Held: true,
		DurationMs: 30_000,
	}, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	saveAcquisitionRun(t, s, "acquisition-1")
	current := pipelinestate.ClipPipeline{
		ClipHash: hash, AcquisitionID: "acquisition-1", Stage: pipelinestate.StageFinish,
		Status: pipelinestate.StatusRunning, Progress: 100, Disposition: pipelinestate.DispositionRunning,
		EnrolledAt: at, UpdatedAt: at,
	}
	for _, stage := range pipelinestate.StageOrder[:len(pipelinestate.StageOrder)-1] {
		current.Stages = append(current.Stages, pipelinestate.StageRecord{Stage: stage, Status: pipelinestate.StatusDone, At: at})
	}
	if err := s.UpsertClipPipeline(ctx, current); err != nil {
		t.Fatal(err)
	}
	settled := current
	settled.Status = pipelinestate.StatusDone
	settled.Disposition = pipelinestate.DispositionReady
	settled.NextRun = time.Time{}
	settled.Stages = append(settled.Stages, pipelinestate.StageRecord{Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone, At: at})
	event := filler.ReadyEvent{
		ID: "ready:" + hash, ClipHash: hash, AcquisitionID: current.AcquisitionID,
		Enrollment: filler.Enrollment{Kind: filler.EnrollmentAcquisition, Reference: current.AcquisitionID},
		Placement:  clips.PlacementBreakBody, CreatedAt: at,
	}
	commit := filler.ReadyCommit{Event: event, Pipeline: settled}
	if err := s.CommitFillerReady(ctx, commit); err != nil {
		t.Fatal(err)
	}
	clip, err := s.GetClip(ctx, hash)
	if err != nil || clip.Held || clip.Placement != clips.PlacementBreakBody || clip.Role != clips.Unclassified {
		t.Fatalf("ready clip = %+v, err = %v", clip, err)
	}
	row, found, err := s.GetClipPipeline(ctx, hash)
	if err != nil || !found || row.Disposition != pipelinestate.DispositionReady || row.Status != pipelinestate.StatusDone {
		t.Fatalf("ready pipeline = %+v, found=%t err=%v", row, found, err)
	}
	gotEvent, found, err := s.GetFillerReadyEvent(ctx, hash)
	if err != nil || !found || gotEvent.ID != event.ID || gotEvent.Placement != clips.PlacementBreakBody ||
		gotEvent.Enrollment != event.Enrollment {
		t.Fatalf("ready event = %+v, found=%t err=%v", gotEvent, found, err)
	}
	playable, err := s.ListClips(ctx, ClipFilter{Hashes: []string{hash}})
	if err != nil || len(playable) != 1 {
		t.Fatalf("ready unknown-role clip is not playable: %+v, err=%v", playable, err)
	}
	if err := s.CommitFillerReady(ctx, commit); err != nil {
		t.Fatalf("exact ready retry was not idempotent: %v", err)
	}

	// A deliberate restart retains the Ready event but puts the clip back on hold and
	// returns its conveyor to running. Reaching the terminal rung again must reapply publication;
	// treating the old event as proof that the current row is already settled leaves the clip at
	// score/running forever while every pass reports success.
	restartedAt := at.Add(time.Minute)
	if n, err := s.HoldClips(ctx, []string{"77/77/" + hash + ".mp4"}, restartedAt); err != nil || n != 1 {
		t.Fatalf("hold ready clip for restart = %d, %v", n, err)
	}
	restarted := current
	restarted.Attempts = 2
	restarted.ForceRun = true
	restarted.PreparationAttempt = 2
	restarted.PreparationStartedAt = restartedAt
	restarted.PreparationStartReason = pipelinestate.PreparationStartedByRestart
	restarted.StageQueuedAt = restartedAt
	restarted.StageStartedAt = restartedAt
	restarted.UpdatedAt = restartedAt
	if err := s.UpsertClipPipeline(ctx, restarted); err != nil {
		t.Fatal(err)
	}
	republished := commit
	republished.Pipeline.Attempts = restarted.Attempts
	republished.Pipeline.PreparationAttempt = restarted.PreparationAttempt
	republished.Pipeline.PreparationStartedAt = restarted.PreparationStartedAt
	republished.Pipeline.PreparationStartReason = restarted.PreparationStartReason
	republished.Pipeline.StageQueuedAt = restarted.StageQueuedAt
	republished.Pipeline.StageStartedAt = restarted.StageStartedAt
	republished.Pipeline.UpdatedAt = restartedAt.Add(time.Second)
	if err := s.CommitFillerReady(ctx, republished); err != nil {
		t.Fatalf("publish after a completed restart: %v", err)
	}
	republishedClip, err := s.GetClip(ctx, hash)
	if err != nil || republishedClip.Held || republishedClip.Placement != clips.PlacementBreakBody {
		t.Fatalf("restarted clip was not republished = %+v, err=%v", republishedClip, err)
	}
	republishedRow, found, err := s.GetClipPipeline(ctx, hash)
	if err != nil || !found || republishedRow.Disposition != pipelinestate.DispositionReady ||
		republishedRow.Status != pipelinestate.StatusDone || republishedRow.PreparationAttempt != 2 {
		t.Fatalf("restarted conveyor was not settled = %+v, found=%t err=%v", republishedRow, found, err)
	}
	unchangedEvent, found, err := s.GetFillerReadyEvent(ctx, hash)
	if err != nil || !found || unchangedEvent.CreatedAt != event.CreatedAt {
		t.Fatalf("restart rewrote a Ready event nothing about has changed = %+v, found=%t err=%v", unchangedEvent, found, err)
	}

	staleHash := strings.Repeat("6", 64)
	if err := s.UpsertClip(ctx, Clip{Clip: clips.Clip{
		Hash: staleHash, Path: "66/66/" + staleHash + ".mp4", Name: "No pipeline",
		Role: clips.Unclassified, Source: "test-folder", Held: true, DurationMs: 30_000,
	}, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	stale := commit
	stale.Event.ID = "ready:" + staleHash
	stale.Event.ClipHash = staleHash
	stale.Event.AcquisitionID = ""
	stale.Event.Enrollment = filler.Enrollment{Kind: filler.EnrollmentSource, Reference: "test-folder"}
	stale.Pipeline.ClipHash = staleHash
	stale.Pipeline.AcquisitionID = ""
	if err := s.CommitFillerReady(ctx, stale); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing conveyor error = %v, want not found", err)
	}
	staleClip, err := s.GetClip(ctx, staleHash)
	if err != nil || !staleClip.Held || staleClip.Placement != clips.PlacementNotPlayable {
		t.Fatalf("failed ready transaction changed clip = %+v, err=%v", staleClip, err)
	}
	if _, found, err := s.GetFillerReadyEvent(ctx, staleHash); err != nil || found {
		t.Fatalf("failed ready transaction recorded event, found=%t err=%v", found, err)
	}

	// A caller cannot publish a fabricated completed ladder over a row whose header still looks
	// current. The transaction compares every persisted prior rung before changing any table.
	driftHash := strings.Repeat("5", 64)
	if err := s.UpsertClip(ctx, Clip{Clip: clips.Clip{
		Hash: driftHash, Path: "55/55/" + driftHash + ".mp4", Name: "Drifted ladder",
		Role: clips.Unclassified, Source: "archive:classic_tv_commercials", Held: true,
		DurationMs: 30_000,
	}, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	driftedCurrent := current
	driftedCurrent.ClipHash = driftHash
	driftedCurrent.Stages = append([]pipelinestate.StageRecord(nil), current.Stages...)
	driftedCurrent.Stages[0].Note = "the persisted probe evidence changed"
	if err := s.UpsertClipPipeline(ctx, driftedCurrent); err != nil {
		t.Fatal(err)
	}
	driftedCommit := commit
	driftedCommit.Event.ID = "ready:" + driftHash
	driftedCommit.Event.ClipHash = driftHash
	driftedCommit.Pipeline.ClipHash = driftHash
	if err := s.CommitFillerReady(ctx, driftedCommit); !errors.Is(err, filler.ErrReadyStale) {
		t.Fatalf("drifted ladder error = %v, want ErrReadyStale", err)
	}
	driftedClip, err := s.GetClip(ctx, driftHash)
	if err != nil || !driftedClip.Held || driftedClip.Placement != clips.PlacementNotPlayable {
		t.Fatalf("drifted transaction changed clip = %+v, err=%v", driftedClip, err)
	}
	if _, found, err := s.GetFillerReadyEvent(ctx, driftHash); err != nil || found {
		t.Fatalf("drifted transaction recorded event, found=%t err=%v", found, err)
	}
}
