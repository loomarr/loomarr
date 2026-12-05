package transcodestage

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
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

func TestTranscodeStage_UnavailableOrMalformedConditioningHoldsChildWithoutTranscoding(t *testing.T) {
	dir := t.TempDir()
	parentHash := writeContentAddressedClip(t, dir, []byte("parent"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	childBytes := []byte("child source bytes")
	childHash := writeContentAddressedClip(t, dir, childBytes, ".mkv")
	childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mkv"))
	childFull := filepath.Join(dir, filepath.FromSlash(childRel))
	if err := asset.WriteSidecarTags(childFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
		ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
	}}, false); err != nil {
		t.Fatal(err)
	}
	stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
		Hash: parentHash, Path: parentRel, IsComposite: true,
	}}}}
	stage := New(stored, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(context.Context, tools.TranscodeRequest, func(int)) (tools.MediaQuality, error) {
		t.Fatal("unavailable evidence must stop before transcode")
		return tools.MediaQuality{}, nil
	}
	cases := []struct {
		name   string
		mutate func(*tools.ConditioningMeasurement)
	}{
		{name: "unavailable loudness", mutate: func(m *tools.ConditioningMeasurement) {
			m.Loudness.Available = false
		}},
		{name: "non-finite loudness", mutate: func(m *tools.ConditioningMeasurement) {
			m.Loudness.IntegratedLUFS = math.NaN()
		}},
		{name: "unknown stream kind", mutate: func(m *tools.ConditioningMeasurement) {
			m.Streams[0].Kind = tools.StreamKind("subtitle")
		}},
		{name: "duplicate stream", mutate: func(m *tools.ConditioningMeasurement) {
			m.Streams = append(m.Streams, m.Streams[0])
		}},
		{name: "unavailable cut edge", mutate: func(m *tools.ConditioningMeasurement) {
			m.Cuts[0].Streams[0].EndError.Available = false
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			measurement := mediaassetfixture.ConditioningMeasurement(-23)
			tc.mutate(&measurement)
			stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
				return measurement, nil
			})
			out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
				Hash: childHash, Path: childRel, Name: "Child", Role: clips.Commercial, ParentHash: parentHash,
			}})
			if err != nil {
				t.Fatal(err)
			}
			if out.Verdict != pipelinestate.VerdictReview || out.Clip.Hash != childHash || stored.oldHash != "" {
				t.Fatalf("invalid evidence result = %+v, stored replacement = %q", out, stored.oldHash)
			}
			got, err := os.ReadFile(childFull)
			if err != nil || string(got) != string(childBytes) {
				t.Fatalf("source bytes changed: %q, %v", got, err)
			}
		})
	}
}

func TestTranscodeStage_HoldsWhenConditioningSourceOrParentBytesDoNotMatchCatalogIdentity(t *testing.T) {
	for _, target := range []string{"child", "parent"} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			parentHash := writeContentAddressedClip(t, dir, []byte("retained parent"), ".mp4")
			parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
			parentFull := filepath.Join(dir, filepath.FromSlash(parentRel))
			childHash := writeContentAddressedClip(t, dir, []byte("reviewed child"), ".mkv")
			childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mkv"))
			childFull := filepath.Join(dir, filepath.FromSlash(childRel))
			if err := asset.WriteSidecarTags(childFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
				ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
			}}, false); err != nil {
				t.Fatal(err)
			}
			if target == "child" {
				if err := os.WriteFile(childFull, []byte("replaced child bytes"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(parentFull, []byte("replaced parent bytes"), 0o600); err != nil {
				t.Fatal(err)
			}
			stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
				Hash: parentHash, Path: parentRel, IsComposite: true,
			}}}}
			stage := New(stored, func(context.Context, string) (tools.Probed, error) {
				return tools.Probed{DurationMs: 30_000, Height: 480}, nil
			}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
			stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
				t.Fatal("identity mismatch must stop before conditioning measurement")
				return tools.ConditioningMeasurement{}, nil
			})
			stage.transcode = func(context.Context, tools.TranscodeRequest, func(int)) (tools.MediaQuality, error) {
				t.Fatal("identity mismatch must stop before transcode")
				return tools.MediaQuality{}, nil
			}

			out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
				Hash: childHash, Path: childRel, ParentHash: parentHash,
			}})
			if err != nil || out.Verdict != pipelinestate.VerdictReview || stored.oldHash != "" {
				t.Fatalf("identity mismatch result = %+v, stored=%q, err=%v", out, stored.oldHash, err)
			}
		})
	}
}

