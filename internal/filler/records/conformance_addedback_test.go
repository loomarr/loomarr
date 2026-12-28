package records

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

// testClipPipelineReadmit pins #5129: once the files of a clip let go are marked as moved, a file
// that turns up again takes the clip back in one transaction, as added by hand unless a download
// brought it. Before the mark, and for a clip never let go, nothing is written.
func testClipPipelineReadmit(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	later := now.Add(time.Hour)
	saveAcquisitionRun(t, s, "run-1")
	saveAcquisitionRun(t, s, "run-2")
	add := func(name string, d pipelinestate.Disposition, mutate func(*clips.Clip)) string {
		t.Helper()
		c := clipAt("readmit/"+name+".mp4", name, clips.Commercial, 30_000)
		mutate(&c)
		if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: now.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
		row := pipelinestate.ClipPipeline{
			ClipHash: c.Hash, AcquisitionID: "run-1", Stage: pipelinestate.StageFinish,
			Status: pipelinestate.StatusDone, Disposition: d, Attempts: 2,
			EnrolledAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
		}
		row.Record(pipelinestate.StageFinish, pipelinestate.StatusDone, "", 1, now.Add(-time.Hour))
		if d == pipelinestate.DispositionRejected {
			row.RejectReason, row.RejectDetail = pipelinestate.ReasonTooQuiet, "-60 dB"
		}
		if err := s.UpsertClipPipeline(ctx, row); err != nil {
			t.Fatal(err)
		}
		return c.Hash
	}
	held := func(c *clips.Clip) { c.Held = true }
	onAir := func(*clips.Clip) {}
	cut := func(c *clips.Clip) { c.IsComposite = true }
	reject := add("reject", pipelinestate.DispositionRejected, held)
	evicted := add("evicted", pipelinestate.DispositionReady, onAir)
	fetchedAgain := add("fetched-again", pipelinestate.DispositionReady, onAir)
	reel := add("reel", pipelinestate.DispositionComplete, cut)
	kept := add("kept", pipelinestate.DispositionReady, onAir)

	letGo := func(name string, retired bool, err error) {
		t.Helper()
		if err != nil || !retired {
			t.Fatalf("let go of %s = %v, %v; want it let go", name, retired, err)
		}
	}
	retired, err := s.RetireRejectedClip(ctx, reject, now, now)
	letGo("reject", retired, err)
	retired, err = s.RetireReadyClip(ctx, evicted, now)
	letGo("evicted", retired, err)
	retired, err = s.RetireReadyClip(ctx, fetchedAgain, now)
	letGo("fetched-again", retired, err)
	retired, err = s.RetireSettledReel(ctx, reel, now)
	letGo("reel", retired, err)

	standing := func(want map[string]pipelinestate.LetGo) {
		t.Helper()
		got, err := s.ListLetGoClips(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("ListLetGoClips = %v, want %v", got, want)
		}
		for hash, w := range want {
			if got[hash] != w {
				t.Fatalf("ListLetGoClips = %v, want %v", got, want)
			}
		}
	}
	readmit := func(hash, acquisition string, want bool) {
		t.Helper()
		got, err := s.ReadmitClip(ctx, hash, acquisition, later)
		if err != nil || got != want {
			t.Fatalf("ReadmitClip(%s) = %v, %v; want %v", hash, got, err, want)
		}
	}
	all := []string{reject, evicted, fetchedAgain, reel}
	moving, gone := map[string]pipelinestate.LetGo{}, map[string]pipelinestate.LetGo{}
	for _, hash := range all {
		moving[hash], gone[hash] = pipelinestate.LetGoMoving, pipelinestate.LetGoGone
	}

	standing(moving)
	readmit(reject, "", false)
	readmit(kept, "", false)
	readmit("no-such-clip", "", false)
	standing(moving)

	for _, hash := range append([]string{kept, "no-such-clip"}, all...) {
		if err := s.MarkFilesMoved(ctx, hash, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MarkFilesMoved(ctx, reject, later); err != nil {
		t.Fatal(err)
	}
	standing(gone)
	if row, _, err := s.GetClipPipeline(ctx, reject); err != nil || !row.FilesMovedAt.Equal(now) {
		t.Fatalf("files_moved_at = %v, %v; want the first mark, %v", row.FilesMovedAt, err, now)
	}
	// A runner write carrying the row as it was read before the move cannot clear the mark.
	stale, _, err := s.GetClipPipeline(ctx, reject)
	if err != nil {
		t.Fatal(err)
	}
	stale.FilesDeletedAt, stale.FilesMovedAt = time.Time{}, time.Time{}
	if err := s.UpsertClipPipeline(ctx, stale); err != nil {
		t.Fatal(err)
	}
	standing(gone)

	readmit(reject, "", true)
	readmit(evicted, "", true)
	readmit(fetchedAgain, "run-2", true)
	readmit(reel, "", true)
	readmit(reject, "", false)
	standing(nil)

	live, err := s.LiveClipPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for hash, run := range map[string]string{reject: "", evicted: "", fetchedAgain: "run-2"} {
		clip, err := s.GetClip(ctx, hash)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := live[hash]; !ok || !clip.Held || !clip.RemovedAt.IsZero() {
			t.Fatalf("readmitted clip live=%v held=%v removed=%v; want it present and held", ok, clip.Held, clip.RemovedAt)
		}
		row, _, err := s.GetClipPipeline(ctx, hash)
		if err != nil {
			t.Fatal(err)
		}
		if row.Disposition != pipelinestate.DispositionRunning || row.Stage != pipelinestate.StageProbe ||
			row.Status != pipelinestate.StatusQueued || row.AcquisitionID != run || row.RejectReason != "" ||
			row.RejectDetail != "" || row.Attempts != 0 || len(row.Stages) != 0 ||
			!row.FilesDeletedAt.IsZero() || !row.FilesMovedAt.IsZero() || !row.UpdatedAt.Equal(later) {
			t.Fatalf("readmitted row = %+v; want a fresh start naming acquisition %q", row, run)
		}
	}

	// A reel's pieces are in the catalog already, so it is kept as it was rather than cut again.
	clip, err := s.GetClip(ctx, reel)
	if err != nil {
		t.Fatal(err)
	}
	row, _, err := s.GetClipPipeline(ctx, reel)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := live[reel]; !ok || !clip.IsComposite || clip.Held || row.Disposition != pipelinestate.DispositionComplete ||
		len(row.Stages) != 1 || row.AcquisitionID != "" || !row.FilesDeletedAt.IsZero() {
		t.Fatalf("readmitted reel live=%v clip=%+v row=%+v; want it present, complete and added by hand", ok, clip.Clip, row)
	}
	if settled, err := s.ListSettledReels(ctx); err != nil || len(settled) != 0 {
		t.Fatalf("ListSettledReels = %v, %v; want a reel added back kept for good", settled, err)
	}
}

// testFilesMovedMarksTheDownload pins what keeps a download from claiming a file somebody adds after
// its own were let go (#5129). The mark lands with the clip's, on the downloads that delivered it and
// no others, no later write of the download clears it, and a download with files of its own to
// deliver answers for the clip first.
func testFilesMovedMarksTheDownload(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	saveAcquisitionRun(t, s, "run-1")
	run, err := s.GetAcquisitionRun(ctx, "run-1", now)
	if err != nil {
		t.Fatal(err)
	}
	clip := clipAt("marked/ad.mp4", "ad", clips.Commercial, 30_000)
	other := clipAt("marked/other.mp4", "other", clips.Commercial, 30_000)
	for _, c := range []clips.Clip{clip, other} {
		if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
			ClipHash: c.Hash, AcquisitionID: "run-1", Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone,
			Disposition: pipelinestate.DispositionReady, EnrolledAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	artifact := func(id, hash string, state acquisition.ArtifactState) acquisition.Artifact {
		a := acquisition.Artifact{
			ID: id, AcquisitionID: "run-1", SourceID: run.SourceID, Provider: "archive",
			SourceURL: "https://archive.example/details/" + id, RemoteID: id, MediaPath: id + ".mp4",
			MediaSHA256: strings.Repeat("a", 64), MediaBytes: 42, ClipHash: hash,
			State: state, CompletedAt: now, UpdatedAt: now,
		}
		if state == acquisition.ArtifactRepair {
			a.RepairReason = acquisition.ArtifactIdentityMismatch
		}
		return a
	}
	delivered := artifact("delivered", clip.Hash, acquisition.ArtifactConsumed)
	delivered.UpdatedAt = now.Add(time.Hour) // the latest, so only the mark puts another first
	hashed := "/ab/cd/" + strings.Repeat("ab", 32) + ".mp4"
	filed := artifact("filed-in-repair", clip.Hash, acquisition.ArtifactRepair)
	filed.MediaPath = hashed[1:]
	master := artifact("original-in-repair", clip.Hash, acquisition.ArtifactRepair)
	master.MediaPath = ".loomarr-media/masters" + hashed
	unconsumed := artifact("filed-unconsumed", clip.Hash, acquisition.ArtifactPublished)
	unconsumed.MediaPath = hashed[1:]
	for _, a := range []*acquisition.Artifact{&filed, &master, &unconsumed} {
		a.SidecarPath = a.ID + ".info.json" // as intake leaves it, which is what finds each one here
	}
	if err := s.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{
		delivered, filed, master, unconsumed,
		artifact("held-in-repair", clip.Hash, acquisition.ArtifactRepair),
		artifact("on-its-way", clip.Hash, acquisition.ArtifactPublished),
		artifact("another-clips", other.Hash, acquisition.ArtifactConsumed),
	}); err != nil {
		t.Fatal(err)
	}
	wantGone := func(want map[string]time.Time) {
		t.Helper()
		for id, at := range want {
			got, found, err := s.AcquisitionArtifactForClip(ctx, id+".mp4", "")
			if err != nil || !found || !got.FilesGoneAt.Equal(at) {
				t.Fatalf("the download %s = %v, found=%v err=%v; want its files gone at %v", id, got.FilesGoneAt, found, err, at)
			}
		}
	}
	none := map[string]time.Time{
		"delivered": {}, "filed-in-repair": {}, "original-in-repair": {}, "filed-unconsumed": {},
		"held-in-repair": {}, "on-its-way": {}, "another-clips": {},
	}

	if err := s.MarkFilesMoved(ctx, clip.Hash, now); err != nil {
		t.Fatal(err)
	}
	wantGone(none) // the clip is not let go
	if retired, err := s.RetireReadyClip(ctx, clip.Hash, now); err != nil || !retired {
		t.Fatalf("RetireReadyClip = %v, %v", retired, err)
	}
	wantGone(none) // its files are still in place
	if err := s.MarkFilesMoved(ctx, clip.Hash, now); err != nil {
		t.Fatal(err)
	}
	marked := map[string]time.Time{
		"delivered": now, "filed-in-repair": now, "original-in-repair": now, "filed-unconsumed": now,
		"held-in-repair": {}, "on-its-way": {}, "another-clips": {},
	}
	wantGone(marked)
	for id, want := range map[string]acquisition.ArtifactState{
		"filed-unconsumed": acquisition.ArtifactConsumed, "filed-in-repair": acquisition.ArtifactRepair,
	} {
		if got, _, err := s.AcquisitionArtifactForClip(ctx, id+".mp4", ""); err != nil || got.State != want {
			t.Fatalf("the download %s is %s, %v; want %s", id, got.State, err, want)
		}
	}
	if err := s.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{delivered}); err != nil {
		t.Fatal(err)
	}
	wantGone(marked)
	if got, _, err := s.AcquisitionArtifactForClip(ctx, "", clip.Hash); err != nil || got.ID != "on-its-way" {
		t.Fatalf("the clip's download = %s, %v; want the one still on its way in", got.ID, err)
	}

	// The same for a lookup by what was downloaded, which knows no other acquisition's bytes.
	bytes := delivered.MediaSHA256
	if got, found, err := s.AcquiredBytes(ctx, "run-1", bytes); err != nil || !found || !got.FilesGoneAt.IsZero() {
		t.Fatalf("AcquiredBytes = %+v, found=%v err=%v; want one whose files are kept", got, found, err)
	}
	for _, miss := range [][2]string{{"run-1", strings.Repeat("b", 64)}, {"run-2", bytes}} {
		if got, found, err := s.AcquiredBytes(ctx, miss[0], miss[1]); err != nil || found {
			t.Fatalf("AcquiredBytes(%v) = %s, found=%v err=%v; want none", miss, got.ID, found, err)
		}
	}
}
