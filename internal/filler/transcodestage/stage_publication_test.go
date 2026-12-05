package transcodestage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/testkit/mediaassetfixture"
)

func TestTranscodeStage_RefusesCapacityBeforeCreatingRetainedOrDerivedMedia(t *testing.T) {
	dir := t.TempDir()
	hash := writeContentAddressedClip(t, dir, []byte("source bytes that must remain untouched"), ".mp4")
	rel := filepath.ToSlash(cliplibrary.ClipRelPath(hash, ".mp4"))
	governor := storagegovernor.New(mediaassetfixture.CapacityMeter{Measurement: storagegovernor.Measurement{
		ID: "clips", TotalBytes: 64 * storagegovernor.GiB, FreeBytes: 60 * storagegovernor.GiB,
	}}, func(storagegovernor.Domain) storagegovernor.Policy {
		return storagegovernor.Policy{SoftBudgetBytes: 1}
	})
	stage := New(&transcodeStore{}, nil, dir, tools.DefaultMezzanine(), nil, nil, time.Now).
		WithMediaDerivatives().
		WithStorageGovernor(governor)

	_, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: hash, Path: rel, DurationMs: 30_000,
	}})
	if err == nil || !strings.Contains(err.Error(), string(storagegovernor.ReasonLibraryLimit)) {
		t.Fatalf("Run error = %v, want capacity refusal", err)
	}
	if _, err := os.Stat(filepath.Join(dir, split.MediaAssetRootName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retained-media tree exists after refusal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, transcodeStagingDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("transcode staging exists after refusal: %v", err)
	}
}

func TestTranscodeStage_StopsOversizedPrivateOutputBeforePublication(t *testing.T) {
	dir := t.TempDir()
	hash := writeContentAddressedClip(t, dir, []byte("small source with a deliberately oversized transcode"), ".mp4")
	rel := filepath.ToSlash(cliplibrary.ClipRelPath(hash, ".mp4"))
	oldFull := filepath.Join(dir, filepath.FromSlash(rel))
	info, err := os.Stat(oldFull)
	if err != nil {
		t.Fatal(err)
	}
	budget, ok := storagegovernor.EstimateMedia(storagegovernor.MediaEstimate{
		DeclaredBytes: info.Size(), DurationMS: 30_000,
	})
	if !ok {
		t.Fatal("source has no transcode storage estimate")
	}
	store := &transcodeStore{}
	stage := New(store, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		if err := os.WriteFile(request.Out, nil, 0o600); err != nil {
			return tools.MediaQuality{}, err
		}
		if err := os.Truncate(request.Out, budget.ReservationBytes+1); err != nil {
			return tools.MediaQuality{}, err
		}
		return tools.MediaQuality{DurationMs: 30_000}, nil
	}
	stage.WithStorageGovernor(storagegovernor.New(mediaassetfixture.CapacityMeter{Measurement: storagegovernor.Measurement{
		ID: "clips", TotalBytes: 64 * storagegovernor.GiB, FreeBytes: 60 * storagegovernor.GiB,
	}}, func(storagegovernor.Domain) storagegovernor.Policy {
		return storagegovernor.Policy{SoftBudgetBytes: storagegovernor.GiB}
	}))

	_, err = stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: hash, Path: rel, Name: "oversized", DurationMs: 30_000,
	}})
	if err == nil || !strings.Contains(err.Error(), string(storagegovernor.ReasonEstimateUnknown)) {
		t.Fatalf("Run error = %v, want estimate ceiling", err)
	}
	if store.oldHash != "" {
		t.Fatalf("catalog was re-keyed after storage overrun: %q", store.oldHash)
	}
	if _, err := os.Stat(oldFull); err != nil {
		t.Fatalf("source changed after storage overrun: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, transcodeStagingDir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("oversized transcode left private output: %v", entries)
	}
}

func TestTranscodeStage_RecoversAPublishedPairAfterStoreFailure(t *testing.T) {
	dir := t.TempDir()
	oldHash := writeContentAddressedClip(t, dir, []byte("original"), ".mkv")
	oldRel := filepath.ToSlash(cliplibrary.ClipRelPath(oldHash, ".mkv"))
	stored := &transcodeStore{err: errors.New("commit failed")}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}
	stage := New(stored, probe, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return tools.MediaQuality{}, os.WriteFile(req.Out, []byte("replacement"), 0o644)
	}
	clip := clipstore.Clip{Clip: clips.Clip{Hash: oldHash, Path: oldRel, Name: "Named advert", Role: clips.Commercial}}

	if _, err := stage.Run(context.Background(), clip); err == nil {
		t.Fatal("first run succeeded despite the simulated store failure")
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(oldRel))); err != nil {
		t.Fatalf("store failure removed the original: %v", err)
	}
	// The verified replacement is deliberately retained. The retry recognizes its marker and
	// finishes the database re-key instead of rejecting the clip as a collision forever.
	out, err := stage.Run(context.Background(), clip)
	if err != nil {
		t.Fatal(err)
	}
	if out.Clip.Hash == oldHash || stored.clip.Hash != out.Clip.Hash {
		t.Errorf("retry did not complete replacement: %+v / %+v", out.Clip, stored.clip)
	}
}