func TestTranscodeStage_PathReplacementDuringConditioningPublishesNothing(t *testing.T) {
	dir := t.TempDir()
	parentHash := writeContentAddressedClip(t, dir, []byte("retained parent"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	childHash := writeContentAddressedClip(t, dir, []byte("reviewed child"), ".mkv")
	childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mkv"))
	childFull := filepath.Join(dir, filepath.FromSlash(childRel))
	if err := asset.WriteSidecarTags(childFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
		ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
	}}, false); err != nil {
		t.Fatal(err)
	}
	stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
		Hash: parentHash, Path: parentRel, IsComposite: true,
	}}}}
	stage := New(stored, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	measurements := 0
	stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
		measurements++
		if measurements == 1 {
			if err := os.WriteFile(childFull, []byte("replacement during measurement"), 0o600); err != nil {
				return tools.ConditioningMeasurement{}, err
			}
		}
		measurement := mediaassetfixture.ConditioningMeasurement(-23)
		if measurements > 1 {
			for i := range measurement.Cuts[0].Streams {
				measurement.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
				measurement.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
			}
		}
		return measurement, nil
	})
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		measurement := mediaassetfixture.ConditioningMeasurement(-23)
		return measurement.Quality, os.WriteFile(req.Out, []byte("would-be output"), 0o600)
	}

	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: childHash, Path: childRel, ParentHash: parentHash,
	}})
	if err != nil || out.Verdict != pipelinestate.VerdictReview || stored.oldHash != "" {
		t.Fatalf("path replacement result = %+v, stored=%q, err=%v", out, stored.oldHash, err)
	}
}

func TestTranscodeStage_SparseIdentityCollisionCannotHideSourceOrParentReplacement(t *testing.T) {
	for _, target := range []string{"child", "parent"} {
		t.Run(target, func(t *testing.T) {
			childOriginal, childReplacement := sparseIdentityCollision()
			parentOriginal, parentReplacement := sparseIdentityCollision()
			parentOriginal[0], parentReplacement[0] = 'p', 'p'
			dir := t.TempDir()
			parentHash := writeContentAddressedClip(t, dir, parentOriginal, ".mp4")
			parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
			parentFull := filepath.Join(dir, filepath.FromSlash(parentRel))
			childHash := writeContentAddressedClip(t, dir, childOriginal, ".mkv")
			childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mkv"))
			childFull := filepath.Join(dir, filepath.FromSlash(childRel))
			if parentHash == childHash {
				t.Fatal("parent and child fixtures must have distinct catalog identities")
			}
			if err := asset.WriteSidecarTags(childFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
				ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
			}}, false); err != nil {
				t.Fatal(err)
			}
			stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
				Hash: parentHash, Path: parentRel, IsComposite: true,
			}}}}
			stage := New(stored, func(context.Context, string) (tools.Probed, error) {
				return tools.Probed{DurationMs: 30_000, Height: 480}, nil
			}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
			measurements := 0
			stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
				measurements++
				if measurements == 1 {
					path, replacement := childFull, childReplacement
					if target == "parent" {
						path = parentFull
						replacement = parentReplacement
					}
					if err := os.WriteFile(path, replacement, 0o600); err != nil {
						return tools.ConditioningMeasurement{}, err
					}
				}
				measurement := mediaassetfixture.ConditioningMeasurement(-23)
				if measurements > 1 {
					for i := range measurement.Cuts[0].Streams {
						measurement.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
						measurement.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
					}
				}
				return measurement, nil
			})
			stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
				measurement := mediaassetfixture.ConditioningMeasurement(-23)
				return measurement.Quality, os.WriteFile(req.Out, []byte("would-be output"), 0o600)
			}

			out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
				Hash: childHash, Path: childRel, ParentHash: parentHash,
			}})
			if err != nil || out.Verdict != pipelinestate.VerdictReview || stored.oldHash != "" {
				t.Fatalf("sparse %s replacement result = %+v, stored=%q, err=%v", target, out, stored.oldHash, err)
			}
			if _, err := os.Stat(childFull); err != nil {
				t.Fatalf("source was not preserved: %v", err)
			}
		})
	}
}

