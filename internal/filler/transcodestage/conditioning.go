package transcodestage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/mediaassets"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// conditioningJob is a conditioned split child's transcode once its lineage, parent and
// before-rewrite measurement have checked out: the snapshots the encode reads, and the
// measurement the staged rewrite is compared against.
type conditioningJob struct {
	// req.Path is the source snapshot the encode reads; req.ParentPath the parent's snapshot.
	req     tools.ConditioningRequest
	before  tools.ConditioningMeasurement
	lineage *asset.ConditioningLineage
	// parentFull is the parent asset as resolved, compared to its snapshot before publication.
	parentFull string
	// stageDir holds the snapshots and the staged encode; the caller removes it.
	stageDir string
}

// prepareConditioning validates a conditioned child's lineage and parent, snapshots both, and
// measures the source before the rewrite. A nil job with a nil error ends the run with the
// returned result: a review, or the re-emitted outcome of a child that is already conditioned.
func (s *Stage) prepareConditioning(ctx context.Context, c clipstore.Clip, oldFull, sourceFull string, sourceMaster asset.Identity, mezzanine string, storageWrites *storagegovernor.WriteTracker) (job *conditioningJob, done filler.StageResult, err error) {
	review := func(note string) (*conditioningJob, filler.StageResult, error) {
		return nil, conditioningReview(c, note), nil
	}
	tags, hasTags, err := readConditioningSidecar(oldFull)
	if err != nil {
		return nil, filler.StageResult{}, err
	}
	if !hasTags || !asset.ValidConditioningLineage(tags.ConditioningLineage, c.ParentHash) ||
		(tags.Mezzanine != mezzanine && tags.ConditioningLineage.ChildHash != c.Hash) {
		return review("conditioning lineage is missing or does not match the child")
	}
	parent, found, err := s.store.GetClip(ctx, c.ParentHash)
	if err != nil {
		return nil, filler.StageResult{}, fmt.Errorf("get conditioning parent %s: %w", c.ParentHash, err)
	}
	if !found || parent.Hash != c.ParentHash || parent.Path == "" || !parent.IsComposite {
		return review("conditioning parent is unavailable")
	}
	parentFull := filepath.Join(s.clipDir, filepath.FromSlash(parent.Path))
	parentHash := parent.Hash
	if tags.ConditioningLineage.ParentAssetRole != "" {
		var parentSource split.SourceAsset
		switch split.SourceRole(tags.ConditioningLineage.ParentAssetRole) {
		case split.SourceEvidence:
			parentTags, ok := asset.ReadSidecarTags(parentFull)
			if !ok || parentTags.MediaAssets == nil || parentTags.MediaAssets.Evidence == nil ||
				parentTags.MediaAssets.Evidence.Asset.SHA256 != tags.ConditioningLineage.ParentAssetSHA256 {
				return review("conditioning parent evidence asset is unavailable")
			}
			evidence := parentTags.MediaAssets.Evidence
			parentSource = split.SourceAsset{
				Role: split.SourceEvidence, SHA256: evidence.Asset.SHA256, Bytes: evidence.Asset.Bytes,
				ClipHash: evidence.Asset.ClipHash, Path: evidence.Asset.Path, DurationMs: evidence.DurationMs,
			}
		case split.SourceLegacyPlayback:
			digest, size, err := asset.FileSHA256(parentFull)
			if err != nil || digest != tags.ConditioningLineage.ParentAssetSHA256 {
				return review("conditioning parent playback asset changed")
			}
			parentSource = split.SourceAsset{
				Role: split.SourceLegacyPlayback, SHA256: digest, Bytes: size,
				ClipHash: parent.Hash, Path: parent.Path, DurationMs: parent.DurationMs,
			}
		default:
			return review("conditioning parent asset role is invalid")
		}
		resolvedParent, resolvedPath, err := mediaassets.ResolveSplitSource(ctx, s.clipDir, parent, parentSource)
		if err != nil {
			return review("conditioning parent asset changed")
		}
		parentFull = resolvedPath
		parentHash = resolvedParent.ClipHash
	}
	stageRoot := filepath.Join(s.clipDir, transcodeStagingDir)
	if err := os.MkdirAll(stageRoot, 0o755); err != nil {
		return nil, filler.StageResult{}, fmt.Errorf("create transcode staging folder: %w", err)
	}
	stageDir, err := os.MkdirTemp(stageRoot, "conditioning-")
	if err != nil {
		return nil, filler.StageResult{}, fmt.Errorf("create conditioning staging folder: %w", err)
	}
	defer func() {
		if job == nil {
			_ = os.RemoveAll(stageDir)
		}
	}()
	// After a committed re-key c.Hash names playback bytes while the retained master keeps the
	// reviewed stream-copy child's sparse identity. Restart validation must bind each role to
	// its own identity rather than asking the master to masquerade as playback.
	snapshotCtx, finishStorage := storageWrites.Monitor(ctx, stageDir)
	snapshots, err := snapshotConditioningArtifacts(snapshotCtx, stageDir, sourceFull, parentFull, sourceMaster.ClipHash, parentHash)
	if err != nil {
		if storageErr := finishStorage(); storageErr != nil {
			return nil, filler.StageResult{}, storageErr
		}
		return review(err.Error())
	}
	if err := finishStorage(); err != nil {
		return nil, filler.StageResult{}, err
	}
	if err := storageWrites.RecordFile(ctx, snapshots.Source); err != nil {
		return nil, filler.StageResult{}, err
	}
	if err := storageWrites.RecordFile(ctx, snapshots.Parent); err != nil {
		return nil, filler.StageResult{}, err
	}
	req := tools.ConditioningRequest{
		Path:       snapshots.Source,
		ParentPath: snapshots.Parent,
		IntendedCuts: []tools.Interval{{
			StartMs: tags.ConditioningLineage.IntendedStartMs,
			EndMs:   tags.ConditioningLineage.IntendedEndMs,
		}},
	}
	if tags.Mezzanine == mezzanine {
		if tags.MediaQuality == nil || tags.Conditioning == nil ||
			tools.ValidateMediaQualityEvidence(*tags.MediaQuality) != nil ||
			asset.ValidateConditioningPair(*tags.Conditioning, tags.Conditioning.BeforeRewriteHash, tags.Conditioning.AfterRewriteHash) != nil ||
			!asset.EvidenceMatchesLineage(*tags.Conditioning, *tags.ConditioningLineage) ||
			!reflect.DeepEqual(*tags.MediaQuality, tags.Conditioning.AfterRewrite.Quality) {
			return review("persisted conditioning evidence is incomplete or invalid")
		}
		if tags.ConditioningPublication != nil {
			publication := tags.ConditioningPublication
			if !validConditioningPublication(publication, publication.SourceHash, c.Hash) {
				return review("persisted conditioning publication is invalid")
			}
			if err := s.store.CommitConditioningPublication(ctx, *publication, c); err != nil {
				done, err := conditioningCommitOutcome(c, err)
				return nil, done, err
			}
			if err := clearConditioningPublication(oldFull, publication); err != nil {
				done, err := conditioningCommitOutcome(c, err)
				return nil, done, err
			}
		}
		return nil, mediaQualityResult(c, *tags.MediaQuality), nil
	}
	if s.condition == nil {
		return review("conditioning measurement is unavailable")
	}
	measured, err := s.condition(ctx, req)
	if err != nil {
		return review("conditioning measurement failed")
	}
	if ctx.Err() != nil {
		return review("conditioning measurement was cancelled")
	}
	if err := tools.ValidateConditioningEvidence(measured, tools.ConditioningBeforeRewrite); err != nil {
		return review("conditioning measurement is incomplete or invalid")
	}
	intended := tools.Interval{StartMs: tags.ConditioningLineage.IntendedStartMs, EndMs: tags.ConditioningLineage.IntendedEndMs}
	if err := tools.ValidateConditioningCutEvidence(measured, intended); err != nil {
		return review("conditioning cut evidence is incomplete or unavailable")
	}
	return &conditioningJob{
		req: req, before: measured, lineage: tags.ConditioningLineage,
		parentFull: parentFull, stageDir: stageDir,
	}, filler.StageResult{}, nil
}

// measureAfter measures the staged rewrite and pairs it with the before-rewrite measurement. A
// non-empty note is why the child goes to review instead. AfterRewriteHash is left for the caller,
// which knows it only once the staged bytes are hashed.
func (j *conditioningJob) measureAfter(ctx context.Context, condition func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error), beforeHash, stageFull string) (*asset.ConditioningEvidence, string) {
	req := j.req
	req.Path = stageFull
	measured, err := condition(ctx, req)
	if err != nil {
		return nil, "conditioning measurement failed after transcode"
	}
	if ctx.Err() != nil {
		return nil, "conditioning measurement after transcode was cancelled"
	}
	if err := tools.ValidateConditioningEvidence(measured, tools.ConditioningAfterRewrite); err != nil {
		return nil, "conditioning measurement after transcode is incomplete or invalid"
	}
	parentEdges, err := tools.DeriveConditioningParentEdges(j.before, measured)
	if err != nil {
		return nil, "conditioning parent edges after transcode are unavailable"
	}
	return &asset.ConditioningEvidence{
		BeforeRewriteHash:              beforeHash,
		BeforeRewrite:                  j.before,
		AfterRewrite:                   measured,
		DerivedParentEdgesAfterRewrite: parentEdges,
	}, ""
}
