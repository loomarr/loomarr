package records

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
)

// testClipPipelineRetireSettledReel pins #4421: a split reel Loomarr fetched is let go once every
// piece cut from it is settled, in one transaction that reaps the row and marks its files deleted.
// A reel added by hand, one with a proposal left, one with a piece still running or waiting on a
// person, and one already let go all stay. The reaped row survives a sync that no longer finds its
// file, so every piece's parent_hash still resolves.
func testClipPipelineRetireSettledReel(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	add := func(name, parent string, composite bool, acquisition string, d pipelinestate.Disposition) string {
		t.Helper()
		c := clipAt("reels/"+name+".mp4", name, clips.Commercial, 30_000)
		c.IsComposite, c.ParentHash = composite, parent
		if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: now.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if d != "" {
			if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
				ClipHash: c.Hash, AcquisitionID: acquisition, Stage: pipelinestate.StageFinish,
				Status: pipelinestate.StatusDone, Disposition: d,
				EnrolledAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
			}); err != nil {
				t.Fatal(err)
			}
		}
		return c.Hash
	}
	reel := func(name, acquisition string) string {
		return add(name, "", true, acquisition, pipelinestate.DispositionComplete)
	}

	for _, run := range []string{"run-1", "run-2", "run-3", "run-4", "run-5", "run-6", "run-7"} {
		saveAcquisitionRun(t, s, run)
	}
	settled := reel("settled", "run-1")
	onAir := add("settled-on-air", settled, false, "run-1", pipelinestate.DispositionReady)
	add("settled-dropped", settled, false, "run-1", pipelinestate.DispositionRejected)
	add("settled-dismissed", settled, false, "run-1", pipelinestate.DispositionDismissed)

	running := reel("running", "run-2")
	add("running-piece", running, false, "run-2", pipelinestate.DispositionRunning)
	review := reel("review", "run-3")
	add("review-piece", review, false, "run-3", pipelinestate.DispositionReview)
	unenrolled := reel("unenrolled", "run-4")
	add("unenrolled-piece", unenrolled, false, "", "")
	byHand := reel("by-hand", "")
	proposed := reel("proposed", "run-5")
	if err := s.UpsertSplitProposal(ctx, splitjob.SplitProposal{
		ID: "left-over", ClipHash: proposed, CreatedAt: now,
		Segments: []split.Segment{{StartMs: 0, EndMs: 10_000, Name: "leftover"}},
	}); err != nil {
		t.Fatal(err)
	}
	// A piece already taken off the catalog will never be worked again, so it holds nothing.
	removedPiece := reel("removed-piece", "run-6")
	gone := add("removed-piece-running", removedPiece, false, "run-6", pipelinestate.DispositionRunning)
	goneClip, err := s.GetClip(ctx, gone)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetClipsRemoved(ctx, []string{goneClip.Path}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	// A composite still on the belt is not settled however its pieces stand.
	onBelt := add("on-belt", "", true, "run-7", pipelinestate.DispositionReview)

	listed, err := s.ListSettledReels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(listed)
	want := []string{removedPiece, settled}
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		t.Fatalf("ListSettledReels = %v, want %v", listed, want)
	}

	for _, tc := range []struct {
		name, hash string
		want       bool
	}{
		{"settled", settled, true}, {"running", running, false}, {"review", review, false},
		{"unenrolled", unenrolled, false}, {"by hand", byHand, false}, {"proposed", proposed, false},
		{"on the belt", onBelt, false}, {"a piece", onAir, false}, {"settled again", settled, false},
	} {
		got, err := s.RetireSettledReel(ctx, tc.hash, now)
		if err != nil || got != tc.want {
			t.Fatalf("RetireSettledReel(%s) = %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
	if got, err := s.RetireSettledReel(ctx, "no-such-clip", now); err != nil || got {
		t.Fatalf("RetireSettledReel(unknown) = %v, %v; want false", got, err)
	}

	row, _, err := s.GetClipPipeline(ctx, settled)
	if err != nil {
		t.Fatal(err)
	}
	if !row.FilesDeletedAt.Equal(now) || row.Disposition != pipelinestate.DispositionComplete {
		t.Fatalf("let-go row = %+v, want complete with files deleted at %v", row, now)
	}
	live, err := s.LiveClipPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, stillLive := live[settled]; stillLive {
		t.Error("the let-go reel is still live, want it reaped")
	}
	if listed, err = s.ListSettledReels(ctx); err != nil || slices.Contains(listed, settled) {
		t.Fatalf("after the retire, ListSettledReels = %v (%v); want the let-go reel gone from it", listed, err)
	}

	// A sync that no longer finds the reel's file keeps its row, and the pieces keep theirs.
	var keep []string
	for hash := range live {
		keep = append(keep, hash)
	}
	if _, err := s.DeleteClipsNotIn(ctx, keep); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetClip(ctx, settled)
	if err != nil {
		t.Fatalf("the let-go reel's row was pruned: %v", err)
	}
	if !got.RemovedAt.IsZero() || !got.IsComposite {
		t.Fatalf("let-go reel = removed %v composite %v, want present and composite", got.RemovedAt, got.IsComposite)
	}
	piece, err := s.GetClip(ctx, onAir)
	if err != nil || piece.ParentHash != settled || !piece.RemovedAt.IsZero() {
		t.Fatalf("the reel's piece = %+v, %v; want it on air with its parent", piece, err)
	}
}

// testClipPipelineRetireUncutReel pins #5126: a held reel whose split was given up on is let go
// together with its proposal, in one transaction. Every refusal keeps the proposal, which is what a
// retry resumes from.
func testClipPipelineRetireUncutReel(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	gaveUp := now.Add(-time.Hour)
	saveAcquisitionRun(t, s, "run")
	type reel struct {
		held        bool
		acquisition string
		state       pipelinestate.Disposition
		proposedAt  time.Time
	}
	fetched := reel{held: true, acquisition: "run", state: pipelinestate.DispositionComplete, proposedAt: gaveUp.Add(-time.Hour)}
	add := func(name string, r reel) string {
		t.Helper()
		c := clipAt("uncut/"+name+".mp4", name, clips.Commercial, 30_000)
		c.IsComposite, c.Held = true, r.held
		if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: gaveUp}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
			ClipHash: c.Hash, AcquisitionID: r.acquisition, Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone,
			Disposition: r.state, EnrolledAt: gaveUp, UpdatedAt: gaveUp,
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertSplitProposal(ctx, splitjob.SplitProposal{
			ID: "proposal-" + name, ClipHash: c.Hash, CreatedAt: r.proposedAt,
			Segments: []split.Segment{{StartMs: 0, EndMs: 10_000, Name: "cut"}},
		}); err != nil {
			t.Fatal(err)
		}
		return c.Hash
	}
	with := func(change func(*reel)) reel {
		r := fetched
		change(&r)
		return r
	}
	claim := func(name string, expires time.Time) {
		t.Helper()
		if _, err := s.AcquireSplitProposalClaim(ctx, "proposal-"+name, "token", gaveUp, expires); err != nil {
			t.Fatal(err)
		}
	}

	uncut := add("uncut", fetched)
	abandoned := add("abandoned claim", fetched)
	claim("abandoned claim", now.Add(-time.Minute))
	claimed := add("claimed", fetched)
	claim("claimed", now.Add(time.Minute))
	busy := add("busy", fetched)
	piece := clipAt("uncut/piece.mp4", "piece", clips.Commercial, 30_000)
	piece.ParentHash = busy
	if err := s.UpsertClip(ctx, Clip{Clip: piece, UpdatedAt: gaveUp}); err != nil {
		t.Fatal(err)
	}
	// A person asked for one to be split again after it was given up on, and for another before.
	asked := func(name string, at time.Time) string {
		t.Helper()
		hash := add(name, fetched)
		if err := s.UpsertInteractiveOperation(ctx, InteractiveOperation{
			ID: "split-" + name, Kind: InteractiveOperationFillerSplit, Subject: hash,
			Status: InteractiveOperationRunning, StartedAt: at, UpdatedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
		return hash
	}
	askedSince := asked("asked since", gaveUp.Add(time.Minute))
	askedBefore := asked("asked before", gaveUp.Add(-time.Minute))
	removed := add("removed", fetched)
	removedClip, err := s.GetClip(ctx, removed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetClipsRemoved(ctx, []string{removedClip.Path}, gaveUp); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, hash string
		gaveUpAt   time.Time
		want       string
	}{
		{"uncut", uncut, gaveUp, "proposal-uncut"},
		{"abandoned claim", abandoned, gaveUp, "proposal-abandoned claim"},
		{"asked before", askedBefore, gaveUp, "proposal-asked before"},
		{"asked since", askedSince, gaveUp, ""},
		{"claimed", claimed, gaveUp, ""},
		{"busy", busy, gaveUp, ""},
		{"removed", removed, gaveUp, ""},
		{"changed since", add("changed since", fetched), gaveUp.Add(-time.Minute), ""},
		{"by hand", add("by hand", with(func(r *reel) { r.acquisition = "" })), gaveUp, ""},
		{"released", add("released", with(func(r *reel) { r.held = false })), gaveUp, ""},
		{"running", add("running", with(func(r *reel) { r.state = pipelinestate.DispositionRunning })), gaveUp, ""},
		{"proposed again", add("proposed again", with(func(r *reel) { r.proposedAt = now })), gaveUp, ""},
		{"uncut again", uncut, gaveUp, ""},
		{"unknown", "no-such-clip", gaveUp, ""},
	} {
		got, err := s.RetireUncutReel(ctx, tc.hash, tc.gaveUpAt, now)
		if err != nil || got != tc.want {
			t.Errorf("RetireUncutReel(%s) = %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}

	left := map[string]bool{}
	proposals, err := s.ListSplitProposals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range proposals {
		left[p.ID] = true
	}
	for _, name := range []string{"asked since", "claimed", "busy", "removed", "changed since", "by hand", "released", "running", "proposed again"} {
		if !left["proposal-"+name] {
			t.Errorf("the refused reel %q lost its proposal", name)
		}
	}
	if len(left) != 9 {
		t.Errorf("proposals left = %v, want only the refused reels'", left)
	}
	row, _, err := s.GetClipPipeline(ctx, uncut)
	if err != nil || !row.FilesDeletedAt.Equal(now) || row.Disposition != pipelinestate.DispositionComplete {
		t.Fatalf("let-go row = %+v, %v; want complete with files deleted at %v", row, err, now)
	}
	live, err := s.LiveClipPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, stillLive := live[uncut]; stillLive {
		t.Error("the let-go reel is still live, want it reaped")
	}
}
