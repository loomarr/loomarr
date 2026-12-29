package app

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/quarantine"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/filler/storeadapter"
	"github.com/loomarr/loomarr/internal/filler/upkeep"
	"github.com/loomarr/loomarr/internal/media/defects"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/testkit"
)

// addedBack is one install with one clip Loomarr downloaded, rejected and is about to let go, on the
// real store, sync, upkeep and quarantine.
type addedBack struct {
	st     records.Combined
	layout cliplibrary.Layout
	now    time.Time
	hash   string
	path   string // where the clip is filed
	bytes  []byte
}

func newAddedBack(t *testing.T) *addedBack {
	t.Helper()
	layout, err := cliplibrary.NewLayout(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(layout.WatchDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := records.Open(t.Context(), testkit.MigratedSQLiteDSN(t), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &addedBack{st: st, layout: layout, now: time.Unix(1_800_000_000, 0).UTC(), bytes: []byte("an ad Loomarr downloaded")}
	testkit.SaveFillerSources(t, st, "archive:classic")
	f.download(t, "run-1", "artifact-1")
	f.sync(t)
	if err := st.UpsertClipPipeline(t.Context(), pipelinestate.ClipPipeline{
		ClipHash: f.hash, AcquisitionID: "run-1", Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusDone,
		Disposition: pipelinestate.DispositionRejected, RejectReason: pipelinestate.ReasonTooQuiet,
		EnrolledAt: f.now, UpdatedAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(upkeep.RejectRest + time.Hour)
	return f
}

// download publishes the clip's bytes into the watch folder as a download run does.
func (f *addedBack) download(t *testing.T, run, id string) {
	t.Helper()
	f.downloadAs(t, run, id, id)
}

// downloadAs is download with the published file named apart from the listing it came from.
func (f *addedBack) downloadAs(t *testing.T, run, id, name string) {
	t.Helper()
	published := f.drop(t, filepath.Join(f.layout.WatchDir(), name+".mp4"))
	hash, err := asset.ClipID(published)
	if err != nil {
		t.Fatal(err)
	}
	digest, size, err := asset.FileSHA256(published)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpsertAcquisitionRun(t.Context(), acquisition.AcquisitionRun{
		ID: run, Trigger: acquisition.TriggerSource, SourceID: "archive:classic",
		Status: acquisition.RunSuccess, Requested: 1, StartedAt: f.now, CompletedAt: f.now, UpdatedAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpsertAcquisitionArtifacts(t.Context(), []acquisition.Artifact{{
		ID: id, AcquisitionID: run, SourceID: "archive:classic", Provider: "archive",
		SourceURL: "https://archive.example/details/" + id, RemoteID: id,
		MediaPath: name + ".mp4", SidecarPath: name + ".info.json",
		MediaSHA256: digest, MediaBytes: size, ClipHash: hash,
		State: acquisition.ArtifactPublished, CompletedAt: f.now, UpdatedAt: f.now,
	}}); err != nil {
		t.Fatal(err)
	}
	f.hash = hash
	if f.path, err = cliplibrary.ClipPath(f.layout.ClipDir(), hash, ".mp4"); err != nil {
		t.Fatal(err)
	}
}

// drop puts the clip's bytes at path, as somebody copying the file there does.
func (f *addedBack) drop(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, f.bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *addedBack) sync(t *testing.T) filler.SyncResult {
	t.Helper()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	source := cliplibrary.DirSource{Layout: f.layout, Probe: func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000}, nil
	}}
	stores := newSyncerStores(f.st)
	res, err := filler.NewSyncer(source, storeadapter.NewSync(stores.sync), f.layout, func() time.Time { return f.now }, quiet).
		WithAcquisitionManifests(stores.manifests).
		WithInferiorCopies(stores.inferior).
		WithLetGoClips(stores.letGo).
		Sync(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// upkeep runs one pass in a new process, so nothing an earlier pass held in memory helps it.
func (f *addedBack) upkeep(t *testing.T) upkeep.Result {
	t.Helper()
	clock := func() time.Time { return f.now }
	res, err := upkeep.New(storeadapter.NewUpkeep(f.st), quarantine.New(f.layout.ClipDir(), clock), nil, f.layout.ClipDir(),
		clock, slog.New(slog.NewTextHandler(io.Discard, nil))).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *addedBack) row(t *testing.T) pipelinestate.ClipPipeline {
	t.Helper()
	row, found, err := f.st.GetClipPipeline(t.Context(), f.hash)
	if err != nil || !found {
		t.Fatalf("pipeline row: found=%v err=%v", found, err)
	}
	return row
}

// wantTheirs asserts the clip is back as one added by hand and stays through two days of passes.
func (f *addedBack) wantTheirs(t *testing.T) {
	t.Helper()
	clip, err := f.st.GetClip(t.Context(), f.hash)
	if err != nil {
		t.Fatal(err)
	}
	row := f.row(t)
	if !clip.RemovedAt.IsZero() || !clip.Held {
		t.Fatalf("clip removed=%v held=%v; want it present and held until it is checked", clip.RemovedAt, clip.Held)
	}
	if row.Disposition != pipelinestate.DispositionRunning || row.Stage != pipelinestate.StageProbe ||
		row.AcquisitionID != "" || !row.FilesDeletedAt.IsZero() || row.RejectReason != "" {
		t.Fatalf("pipeline row = %+v; want a fresh start as a clip added by hand", row)
	}
	// It is refused again, which is where a clip Loomarr fetched would go a week later.
	row.Disposition, row.RejectReason, row.UpdatedAt = pipelinestate.DispositionRejected, pipelinestate.ReasonTooQuiet, f.now
	if err := f.st.UpsertClipPipeline(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(upkeep.RejectRest + time.Hour)
	for range 3 {
		f.upkeep(t)
		if res := f.sync(t); res.Pruned != 0 || res.AddedBack != 0 {
			t.Fatalf("sync = %+v; want nothing pruned and nothing taken back twice", res)
		}
		f.now = f.now.Add(24 * time.Hour)
	}
	got, err := os.ReadFile(f.path)
	if err != nil || string(got) != string(f.bytes) {
		t.Fatalf("the file added back is gone or changed: %v", err)
	}
}

// A file somebody puts back after Loomarr let the clip go is theirs: it is catalogued again as added
// by hand, wherever they put it, and no restart or later pass deletes it (#5129).
func TestAnAdAddedBackByHandIsKept(t *testing.T) {
	for name, where := range map[string]func(*addedBack) string{
		"in the watch folder":       func(f *addedBack) string { return filepath.Join(f.layout.WatchDir(), "Old Ad 1988.mp4") },
		"in the clip folder":        func(f *addedBack) string { return filepath.Join(f.layout.ClipDir(), "Old Ad 1988.mp4") },
		"where the clip was filed":  func(f *addedBack) string { return f.path },
		"under the download's name": func(f *addedBack) string { return filepath.Join(f.layout.WatchDir(), "artifact-1.mp4") },
		"in a folder in the clips":  func(f *addedBack) string { return filepath.Join(f.layout.ClipDir(), "mine", "ad.mp4") },
		"with another extension":    func(f *addedBack) string { return filepath.Join(f.layout.WatchDir(), "Old Ad 1988.mkv") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newAddedBack(t)
			if res := f.upkeep(t); res.LetGo != 1 || res.Quarantined != 1 {
				t.Fatalf("upkeep = %+v; want the reject let go and its files moved", res)
			}
			path := where(f)
			f.path = strings.TrimSuffix(f.path, filepath.Ext(f.path)) + filepath.Ext(path)
			f.drop(t, path)
			if res := f.sync(t); res.AddedBack != 1 {
				t.Fatalf("sync = %+v; want the clip taken back", res)
			}
			f.wantTheirs(t)
		})
	}
}

// The copy Loomarr aired need not be the bytes it downloaded, and an earlier attempt to add it back
// can have left the download in repair. Neither holds up a file somebody adds.
func TestTheOldDownloadDoesNotClaimAnAdAddedBack(t *testing.T) {
	for name, change := range map[string]func(*acquisition.Artifact){
		"the download's bytes differ": func(a *acquisition.Artifact) { a.MediaSHA256 = strings.Repeat("a", 64) },
		"the download is in repair": func(a *acquisition.Artifact) {
			a.State, a.RepairReason = acquisition.ArtifactRepair, acquisition.ArtifactIdentityMismatch
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAddedBack(t)
			f.upkeep(t)
			artifact, found, err := f.st.AcquisitionArtifactForClip(t.Context(), "", f.hash)
			if err != nil || !found {
				t.Fatalf("artifact: found=%v err=%v", found, err)
			}
			change(&artifact)
			if err := f.st.UpsertAcquisitionArtifacts(t.Context(), []acquisition.Artifact{artifact}); err != nil {
				t.Fatal(err)
			}
			f.drop(t, filepath.Join(f.layout.WatchDir(), "Old Ad 1988.mp4"))
			f.sync(t)
			f.wantTheirs(t)
			after, _, err := f.st.AcquisitionArtifactForClip(t.Context(), "", f.hash)
			if err != nil || after.State != artifact.State || after.RemoteID != "artifact-1" {
				t.Fatalf("artifact = %+v, %v; want the download's record unchanged, so it still blocks a re-download", after, err)
			}
		})
	}
}

// A crash between letting a clip go and moving its files is finished by the next pass, and a copy
// somebody adds in between waits in place instead of being swept up with them.
func TestAnAdAddedBeforeTheOldFilesAreGoneWaits(t *testing.T) {
	f := newAddedBack(t)
	if retired, err := f.st.RetireRejectedClip(t.Context(), f.hash, f.now, f.now); err != nil || !retired {
		t.Fatalf("RetireRejectedClip = %v, %v", retired, err)
	}
	arrival := f.drop(t, filepath.Join(f.layout.WatchDir(), "Old Ad 1988.mp4"))

	if res := f.sync(t); res.AddedBack != 0 || !f.row(t).OwesFileMove() {
		t.Fatalf("sync = %+v; want nothing taken back while the old files are in place", res)
	}
	if _, err := os.Stat(arrival); err != nil {
		t.Fatalf("the copy added is not where it was put: %v", err)
	}
	if res := f.upkeep(t); res.Quarantined != 1 {
		t.Fatalf("upkeep = %+v; want the crashed move finished", res)
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Fatalf("the old file is still in place: %v", err)
	}
	if res := f.sync(t); res.AddedBack != 1 {
		t.Fatalf("sync = %+v; want the waiting copy taken back", res)
	}
	f.wantTheirs(t)
}

// A copy the defect floor retired stays off the catalog, so a file with its bytes that somebody adds is
// left where they put it, before upkeep has taken the retired copy's own file and after (#5169).
func TestAFileWithARetiredCopysBytesIsLeftWhereItIs(t *testing.T) {
	f := newAddedBack(t)
	row := f.row(t)
	row.Disposition, row.RejectReason = pipelinestate.DispositionReady, ""
	if err := f.st.UpsertClipPipeline(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpsertClipDefects(t.Context(), defects.Record{
		ClipHash: f.hash, Readings: defects.Readings{Version: defects.MeasurementVersion}, MeasuredAt: f.now,
		Assessment: defects.Assessment{Version: defects.FloorVersion, Outcome: defects.Fail}, Verdict: defects.VerdictFail,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RetireDefectiveCopy(t.Context(), f.hash, f.now); err != nil {
		t.Fatal(err)
	}
	early := f.drop(t, filepath.Join(f.layout.WatchDir(), "Old Ad 1988.mp4"))
	f.sync(t)
	f.now = f.now.Add(upkeep.CopyRest)
	if res := f.upkeep(t); res.Copies != 1 {
		t.Fatalf("upkeep = %+v; want the retired copy's file set aside", res)
	}
	late := f.drop(t, filepath.Join(f.layout.WatchDir(), "Old Ad again.mp4"))
	for range 3 {
		f.sync(t)
		if res := f.upkeep(t); res.Copies != 0 {
			t.Fatalf("upkeep = %+v; want nothing taken for a retired copy's file", res)
		}
		f.now = f.now.Add(24 * time.Hour)
	}
	for _, path := range []string{early, late} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("a file somebody added is not where it was put: %v", err)
		}
	}
}

// A second download with the same bytes, as from another listing of the same ad, is still Loomarr's:
// the clip comes back as fetched, its download is consumed, and it may be let go again.
func TestADownloadOfALetGoClipStaysLoomarrs(t *testing.T) {
	for name, arrive := range map[string]func(*testing.T, *addedBack){
		"under its own name": func(t *testing.T, f *addedBack) { f.download(t, "run-2", "artifact-2") },
		// Nothing the scan reads tells it from the clip let go.
		"under the first download's name": func(t *testing.T, f *addedBack) {
			f.downloadAs(t, "run-2", "artifact-2", "artifact-1")
		},
		"found by recovery after a crash": func(t *testing.T, f *addedBack) {
			f.download(t, "run-2", "artifact-2")
			f.crashAfterIntake(t)
			if res, err := fetch.RecoverAcquisitionArtifacts(t.Context(), f.layout.WatchDir(), f.layout.ClipDir(), f.st,
				func() time.Time { return f.now }); err != nil || res.Repair != 0 {
				t.Fatalf("recovery = %+v, %v", res, err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAddedBack(t)
			f.upkeep(t)
			f.now = f.now.Add(time.Hour)
			arrive(t, f)
			if res := f.sync(t); res.AddedBack != 1 {
				t.Fatalf("sync = %+v; want the clip back", res)
			}
			f.wantFetchedAgain(t)
		})
	}
}

// The same ad downloaded twice is one clip, and both downloads are done with once it is filed. When
// it is let go neither claims a copy somebody adds, with or without a restart in between.
func TestNeitherOfTwoDownloadsClaimsAnAdAddedBack(t *testing.T) {
	for name, restart := range map[string]bool{"same process": false, "restarted": true} {
		t.Run(name, func(t *testing.T) {
			f := newAddedBack(t)
			f.download(t, "run-2", "artifact-2")
			f.sync(t)
			if second, found, err := f.st.AcquisitionArtifactForClip(t.Context(), "", f.hash); err != nil || !found ||
				second.ID != "artifact-2" || second.State != acquisition.ArtifactConsumed {
				t.Fatalf("artifact = %+v found=%v err=%v; want artifact-2 consumed", second, found, err)
			}
			if res := f.upkeep(t); res.LetGo != 1 {
				t.Fatalf("upkeep = %+v; want the reject let go", res)
			}
			if restart {
				if res, err := fetch.RecoverAcquisitionArtifacts(t.Context(), f.layout.WatchDir(), f.layout.ClipDir(), f.st,
					func() time.Time { return f.now }); err != nil || res.Repair != 0 {
					t.Fatalf("recovery = %+v, %v", res, err)
				}
			}
			f.drop(t, filepath.Join(f.layout.WatchDir(), "Old Ad 1988.mp4"))
			if res := f.sync(t); res.AddedBack != 1 {
				t.Fatalf("sync = %+v; want the clip taken back", res)
			}
			f.wantTheirs(t)
		})
	}
}

// An ad refused before it was encoded, mended by somebody and put back with its old sidecar, has bytes
// no download fetched. The sidecar still names one, and must not make the mended copy Loomarr's.
func TestAMendedAdAddedBackWithItsOldSidecarIsKept(t *testing.T) {
	f := newAddedBack(t)
	sidecar, err := os.ReadFile(tools.SidecarPathFor(f.path))
	if err != nil {
		t.Fatal(err)
	}
	f.upkeep(t)

	f.bytes = []byte("the same ad with its sound mended")
	mended := f.drop(t, filepath.Join(f.layout.WatchDir(), "Old Ad 1988.mp4"))
	if err := os.WriteFile(tools.SidecarPathFor(mended), sidecar, 0o600); err != nil {
		t.Fatal(err)
	}
	if f.hash, err = asset.ClipID(mended); err != nil {
		t.Fatal(err)
	}
	if f.path, err = cliplibrary.ClipPath(f.layout.ClipDir(), f.hash, ".mp4"); err != nil {
		t.Fatal(err)
	}
	if res := f.sync(t); res.Added != 1 {
		t.Fatalf("sync = %+v; want the mended ad catalogued", res)
	}
	if tags, ok := asset.ReadSidecarTags(f.path); !ok || tags.AcquisitionID != "" {
		t.Fatalf("sidecar = %+v, %v; want it kept, naming no download", tags, ok)
	}
}

// A download held in the watch folder for repair never delivered the clip, so letting the clip go
// does not release its file from there.
func TestADownloadHeldForRepairStaysHeldWhenTheClipGoes(t *testing.T) {
	f := newAddedBack(t)
	f.download(t, "run-2", "artifact-2")
	held, _, err := f.st.AcquisitionArtifactForClip(t.Context(), "artifact-2.mp4", "")
	if err != nil {
		t.Fatal(err)
	}
	held.State, held.RepairReason = acquisition.ArtifactRepair, "published artifact validation: no provenance"
	if err := f.st.UpsertAcquisitionArtifacts(t.Context(), []acquisition.Artifact{held}); err != nil {
		t.Fatal(err)
	}
	f.sync(t)
	if res := f.upkeep(t); res.LetGo != 1 {
		t.Fatalf("upkeep = %+v; want the reject let go", res)
	}
	if res := f.sync(t); res.AddedBack != 0 {
		t.Fatalf("sync = %+v; want the held download left where it is", res)
	}
	if _, err := os.Stat(filepath.Join(f.layout.WatchDir(), "artifact-2.mp4")); err != nil {
		t.Fatalf("the held download left the watch folder: %v", err)
	}
}

// A download that arrives before the clip's own files have moved waits with its file: the clip's old
// file has the same bytes, and must not be taken for the one the download brought.
func TestADownloadWaitsForTheOldFilesToGo(t *testing.T) {
	f := newAddedBack(t)
	if retired, err := f.st.RetireRejectedClip(t.Context(), f.hash, f.now, f.now); err != nil || !retired {
		t.Fatalf("RetireRejectedClip = %v, %v", retired, err)
	}
	f.now = f.now.Add(time.Minute)
	f.download(t, "run-2", "artifact-2")
	if res := f.sync(t); res.AddedBack != 0 {
		t.Fatalf("sync = %+v; want nothing taken back yet", res)
	}
	artifact, found, err := f.st.AcquisitionArtifactForClip(t.Context(), "", f.hash)
	if err != nil || !found || artifact.ID != "artifact-2" || artifact.State != acquisition.ArtifactPublished {
		t.Fatalf("artifact = %+v found=%v err=%v; want artifact-2 still on its way in", artifact, found, err)
	}
	if tags, _ := asset.ReadSidecarTags(f.path); tags.AcquisitionID != "run-1" {
		t.Fatalf("the old file's sidecar names acquisition %q; want the run-1 that fetched it", tags.AcquisitionID)
	}
	f.upkeep(t)
	if res := f.sync(t); res.AddedBack != 1 {
		t.Fatalf("sync = %+v; want the clip back", res)
	}
	f.wantFetchedAgain(t)
}

// crashAfterIntake files what is in the watch folder as a sync does, and stops there.
func (f *addedBack) crashAfterIntake(t *testing.T) {
	t.Helper()
	artifact, found, err := f.st.AcquisitionArtifactForClip(t.Context(), "", f.hash)
	if err != nil || !found {
		t.Fatalf("artifact: found=%v err=%v", found, err)
	}
	if err := asset.WriteSidecarTags(filepath.Join(f.layout.WatchDir(), artifact.MediaPath), asset.SidecarTags{
		SourceID: artifact.SourceID, AcquisitionID: artifact.AcquisitionID,
	}, true); err != nil {
		t.Fatal(err)
	}
	bind := func(_, _, _, filed, _ string) error {
		artifact.MediaPath, artifact.UpdatedAt = filed, f.now
		return f.st.UpsertAcquisitionArtifacts(t.Context(), []acquisition.Artifact{artifact})
	}
	if res, err := cliplibrary.TakeInFrom(t.Context(), f.layout.WatchDir(), f.layout.ClipDir(), false, "", nil, bind, nil, nil); err != nil || res.Taken != 1 {
		t.Fatalf("intake = %+v, %v", res, err)
	}
}

// wantFetchedAgain asserts the clip is back as one fetched by run-2, and is let go like any other.
func (f *addedBack) wantFetchedAgain(t *testing.T) {
	t.Helper()
	row := f.row(t)
	if row.AcquisitionID != "run-2" || row.Disposition != pipelinestate.DispositionRunning {
		t.Fatalf("pipeline row = %+v; want a fresh start fetched by run-2", row)
	}
	artifact, found, err := f.st.AcquisitionArtifactForClip(t.Context(), "", f.hash)
	if err != nil || !found || artifact.ID != "artifact-2" || artifact.State != acquisition.ArtifactConsumed {
		t.Fatalf("artifact = %+v found=%v err=%v; want artifact-2 consumed", artifact, found, err)
	}
	row.Disposition, row.RejectReason, row.UpdatedAt = pipelinestate.DispositionRejected, pipelinestate.ReasonTooQuiet, f.now
	if err := f.st.UpsertClipPipeline(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(upkeep.RejectRest + time.Hour)
	if res := f.upkeep(t); res.LetGo != 1 || res.Quarantined != 1 {
		t.Fatalf("upkeep = %+v; want it let go again", res)
	}
}
