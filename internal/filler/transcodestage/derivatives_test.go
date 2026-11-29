package transcodestage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/mediaassets"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/testkit/mediaassetfixture"
)

func TestTranscodeStage_ConditionsEvidenceBoundChildAgainstExactEvidenceAsset(t *testing.T) {
	out, measurements, stored, childHash, err := runEvidenceBoundConditioning(t, 30_000)
	if err != nil || out.Verdict != pipelinestate.VerdictContinue || measurements != 2 || stored.oldHash != childHash {
		t.Fatalf("evidence-bound conditioning = %+v, measurements=%d stored=%q err=%v", out, measurements, stored.oldHash, err)
	}
}

// The probe truncates format.duration to the millisecond and conditioning evidence rounds it, so a
// staged file 1 ms short of its measured container is the same length and publishes at the
// evidence's; any other gap is a different file and holds for review.
func TestTranscodeStage_ConditionedChildTakesTheMeasuredContainerLength(t *testing.T) {
	for _, tc := range []struct {
		probedMs  int64
		publishes bool
	}{
		{probedMs: 30_000, publishes: true},
		{probedMs: 29_999, publishes: true},
		{probedMs: 29_998},
		{probedMs: 30_001},
	} {
		t.Run(fmt.Sprint(tc.probedMs), func(t *testing.T) {
			out, _, stored, _, err := runEvidenceBoundConditioning(t, tc.probedMs)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.publishes {
				if out.Verdict != pipelinestate.VerdictReview || stored.oldHash != "" {
					t.Fatalf("probed %d ms against a 30000 ms container = %+v, replaced=%q; want held for review",
						tc.probedMs, out, stored.oldHash)
				}
				return
			}
			if out.Verdict != pipelinestate.VerdictContinue || stored.clip.DurationMs != 30_000 {
				t.Fatalf("probed %d ms = %+v, duration %d; want published at the measured 30000 ms",
					tc.probedMs, out, stored.clip.DurationMs)
			}
		})
	}
}

func runEvidenceBoundConditioning(t *testing.T, probedMs int64) (filler.StageResult, int, *transcodeStore, string, error) {
	t.Helper()
	dir := t.TempDir()
	parentSource := filepath.Join(dir, "parent-source.mkv")
	if err := os.WriteFile(parentSource, []byte("parent source master bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	parentSourceHash, err := asset.ClipID(parentSource)
	if err != nil {
		t.Fatal(err)
	}
	master, err := preserveSourceMaster(context.Background(), dir, parentSource, parentSourceHash, asset.SidecarTags{})
	if err != nil {
		t.Fatal(err)
	}
	tool := tools.MediaToolIdentity{
		Name: "ffmpeg", Version: "ffmpeg version fixture",
		ExecutableSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	evidenceBytes := []byte("the exact evidence rendition used to detect and cut")
	evidence, err := mediaassets.BuildDerivative(context.Background(), mediaassets.DerivativeRequest{
		ClipDir: dir, Source: master, Input: tools.Probed{DurationMs: 61_000, Height: 480},
		Recipe: tools.EvidenceDerivativeRecipe(tools.DefaultMezzanine()), Tool: tool,
		Probe: func(context.Context, string) (tools.Probed, error) {
			return tools.Probed{DurationMs: 61_000, Height: 480}, nil
		},
		Verify: func(_ context.Context, _, _ string, durationMs int64, keyframeSeconds int, hadAudio bool, targetLUFS float64) (tools.DerivativeQC, error) {
			return mediaassetfixture.DerivativeQC(durationMs, keyframeSeconds, hadAudio, targetLUFS), nil
		},
		Transcode: func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
			return tools.MediaQuality{DurationMs: 61_000}, os.WriteFile(request.Out, evidenceBytes, 0o600)
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	parentHash := writeContentAddressedClip(t, dir, []byte("playback rendition differs from evidence"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	parentFull := filepath.Join(dir, filepath.FromSlash(parentRel))
	if err := asset.WriteSidecarTags(parentFull, asset.SidecarTags{MediaAssets: &asset.Manifest{
		Version: asset.ManifestVersion, SourceMaster: master, Evidence: &evidence,
	}}, false); err != nil {
		t.Fatal(err)
	}
	childHash := writeContentAddressedClip(t, dir, []byte("reviewed child cut from evidence"), ".mkv")
	childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mkv"))
	childFull := filepath.Join(dir, filepath.FromSlash(childRel))
	if err := asset.WriteSidecarTags(childFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
		ChildHash: childHash, ParentHash: parentHash,
		ParentAssetRole: string(split.SourceEvidence), ParentAssetSHA256: evidence.Asset.SHA256,
		IntendedStartMs: 1_000, IntendedEndMs: 31_000,
	}}, false); err != nil {
		t.Fatal(err)
	}

	before := mediaassetfixture.ConditioningMeasurement(-28.4)
	after := mediaassetfixture.ConditioningMeasurement(-23.1)
	for i := range after.Cuts[0].Streams {
		after.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
		after.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
	}
	stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
		Hash: parentHash, Path: parentRel, DurationMs: 61_000, IsComposite: true,
	}}}}
	stage := New(stored, func(_ context.Context, path string) (tools.Probed, error) {
		if path == childFull {
			return tools.Probed{DurationMs: 30_000, Height: 480}, nil
		}
		return tools.Probed{DurationMs: probedMs, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return after.Quality, os.WriteFile(request.Out, []byte("conditioned playback child"), 0o600)
	}
	measurements := 0
	stage.WithConditioning(func(_ context.Context, request tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
		gotParent, err := os.ReadFile(request.ParentPath)
		if err != nil || !bytes.Equal(gotParent, evidenceBytes) {
			t.Fatalf("conditioning parent bytes = %q, %v; want exact evidence bytes", gotParent, err)
		}
		measurements++
		if measurements == 1 {
			return before, nil
		}
		return after, nil
	})

	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: childHash, Path: childRel, Name: "Reviewed child", Role: clips.Commercial, ParentHash: parentHash,
	}})
	return out, measurements, stored, childHash, err
}