func TestTranscodeStage_RestartReusesCompleteConditioningWithoutRewrite(t *testing.T) {
	dir := t.TempDir()
	parentHash := writeContentAddressedClip(t, dir, []byte("parent"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	childHash := writeContentAddressedClip(t, dir, []byte("completed child mezzanine"), ".mp4")
	childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mp4"))
	measurement := mediaassetfixture.ConditioningMeasurement(-23)
	if err := asset.WriteSidecarTags(filepath.Join(dir, filepath.FromSlash(childRel)), asset.SidecarTags{
		OriginalName: "Completed child", Mezzanine: tools.DefaultMezzanine().ID(),
		MediaQuality: &measurement.Quality,
		ConditioningLineage: &asset.ConditioningLineage{
			ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
		},
		Conditioning: &asset.ConditioningEvidence{
			BeforeRewriteHash: childHash, AfterRewriteHash: childHash,
			BeforeRewrite: measurement, AfterRewrite: measurement,
			DerivedParentEdgesAfterRewrite: measurement.Cuts[0],
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
		Hash: parentHash, Path: parentRel, IsComposite: true,
	}}}}
	stage := New(stored, func(context.Context, string) (tools.Probed, error) {
		t.Fatal("complete restart evidence must avoid another probe")
		return tools.Probed{}, nil
	}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(context.Context, tools.TranscodeRequest, func(int)) (tools.MediaQuality, error) {
		t.Fatal("complete restart evidence must avoid another transcode")
		return tools.MediaQuality{}, nil
	}
	stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
		t.Fatal("complete restart evidence must avoid another measurement")
		return tools.ConditioningMeasurement{}, nil
	})

	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: childHash, Path: childRel, Name: "Completed child", Role: clips.Commercial, ParentHash: parentHash,
	}})
	if err != nil || out.Verdict != pipelinestate.VerdictContinue || out.Clip.Hash != childHash {
		t.Fatalf("restart result = %+v, %v", out, err)
	}
}

