package transcodestage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/testkit/mediaassetfixture"
)

func TestTranscodeStage_ConcurrentSyncHoldsPublishedConditionedTargetUntilCatalogRekey(t *testing.T) {
	dir := t.TempDir()
	parentHash := writeContentAddressedClip(t, dir, []byte("retained composite"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	sourceHash := writeContentAddressedClip(t, dir, []byte("reviewed child source"), ".mkv")
	sourceRel := filepath.ToSlash(cliplibrary.ClipRelPath(sourceHash, ".mkv"))
	sourceFull := filepath.Join(dir, filepath.FromSlash(sourceRel))
	if err := asset.WriteSidecarTags(sourceFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
		ChildHash: sourceHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
	}}, false); err != nil {
		t.Fatal(err)
	}

	before := mediaassetfixture.ConditioningMeasurement(-28.4)
	after := mediaassetfixture.ConditioningMeasurement(-23.1)
	for i := range after.Cuts[0].Streams {
		after.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
		after.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
	}
	published := make(chan clipstore.Clip, 1)
	resumeRekey := make(chan struct{})
	stageStore := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
		Hash: parentHash, Path: parentRel, IsComposite: true,
	}}}}
	stageStore.beforeReplace = func(_ string, target clipstore.Clip) {
		published <- target
		<-resumeRekey
	}
	stage := New(stageStore, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, func() float64 { return -23 }, time.Now)
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return after.Quality, os.WriteFile(req.Out, []byte("conditioned target bytes"), 0o600)
	}
	measurements := 0
	stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
		measurements++
		if measurements == 1 {
			return before, nil
		}
		return after, nil
	})

	type runResult struct {
		result filler.StageResult
		err    error
	}
	runDone := make(chan runResult, 1)
	go func() {
		result, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
			Hash: sourceHash, Path: sourceRel, Name: "Reviewed child", Role: clips.Commercial, ParentHash: parentHash,
		}})
		runDone <- runResult{result: result, err: err}
	}()
	target := <-published

	syncStore := &cleanupSyncStore{clips: map[string]clipstore.Clip{
		sourceHash: {Clip: clips.Clip{Hash: sourceHash, Path: sourceRel, Name: "Reviewed child", Role: clips.Commercial, ParentHash: parentHash}},
		parentHash: {Clip: clips.Clip{Hash: parentHash, Path: parentRel, Name: "Composite", IsComposite: true}},
	}}
	layout, err := cliplibrary.NewLayout(dir, "")
	if err != nil {
		close(resumeRekey)
		<-runDone
		t.Fatal(err)
	}
	_, syncErr := filler.NewSyncer(cleanupSyncSource{dir}, syncStore, layout, time.Now, nil).Sync(context.Background())
	observed, found, getErr := syncStore.GetClip(context.Background(), target.Hash)
	close(resumeRekey)
	run := <-runDone
	if syncErr != nil || getErr != nil || !found {
		t.Fatalf("concurrent Sync target = %+v, found=%v, syncErr=%v, getErr=%v", observed, found, syncErr, getErr)
	}
	if !observed.Held || observed.ParentHash != parentHash {
		t.Fatalf("concurrent Sync published target = %+v; want owner-bound conditioning hold", observed)
	}
	if run.err != nil || run.result.Verdict != pipelinestate.VerdictContinue {
		t.Fatalf("transcode result = %+v, err=%v", run.result, run.err)
	}
}