func TestTranscodeStage_RekeysBytesAndPreservesHumanMetadata(t *testing.T) {
	dir := t.TempDir()
	oldBytes := []byte("the original container bytes")
	newBytes := []byte("the verified mezzanine bytes are different")
	oldHash := writeContentAddressedClip(t, dir, oldBytes, ".mkv")
	oldRel := filepath.ToSlash(cliplibrary.ClipRelPath(oldHash, ".mkv"))
	oldFull := filepath.Join(dir, filepath.FromSlash(oldRel))

	stored := &transcodeStore{}
	probe := func(_ context.Context, path string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}
	stage := New(stored, probe, dir, tools.DefaultMezzanine(), nil, nil,
		func() time.Time { return time.Unix(1_900_000_000, 0) })
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return tools.MediaQuality{}, os.WriteFile(req.Out, newBytes, 0o644)
	}

	in := clipstore.Clip{Clip: clips.Clip{
		Hash: oldHash, Path: oldRel, Name: "Burger Barn 1993", Role: clips.Commercial,
		Era: 1993, Audience: clips.Kids, Category: "fast_food", Source: "archive:wktl",
		Held: true,
	}, UpdatedAt: time.Unix(1_800_000_000, 0)}
	out, err := stage.Run(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}

	newHash, err := asset.ClipID(filepath.Join(dir, filepath.FromSlash(out.Clip.Path)))
	if err != nil {
		t.Fatal(err)
	}
	if out.Clip.Hash != newHash || stored.clip.Hash != newHash {
		t.Fatalf("transformed identity = %q / stored %q, want content hash %q", out.Clip.Hash, stored.clip.Hash, newHash)
	}
	if want := filepath.ToSlash(cliplibrary.ClipRelPath(newHash, ".mp4")); out.Clip.Path != want {
		t.Errorf("transformed path = %q, want canonical %q", out.Clip.Path, want)
	}
	if stored.oldHash != oldHash {
		t.Errorf("replaced hash = %q, want %q", stored.oldHash, oldHash)
	}
	if stored.clip.Name != in.Name || stored.clip.Source != in.Source {
		t.Errorf("human metadata did not follow the transform: %+v", stored.clip.Clip)
	}
	if _, err := os.Stat(oldFull); !os.IsNotExist(err) {
		t.Errorf("old media still exists after durable replacement: %v", err)
	}

	tags, ok := asset.ReadSidecarTags(filepath.Join(dir, filepath.FromSlash(out.Clip.Path)))
	if !ok {
		t.Fatal("transformed clip has no sidecar")
	}
	if tags.OriginalName != in.Name {
		t.Errorf("originalName = %q, want display name %q — a split child must not rescan as a hash", tags.OriginalName, in.Name)
	}
	if tags.Mezzanine != tools.DefaultMezzanine().ID() || tags.Era != in.Era {
		t.Errorf("sidecar did not carry the transform metadata: %+v", tags)
	}
	if tags.MediaAssets == nil || tags.MediaAssets.SourceMaster.ClipHash != oldHash {
		t.Fatalf("playable sidecar lost source-master lineage: %+v", tags.MediaAssets)
	}
	masterPath := filepath.Join(dir, filepath.FromSlash(tags.MediaAssets.SourceMaster.Path))
	masterBytes, err := os.ReadFile(masterPath)
	if err != nil {
		t.Fatalf("retained source master is unavailable after replacement: %v", err)
	}
	if !bytes.Equal(masterBytes, oldBytes) {
		t.Fatalf("retained source master = %q, want exact input %q", masterBytes, oldBytes)
	}

	// Drive the real scanner over the transformed layout. This is the lifecycle seam that
	// originally replaced the title with the stale hash on the pass after transcode.
	clips, skipped, err := scanDir(context.Background(), dir, probe)
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 0 || len(clips) != 1 {
		t.Fatalf("rescan = %d clips / %d skipped, want one clean clip", len(clips), skipped)
	}
	if clips[0].ID != newHash || clips[0].Name != in.Name || clips[0].Path != out.Clip.Path {
		t.Errorf("rescan lost identity/title/path: %+v", clips[0])
	}
}

func TestTranscodeStage_IdenticalOutputAlreadyAtCanonicalPath(t *testing.T) {
	dir := t.TempDir()
	bytes := []byte("already normalized mezzanine bytes")
	hash := writeContentAddressedClip(t, dir, bytes, ".mp4")
	rel := filepath.ToSlash(cliplibrary.ClipRelPath(hash, ".mp4"))
	stored := &transcodeStore{}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}
	stage := New(stored, probe, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return tools.MediaQuality{}, os.WriteFile(req.Out, bytes, 0o644)
	}

	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: hash, Path: rel, Name: "Already normalized", Role: clips.Commercial,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Clip.Hash != hash || out.Clip.Path != rel || stored.oldHash != hash || stored.clip.Hash != hash {
		t.Fatalf("same-identity result = %+v, stored old=%q clip=%+v", out.Clip, stored.oldHash, stored.clip)
	}
	got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(bytes) {
		t.Fatalf("canonical media changed: %q", got)
	}
	tags, ok := asset.ReadSidecarTags(filepath.Join(dir, filepath.FromSlash(rel)))
	if !ok || tags.Mezzanine != tools.DefaultMezzanine().ID() || tags.MediaQuality == nil {
		t.Fatalf("canonical sidecar = %+v, ok=%v", tags, ok)
	}
}