func TestTranscodeStage_RestartHoldsMalformedOrUnboundConditioningEvidence(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*asset.ConditioningLineage, *asset.ConditioningEvidence, *tools.MediaQuality, *clipstore.Clip)
	}{
		{name: "empty intended interval", mutate: func(lineage *asset.ConditioningLineage, _ *asset.ConditioningEvidence, _ *tools.MediaQuality, _ *clipstore.Clip) {
			lineage.IntendedEndMs = lineage.IntendedStartMs
		}},
		{name: "invalid structure decision identity", mutate: func(lineage *asset.ConditioningLineage, _ *asset.ConditioningEvidence, _ *tools.MediaQuality, _ *clipstore.Clip) {
			lineage.StructureDecisionSHA256 = "not-a-digest"
		}},
		{name: "parent is airable", mutate: func(_ *asset.ConditioningLineage, _ *asset.ConditioningEvidence, _ *tools.MediaQuality, parent *clipstore.Clip) {
			parent.IsComposite = false
		}},
		{name: "media quality provenance missing", mutate: func(_ *asset.ConditioningLineage, _ *asset.ConditioningEvidence, quality *tools.MediaQuality, _ *clipstore.Clip) {
			quality.Provenance = ""
		}},
		{name: "detector intervals are not normalized", mutate: func(_ *asset.ConditioningLineage, evidence *asset.ConditioningEvidence, _ *tools.MediaQuality, _ *clipstore.Clip) {
			evidence.BeforeRewrite.Quality.Black = []tools.Interval{{StartMs: 2_000, EndMs: 3_000}, {StartMs: 1_000, EndMs: 1_500}}
		}},
		{name: "stream index is reused across kinds", mutate: func(_ *asset.ConditioningLineage, evidence *asset.ConditioningEvidence, _ *tools.MediaQuality, _ *clipstore.Clip) {
			evidence.BeforeRewrite.Streams[1].Index = 0
			evidence.BeforeRewrite.Cuts[0].Streams[1].Index = 0
		}},
		{name: "before after identities differ", mutate: func(_ *asset.ConditioningLineage, evidence *asset.ConditioningEvidence, _ *tools.MediaQuality, _ *clipstore.Clip) {
			evidence.AfterRewrite.Streams[1].Index = 2
			evidence.AfterRewrite.Cuts[0].Streams[1].Index = 2
		}},
		{name: "before and after agree on interval different from lineage", mutate: func(lineage *asset.ConditioningLineage, evidence *asset.ConditioningEvidence, _ *tools.MediaQuality, _ *clipstore.Clip) {
			lineage.IntendedStartMs, lineage.IntendedEndMs = 2_000, 32_000
			evidence.BeforeRewrite.Cuts[0].Intended = tools.Interval{StartMs: 1_000, EndMs: 31_000}
			evidence.AfterRewrite.Cuts[0].Intended = tools.Interval{StartMs: 1_000, EndMs: 31_000}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			parentHash := writeContentAddressedClip(t, dir, []byte("retained parent"), ".mp4")
			parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
			childHash := writeContentAddressedClip(t, dir, []byte("completed child"), ".mp4")
			childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mp4"))
			lineage := asset.ConditioningLineage{ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000}
			before := mediaassetfixture.ConditioningMeasurement(-28.4)
			after := mediaassetfixture.ConditioningMeasurement(-23.1)
			for i := range after.Cuts[0].Streams {
				after.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
				after.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
			}
			evidence := asset.ConditioningEvidence{
				BeforeRewriteHash: childHash, AfterRewriteHash: childHash,
				BeforeRewrite: before, AfterRewrite: after,
				DerivedParentEdgesAfterRewrite: before.Cuts[0],
			}
			quality := after.Quality
			parent := clipstore.Clip{Clip: clips.Clip{Hash: parentHash, Path: parentRel, IsComposite: true}}
			tc.mutate(&lineage, &evidence, &quality, &parent)
			if err := asset.WriteSidecarTags(filepath.Join(dir, filepath.FromSlash(childRel)), asset.SidecarTags{
				Mezzanine:    tools.DefaultMezzanine().ID(),
				MediaQuality: &quality, ConditioningLineage: &lineage, Conditioning: &evidence,
			}, false); err != nil {
				t.Fatal(err)
			}
			stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: parent}}
			stage := New(stored, func(context.Context, string) (tools.Probed, error) {
				t.Fatal("invalid restart evidence must hold before probing")
				return tools.Probed{}, nil
			}, dir, tools.DefaultMezzanine(), nil, func() float64 { return -23 }, time.Now)
			stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
				t.Fatal("invalid restart evidence must hold before measuring")
				return tools.ConditioningMeasurement{}, nil
			})
			out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
				Hash: childHash, Path: childRel, ParentHash: parentHash,
			}})
			if err != nil || out.Verdict != pipelinestate.VerdictReview || stored.oldHash != "" {
				t.Fatalf("invalid restart result = %+v, stored=%q, err=%v", out, stored.oldHash, err)
			}
		})
	}
}

func TestReadConditioningSidecar_ReturnsRetryableErrorWhenPathBecomesDirectory(t *testing.T) {
	dir := t.TempDir()
	media := filepath.Join(dir, "child.mp4")
	if err := os.WriteFile(media, []byte("child"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := asset.WriteSidecarTags(media, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
		ChildHash: "child", ParentHash: "parent", IntendedStartMs: 1_000, IntendedEndMs: 31_000,
	}}, false); err != nil {
		t.Fatal(err)
	}
	if _, present, err := readConditioningSidecar(media); err != nil || !present {
		t.Fatalf("valid conditioning sidecar = present %v, err %v", present, err)
	}
	path := tools.SidecarPathFor(media)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, present, err := readConditioningSidecar(media); err == nil || present {
		t.Fatalf("directory conditioning sidecar = present %v, err %v; want retryable error", present, err)
	}
}