// #2121: one encode from the master serves both roles. The playback rendition is the evidence
// bytes, never a second encode, and both lineages stay bound to the master they came from.
func TestTranscodeStage_OneEncodeFromMasterServesEvidenceAndPlayback(t *testing.T) {
	dir := t.TempDir()
	oldHash := writeContentAddressedClip(t, dir, []byte("authoritative source master"), ".mkv")
	oldRel := filepath.ToSlash(cliplibrary.ClipRelPath(oldHash, ".mkv"))
	stored := &transcodeStore{}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}
	stage := New(stored, probe, dir, tools.DefaultMezzanine(), nil, func() float64 { return -23 }, time.Now).WithMediaDerivatives()
	tool := tools.MediaToolIdentity{Name: "ffmpeg", Version: "ffmpeg version fixture", ExecutableSHA256: strings.Repeat("a", 64)}
	stage.identifyFFmpeg = func(context.Context, string) (tools.MediaToolIdentity, error) { return tool, nil }
	stage.verifyDerivative = func(_ context.Context, _, _ string, durationMs int64, keyframeSeconds int, hadAudio bool, targetLUFS float64) (tools.DerivativeQC, error) {
		return mediaassetfixture.DerivativeQC(durationMs, keyframeSeconds, hadAudio, targetLUFS), nil
	}
	var evidenceInput string
	stage.evidenceTranscode = func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		evidenceInput = request.In
		// #2032: no derivative is levelled on disk; playout corrects it at air time.
		if request.Profile.KeyframeSeconds != 1 || request.TargetLUFS != 0 {
			t.Fatalf("evidence recipe = %+v", request)
		}
		return tools.MediaQuality{DurationMs: 30_000, Black: []tools.Interval{{StartMs: 0, EndMs: 120}}},
			os.WriteFile(request.Out, []byte("the one derivative encode"), 0o600)
	}
	stage.transcode = func(context.Context, tools.TranscodeRequest, func(int)) (tools.MediaQuality, error) {
		t.Fatal("a top-level clip's playback rendition was encoded a second time")
		return tools.MediaQuality{}, nil
	}

	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{Hash: oldHash, Path: oldRel, Name: "Advert", Role: clips.Commercial}})
	if err != nil {
		t.Fatal(err)
	}
	tags, state := asset.ReadSidecarTagsState(filepath.Join(dir, filepath.FromSlash(out.Clip.Path)))
	if state != asset.SidecarValid || tags.MediaAssets == nil || tags.MediaAssets.Evidence == nil || tags.MediaAssets.Playback == nil {
		t.Fatalf("media asset manifest = %+v state=%v", tags.MediaAssets, state)
	}
	masterPath := filepath.Join(dir, filepath.FromSlash(tags.MediaAssets.SourceMaster.Path))
	if evidenceInput != masterPath {
		t.Fatalf("evidence input %q, want master %q", evidenceInput, masterPath)
	}
	if tags.MediaAssets.Playback.Asset.SHA256 != tags.MediaAssets.Evidence.Asset.SHA256 {
		t.Fatalf("playback %s is not the evidence bytes %s", tags.MediaAssets.Playback.Asset.SHA256, tags.MediaAssets.Evidence.Asset.SHA256)
	}
	if got := tags.MediaAssets.Playback.Quality.Black; len(got) != 1 {
		t.Fatalf("playback quality %+v does not carry the evidence encode's detector findings", tags.MediaAssets.Playback.Quality)
	}
	if tags.MediaAssets.Evidence.InputSHA256 != tags.MediaAssets.SourceMaster.SHA256 ||
		tags.MediaAssets.Playback.InputSHA256 != tags.MediaAssets.SourceMaster.SHA256 {
		t.Fatalf("derivatives are not independently bound to master: %+v", tags.MediaAssets)
	}
	if !tags.MediaAssets.Evidence.QC.CompleteDecode || !tags.MediaAssets.Playback.QC.Seekable {
		t.Fatalf("derivative QC was not persisted: %+v", tags.MediaAssets)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(tags.MediaAssets.Evidence.Asset.Path))); err != nil {
		t.Fatalf("evidence derivative is unavailable: %v", err)
	}
}

