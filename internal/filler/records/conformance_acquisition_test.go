package records

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

func testFillerAcquisitionRuns(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	saveFillerSources(t, s, "archive:classic", "archive:vault")
	older := acquisition.AcquisitionRun{
		ID: "acq-old", Trigger: acquisition.TriggerScheduled, SourceID: "archive:classic",
		Status: acquisition.RunRunning, Requested: 3, StartedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
	}
	newer := acquisition.AcquisitionRun{
		ID: "acq-new", Trigger: acquisition.TriggerPull, SourceID: "archive:vault", PullID: "pull-7",
		Status: acquisition.RunSuccess, Requested: 4, Fetched: 2, Skipped: 1, Failed: 1,
		StartedAt: now.Add(-time.Minute), CompletedAt: now, UpdatedAt: now,
	}
	// Establish the pull-bound run through the same durable approval boundary.
	approval := acquisition.Pull{ID: newer.PullID, Status: acquisition.PullPending, CreatedAt: newer.StartedAt,
		Plan: []acquisition.PullPlanRow{{SourceID: "archive:vault"}, {SourceID: "archive:vault"}, {SourceID: "archive:vault"}, {SourceID: "archive:vault"}}}
	if err := s.UpsertPull(ctx, approval); err != nil {
		t.Fatal(err)
	}
	approval.Status, approval.DecidedAt = acquisition.PullApproved, newer.StartedAt
	initial := acquisition.AcquisitionRun{ID: newer.ID, Trigger: newer.Trigger, SourceID: newer.SourceID, PullID: newer.PullID, Status: acquisition.RunQueued, Requested: newer.Requested, StartedAt: newer.StartedAt, UpdatedAt: newer.StartedAt}
	if err := s.CommitPullApproval(ctx, approval, initial); err != nil {
		t.Fatal(err)
	}
	for _, run := range []acquisition.AcquisitionRun{older, newer} {
		if err := s.UpsertAcquisitionRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	queued := acquisition.AcquisitionRun{
		ID: "acq-queued", Trigger: acquisition.TriggerManual, Status: acquisition.RunQueued,
		Requested: 1, StartedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour),
	}
	if err := s.UpsertAcquisitionRun(ctx, queued); err != nil {
		t.Fatal(err)
	}
	pipelines := []pipelinestate.ClipPipeline{
		{ClipHash: "preparing", AcquisitionID: newer.ID, Stage: pipelinestate.StageVision, Status: pipelinestate.StatusRunning,
			Disposition: pipelinestate.DispositionRunning, EnrolledAt: now, UpdatedAt: now},
		{ClipHash: "review", AcquisitionID: newer.ID, Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone,
			Disposition: pipelinestate.DispositionReview, EnrolledAt: now, UpdatedAt: now},
		{ClipHash: "ready", AcquisitionID: newer.ID, Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone,
			Disposition: pipelinestate.DispositionReady, EnrolledAt: now, UpdatedAt: now},
		{ClipHash: "rejected", AcquisitionID: newer.ID, Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusFailed,
			Disposition: pipelinestate.DispositionRejected, EnrolledAt: now, UpdatedAt: now},
	}
	for _, row := range pipelines {
		if err := s.UpsertClipPipeline(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	// #749: "ready" was downloaded for a coverage gap and "rejected" was split out of it, so both
	// count toward that gap; "review" was an unsteered download of the same run.
	for _, a := range []acquisition.Artifact{
		{ID: "gap-art", ClipHash: "ready", Gap: "era:1990-1999", MediaPath: "ready.mp4"},
		{ID: "plain-art", ClipHash: "review", MediaPath: "review.mp4"},
	} {
		a.AcquisitionID, a.Provider, a.SourceURL = newer.ID, "archive", "https://archive.org/details/"+a.ID
		a.MediaSHA256, a.MediaBytes, a.State, a.CompletedAt, a.UpdatedAt = strings.Repeat("d", 64), 1, acquisition.ArtifactConsumed, now, now
		if err := s.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{a}); err != nil {
			t.Fatal(err)
		}
	}
	split := sampleClip("rejected", "rejected.mp4", clips.Commercial, 1994, clips.General, "")
	split.ParentHash = "ready"
	if err := s.UpsertClip(ctx, split); err != nil {
		t.Fatal(err)
	}

	runs, err := s.ListAcquisitionRuns(ctx, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != newer.ID {
		t.Fatalf("latest acquisition = %+v, want only %s", runs, newer.ID)
	}
	wantOutcome := acquisition.Outcome{Enrolled: 4, Preparing: 1, NeedsDecision: 1, Ready: 1, Rejected: 1}
	if runs[0].Outcome != wantOutcome {
		t.Fatalf("outcome = %+v, want %+v", runs[0].Outcome, wantOutcome)
	}
	if runs[0].PullID != "pull-7" || runs[0].Fetched != 2 || !runs[0].CompletedAt.Equal(now) {
		t.Fatalf("run facts did not round-trip: %+v", runs[0])
	}
	wantYield := []acquisition.GapYield{{Gap: "era:1990-1999", Downloads: 1,
		Outcome: acquisition.Outcome{Enrolled: 2, Ready: 1, Rejected: 1}}}
	if !reflect.DeepEqual(runs[0].GapYield, wantYield) {
		t.Fatalf("gap yield = %+v, want %+v", runs[0].GapYield, wantYield)
	}

	newer.Status, newer.Error, newer.UpdatedAt = acquisition.RunError, "catalogue failed", now.Add(time.Minute)
	if err := s.UpsertAcquisitionRun(ctx, newer); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetAcquisitionRun(ctx, newer.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != acquisition.RunError || got.Error != "catalogue failed" || got.Outcome != wantOutcome {
		t.Fatalf("updated acquisition = %+v", got)
	}
	if _, err := s.GetAcquisitionRun(ctx, "missing", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing acquisition = %v, want ErrNotFound", err)
	}

	recoveredAt := now.Add(2 * time.Minute)
	if n, err := s.RecoverInterruptedAcquisitionRuns(ctx, recoveredAt); err != nil || n != 2 {
		t.Fatalf("recover interrupted = %d, %v; want two queued/running runs", n, err)
	}
	for _, id := range []string{older.ID, queued.ID} {
		run, err := s.GetAcquisitionRun(ctx, id, recoveredAt)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status != acquisition.RunError || run.Error == "" || !run.CompletedAt.Equal(recoveredAt) {
			t.Fatalf("recovered %s = %+v", id, run)
		}
	}
	terminal, err := s.GetAcquisitionRun(ctx, newer.ID, recoveredAt)
	if err != nil {
		t.Fatal(err)
	}
	if terminal.UpdatedAt.Equal(recoveredAt) {
		t.Fatal("startup recovery rewrote an already-terminal acquisition")
	}
}

func testFillerAcquisitionArtifacts(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	saveFillerSources(t, s, "archive:classic")
	run := acquisition.AcquisitionRun{
		ID: "acq-manifest", Trigger: acquisition.TriggerSource, SourceID: "archive:classic",
		Status: acquisition.RunRunning, Requested: 2, StartedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertAcquisitionRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	artifacts := []acquisition.Artifact{
		{
			ID: "artifact-one", AcquisitionID: run.ID, SourceID: run.SourceID,
			Provider: "youtube", SourceURL: "https://youtube.com/watch?v=artifact-one", RemoteID: "artifact-one",
			StagingPath: ".loomarr-acquisitions/acq-manifest/one.mp4", MediaPath: "one.mp4",
			SidecarPath: "one.info.json", MediaSHA256: strings.Repeat("a", 64), MediaBytes: 42,
			ProviderArchiveEntry: "youtube artifact-one", ProviderArchiveCommitted: true,
			Gap:   "era:1990-1999", // #749: which coverage gap this download was for
			State: acquisition.ArtifactStaged, CompletedAt: now, UpdatedAt: now,
		},
		{
			ID: "artifact-two", AcquisitionID: run.ID, SourceID: run.SourceID,
			Provider: "archive", SourceURL: "https://archive.org/details/two", RemoteID: "two",
			StagingPath: ".loomarr-acquisitions/acq-manifest/two.mp4", MediaPath: "two.mp4",
			SidecarPath: "two.info.json", MediaSHA256: strings.Repeat("b", 64), MediaBytes: 84,
			State: acquisition.ArtifactPublished, CompletedAt: now, UpdatedAt: now,
		},
	}
	if err := s.UpsertAcquisitionArtifacts(ctx, artifacts); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListRecoverableAcquisitionArtifactsAfter(ctx, acquisition.ArtifactCursor{UpdatedAt: now, ID: artifacts[0].ID}, 10)
	if err != nil || len(page) != 1 || page[0].ID != artifacts[1].ID {
		t.Fatalf("recoverable page after first artifact = %+v, %v", page, err)
	}
	got, found, err := s.AcquisitionArtifactForClip(ctx, "one.mp4", "")
	if err != nil || !found || got != artifacts[0] {
		t.Fatalf("artifact by path = %+v, %v, %v; want %+v", got, found, err, artifacts[0])
	}
	artifacts[0].ClipHash = strings.Repeat("c", 64)
	artifacts[0].MediaPath = "aa/bb/" + artifacts[0].ClipHash + ".mp4"
	artifacts[0].State = acquisition.ArtifactConsumed
	artifacts[0].UpdatedAt = now.Add(time.Minute)
	if err := s.UpsertAcquisitionArtifacts(ctx, artifacts[:1]); err != nil {
		t.Fatal(err)
	}
	got, found, err = s.AcquisitionArtifactForClip(ctx, "elsewhere.mp4", artifacts[0].ClipHash)
	if err != nil || !found || got != artifacts[0] {
		t.Fatalf("artifact by clip hash = %+v, %v, %v; want %+v", got, found, err, artifacts[0])
	}
	recoverable, err := s.ListRecoverableAcquisitionArtifacts(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recoverable) != 1 || recoverable[0].ID != artifacts[1].ID {
		t.Fatalf("recoverable artifacts = %+v, want only published artifact", recoverable)
	}
	remoteStates, err := s.ListAcquisitionRemoteStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if remoteStates[(acquisition.RemoteIdentity{Provider: "youtube", SourceID: run.SourceID, RemoteID: "artifact-one"}).Key()] != acquisition.RemoteCatalogued ||
		remoteStates[(acquisition.RemoteIdentity{Provider: "archive", SourceID: run.SourceID, RemoteID: "two"}).Key()] != acquisition.RemoteQueued {
		t.Fatalf("remote acquisition states = %v", remoteStates)
	}
	runs, err := s.ListAcquisitionRuns(ctx, 10, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].Artifacts.Consumed != 1 || runs[0].Artifacts.Published != 1 {
		t.Fatalf("run artifact outcome = %+v", runs)
	}

	invalid := artifacts[1]
	invalid.ID = "invalid"
	invalid.MediaPath = "../escape.mp4"
	if err := s.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{invalid}); err == nil {
		t.Fatal("invalid manifest reached persistence")
	}
}

// A download counts once from the moment it is queued until its clip is ready or refused, toward the
// gap it was for. A piece cut from a reel counts toward the reel's gap.
func testClipsOnTheWay(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	const gap = "era:1994"
	at := now
	want := func(when string, want map[string]int) {
		t.Helper()
		got, err := s.ClipsOnTheWay(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: on the way = %v, want %v", when, got, want)
		}
	}
	want("an empty store", map[string]int{})

	saveFillerSources(t, s, "archive:classic")
	run := acquisition.AcquisitionRun{ID: "acq", Trigger: acquisition.TriggerSource, SourceID: "archive:classic",
		Status: acquisition.RunQueued, Requested: 6, StartedAt: now, UpdatedAt: now,
		Planned: map[string]int{"": 2, gap: 2, "other:1994": 1, "role:bumper": 1}}
	save := func(run acquisition.AcquisitionRun) {
		t.Helper()
		if err := s.UpsertAcquisitionRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	save(run)
	want("queued", run.Planned)
	if got, err := s.GetAcquisitionRun(ctx, run.ID, now); err != nil || !reflect.DeepEqual(got.Planned, run.Planned) {
		t.Fatalf("run was queued with %v (err %v), want %v", got.Planned, err, run.Planned)
	}

	artifact := func(id, gap, clip string, state acquisition.ArtifactState) {
		t.Helper()
		if err := s.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{{
			ID: id, AcquisitionID: run.ID, SourceID: run.SourceID, Provider: "archive", RemoteID: id,
			SourceURL: "https://archive.org/details/" + id, MediaPath: id + ".mp4", ClipHash: clip, Gap: gap,
			StagingPath: ".loomarr-acquisitions/acq/" + id + ".mp4", SidecarPath: id + ".info.json",
			MediaSHA256: strings.Repeat("a", 64), MediaBytes: 1, State: state, CompletedAt: now, UpdatedAt: now,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	artifact("steered", gap, "", acquisition.ArtifactStaged)
	artifact("reel", "other:1994", "", acquisition.ArtifactPublished)
	artifact("plain", "", "", acquisition.ArtifactPublished)
	run.Status = acquisition.RunRunning
	save(run)
	want("three of six downloaded", run.Planned)

	run.Status, run.Fetched, run.Failed, run.CompletedAt = acquisition.RunSuccess, 3, 3, now
	save(run)
	want("three of six failed", map[string]int{"": 1, gap: 1, "other:1994": 1})
	enrol := func(hash string, disposition pipelinestate.Disposition) {
		t.Helper()
		if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{ClipHash: hash, AcquisitionID: run.ID,
			Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusQueued, Disposition: disposition,
			EnrolledAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ hash, parent string }{{"steered", ""}, {"reel", ""}, {"piece-1", "reel"}, {"piece-2", "reel"}} {
		clip := sampleClip(c.hash, c.hash, clips.Commercial, 1994, clips.General, "")
		clip.ParentHash = c.parent
		if err := s.UpsertClip(ctx, clip); err != nil {
			t.Fatal(err)
		}
	}
	artifact("steered", gap, "steered", acquisition.ArtifactConsumed)
	artifact("reel", "other:1994", "reel", acquisition.ArtifactConsumed)
	enrol("steered", pipelinestate.DispositionRunning)
	enrol("reel", pipelinestate.DispositionReady)
	enrol("piece-1", pipelinestate.DispositionRunning)
	enrol("piece-2", pipelinestate.DispositionRunning)
	want("being prepared", map[string]int{"": 1, gap: 1, "other:1994": 2})

	enrol("steered", pipelinestate.DispositionReady)
	enrol("piece-1", pipelinestate.DispositionRejected)
	if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{ClipHash: "steered-by-hand",
		Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusQueued, Disposition: pipelinestate.DispositionRunning,
		EnrolledAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	want("one ready, one refused, and a clip nobody downloaded", map[string]int{"": 1, "other:1994": 1})

	at = now.Add(25 * time.Hour)
	want("a day later, with a download intake left in place", map[string]int{"other:1994": 1})
}

func testInteractiveOperations(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_100_000, 0).UTC()

	split := InteractiveOperation{
		ID: "split-1", Kind: InteractiveOperationFillerSplit, Subject: "clip-hash",
		Status: InteractiveOperationRunning, StartedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertInteractiveOperation(ctx, split); err != nil {
		t.Fatal(err)
	}
	split.Status = InteractiveOperationSuccess
	split.CompletedAt, split.UpdatedAt = now.Add(time.Minute), now.Add(time.Minute)
	if err := s.UpsertInteractiveOperation(ctx, split); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetInteractiveOperation(ctx, split.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != split {
		t.Fatalf("split operation = %+v, want %+v", got, split)
	}

	pull := InteractiveOperation{
		ID: "pull-1", Kind: InteractiveOperationLLMPull, Subject: "qwen3:8b",
		Status: InteractiveOperationRunning, Percent: 42, Completed: 420, Total: 1000,
		StartedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second),
	}
	if err := s.UpsertInteractiveOperation(ctx, pull); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetInteractiveOperation(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing operation = %v, want ErrNotFound", err)
	}

	recoveredAt := now.Add(2 * time.Minute)
	if n, err := s.RecoverInterruptedInteractiveOperations(ctx, recoveredAt); err != nil || n != 1 {
		t.Fatalf("recover operations = %d, %v; want one running pull", n, err)
	}
	recovered, err := s.GetInteractiveOperation(ctx, pull.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Status != InteractiveOperationError || recovered.Error == "" || !recovered.CompletedAt.Equal(recoveredAt) {
		t.Fatalf("recovered pull = %+v", recovered)
	}
	terminal, err := s.GetInteractiveOperation(ctx, split.ID)
	if err != nil {
		t.Fatal(err)
	}
	if terminal != split {
		t.Fatalf("recovery rewrote terminal split = %+v, want %+v", terminal, split)
	}
}