func TestTranscodeStage_MezzanineMarkerAloneCannotCertifyAChildRestart(t *testing.T) {
	dir := t.TempDir()
	parentHash := writeContentAddressedClip(t, dir, []byte("retained parent"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	childHash := writeContentAddressedClip(t, dir, []byte("marker-only child"), ".mp4")
	childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mp4"))
	if err := asset.WriteSidecarTags(filepath.Join(dir, filepath.FromSlash(childRel)), asset.SidecarTags{
		Mezzanine: tools.DefaultMezzanine().ID(),
		MediaQuality: &tools.MediaQuality{
			EvidenceVersion: tools.MediaQualityEvidenceV1,
			Provenance:      tools.MediaQualityProvenanceFFmpegDetectors,
			DurationMs:      30_000,
		},
		ConditioningLineage: &asset.ConditioningLineage{
			ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	stage := New(&transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
		Hash: parentHash, Path: parentRel, IsComposite: true,
	}}}}, nil, dir, tools.DefaultMezzanine(), nil, func() float64 { return -23 }, time.Now)
	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: childHash, Path: childRel, ParentHash: parentHash,
	}})
	if err != nil || out.Verdict != pipelinestate.VerdictReview {
		t.Fatalf("marker-only restart = %+v, %v; want review", out, err)
	}
}

func TestTranscodeStage_PostMeasurementFailurePublishesNothing(t *testing.T) {
	dir := t.TempDir()
	parentHash := writeContentAddressedClip(t, dir, []byte("parent"), ".mp4")
	parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
	childBytes := []byte("immutable child")
	childHash := writeContentAddressedClip(t, dir, childBytes, ".mkv")
	childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mkv"))
	childFull := filepath.Join(dir, filepath.FromSlash(childRel))
	if err := asset.WriteSidecarTags(childFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
		ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
	}}, false); err != nil {
		t.Fatal(err)
	}
	stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
		Hash: parentHash, Path: parentRel, IsComposite: true,
	}}}}
	stage := New(stored, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.transcode = func(_ context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
		return tools.MediaQuality{DurationMs: 30_000}, os.WriteFile(req.Out, []byte("unpublished mezzanine"), 0o644)
	}
	measurements := 0
	stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
		measurements++
		if measurements == 2 {
			return tools.ConditioningMeasurement{}, errors.New("post measurement failed")
		}
		return mediaassetfixture.ConditioningMeasurement(-27), nil
	})

	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: childHash, Path: childRel, Name: "Child", Role: clips.Commercial, ParentHash: parentHash,
	}})
	if err != nil || out.Verdict != pipelinestate.VerdictReview || stored.oldHash != "" {
		t.Fatalf("post-measurement result = %+v, stored=%q, err=%v", out, stored.oldHash, err)
	}
	got, readErr := os.ReadFile(childFull)
	if readErr != nil || string(got) != string(childBytes) {
		t.Fatalf("source bytes changed: %q, %v", got, readErr)
	}
	entries, readDirErr := os.ReadDir(filepath.Join(dir, transcodeStagingDir))
	if readDirErr != nil || len(entries) != 0 {
		t.Fatalf("staging after failed measurement = %+v, %v", entries, readDirErr)
	}
}