// #2121: with a host wired, the derivative encodes on its measured family, read once for the clip,
// and both roles' recipes and the profile mark name that encoder rather than the fixed profile's.
func TestTranscodeStage_EncodesBothDerivativesOnTheHostFamily(t *testing.T) {
	dir := t.TempDir()
	oldHash := writeContentAddressedClip(t, dir, []byte("hardware host master"), ".mkv")
	oldRel := filepath.ToSlash(cliplibrary.ClipRelPath(oldHash, ".mkv"))
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}
	reads := 0
	host := encode.HostProfile{Family: encode.FamilyNVENC, Encoder: encode.EncoderNVENC}
	stage := New(&transcodeStore{}, probe, dir, tools.DefaultMezzanine(), nil, nil, time.Now).
		WithMediaDerivatives().
		WithEncodeHost(func() encode.HostProfile { reads++; return host })
	tool := tools.MediaToolIdentity{Name: "ffmpeg", Version: "ffmpeg version fixture", ExecutableSHA256: strings.Repeat("a", 64)}
	stage.identifyFFmpeg = func(context.Context, string) (tools.MediaToolIdentity, error) { return tool, nil }
	stage.verifyDerivative = func(_ context.Context, _, _ string, durationMs int64, keyframeSeconds int, hadAudio bool, targetLUFS float64) (tools.DerivativeQC, error) {
		return mediaassetfixture.DerivativeQC(durationMs, keyframeSeconds, hadAudio, targetLUFS), nil
	}
	onHost := func(role string) func(context.Context, tools.TranscodeRequest, func(int)) (tools.MediaQuality, error) {
		return func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
			if request.Profile.Family != encode.FamilyNVENC || request.Host.Family != encode.FamilyNVENC {
				t.Fatalf("%s encode is not on the host family: %+v", role, request)
			}
			return tools.MediaQuality{DurationMs: 30_000}, os.WriteFile(request.Out, []byte(role+" derivative"), 0o600)
		}
	}
	stage.evidenceTranscode, stage.transcode = onHost("evidence"), onHost("playback")

	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{Hash: oldHash, Path: oldRel, Name: "Advert", Role: clips.Commercial}})
	if err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Errorf("host read %d times for one clip, want once", reads)
	}
	tags, _ := asset.ReadSidecarTagsState(filepath.Join(dir, filepath.FromSlash(out.Clip.Path)))
	if tags.MediaAssets == nil || tags.MediaAssets.Evidence == nil || tags.MediaAssets.Playback == nil {
		t.Fatalf("media asset manifest = %+v", tags.MediaAssets)
	}
	for role, recipe := range map[string]tools.DerivativeRecipe{"evidence": tags.MediaAssets.Evidence.Recipe, "playback": tags.MediaAssets.Playback.Recipe} {
		if recipe.VideoEncoder != "h264_nvenc" || recipe.Preset != "" {
			t.Errorf("%s recipe names %s preset %q, want the host's h264_nvenc", role, recipe.VideoEncoder, recipe.Preset)
		}
	}
	if want := tools.FileMezzanine(host).ID(); tags.Mezzanine != want {
		t.Errorf("profile mark %q, want %q", tags.Mezzanine, want)
	}
}