func TestTranscodeStage_PersistsConditioningBeforeAndAfterWithRekeyedLineage(t *testing.T) {
	dir := t.TempDir()
	parentHash := writeContentAddressedClip(t, dir, []byte("immutable parent compilation"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	childHash := writeContentAddressedClip(t, dir, []byte("reviewed stream-copy child"), ".mkv")
	childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mkv"))
	lineage := &asset.ConditioningLineage{ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 10_000, IntendedEndMs: 40_000}
	if err := asset.WriteSidecarTags(filepath.Join(dir, filepath.FromSlash(childRel)), asset.SidecarTags{
		OriginalName: "Reviewed advert", ConditioningLineage: lineage,
	}, false); err != nil {
		t.Fatal(err)
	}

	stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
		Hash: parentHash, Path: parentRel, Name: "Compilation", IsComposite: true,
	}}}}
	stage := New(stored, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	before := mediaassetfixture.ConditioningMeasurement(-28.4)
	after := mediaassetfixture.ConditioningMeasurement(-23.1)
	before.Cuts[0].Intended = tools.Interval{StartMs: 10_000, EndMs: 40_000}
	after.Cuts[0].Intended = before.Cuts[0].Intended
	for i := range after.Cuts[0].Streams {
		after.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
		after.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
	}
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return after.Quality, os.WriteFile(req.Out, []byte("measured mezzanine"), 0o644)
	}
	measurements := 0
	stage.WithConditioning(func(_ context.Context, req tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
		measurements++
		if measurements%2 == 1 {
			return before, nil
		}
		return after, nil
	})

	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: childHash, Path: childRel, Name: "Reviewed advert", Role: clips.Commercial,
		ParentHash: parentHash,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Verdict != pipelinestate.VerdictContinue || out.Clip.Hash == childHash || out.Clip.ParentHash != parentHash {
		t.Fatalf("transcode result = %+v", out)
	}
	tags, ok := asset.ReadSidecarTags(filepath.Join(dir, filepath.FromSlash(out.Clip.Path)))
	if !ok || tags.Conditioning == nil {
		t.Fatalf("replacement sidecar conditioning = %+v, ok=%v", tags.Conditioning, ok)
	}
	if !reflect.DeepEqual(tags.ConditioningLineage, lineage) ||
		!reflect.DeepEqual(tags.Conditioning.BeforeRewrite, before) ||
		!reflect.DeepEqual(tags.Conditioning.AfterRewrite, after) ||
		!reflect.DeepEqual(tags.Conditioning.DerivedParentEdgesAfterRewrite, before.Cuts[0]) {
		t.Fatalf("replacement evidence = lineage %+v conditioning %+v", tags.ConditioningLineage, tags.Conditioning)
	}
	for _, edge := range tags.Conditioning.AfterRewrite.Cuts[0].Streams {
		if edge.StartError.Available || edge.EndError.Available {
			t.Fatalf("raw post-rewrite packet edges were overwritten by derived evidence: %+v", edge)
		}
	}
	raw, err := os.ReadFile(tools.SidecarPathFor(filepath.Join(dir, filepath.FromSlash(out.Clip.Path))))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"derivedParentEdgesAfterRewrite"`)) ||
		bytes.Contains(raw, []byte(`"parentEdgesAfterRewrite"`)) {
		t.Fatalf("conditioning sidecar must name derived provenance explicitly: %s", raw)
	}
}

// The transcode's own detector pass watches the source on the source's timeline; the post-rewrite
// measurement watches the staged file on its container timeline, which a production mezzanine
// starts at the AAC priming offset. They cannot agree interval for interval, so a conditioned child
// persists the staged file's own measurement (#1719). The staged file's probed duration must still
// be the measured container's.
func TestTranscodeStage_ConditionedChildPersistsTheStagedFilesQualityEvidence(t *testing.T) {
	sourceTimeline := tools.MediaQuality{
		EvidenceVersion: tools.MediaQualityEvidenceV1,
		Provenance:      tools.MediaQualityProvenanceFFmpegDetectors,
		DurationMs:      30_000,
		Silence:         []tools.Interval{{StartMs: 25_999, EndMs: 30_000}},
	}
	for name, tc := range map[string]struct {
		probedMs    int64
		wantVerdict pipelinestate.Verdict
	}{
		"publishes the staged measurement":         {probedMs: 30_000, wantVerdict: pipelinestate.VerdictContinue},
		"holds when the probe disagrees on length": {probedMs: 30_021, wantVerdict: pipelinestate.VerdictReview},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			parentHash := writeContentAddressedClip(t, dir, []byte("immutable parent compilation"), ".mp4")
			parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
			childHash := writeContentAddressedClip(t, dir, []byte("reviewed stream-copy child"), ".mkv")
			childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mkv"))
			lineage := &asset.ConditioningLineage{ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 10_000, IntendedEndMs: 40_000}
			if err := asset.WriteSidecarTags(filepath.Join(dir, filepath.FromSlash(childRel)), asset.SidecarTags{
				OriginalName: "Reviewed advert", ConditioningLineage: lineage,
			}, false); err != nil {
				t.Fatal(err)
			}
			stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
				Hash: parentHash, Path: parentRel, Name: "Compilation", IsComposite: true,
			}}}}
			stage := New(stored, func(context.Context, string) (tools.Probed, error) {
				return tools.Probed{DurationMs: tc.probedMs, Height: 480}, nil
			}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
			before := mediaassetfixture.ConditioningMeasurement(-28.4)
			after := mediaassetfixture.ConditioningMeasurement(-23.1)
			before.Cuts[0].Intended = tools.Interval{StartMs: 10_000, EndMs: 40_000}
			after.Cuts[0].Intended = before.Cuts[0].Intended
			for i := range after.Cuts[0].Streams {
				after.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
				after.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
			}
			// The same trailing silence, on the staged file's container timeline.
			after.Quality.Silence = []tools.Interval{{StartMs: 26_021, EndMs: 30_000}}
			stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
				return sourceTimeline, os.WriteFile(req.Out, []byte("measured mezzanine"), 0o644)
			}
			measurements := 0
			stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
				measurements++
				if measurements%2 == 1 {
					return before, nil
				}
				return after, nil
			})

			out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
				Hash: childHash, Path: childRel, Name: "Reviewed advert", Role: clips.Commercial, ParentHash: parentHash,
			}})
			if err != nil {
				t.Fatal(err)
			}
			if out.Verdict != tc.wantVerdict {
				t.Fatalf("verdict = %v (%s), want %v", out.Verdict, out.Detail, tc.wantVerdict)
			}
			if tc.wantVerdict != pipelinestate.VerdictContinue {
				return
			}
			tags, ok := asset.ReadSidecarTags(filepath.Join(dir, filepath.FromSlash(out.Clip.Path)))
			if !ok || tags.MediaQuality == nil || tags.Conditioning == nil ||
				!reflect.DeepEqual(*tags.MediaQuality, after.Quality) ||
				!reflect.DeepEqual(tags.Conditioning.AfterRewrite.Quality, after.Quality) {
				t.Fatalf("persisted quality = %+v, want the staged file's measurement %+v", tags.MediaQuality, after.Quality)
			}
		})
	}
}

func TestTranscodeStage_ExistingConditionedOutputMustMatchTheCurrentChildEvidence(t *testing.T) {
	cases := []struct {
		name    string
		missing bool
		corrupt bool
		sparse  bool
		mutate  func(string, *asset.SidecarTags) []byte
	}{
		{name: "missing sidecar", missing: true, mutate: func(_ string, _ *asset.SidecarTags) []byte { return nil }},
		{name: "top-level artifact", mutate: func(_ string, tags *asset.SidecarTags) []byte {
			tags.ConditioningLineage = nil
			tags.Conditioning = nil
			return nil
		}},
		{name: "different parent", mutate: func(_ string, tags *asset.SidecarTags) []byte {
			tags.ConditioningLineage.ParentHash = "other-parent"
			return nil
		}},
		{name: "different reviewed child", mutate: func(_ string, tags *asset.SidecarTags) []byte {
			tags.ConditioningLineage.ChildHash = "other-child"
			return nil
		}},
		{name: "different interval", mutate: func(_ string, tags *asset.SidecarTags) []byte { tags.ConditioningLineage.IntendedStartMs++; return nil }},
		{name: "incomplete evidence", mutate: func(_ string, tags *asset.SidecarTags) []byte {
			tags.Conditioning.AfterRewrite.Loudness.Available = false
			return nil
		}},
		{name: "different evidence", mutate: func(_ string, tags *asset.SidecarTags) []byte {
			tags.Conditioning.AfterRewrite.Loudness.IntegratedLUFS = -18
			return nil
		}},
		{name: "corrupt sidecar", mutate: func(_ string, _ *asset.SidecarTags) []byte { return []byte(`{"loomarr":`) }},
		{name: "corrupt output bytes", corrupt: true, mutate: func(_ string, _ *asset.SidecarTags) []byte { return nil }},
		{name: "same sparse identity with different middle bytes", sparse: true, mutate: func(_ string, _ *asset.SidecarTags) []byte { return nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			parentHash := writeContentAddressedClip(t, dir, []byte("retained composite"), ".mp4")
			parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
			sourceHash := writeContentAddressedClip(t, dir, []byte("reviewed child source"), ".mkv")
			sourceRel := filepath.ToSlash(cliplibrary.ClipRelPath(sourceHash, ".mkv"))
			sourceFull := filepath.Join(dir, filepath.FromSlash(sourceRel))
			lineage := &asset.ConditioningLineage{
				ChildHash: sourceHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
			}
			if err := asset.WriteSidecarTags(sourceFull, asset.SidecarTags{ConditioningLineage: lineage}, false); err != nil {
				t.Fatal(err)
			}
			outputBytes := []byte("same transformed bytes")
			var sparseReplacement []byte
			if tc.sparse {
				outputBytes, sparseReplacement = sparseIdentityCollision()
			}
			outputHash := writeContentAddressedClip(t, dir, outputBytes, ".mp4")
			outputRel := filepath.ToSlash(cliplibrary.ClipRelPath(outputHash, ".mp4"))
			outputFull := filepath.Join(dir, filepath.FromSlash(outputRel))
			before := mediaassetfixture.ConditioningMeasurement(-28.4)
			after := mediaassetfixture.ConditioningMeasurement(-23.1)
			for i := range after.Cuts[0].Streams {
				after.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
				after.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
			}
			existing := asset.SidecarTags{
				Mezzanine: tools.DefaultMezzanine().ID(), MediaQuality: &after.Quality,
				ConditioningLineage: lineage,
				Conditioning: &asset.ConditioningEvidence{
					BeforeRewriteHash: sourceHash, AfterRewriteHash: outputHash,
					BeforeRewrite: before, AfterRewrite: after,
					DerivedParentEdgesAfterRewrite: before.Cuts[0],
				},
			}
			raw := tc.mutate(outputFull, &existing)
			if tc.corrupt {
				if err := os.WriteFile(outputFull, []byte("replacement bytes at the output hash"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else if tc.sparse {
				if err := os.WriteFile(outputFull, sparseReplacement, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.missing {
				if err := os.Remove(tools.SidecarPathFor(outputFull)); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			} else if raw != nil {
				if err := os.WriteFile(tools.SidecarPathFor(outputFull), raw, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err := asset.WriteSidecarTags(outputFull, existing, false); err != nil {
				t.Fatal(err)
			}

			stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
				Hash: parentHash, Path: parentRel, IsComposite: true,
			}}}}
			stage := New(stored, func(context.Context, string) (tools.Probed, error) {
				return tools.Probed{DurationMs: 30_000, Height: 480}, nil
			}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
			stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
				return after.Quality, os.WriteFile(req.Out, outputBytes, 0o600)
			}
			measurements := 0
			stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
				measurements++
				if measurements == 1 {
					return before, nil
				}
				return after, nil
			})
			out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
				Hash: sourceHash, Path: sourceRel, ParentHash: parentHash,
			}})
			if err != nil || out.Verdict != pipelinestate.VerdictReview || stored.oldHash != "" {
				t.Fatalf("mismatched existing output = %+v, stored=%q, err=%v", out, stored.oldHash, err)
			}
			if got, readErr := os.ReadFile(sourceFull); readErr != nil || string(got) != "reviewed child source" {
				t.Fatalf("source was not preserved: %q, %v", got, readErr)
			}
		})
	}
}

func TestTranscodeStage_ConditionedReplacementFailurePreservesSourceAndEvidenceForRecovery(t *testing.T) {
	dir := t.TempDir()
	parentHash := writeContentAddressedClip(t, dir, []byte("retained composite"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	sourceHash := writeContentAddressedClip(t, dir, []byte("reviewed child source"), ".mkv")
	sourceRel := filepath.ToSlash(cliplibrary.ClipRelPath(sourceHash, ".mkv"))
	sourceFull := filepath.Join(dir, filepath.FromSlash(sourceRel))
	lineage := &asset.ConditioningLineage{
		ChildHash: sourceHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
	}
	if err := asset.WriteSidecarTags(sourceFull, asset.SidecarTags{ConditioningLineage: lineage}, false); err != nil {
		t.Fatal(err)
	}
	before := mediaassetfixture.ConditioningMeasurement(-28.4)
	after := mediaassetfixture.ConditioningMeasurement(-23.1)
	for i := range after.Cuts[0].Streams {
		after.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
		after.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
	}
	outputBytes := []byte("recoverable conditioned output")
	stored := &transcodeStore{err: errors.New("catalog replacement failed"), clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
		Hash: parentHash, Path: parentRel, IsComposite: true,
	}}}}
	stage := New(stored, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, func() float64 { return -23 }, time.Now)
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return after.Quality, os.WriteFile(req.Out, outputBytes, 0o600)
	}
	measurements := 0
	stage.WithConditioning(func(_ context.Context, req tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
		measurements++
		if measurements%2 == 1 {
			return before, nil
		}
		return after, nil
	})
	clip := clipstore.Clip{Clip: clips.Clip{Hash: sourceHash, Path: sourceRel, ParentHash: parentHash}}

	first, err := stage.Run(context.Background(), clip)
	if err == nil || first.Verdict != pipelinestate.VerdictContinue {
		t.Fatalf("failed conditioned replacement = %+v, %v; want retryable error", first, err)
	}
	if _, err := os.Stat(sourceFull); err != nil {
		t.Fatalf("failed replacement removed source: %v", err)
	}
	outputHashPath := filepath.Join(dir, filepath.FromSlash(cliplibrary.ClipRelPath(stored.clip.Hash, ".mp4")))
	tags, ok := asset.ReadSidecarTags(outputHashPath)
	if !ok || tags.Conditioning == nil || tags.Conditioning.BeforeRewriteHash != sourceHash ||
		tags.Conditioning.AfterRewriteHash != stored.clip.Hash {
		t.Fatalf("recoverable published evidence = %+v, ok=%v", tags, ok)
	}

	second, err := stage.Run(context.Background(), clip)
	if err != nil || second.Verdict != pipelinestate.VerdictContinue || second.Clip.Hash != stored.clip.Hash {
		t.Fatalf("conditioned recovery = %+v, %v", second, err)
	}
	if _, err := os.Stat(sourceFull); !os.IsNotExist(err) {
		t.Fatalf("successful recovery retained obsolete source: %v", err)
	}
}

func TestTranscodeStage_RecoveryCanonicalizesPostRewriteDurationBeforeEvidenceComparison(t *testing.T) {
	dir := t.TempDir()
	parentHash := writeContentAddressedClip(t, dir, []byte("retained composite"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	sourceHash := writeContentAddressedClip(t, dir, []byte("duration-shift source"), ".mkv")
	sourceRel := filepath.ToSlash(cliplibrary.ClipRelPath(sourceHash, ".mkv"))
	sourceFull := filepath.Join(dir, filepath.FromSlash(sourceRel))
	if err := asset.WriteSidecarTags(sourceFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
		ChildHash: sourceHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
	}}, false); err != nil {
		t.Fatal(err)
	}
	before := mediaassetfixture.ConditioningMeasurement(-28.4)
	after := mediaassetfixture.ConditioningMeasurement(-23.1)
	after.ContainerDurationMs = 29_967
	after.Streams[0].Duration.Milliseconds = 29_967
	after.Streams[1].Duration.Milliseconds = 29_847
	after.Quality.DurationMs = 29_967
	for i := range after.Cuts[0].Streams {
		after.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
		after.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
	}
	outputBytes := []byte("duration-shift output")
	stored := &transcodeStore{err: errors.New("first replacement failed"), clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
		Hash: parentHash, Path: parentRel, IsComposite: true,
	}}}}
	stage := New(stored, func(_ context.Context, path string) (tools.Probed, error) {
		if filepath.Ext(path) == ".mp4" && !strings.Contains(filepath.Base(path), "parent") {
			return tools.Probed{DurationMs: 29_967, Height: 480}, nil
		}
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		quality := after.Quality
		quality.DurationMs = 30_000 // detector result before canonical output probe duration is applied
		return quality, os.WriteFile(req.Out, outputBytes, 0o600)
	}
	stage.WithConditioning(func(_ context.Context, req tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
		if req.Path == sourceFull || filepath.Ext(req.Path) == ".mkv" {
			return before, nil
		}
		return after, nil
	})
	clip := clipstore.Clip{Clip: clips.Clip{Hash: sourceHash, Path: sourceRel, ParentHash: parentHash}}
	first, err := stage.Run(context.Background(), clip)
	if err == nil || first.Verdict != pipelinestate.VerdictContinue {
		t.Fatalf("first interrupted publication = %+v, %v; want retryable error", first, err)
	}
	second, err := stage.Run(context.Background(), clip)
	if err != nil || second.Verdict != pipelinestate.VerdictContinue || second.Clip.Hash == sourceHash {
		t.Fatalf("duration-shift recovery = %+v, %v; want exact existing evidence recovery", second, err)
	}
}

func TestTranscodeStage_SourceCleanupFailureLeavesDurableQuarantineAcrossSync(t *testing.T) {
	dir := t.TempDir()
	parentHash := writeContentAddressedClip(t, dir, []byte("retained composite"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	sourceHash := writeContentAddressedClip(t, dir, []byte("reviewed child source"), ".mkv")
	sourceRel := filepath.ToSlash(cliplibrary.ClipRelPath(sourceHash, ".mkv"))
	sourceFull := filepath.Join(dir, filepath.FromSlash(sourceRel))
	if err := asset.WriteSidecarTags(sourceFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
		ChildHash: sourceHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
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
		Hash: parentHash, Path: parentRel, IsComposite: true,
	}}}}
	stage := New(stored, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, func() float64 { return -23 }, time.Now)
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return after.Quality, os.WriteFile(req.Out, []byte("conditioned replacement"), 0o600)
	}
	measurements := 0
	stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
		measurements++
		if measurements == 1 {
			return before, nil
		}
		return after, nil
	})
	stage.removeSource = func(string) error { return errors.New("injected source cleanup failure") }

	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: sourceHash, Path: sourceRel, ParentHash: parentHash,
	}})
	if err != nil || out.Verdict != pipelinestate.VerdictContinue || out.Clip.Hash == sourceHash {
		t.Fatalf("cleanup failure result = %+v, %v", out, err)
	}
	if _, err := os.Stat(sourceFull); err != nil {
		t.Fatalf("obsolete source was not preserved: %v", err)
	}
	tags, ok := asset.ReadSidecarTags(sourceFull)
	if !ok || tags.SupersededByHash != out.Clip.Hash {
		t.Fatalf("obsolete source quarantine = %+v, ok=%v", tags, ok)
	}

	watch := t.TempDir()
	layout, err := cliplibrary.NewLayout(dir, watch)
	if err != nil {
		t.Fatal(err)
	}
	scanStore := &cleanupSyncStore{clips: map[string]clipstore.Clip{}}
	if _, err := filler.NewSyncer(cleanupSyncSource{dir: dir}, scanStore, layout, time.Now, nil).Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	old, found, err := scanStore.GetClip(context.Background(), sourceHash)
	if err != nil || !found || !old.Held {
		t.Fatalf("obsolete source after Sync = %+v, found=%v, err=%v; want held", old, found, err)
	}
}
