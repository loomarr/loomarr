package transcodestage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/quarantine"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/filler/storeadapter"
	"github.com/loomarr/loomarr/internal/filler/upkeep"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/testkit"
)

const (
	originalBytes = "the original as it was downloaded"
	encodedBytes  = "the ad as Loomarr encoded it"
)

// reencodedAd is an ad Loomarr downloaded, encoded, refused and let go, on the real store, sync,
// upkeep and quarantine: the clip let go is the encode, under a hash the original never had.
type reencodedAd struct {
	st     records.Combined
	layout cliplibrary.Layout
	now    time.Time
	stage  *Stage
	// encoded is the clip that was let go, and files its media, sidecar, original and evidence copy
	// as they were, by path under the clip folder.
	encoded clipstore.Clip
	files   map[string][]byte
}

func newReencodedAd(t *testing.T) *reencodedAd {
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
	testkit.SaveFillerSources(t, st, "archive:classic")
	a := &reencodedAd{st: st, layout: layout, now: time.Unix(1_800_000_000, 0).UTC(), files: map[string][]byte{}}
	a.stage = derivativeStage(t, layout.ClipDir(), nil, encodedBytes)
	a.stage.store = storeadapter.NewPipelineClips(st)
	a.stage.now = func() time.Time { return a.now }

	a.encoded = a.transcode(t, a.download(t, "run-1", "listing-1"), "run-1")
	if err := filepath.WalkDir(layout.ClipDir(), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(layout.ClipDir(), path)
		a.files[rel] = body
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.enrol(t, a.encoded.Hash, "run-1", pipelinestate.DispositionRejected)
	a.sync(t)
	a.now = a.now.Add(upkeep.RejectRest + time.Hour)
	if res := a.upkeep(t); res.LetGo != 1 || res.Quarantined != 1 {
		t.Fatalf("upkeep = %+v; want the encode let go and its files moved", res)
	}
	return a
}

// download publishes the original into the watch folder as a download run does, and returns its hash.
func (a *reencodedAd) download(t *testing.T, run, id string) string {
	t.Helper()
	published := a.write(t, filepath.Join(a.layout.WatchDir(), id+".mp4"), originalBytes)
	hash, err := asset.ClipID(published)
	if err != nil {
		t.Fatal(err)
	}
	digest, size, err := asset.FileSHA256(published)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.st.UpsertAcquisitionRun(t.Context(), acquisition.AcquisitionRun{
		ID: run, Trigger: acquisition.TriggerSource, SourceID: "archive:classic",
		Status: acquisition.RunSuccess, Requested: 1, StartedAt: a.now, CompletedAt: a.now, UpdatedAt: a.now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.st.UpsertAcquisitionArtifacts(t.Context(), []acquisition.Artifact{{
		ID: id, AcquisitionID: run, SourceID: "archive:classic", Provider: "archive",
		SourceURL: "https://archive.example/details/" + id, RemoteID: id,
		MediaPath: id + ".mp4", SidecarPath: id + ".info.json",
		MediaSHA256: digest, MediaBytes: size, ClipHash: hash,
		State: acquisition.ArtifactPublished, CompletedAt: a.now, UpdatedAt: a.now,
	}}); err != nil {
		t.Fatal(err)
	}
	return hash
}

func (a *reencodedAd) write(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (a *reencodedAd) enrol(t *testing.T, hash, run string, d pipelinestate.Disposition) {
	t.Helper()
	row := pipelinestate.Enrolled(hash, run, a.now)
	if row.Disposition = d; d == pipelinestate.DispositionRejected {
		row.RejectReason = pipelinestate.ReasonTooQuiet
	}
	if err := a.st.UpsertClipPipeline(t.Context(), row); err != nil {
		t.Fatal(err)
	}
}

// transcode catalogues what is in the watch folder and runs the rung on the clip at hash.
func (a *reencodedAd) transcode(t *testing.T, hash, run string) clipstore.Clip {
	t.Helper()
	a.sync(t)
	a.enrol(t, hash, run, pipelinestate.DispositionRunning)
	out, err := a.stage.Run(t.Context(), a.clip(t, hash))
	if err != nil {
		t.Fatalf("transcode: %v", err)
	}
	return out.Clip
}

func (a *reencodedAd) clip(t *testing.T, hash string) clipstore.Clip {
	t.Helper()
	clip, err := a.st.GetClip(t.Context(), hash)
	if err != nil {
		t.Fatalf("clip %s: %v", hash, err)
	}
	return clip
}

func (a *reencodedAd) row(t *testing.T, hash string) pipelinestate.ClipPipeline {
	t.Helper()
	row, found, err := a.st.GetClipPipeline(t.Context(), hash)
	if err != nil || !found {
		t.Fatalf("pipeline row %s: found=%v err=%v", hash, found, err)
	}
	return row
}

func (a *reencodedAd) sync(t *testing.T) filler.SyncResult {
	t.Helper()
	source := cliplibrary.DirSource{Layout: a.layout, Probe: func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}}
	res, err := filler.NewSyncer(source, storeadapter.NewSync(a.st), a.layout, func() time.Time { return a.now },
		slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithAcquisitionManifests(a.st).WithInferiorCopies(a.st).WithLetGoClips(a.st).Sync(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (a *reencodedAd) upkeep(t *testing.T) upkeep.Result {
	t.Helper()
	clock := func() time.Time { return a.now }
	res, err := upkeep.New(storeadapter.NewUpkeep(a.st), quarantine.New(a.layout.ClipDir(), clock), nil, a.layout.ClipDir(),
		clock, slog.New(slog.NewTextHandler(io.Discard, nil))).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// refuseAndWait rejects the clip and lets the time a fetched reject rests go by.
func (a *reencodedAd) refuseAndWait(t *testing.T, hash string) upkeep.Result {
	t.Helper()
	row := a.row(t, hash)
	row.Disposition, row.RejectReason, row.UpdatedAt = pipelinestate.DispositionRejected, pipelinestate.ReasonTooQuiet, a.now
	if err := a.st.UpsertClipPipeline(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	a.now = a.now.Add(upkeep.RejectRest + time.Hour)
	return a.upkeep(t)
}

// The original of an ad Loomarr re-encoded has a hash of its own, so adding it back is a new clip
// until it encodes to the bytes that were let go. It then takes over their identity, and stays
// whoever's it is (#5129).
func TestAnOriginalAddedBackTakesTheIdentityItEncodesTo(t *testing.T) {
	for name, tc := range map[string]struct {
		run    string
		arrive func(*testing.T, *reencodedAd) string
		letGo  int
	}{
		"by hand": {arrive: func(t *testing.T, a *reencodedAd) string {
			hash, err := asset.ClipID(a.write(t, filepath.Join(a.layout.WatchDir(), "Old Ad 1988.mp4"), originalBytes))
			if err != nil {
				t.Fatal(err)
			}
			return hash
		}},
		"by another download": {run: "run-2", letGo: 1, arrive: func(t *testing.T, a *reencodedAd) string {
			return a.download(t, "run-2", "listing-2")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			a := newReencodedAd(t)
			back := a.transcode(t, tc.arrive(t, a), tc.run)
			if back.Hash != a.encoded.Hash {
				t.Fatalf("encoded to %s, want the bytes let go, %s", back.Hash, a.encoded.Hash)
			}
			for range 2 {
				if res := a.sync(t); res.AddedBack != 0 || res.Pruned != 0 {
					t.Fatalf("sync = %+v; want the clip left as it is", res)
				}
			}
			if clip := a.clip(t, back.Hash); !clip.RemovedAt.IsZero() || !clip.Held {
				t.Fatalf("clip = %+v; want it present and held", clip.Clip)
			}
			if row := a.row(t, back.Hash); row.AcquisitionID != tc.run {
				t.Fatalf("pipeline row = %+v; want acquisition %q", row, tc.run)
			}
			if res := a.refuseAndWait(t, back.Hash); res.LetGo != tc.letGo {
				t.Fatalf("upkeep = %+v; want %d let go", res, tc.letGo)
			}
		})
	}
}

// failOnce is a clip store whose first re-key fails, as one cut off by a crash would.
type failOnce struct {
	ClipStore
	failed bool
}

func (s *failOnce) ReplaceClipIdentity(ctx context.Context, oldHash string, c clipstore.Clip) error {
	if !s.failed {
		s.failed = true
		return errors.New("database is gone")
	}
	return s.ClipStore.ReplaceClipIdentity(ctx, oldHash, c)
}

// The encode is filed before the clip is re-keyed onto it. A sync in between finds a file at the
// hash of a clip that was let go, but nobody added that one back.
func TestAnEncodeWaitingForItsReKeyIsNotAnAdAddedBack(t *testing.T) {
	a := newReencodedAd(t)
	hash := a.download(t, "run-2", "listing-2")
	a.sync(t)
	a.enrol(t, hash, "run-2", pipelinestate.DispositionRunning)
	a.stage.store = &failOnce{ClipStore: a.stage.store}
	if _, err := a.stage.Run(t.Context(), a.clip(t, hash)); err == nil {
		t.Fatal("the re-key was meant to fail")
	}
	if _, err := os.Stat(filepath.Join(a.layout.ClipDir(), filepath.FromSlash(a.encoded.Path))); err != nil {
		t.Fatalf("the encode is not filed: %v", err)
	}
	if res := a.sync(t); res.AddedBack != 0 || res.Pruned != 0 {
		t.Fatalf("sync = %+v; want the encode left for its clip", res)
	}
	out, err := a.stage.Run(t.Context(), a.clip(t, hash))
	if err != nil || out.Clip.Hash != a.encoded.Hash {
		t.Fatalf("retry = %+v, %v; want the clip under %s", out.Clip.Clip, err, a.encoded.Hash)
	}
	if row := a.row(t, out.Clip.Hash); row.AcquisitionID != "run-2" || !row.FilesDeletedAt.IsZero() {
		t.Fatalf("pipeline row = %+v; want the one run-2 fetched", row)
	}
}

// Putting back only the clip and its sidecar leaves a sidecar naming an original that is gone. The
// clip is prepared from the file that is there. With every file back there is nothing to redo.
func TestAnAdAddedBackWithItsOldSidecarIsPrepared(t *testing.T) {
	for name, everything := range map[string]bool{"the clip and its sidecar": false, "every file": true} {
		t.Run(name, func(t *testing.T) {
			a := newReencodedAd(t)
			media := filepath.FromSlash(a.encoded.Path)
			for rel, body := range a.files {
				if everything || rel == media || rel == tools.SidecarPathFor(media) {
					a.write(t, filepath.Join(a.layout.ClipDir(), rel), string(body))
				}
			}
			if res := a.sync(t); res.AddedBack != 1 {
				t.Fatalf("sync = %+v; want the clip taken back", res)
			}
			clip := a.clip(t, a.encoded.Hash)
			if applies, _ := a.stage.Applies(t.Context(), clip); applies == everything {
				t.Fatalf("transcode applies = %v with every file back = %v", applies, everything)
			}
			out, err := a.stage.Run(t.Context(), clip)
			if err != nil || out.Verdict != pipelinestate.VerdictContinue {
				t.Fatalf("transcode = %+v, %v; want the clip prepared", out, err)
			}
			tags, _ := asset.ReadSidecarTags(filepath.Join(a.layout.ClipDir(), filepath.FromSlash(out.Clip.Path)))
			if tags.AcquisitionID != "" || tags.OriginalName == "" || tags.MediaAssets == nil {
				t.Fatalf("sidecar = %+v; want the ad's name and its copies, and no download", tags)
			}
			if res := a.refuseAndWait(t, out.Clip.Hash); res.LetGo != 0 {
				t.Fatalf("upkeep = %+v; want a clip added by hand kept", res)
			}
		})
	}
}