// #2032: a clip the air-time boost limit cannot bring to the target is refused, not aired quiet.
// The household's quietest ad measured -33.7 LUFS, 10.7 dB under -23. A clip just inside the
// limit still continues.
func TestTranscodeStage_RefusesAClipTooQuietToCorrect(t *testing.T) {
	for _, tc := range []struct {
		name     string
		measured float64
		refused  bool
	}{
		{"too quiet", -33.7, true},
		{"quiet but correctable", -28.5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			oldHash := writeContentAddressedClip(t, dir, []byte("quiet source master "+tc.name), ".mkv")
			oldRel := filepath.ToSlash(cliplibrary.ClipRelPath(oldHash, ".mkv"))
			stored := &transcodeStore{}
			probe := func(context.Context, string) (tools.Probed, error) {
				return tools.Probed{DurationMs: 30_000, Height: 480}, nil
			}
			stage := New(stored, probe, dir, tools.DefaultMezzanine(), nil, func() float64 { return -23 }, time.Now).WithMediaDerivatives()
			stage.identifyFFmpeg = func(context.Context, string) (tools.MediaToolIdentity, error) {
				return tools.MediaToolIdentity{Name: "ffmpeg", Version: "fixture", ExecutableSHA256: strings.Repeat("d", 64)}, nil
			}
			stage.verifyDerivative = func(_ context.Context, _, _ string, durationMs int64, keyframeSeconds int, hadAudio bool, _ float64) (tools.DerivativeQC, error) {
				return mediaassetfixture.DerivativeQC(durationMs, keyframeSeconds, hadAudio, tc.measured), nil
			}
			stage.evidenceTranscode = func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
				return tools.MediaQuality{DurationMs: 30_000}, os.WriteFile(request.Out, []byte("evidence"), 0o600)
			}
			stage.transcode = func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
				return tools.MediaQuality{DurationMs: 30_000}, os.WriteFile(request.Out, []byte("playback "+tc.name), 0o600)
			}

			out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{Hash: oldHash, Path: oldRel, Name: "Advert", Role: clips.Commercial}})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.refused {
				if out.Verdict != pipelinestate.VerdictContinue {
					t.Fatalf("correctable clip = %+v, want it to continue", out)
				}
				return
			}
			if out.Verdict != pipelinestate.VerdictReject || out.Reason != pipelinestate.ReasonTooQuiet || !strings.Contains(out.Detail, "-33.7 LUFS") {
				t.Fatalf("too-quiet clip = %+v, want rejected too_quiet with its measurement", out)
			}
			if stored.oldHash != "" {
				t.Fatalf("a refused clip was published into the catalog as %q", stored.oldHash)
			}
		})
	}
}