func TestTranscodeStage_MissingParentHoldsBeforeMeasurement(t *testing.T) {
	dir := t.TempDir()
	childHash := writeContentAddressedClip(t, dir, []byte("child"), ".mkv")
	childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mkv"))
	if err := asset.WriteSidecarTags(filepath.Join(dir, filepath.FromSlash(childRel)), asset.SidecarTags{
		ConditioningLineage: &asset.ConditioningLineage{
			ChildHash: childHash, ParentHash: "missing-parent", IntendedStartMs: 1_000, IntendedEndMs: 31_000,
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	stage := New(&transcodeStore{}, nil, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
	stage.WithConditioning(func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
		t.Fatal("missing parent must stop before measurement")
		return tools.ConditioningMeasurement{}, nil
	})
	stage.transcode = func(context.Context, tools.TranscodeRequest, func(int)) (tools.MediaQuality, error) {
		t.Fatal("missing parent must stop before transcode")
		return tools.MediaQuality{}, nil
	}
	out, err := stage.Run(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: childHash, Path: childRel, Name: "Child", Role: clips.Commercial, ParentHash: "missing-parent",
	}})
	if err != nil || out.Verdict != pipelinestate.VerdictReview || out.Clip.Hash != childHash {
		t.Fatalf("missing parent result = %+v, %v", out, err)
	}
}

func TestTranscodeStage_CancellationHoldsConditionedChildBeforePublish(t *testing.T) {
	for _, phase := range []string{"conditioning", "transcode"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			parentHash := writeContentAddressedClip(t, dir, []byte("parent"), ".mp4")
			parentRel := filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4"))
			childHash := writeContentAddressedClip(t, dir, []byte("child"), ".mkv")
			childRel := filepath.ToSlash(cliplibrary.ClipRelPath(childHash, ".mkv"))
			childFull := filepath.Join(dir, filepath.FromSlash(childRel))
			if err := asset.WriteSidecarTags(childFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
				ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 1_000, IntendedEndMs: 31_000,
			}}, false); err != nil {
				t.Fatal(err)
			}
			beforeMedia, err := os.ReadFile(childFull)
			if err != nil {
				t.Fatal(err)
			}
			beforeSidecar, err := os.ReadFile(tools.SidecarPathFor(childFull))
			if err != nil {
				t.Fatal(err)
			}
			stored := &transcodeStore{clips: map[string]clipstore.Clip{parentHash: {Clip: clips.Clip{
				Hash: parentHash, Path: parentRel, IsComposite: true,
			}}}}
			stage := New(stored, func(context.Context, string) (tools.Probed, error) {
				return tools.Probed{DurationMs: 30_000, Height: 480}, nil
			}, dir, tools.DefaultMezzanine(), nil, nil, time.Now)
			started := make(chan struct{})
			observedCancellation := make(chan error, 1)
			measurements := 0
			stage.WithConditioning(func(ctx context.Context, _ tools.ConditioningRequest) (tools.ConditioningMeasurement, error) {
				measurements++
				measurement := mediaassetfixture.ConditioningMeasurement(-23)
				if measurements > 1 {
					for i := range measurement.Cuts[0].Streams {
						measurement.Cuts[0].Streams[i].StartError = tools.OptionalMilliseconds{}
						measurement.Cuts[0].Streams[i].EndError = tools.OptionalMilliseconds{}
					}
				}
				if phase == "conditioning" && measurements == 1 {
					close(started)
					<-ctx.Done()
					observedCancellation <- ctx.Err()
				}
				return measurement, nil
			})
			stage.transcode = func(ctx context.Context, req tools.TranscodeRequest, _ func(int)) (tools.MediaQuality, error) {
				if phase == "transcode" {
					close(started)
					<-ctx.Done()
					observedCancellation <- ctx.Err()
				}
				measurement := mediaassetfixture.ConditioningMeasurement(-23)
				return measurement.Quality, os.WriteFile(req.Out, []byte("hidden staged output"), 0o600)
			}
			removed := false
			stage.removeSource = func(path string) error {
				removed = true
				return os.Remove(path)
			}

			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan struct {
				out filler.StageResult
				err error
			}, 1)
			go func() {
				out, runErr := stage.Run(ctx, clipstore.Clip{Clip: clips.Clip{
					Hash: childHash, Path: childRel, Name: "Child", Role: clips.Commercial, ParentHash: parentHash,
				}})
				result <- struct {
					out filler.StageResult
					err error
				}{out: out, err: runErr}
			}()
			<-started
			cancel()
			got := <-result
			if observed := <-observedCancellation; !errors.Is(observed, context.Canceled) {
				t.Fatalf("boundary observed %v, want context cancellation identity", observed)
			}
			if got.err != nil || got.out.Verdict != pipelinestate.VerdictReview || stored.oldHash != "" || removed {
				t.Fatalf("%s cancellation result = %+v, stored=%q removed=%v err=%v", phase, got.out, stored.oldHash, removed, got.err)
			}
			afterMedia, mediaErr := os.ReadFile(childFull)
			afterSidecar, sidecarErr := os.ReadFile(tools.SidecarPathFor(childFull))
			if mediaErr != nil || sidecarErr != nil || !bytes.Equal(afterMedia, beforeMedia) || !bytes.Equal(afterSidecar, beforeSidecar) {
				t.Fatalf("%s cancellation mutated source media or sidecar", phase)
			}
		})
	}
}