func TestTranscodeStage_IdenticalOutputMovesToCanonicalPath(t *testing.T) {
	dir := t.TempDir()
	bytes := []byte("unchanged bytes in a noncanonical container path")
	hash := writeContentAddressedClip(t, dir, bytes, ".mkv")
	oldRel := filepath.ToSlash(cliplibrary.ClipRelPath(hash, ".mkv"))
	stored := &transcodeStore{}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}
	stage := New(stored, probe, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return tools.MediaQuality{}, os.WriteFile(req.Out, bytes, 0o644)
	}

	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: hash, Path: oldRel, Name: "Move without re-key", Role: clips.Commercial,
	}})
	if err != nil {
		t.Fatal(err)
	}
	wantRel := filepath.ToSlash(cliplibrary.ClipRelPath(hash, ".mp4"))
	if out.Clip.Hash != hash || out.Clip.Path != wantRel || stored.oldHash != hash || stored.clip.Hash != hash {
		t.Fatalf("same-identity move = %+v, stored old=%q clip=%+v", out.Clip, stored.oldHash, stored.clip)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(oldRel))); !os.IsNotExist(err) {
		t.Fatalf("old path survived canonical move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(wantRel))); err != nil {
		t.Fatalf("canonical path missing: %v", err)
	}
}

func TestScanDir_IgnoresTranscodeStaging(t *testing.T) {
	dir := t.TempDir()
	stageDir := filepath.Join(dir, transcodeStagingDir)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "partial.mp4"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	clips, skipped, err := scanDir(context.Background(), dir, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(clips) != 0 || skipped != 0 {
		t.Fatalf("staging leaked into catalog: clips=%d skipped=%d", len(clips), skipped)
	}
}

func TestTranscodeStage_RejectsNearTotalBlackContentAndPersistsEvidence(t *testing.T) {
	dir := t.TempDir()
	oldHash := writeContentAddressedClip(t, dir, []byte("original"), ".mkv")
	oldRel := filepath.ToSlash(cliplibrary.ClipRelPath(oldHash, ".mkv"))
	stored := &transcodeStore{}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}
	stage := New(stored, probe, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return tools.MediaQuality{DurationMs: 30_000, Black: []tools.Interval{{StartMs: 0, EndMs: 28_000}}},
			os.WriteFile(req.Out, []byte("replacement"), 0o644)
	}
	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: oldHash, Path: oldRel, Name: "Named advert", Role: clips.Commercial,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Verdict != pipelinestate.VerdictReject || out.Reason != pipelinestate.ReasonBlackContent {
		t.Fatalf("quality verdict = %v/%q (%s)", out.Verdict, out.Reason, out.Detail)
	}
	tags, ok := asset.ReadSidecarTags(filepath.Join(dir, filepath.FromSlash(out.Clip.Path)))
	if !ok || tags.MediaQuality == nil || len(tags.MediaQuality.Black) != 1 {
		t.Fatalf("sidecar quality evidence = %+v ok=%v", tags.MediaQuality, ok)
	}
}

// The state a transcode leaves when its verdict's hold/tombstone write failed: the mezzanine and
// an anomalous report are on disk. The next pass must re-emit that verdict from the sidecar.
func TestTranscodeStage_ReemitsPersistedAnomalousQualityWithoutDecoding(t *testing.T) {
	dir := t.TempDir()
	hash := writeContentAddressedClip(t, dir, []byte("mezzanine"), ".mp4")
	rel := filepath.ToSlash(cliplibrary.ClipRelPath(hash, ".mp4"))
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := asset.WriteSidecarTags(full, asset.SidecarTags{
		OriginalName: "Silent advert", Mezzanine: tools.DefaultMezzanine().ID(),
		MediaQuality: &tools.MediaQuality{DurationMs: 30_000, Silence: []tools.Interval{{StartMs: 0, EndMs: 29_000}}},
	}, false); err != nil {
		t.Fatal(err)
	}
	stage := New(&transcodeStore{}, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(context.Context, tools.TranscodeRequest, func(int)) (tools.MediaQuality, error) {
		t.Fatal("a persisted verdict must not be re-encoded")
		return tools.MediaQuality{}, nil
	}
	clip := clipstore.Clip{Clip: clips.Clip{Hash: hash, Path: rel, Name: "Silent advert", Role: clips.Commercial}}
	if applies, _ := stage.Applies(context.Background(), clip); !applies {
		t.Fatal("an anomalous report must remain applicable until its airability gate is durable")
	}
	retry, err := stage.Run(context.Background(), clip)
	if err != nil || retry.Verdict != pipelinestate.VerdictReject || retry.Reason != pipelinestate.ReasonSilentContent {
		t.Fatalf("persisted quality retry = %+v, %v", retry, err)
	}
}