func TestTranscodeStage_PlaybackQCFailurePreservesSourceAndCatalogIdentity(t *testing.T) {
	dir := t.TempDir()
	sourceBytes := []byte("source must survive a failed playback verification")
	sourceHash := writeContentAddressedClip(t, dir, sourceBytes, ".mkv")
	sourceRel := filepath.ToSlash(cliplibrary.ClipRelPath(sourceHash, ".mkv"))
	sourceFull := filepath.Join(dir, filepath.FromSlash(sourceRel))
	stored := &transcodeStore{}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}
	stage := New(stored, probe, dir, tools.DefaultMezzanine(), nil, nil, time.Now).WithMediaDerivatives()
	stage.identifyFFmpeg = func(context.Context, string) (tools.MediaToolIdentity, error) {
		return tools.MediaToolIdentity{Name: "ffmpeg", Version: "fixture", ExecutableSHA256: strings.Repeat("c", 64)}, nil
	}
	stage.evidenceTranscode = func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return tools.MediaQuality{DurationMs: 30_000}, os.WriteFile(request.Out, []byte("verified evidence"), 0o600)
	}
	stage.transcode = func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return tools.MediaQuality{DurationMs: 30_000}, os.WriteFile(request.Out, []byte("unseekable playback"), 0o600)
	}
	verified := 0
	stage.verifyDerivative = func(_ context.Context, _, _ string, durationMs int64, keyframeSeconds int, hadAudio bool, targetLUFS float64) (tools.DerivativeQC, error) {
		verified++
		if verified == 2 {
			return tools.DerivativeQC{}, errors.New("midpoint seek failed")
		}
		return mediaassetfixture.DerivativeQC(durationMs, keyframeSeconds, hadAudio, targetLUFS), nil
	}

	if _, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: sourceHash, Path: sourceRel, Name: "Advert", Role: clips.Commercial,
	}}); err == nil || !strings.Contains(err.Error(), "midpoint seek failed") {
		t.Fatalf("playback verification error = %v", err)
	}
	got, err := os.ReadFile(sourceFull)
	if err != nil || !bytes.Equal(got, sourceBytes) {
		t.Fatalf("source after failed verification = %q, %v", got, err)
	}
	if stored.oldHash != "" {
		t.Fatalf("catalog was re-keyed after failed verification: %q", stored.oldHash)
	}
}

func TestTranscodeStage_BackfillsEvidenceWithoutReencodingExistingPlayback(t *testing.T) {
	dir := t.TempDir()
	sourceBytes := []byte("legacy playback is the best source still available")
	hash := writeContentAddressedClip(t, dir, sourceBytes, ".mp4")
	rel := filepath.ToSlash(cliplibrary.ClipRelPath(hash, ".mp4"))
	full := filepath.Join(dir, filepath.FromSlash(rel))
	quality := tools.MediaQuality{EvidenceVersion: tools.MediaQualityEvidenceV1,
		Provenance: tools.MediaQualityProvenanceFFmpegDetectors, DurationMs: 30_000}
	if err := asset.WriteSidecarTags(full, asset.SidecarTags{OriginalName: "Legacy advert", Mezzanine: tools.DefaultMezzanine().ID(), MediaQuality: &quality}, false); err != nil {
		t.Fatal(err)
	}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}
	stage := New(&transcodeStore{}, probe, dir, tools.DefaultMezzanine(), nil, nil, time.Now).WithMediaDerivatives()
	stage.identifyFFmpeg = func(context.Context, string) (tools.MediaToolIdentity, error) {
		return tools.MediaToolIdentity{Name: "ffmpeg", Version: "fixture", ExecutableSHA256: strings.Repeat("b", 64)}, nil
	}
	stage.verifyDerivative = func(_ context.Context, _, _ string, durationMs int64, keyframeSeconds int, hadAudio bool, targetLUFS float64) (tools.DerivativeQC, error) {
		return mediaassetfixture.DerivativeQC(durationMs, keyframeSeconds, hadAudio, targetLUFS), nil
	}
	stage.evidenceTranscode = func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return quality, os.WriteFile(request.Out, []byte("evidence from legacy playback"), 0o600)
	}
	stage.transcode = func(context.Context, tools.TranscodeRequest, func(int)) (tools.MediaQuality, error) {
		t.Fatal("backfill must not create another playback generation")
		return tools.MediaQuality{}, nil
	}
	clip := clipstore.Clip{Clip: clips.Clip{Hash: hash, Path: rel, Name: "Legacy advert", Role: clips.Commercial}}
	if applies, _ := stage.Applies(context.Background(), clip); !applies {
		t.Fatal("legacy playback without evidence did not re-enter the rung")
	}
	out, err := stage.Run(context.Background(), clip)
	if err != nil || out.Verdict != pipelinestate.VerdictContinue {
		t.Fatalf("backfill result = %+v, %v", out, err)
	}
	got, err := os.ReadFile(full)
	if err != nil || !bytes.Equal(got, sourceBytes) {
		t.Fatalf("legacy playback was rewritten: %q, %v", got, err)
	}
	tags, state := asset.ReadSidecarTagsState(full)
	if state != asset.SidecarValid || tags.MediaAssets == nil || tags.MediaAssets.Evidence == nil || tags.MediaAssets.Playback != nil {
		t.Fatalf("backfilled asset manifest = %+v state=%v", tags.MediaAssets, state)
	}
	if applies, reason := stage.Applies(context.Background(), clip); applies {
		t.Fatalf("completed evidence backfill still applies: %s", reason)
	}
}

