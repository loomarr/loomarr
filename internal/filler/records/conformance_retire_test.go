package records

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/media/defects"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// #2036: a copy that fails the floor is retired. The row outlives its file, so it is the "wanted:
// better copy" entry; it cannot be restored onto air, and a better copy folding it in removes it
// from the list.
func testDefectiveCopyRetirement(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	at := time.Unix(1_800_000_000, 0).UTC()
	bad := sampleClip("retire-bad", "Soap", clips.Commercial, 1988, clips.General, "")
	passing := sampleClip("retire-ok", "Cola", clips.Commercial, 1988, clips.General, "")
	for _, c := range []Clip{bad, passing} {
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	verdict := func(hash string, o defects.Outcome, v defects.Verdict, reason string) defects.Record {
		return defects.Record{ClipHash: hash, Readings: defects.Readings{Version: defects.MeasurementVersion},
			Assessment: defects.Assessment{Version: defects.FloorVersion, Outcome: o}, Era: 1988, Verdict: v,
			VerdictReason: reason, MeasuredAt: at}
	}
	for _, r := range []defects.Record{verdict(bad.Hash, defects.Fail, defects.VerdictFail, "detectors"),
		verdict(passing.Hash, defects.Pass, defects.VerdictPass, "detectors")} {
		if err := s.UpsertClipDefects(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.RetireDefectiveCopy(ctx, bad.Hash, at); err != nil {
		t.Fatal(err)
	}
	if err := s.RetireDefectiveCopy(ctx, "no-such-clip", at); err == nil {
		t.Fatal("retiring an unknown clip reported success")
	}
	wanted, err := s.ListWantedCopies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(wanted) != 1 || wanted[0].ClipHash != bad.Hash || wanted[0].Name != "Soap" || wanted[0].Reason != "detectors" ||
		!wanted[0].RetiredAt.Equal(at) {
		t.Fatalf("wanted = %+v, want only the retired copy", wanted)
	}
	if listed, err := s.ListClips(ctx, clipstore.ClipFilter{IncludeHeld: true}); err != nil {
		t.Fatal(err)
	} else if len(listed) != 1 || listed[0].Hash != passing.Hash {
		t.Fatalf("catalog = %+v, want only the passing copy", listed)
	}

	// The file is gone, so the next sync does not find it; the entry must survive that.
	if _, err := s.DeleteClipsNotIn(ctx, []string{passing.Hash}); err != nil {
		t.Fatal(err)
	}
	// Restoring would air a missing file.
	if _, err := s.SetClipsRemoved(ctx, []string{bad.Path}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetClip(ctx, bad.Hash); err != nil || got.RemovedAt.IsZero() {
		t.Fatalf("retired copy after sync and restore = %+v (err %v), want still removed", got, err)
	}

	// A better copy arrives and identity folds the entry into it: no longer wanted.
	better := sampleClip("retire-better", "Soap", clips.Commercial, 1988, clips.General, "")
	if err := s.UpsertClip(ctx, better); err != nil {
		t.Fatal(err)
	}
	if err := s.MergeInferiorCopy(ctx, clipstore.InferiorCopy{ClipHash: bad.Hash, SourceHash: bad.Hash,
		SurvivorHash: better.Hash, DecidedAt: at.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if wanted, err := s.ListWantedCopies(ctx); err != nil || len(wanted) != 0 {
		t.Fatalf("wanted after the upgrade = %+v (err %v), want none", wanted, err)
	}
}

// #5169: the copies whose files upkeep sets aside are those merged into a better one and those the
// defect floor retired, each once enough time has passed. A clip that was let go is not one, whatever its
// verdict, nor is a reel the split sweep retired, nor a merged copy whose bytes a later encode filed as a
// clip of its own.
func testRetiredCopies(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := t.Context()
	at := time.Unix(1_800_000_000, 0).UTC()
	saveAcquisitionRun(t, s, "run-1")
	add := func(name string) string {
		t.Helper()
		c := sampleClip(name, name, clips.Commercial, 1988, clips.General, "")
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
			ClipHash: c.Hash, AcquisitionID: "run-1", Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone,
			Disposition: pipelinestate.DispositionReady, EnrolledAt: at, UpdatedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
		return c.Hash
	}
	fails := func(hash string) {
		t.Helper()
		if err := s.UpsertClipDefects(ctx, defects.Record{
			ClipHash: hash, Readings: defects.Readings{Version: defects.MeasurementVersion}, Era: 1988, MeasuredAt: at,
			Assessment: defects.Assessment{Version: defects.FloorVersion, Outcome: defects.Fail}, Verdict: defects.VerdictFail,
		}); err != nil {
			t.Fatal(err)
		}
	}
	survivor, merged, filedAgain := add("survivor"), add("merged"), add("filed-again")
	defective, letGo, removed := add("defective"), add("let-go"), add("removed")
	for _, hash := range []string{merged, filedAgain} {
		if err := s.MergeInferiorCopy(ctx, clipstore.InferiorCopy{
			ClipHash: hash, SourceHash: "source of " + hash, SurvivorHash: survivor, DecidedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("filed-again")
	reel := sampleClip("reel", "reel", clips.Commercial, 1988, clips.General, "")
	reel.IsComposite = true
	if err := s.UpsertClip(ctx, reel); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{defective, letGo, removed, reel.Hash} {
		fails(hash)
	}
	if err := s.MarkClipReaped(ctx, reel.Hash, at); err != nil {
		t.Fatal(err)
	}
	if err := s.RetireDefectiveCopy(ctx, defective, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if retired, err := s.RetireReadyClip(ctx, letGo, at); err != nil || !retired {
		t.Fatalf("RetireReadyClip = %v, %v", retired, err)
	}
	if _, err := s.SetClipsRemoved(ctx, []string{clipPathFor(removed)}, at); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		by   time.Time
		want []string
	}{
		{at.Add(-time.Second), nil},
		{at, []string{merged}},
		{at.Add(time.Hour), []string{defective, merged}},
	} {
		got, err := s.ListRetiredCopies(ctx, tc.by)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, slices.Sorted(slices.Values(tc.want))) {
			t.Errorf("ListRetiredCopies(%v) = %v, want %v", tc.by.Sub(at), got, tc.want)
		}
	}
}
