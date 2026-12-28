package filler

import (
	"context"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

// requeueResumableSplits returns reels to the split stage when it can now progress them without a
// person — incomplete detection, a missing structure decision or shadow observation, a duplicate or
// below-floor fragment, an unchecked segment, and, with splitting on, any reel with cuts at all
// (#4409). It takes them from review, and from the finished reels the stage gave up on (#5126): an
// upgrade or a repaired tool is what changes their outcome, and a restart follows either.
//
// It cannot loop: with splitting on the rung cuts, drops or defers a reel with cuts and never
// returns it to review, and a reel it gives up on again waits for the next process to start.
func (p *Pipeline) requeueResumableSplits(ctx context.Context) (int, error) {
	return p.requeueSplits(ctx,
		func(s SplitReviewStage) (map[string]struct{}, error) { return s.ResumableReviewHashes(ctx) },
		func(row pipelinestate.ClipPipeline) (bool, error) {
			if waitsForSplitReview(row) {
				return true, nil
			}
			if !splitGaveUp(row) {
				return false, nil
			}
			// A cut releases the reel's hold and an operator can remove it, and either settles it.
			clip, found, err := p.clips.GetClip(ctx, row.ClipHash)
			return found && clip.Held && clip.RemovedAt.IsZero(), err
		})
}

// requeueUncheckedSplitReviews offers the reviews held for an unchecked duplicate comparison to the
// split stage again.
func (p *Pipeline) requeueUncheckedSplitReviews(ctx context.Context) (int, error) {
	return p.requeueSplits(ctx,
		func(s SplitReviewStage) (map[string]struct{}, error) { return s.UncheckedReviewHashes(ctx) },
		func(row pipelinestate.ClipPipeline) (bool, error) { return waitsForSplitReview(row), nil })
}

func waitsForSplitReview(row pipelinestate.ClipPipeline) bool {
	return row.Disposition == pipelinestate.DispositionReview && row.Stage == pipelinestate.StageSplit
}

// splitGaveUp reports whether a reel finished without its split resolving: the stage spent its
// attempts, was skipped, and the reel walked on to complete with its recording still on disk. A reel
// the stage cut or settled has its split done instead.
func splitGaveUp(row pipelinestate.ClipPipeline) bool {
	if row.Disposition != pipelinestate.DispositionComplete || !row.FilesDeletedAt.IsZero() {
		return false
	}
	return slices.ContainsFunc(row.Stages, func(rec pipelinestate.StageRecord) bool {
		return rec.Stage == pipelinestate.StageSplit && rec.Status == pipelinestate.StatusSkipped
	})
}

// SplitReviewStage is a split stage that can name the reviews it can take back from a person.
type SplitReviewStage interface {
	Stage
	// ResumableReviewHashes names the reviews the stage can progress without a person.
	ResumableReviewHashes(ctx context.Context) (map[string]struct{}, error)
	// UncheckedReviewHashes names the reviews holding a segment whose duplicate check could not run.
	UncheckedReviewHashes(ctx context.Context) (map[string]struct{}, error)
}

// dedupRecheckEvery is how often reviews held for an unchecked duplicate comparison are offered to
// the split stage again.
const dedupRecheckEvery = 30 * time.Minute

// requeueSplits puts back at the split stage every reel the stage picks whose row is eligible.
func (p *Pipeline) requeueSplits(ctx context.Context, pick func(SplitReviewStage) (map[string]struct{}, error), eligible func(pipelinestate.ClipPipeline) (bool, error)) (int, error) {
	stage, ok := p.stages[pipelinestate.StageSplit].(SplitReviewStage)
	if !ok {
		return 0, nil
	}
	hashes, err := pick(stage)
	if err != nil || len(hashes) == 0 {
		return 0, err
	}
	rows, err := p.store.ListClipPipelines(ctx, pipelinestate.PipelineFilter{})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, row := range rows {
		if _, ok := hashes[row.ClipHash]; !ok {
			continue
		}
		if ok, err := eligible(row); err != nil {
			return n, err
		} else if !ok {
			continue
		}
		// The stage and everything after it run again, so none of them keeps a record.
		kept := row.Stages[:0:0]
		for _, rec := range row.Stages {
			if pipelinestate.StageIndex(rec.Stage) < pipelinestate.StageIndex(pipelinestate.StageSplit) {
				kept = append(kept, rec)
			}
		}
		now := p.now().UTC()
		row.Stages = kept
		row.Stage, row.Status, row.Attempts, row.Progress = pipelinestate.StageSplit, pipelinestate.StatusQueued, 0, 0
		row.StageQueuedAt, row.StageStartedAt = now, time.Time{}
		row.Disposition = pipelinestate.DispositionRunning
		row.RejectReason, row.RejectDetail = "", ""
		row.NextRun = time.Time{}
		row.UpdatedAt = now
		if err := p.store.UpsertClipPipeline(ctx, row); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