func TestTranscodeStage_DerivativeReuseVerifiesCurrentBytes(t *testing.T) {
	for _, role := range []asset.Role{asset.RoleEvidence, asset.RolePlayback} {
		t.Run(string(role), func(t *testing.T) {
			dir := t.TempDir()
			stage, counts, clip := derivativeReuseFixture(t, dir)
			out, err := stage.Run(context.Background(), clip)
			if err != nil {
				t.Fatal(err)
			}
			clip = out.Clip
			if counts.evidence != 1 || counts.playback != 0 {
				t.Fatalf("initial derivative builds = %+v, want one encode serving both roles", counts)
			}

			full := derivativeAssetPath(t, dir, clip, role)
			beforeSparse, err := asset.ClipID(full)
			if err != nil {
				t.Fatal(err)
			}
			beforeFull, size, err := asset.FileSHA256(full)
			if err != nil {
				t.Fatal(err)
			}
			mutateDerivativeMiddleByte(t, full, size)
			afterSparse, err := asset.ClipID(full)
			if err != nil {
				t.Fatal(err)
			}
			afterFull, afterSize, err := asset.FileSHA256(full)
			if err != nil {
				t.Fatal(err)
			}
			if afterSparse != beforeSparse {
				t.Fatalf("sparse ClipID changed after middle-byte mutation: %s => %s", beforeSparse, afterSparse)
			}
			if afterFull == beforeFull || afterSize != size {
				t.Fatalf("full identity after mutation = (%s, %d), want changed digest and size %d", afterFull, afterSize, size)
			}

			if applies, reason := stage.Applies(context.Background(), clip); !applies {
				t.Fatalf("drifted %s derivative did not re-enter transcode: %s", role, reason)
			}
		})
	}
}

func TestTranscodeStage_CompletedReuseRejectsDriftedSourceMaster(t *testing.T) {
	dir := t.TempDir()
	stage, counts, clip := derivativeReuseFixture(t, dir)
	out, err := stage.Run(context.Background(), clip)
	if err != nil {
		t.Fatal(err)
	}
	clip = out.Clip
	tags, state := asset.ReadSidecarTagsState(filepath.Join(dir, filepath.FromSlash(clip.Path)))
	if state != asset.SidecarValid || tags.MediaAssets == nil || tags.MediaAssets.Evidence == nil || tags.MediaAssets.Playback == nil {
		t.Fatalf("completed derivative manifest = %+v state=%v", tags.MediaAssets, state)
	}
	evidencePath := filepath.Join(dir, filepath.FromSlash(tags.MediaAssets.Evidence.Asset.Path))
	playbackPath := filepath.Join(dir, filepath.FromSlash(tags.MediaAssets.Playback.Asset.Path))
	evidenceBytes, err := os.ReadFile(evidencePath)
	if err != nil {
		t.Fatal(err)
	}
	playbackBytes, err := os.ReadFile(playbackPath)
	if err != nil {
		t.Fatal(err)
	}
	masterPath := filepath.Join(dir, filepath.FromSlash(tags.MediaAssets.SourceMaster.Path))
	master, err := os.OpenFile(masterPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := master.WriteAt([]byte("x"), 0); err != nil {
		_ = master.Close()
		t.Fatal(err)
	}
	if err := master.Close(); err != nil {
		t.Fatal(err)
	}

	if applies, reason := stage.Applies(context.Background(), clip); !applies {
		t.Fatalf("drifted source master did not re-enter transcode: %s", reason)
	}
	if _, err := stage.Run(context.Background(), clip); err == nil {
		t.Fatalf("drifted source master Run error = %v", err)
	}
	if counts.evidence != 1 || counts.playback != 0 {
		t.Fatalf("drifted source master built or reused unverified derivatives: %+v", counts)
	}
	if got, err := os.ReadFile(evidencePath); err != nil || !bytes.Equal(got, evidenceBytes) {
		t.Fatalf("evidence changed after source-master rejection: %q, %v", got, err)
	}
	if got, err := os.ReadFile(playbackPath); err != nil || !bytes.Equal(got, playbackBytes) {
		t.Fatalf("playback changed after source-master rejection: %q, %v", got, err)
	}
}

func TestTranscodeStage_RunCannotReuseCachedQualityForDriftedDerivative(t *testing.T) {
	for _, role := range []asset.Role{asset.RoleEvidence, asset.RolePlayback} {
		t.Run(string(role), func(t *testing.T) {
			dir := t.TempDir()
			stage, counts, clip := derivativeReuseFixture(t, dir)
			out, err := stage.Run(context.Background(), clip)
			if err != nil {
				t.Fatal(err)
			}
			clip = out.Clip
			full := derivativeAssetPath(t, dir, clip, role)
			_, size, err := asset.FileSHA256(full)
			if err != nil {
				t.Fatal(err)
			}
			mutateDerivativeMiddleByte(t, full, size)

			if _, err := stage.Run(context.Background(), clip); err == nil ||
				!strings.Contains(err.Error(), string(role)+" derivative bytes do not match the manifest") {
				t.Fatalf("drifted %s Run error = %v, want exact-byte rejection", role, err)
			}
			if counts.evidence != 1 || counts.playback != 0 {
				t.Fatalf("drifted direct Run built or reused unverified derivatives: %+v", counts)
			}
		})
	}
}

func TestTranscodeStage_UnchangedDerivativeRetryReusesCompletedQuality(t *testing.T) {
	dir := t.TempDir()
	stage, counts, clip := derivativeReuseFixture(t, dir)
	out, err := stage.Run(context.Background(), clip)
	if err != nil {
		t.Fatal(err)
	}
	clip = out.Clip
	if applies, reason := stage.Applies(context.Background(), clip); applies || reason == "" {
		t.Fatalf("unchanged retry applies=%v reason=%q", applies, reason)
	}
	if _, err := stage.Run(context.Background(), clip); err != nil {
		t.Fatal(err)
	}
	if counts.evidence != 1 || counts.playback != 0 {
		t.Fatalf("unchanged retry rebuilt derivatives: %+v", counts)
	}
}

func TestTranscodeStage_DerivativeReuseRejectsPathSubstitution(t *testing.T) {
	t.Run("relative escape", func(t *testing.T) {
		dir := t.TempDir()
		stage, _, clip := derivativeReuseFixture(t, dir)
		out, err := stage.Run(context.Background(), clip)
		if err != nil {
			t.Fatal(err)
		}
		full := filepath.Join(dir, filepath.FromSlash(out.Clip.Path))
		tags, state := asset.ReadSidecarTagsState(full)
		if state != asset.SidecarValid || tags.MediaAssets == nil || tags.MediaAssets.Evidence == nil {
			t.Fatalf("completed derivative manifest = %+v state=%v", tags.MediaAssets, state)
		}
		tags.MediaAssets.Evidence.Asset.Path = "../escaped.mp4"
		if err := tags.MediaAssets.ValidateReuseFiles(context.Background(), dir, out.Clip.Path, out.Clip.Hash); err == nil {
			t.Fatal("relative evidence path escape was accepted")
		}
	})

	t.Run("symlink", func(t *testing.T) {
		dir := t.TempDir()
		stage, _, clip := derivativeReuseFixture(t, dir)
		out, err := stage.Run(context.Background(), clip)
		if err != nil {
			t.Fatal(err)
		}
		clip = out.Clip
		evidence := derivativeAssetPath(t, dir, clip, asset.RoleEvidence)
		bytes, err := os.ReadFile(evidence)
		if err != nil {
			t.Fatal(err)
		}
		substitute := filepath.Join(t.TempDir(), "evidence.mp4")
		if err := os.WriteFile(substitute, bytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(evidence); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(substitute, evidence); err != nil {
			t.Fatal(err)
		}
		if applies, reason := stage.Applies(context.Background(), clip); !applies {
			t.Fatalf("symlink-substituted evidence did not re-enter transcode: %s", reason)
		}
		if _, err := stage.Run(context.Background(), clip); err == nil || !strings.Contains(err.Error(), "evidence derivative bytes do not match the manifest") {
			t.Fatalf("symlink-substituted evidence Run error = %v", err)
		}
	})
}

func preserveSourceMaster(ctx context.Context, clipDir, sourcePath, clipHash string, tags asset.SidecarTags) (asset.Identity, error) {
	return asset.PreserveSourceMasterWithStorage(ctx, clipDir, sourcePath, clipHash, tags, nil)
}

type derivativeBuildCounts struct {
	evidence int
	playback int
}

func derivativeReuseFixture(t *testing.T, dir string) (*Stage, *derivativeBuildCounts, clipstore.Clip) {
	t.Helper()
	sourceHash := writeContentAddressedClip(t, dir, []byte(strings.Repeat("authoritative source master\n", 4096)), ".mkv")
	clip := clipstore.Clip{Clip: clips.Clip{Hash: sourceHash, Path: filepath.ToSlash(cliplibrary.ClipRelPath(sourceHash, ".mkv")), Name: "Fixture", Role: clips.Commercial}}
	counts := new(derivativeBuildCounts)
	stage := New(&transcodeStore{}, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, func() float64 { return -23 }, time.Now).WithMediaDerivatives()
	stage.identifyFFmpeg = func(context.Context, string) (tools.MediaToolIdentity, error) {
		return tools.MediaToolIdentity{Name: "ffmpeg", Version: "fixture", ExecutableSHA256: strings.Repeat("a", 64)}, nil
	}
	stage.verifyDerivative = func(_ context.Context, _, _ string, durationMs int64, keyframeSeconds int, hadAudio bool, targetLUFS float64) (tools.DerivativeQC, error) {
		return mediaassetfixture.DerivativeQC(durationMs, keyframeSeconds, hadAudio, targetLUFS), nil
	}
	stage.evidenceTranscode = func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		counts.evidence++
		return tools.MediaQuality{DurationMs: 30_000}, os.WriteFile(request.Out, []byte("evidence\n"+strings.Repeat("derivative-byte-", 200000)), 0o600)
	}
	stage.transcode = func(_ context.Context, request tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		counts.playback++
		return tools.MediaQuality{DurationMs: 30_000}, os.WriteFile(request.Out, []byte("playback\n"+strings.Repeat("derivative-byte-", 200000)), 0o600)
	}
	return stage, counts, clip
}

func derivativeAssetPath(t *testing.T, dir string, clip clipstore.Clip, role asset.Role) string {
	t.Helper()
	tags, state := asset.ReadSidecarTagsState(filepath.Join(dir, filepath.FromSlash(clip.Path)))
	if state != asset.SidecarValid || tags.MediaAssets == nil || tags.MediaAssets.Evidence == nil || tags.MediaAssets.Playback == nil {
		t.Fatalf("completed derivative manifest = %+v state=%v", tags.MediaAssets, state)
	}
	identity := tags.MediaAssets.Evidence.Asset
	if role == asset.RolePlayback {
		identity = tags.MediaAssets.Playback.Asset
	}
	return filepath.Join(dir, filepath.FromSlash(identity.Path))
}

func mutateDerivativeMiddleByte(t *testing.T, path string, size int64) {
	t.Helper()
	if size <= 2*asset.HashWindow {
		t.Fatalf("derivative is %d bytes; need more than two sparse-hash windows", size)
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	offset := size / 2
	var value [1]byte
	if _, err := file.ReadAt(value[:], offset); err != nil {
		t.Fatal(err)
	}
	value[0] ^= 0xff
	if _, err := file.WriteAt(value[:], offset); err != nil {
		t.Fatal(err)
	}
}
