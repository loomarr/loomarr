package filler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// Rewind (§10 V51b) — the sanctioned way to make a clip re-run part of the pipeline, INCLUDING the
// invalidation that makes re-running mean anything.
//
// ⚠ **One implementation, deliberately, because the invalidation rules are the hard part.** Each
// rung's `Applies` short-circuits on its OWN output — `transcribe` skips a clip that already has a
// transcript, `vision` skips one already stamped — so "run it again" means nothing unless the
// derived data is cleared with it. Several call sites deciding that separately is several chances
// to rewind a stage that then immediately skips itself, which looks exactly like the button doing
// nothing.
//
// ⚠ `Requeue` below is a different, narrower transition: it un-parks a reel after an operator
// re-detect, and it deliberately invalidates nothing, because the caller has just replaced the
// proposal itself.

// RewindStore is the slice of the store `Rewind` invalidates through.
//
// ⚠ These are the EXISTING single writers of each derived column, reused rather than replaced.
// Rewind adds no new writer to them — it calls the ones that already own them, with the "not yet"
// value each one already defines. Terminal retry's catalog restore is a separate atomic store
// transition because it must change the tombstone, hold, and pipeline row together.
type RewindStore interface {
	// SetClipLanguage with "" — the only value meaning "not yet heard".
	SetClipLanguage(ctx context.Context, path, language string, at time.Time) error
	// SetClipTranscript with "" — `TranscriptNone` is the "heard, wordless" sentinel, so it is a
	// FINAL answer and must not be used to mean "not yet".
	SetClipTranscript(ctx context.Context, path, transcript string, at time.Time) error
	// ClearClipVisibleText forgets the on-screen text vision read.
	//
	// ⚠ A separate narrow method rather than widening `ApplyClipVision`, which writes what it is
	// GIVEN. Passing it empty strings would work by accident today and break the first time it
	// learns to gap-fill.
	ClearClipVisibleText(ctx context.Context, path string, at time.Time) error
	ListSplitProposals(ctx context.Context) ([]splitjob.SplitProposal, error)
	DeleteSplitProposal(ctx context.Context, id string) error
}

// ErrTranscodeNeedsForce is returned when a rewind would re-encode a clip without `force`.
var ErrTranscodeNeedsForce = errors.New("re-encoding loses a generation of quality and the original is gone; pass force to do it anyway")

// ErrFilesDeleted refuses to re-run a clip Loomarr let go (#3855): its files are gone, and its row
// is the record of why.
var ErrFilesDeleted = errors.New("this clip's files were deleted a week after it was turned down; there is nothing to run again")

// ErrPipelineNotRetryable distinguishes an execution retry from an arbitrary rewind or content
// override. API callers map it to a conflict after reloading the authoritative row.
var ErrPipelineNotRetryable = errors.New("pipeline row does not have a retryable execution failure")

// WithRewind attaches the invalidation seam. Without it, `Rewind` still resets the ladder but
// cannot clear derived data — so it refuses rather than producing a rewind that silently
// self-skips.
func (p *Pipeline) WithRewind(store RewindStore, clipDir string) *Pipeline {
	p.rewind = store
	p.clipDir = clipDir
	return p
}

// Rewind resets a clip's ladder from `from` onward and invalidates what those rungs own.
//
// ⚠ **`tag` clears NOTHING, and "reset means clear" is the intuitive-and-wrong reading.** The
// tagger's rule is add-knowledge-never-replace (`taxonomy.UnionLeaves`, and the scalars
// gap-fill), so a re-tag that first blanked the clip would silently destroy the operator's hand-edits and their
// confirmed eras — the very things a person went to the trouble of getting right. A re-tag simply
// runs the classifier again and merges.
//
// ⚠ A rewind on a composite does NOT touch its confirmed segments. They remain the active
// generation while the replacement proposal is incomplete. Final confirmation atomically
// tombstones superseded children, preserving their files and metadata for restore; exact reused
// hashes and channel-pinned clips survive. Touching them here would replace a complete reel with
// an unfinished one and destroy the recovery boundary.
func (p *Pipeline) Rewind(ctx context.Context, hash string, from pipelinestate.StageID, force bool) error {
	idx := pipelinestate.StageIndex(from)
	if idx < 0 {
		return fmt.Errorf("%w: %q", ErrUnknownStage, from)
	}
	if from == pipelinestate.StageTranscode && !force {
		return ErrTranscodeNeedsForce
	}
	if p.rewind == nil {
		return errors.New("this install cannot re-run pipeline stages: no invalidation seam is wired")
	}

	clip, found, err := p.clips.GetClip(ctx, hash)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("clip %s is not in the catalog", hash)
	}
	if clip.Path == "" {
		return fmt.Errorf("clip %s has no playable path", hash)
	}
	current, found, err := p.store.GetClipPipeline(ctx, hash)
	if err != nil {
		return err
	}
	if found && !current.FilesDeletedAt.IsZero() {
		return ErrFilesDeleted
	}
	retire, err := p.holdForRewind(ctx, clip, idx)
	if err != nil {
		return err
	}
	clip.Held = true
	if retire {
		return p.retireForRewind(ctx, clip, current, found, from)
	}

	// An admitted clip's evidence copy is released (#2036), and split and screening read it. The
	// transcode rebuilds it from the source master, so the re-run starts there. The cost is the
	// one the operator asked for: re-checking with evidence the clip no longer keeps. Checked after
	// the hold, because the defect floor releases evidence only from an unheld clip.
	if (from == pipelinestate.StageSplit || from == pipelinestate.StageScreen) && p.evidenceReleased(clip) {
		from, idx = pipelinestate.StageTranscode, pipelinestate.StageIndex(pipelinestate.StageTranscode)
	}

	if err := p.invalidate(ctx, clip, idx); err != nil {
		return err
	}

	row, found, err := p.store.GetClipPipeline(ctx, hash)
	if err != nil {
		return err
	}
	now := p.now().UTC()
	if !found {
		row = pipelinestate.ClipPipeline{ClipHash: hash, EnrolledAt: now}
	}
	row = resetPipelineRow(row, from, now)
	row.PreparationAttempt++
	if row.PreparationAttempt <= 0 {
		row.PreparationAttempt = 1
	}
	row.PreparationStartedAt = now
	row.PreparationStartReason = pipelinestate.PreparationStartedByRestart
	row.PreparationProgress = 0
	if err := p.store.UpsertClipPipeline(ctx, row); err != nil {
		return err
	}
	p.publish(row, clip)
	return nil
}

// evidenceReleased reports whether the clip keeps a source master but no evidence copy: admitted,
// with its evidence dropped.
func (p *Pipeline) evidenceReleased(clip clipstore.Clip) bool {
	full, err := cliplibrary.ClipPath(p.clipDir, clip.Path, filepath.Ext(clip.Path))
	if err != nil {
		return false
	}
	tags, ok := asset.ReadSidecarTags(full)
	return ok && tags.MediaAssets != nil && tags.MediaAssets.SourceMaster.Path != "" && tags.MediaAssets.Evidence == nil
}

// holdForRewind holds the clip so its conveyor can restart.
//
// A Ready clip is unheld. Restarting only its conveyor makes it simultaneously playable and
// "preparing", and the terminal Ready transaction then rejects it forever because publication
// requires the current catalog row to be held. Hold first, before invalidating any derived facts:
// a failed hold leaves both the playable clip and its terminal conveyor untouched.
//
// Probe through screening read the original or the evidence copy built from it, and a rewind
// there re-runs the transcode. A clip whose original is gone (#3855) has neither, so holdForRewind
// reports it is to be retired instead (decision 0048). The check and the hold share the sidecar
// lock with upkeep, which releases an original only from an unheld clip: either the release
// finished first and the clip is retired, or the hold did and the original stays for the re-run.
func (p *Pipeline) holdForRewind(ctx context.Context, clip clipstore.Clip, idx int) (retire bool, err error) {
	// A clip with no resolvable file has no sidecar to read or guard.
	if full, err := cliplibrary.ClipPath(p.clipDir, clip.Path, filepath.Ext(clip.Path)); err == nil {
		unlock := asset.LockSidecar(full)
		defer unlock()
		retire = idx <= pipelinestate.StageIndex(pipelinestate.StageScreen) && p.masterGone(full)
	}
	held, err := p.clips.HoldClips(ctx, []string{clip.Path}, p.now().UTC())
	if err != nil {
		return false, fmt.Errorf("hold clip for pipeline restart: %w", err)
	}
	if held != 1 {
		return false, fmt.Errorf("hold clip for pipeline restart: clip %s changed before restart", clip.Hash)
	}
	return retire, nil
}

// retireForRewind settles a held clip whose original is gone as a retired reject (decision 0048):
// it stays off air, upkeep deletes its files once a reject's rest is over, and the fetcher's
// ordinary top-up finds the pool one clip short and replaces it.
func (p *Pipeline) retireForRewind(ctx context.Context, clip clipstore.Clip, row pipelinestate.ClipPipeline, found bool, from pipelinestate.StageID) error {
	now := p.now().UTC()
	if !found {
		row = pipelinestate.ClipPipeline{ClipHash: clip.Hash, EnrolledAt: now, Stage: from}
	}
	row.Disposition = pipelinestate.DispositionRejected
	row.RejectReason = pipelinestate.ReasonRetired
	row.RejectDetail = fmt.Sprintf("a re-run from %s needs the original download, which was deleted once the clip was ready", from)
	row.NextRun = time.Time{}
	row.UpdatedAt = now
	if err := p.store.UpsertClipPipeline(ctx, row); err != nil {
		return fmt.Errorf("retire clip %s: %w", clip.Hash, err)
	}
	p.publish(row, clip)
	return nil
}

// masterGone reports whether the clip's sidecar records its original as released (#3855), or
// names one whose file is missing: a release that moved the file but had not yet rewritten the
// sidecar, which the next upkeep pass finishes.
func (p *Pipeline) masterGone(full string) bool {
	tags, ok := asset.ReadSidecarTags(full)
	if !ok || tags.MediaAssets == nil || tags.MediaAssets.SourceMaster.Role == "" {
		return false
	}
	master := tags.MediaAssets.SourceMaster
	if master.Released() {
		return true
	}
	_, err := os.Stat(filepath.Join(p.clipDir, filepath.FromSlash(master.Path)))
	return errors.Is(err, fs.ErrNotExist)
}

// RetryFailure retries exactly the failed rung the lifecycle projection permits. It is narrower
// than Rewind: callers cannot choose a rung, cannot override a measured content decision, and do
// not need to authorize transcode force because the server has proved that the transcode itself
// failed. Completed upstream work is retained.
func (p *Pipeline) RetryFailure(ctx context.Context, hash string) error {
	row, found, err := p.store.GetClipPipeline(ctx, hash)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: clip %s has no pipeline row", ErrPipelineNotRetryable, hash)
	}
	now := p.now().UTC()
	lifecycle := row.Lifecycle(now)
	if lifecycle.Recovery != pipelinestate.RecoveryRetry || lifecycle.RetryStage == "" {
		return fmt.Errorf("%w: clip %s", ErrPipelineNotRetryable, hash)
	}
	if p.rewind == nil {
		return errors.New("this install cannot retry pipeline stages: no invalidation seam is wired")
	}
	clip, found, err := p.clips.GetClip(ctx, hash)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("clip %s is not in the catalog", hash)
	}
	if err := p.invalidate(ctx, clip, pipelinestate.StageIndex(lifecycle.RetryStage)); err != nil {
		return err
	}
	failed := row
	restore := failed.Disposition == pipelinestate.DispositionRejected
	row = resetPipelineRow(row, lifecycle.RetryStage, now)
	if err := p.store.RetryClipPipeline(ctx, failed, row, restore); err != nil {
		return err
	}
	p.publish(row, clip)
	return nil
}

func resetPipelineRow(row pipelinestate.ClipPipeline, from pipelinestate.StageID, now time.Time) pipelinestate.ClipPipeline {
	idx := pipelinestate.StageIndex(from)
	// Keep the rungs BELOW the rewind point; drop the rest. The ladder is a picture of where the
	// clip is, so leaving a `done` vision rung above a queued transcribe one would show history
	// that is about to be overwritten.
	kept := row.Stages[:0:0]
	for _, rec := range row.Stages {
		if i := pipelinestate.StageIndex(rec.Stage); i >= 0 && i < idx {
			kept = append(kept, rec)
		}
	}
	row.Stages = kept
	row.Stage, row.Status, row.Attempts, row.Progress = from, pipelinestate.StatusQueued, 0, 0
	row.StageQueuedAt, row.StageStartedAt = now, time.Time{}
	row.ForceRun = true
	row.Disposition = pipelinestate.DispositionRunning
	// ⚠ The reject is cleared as well. A rewound clip is no longer refused — leaving the reason
	// behind would show a clip that is visibly running AND visibly rejected, and the Incoming tab
	// filters on exactly this field.
	row.RejectReason, row.RejectDetail = "", ""
	row.NextRun = time.Time{}
	row.UpdatedAt = now
	return row
}

// Requeue returns a reel parked at the split rung to the belt (§10 V54a). It reports whether it
// moved anything, so a caller can tell "put back" from "was never stuck".
//
// ⚠ **`Rewind`-lite, and deliberately not `Rewind`.** Rewind exists to clear derived data so a rung
// cannot skip itself. This runs immediately AFTER `Propose` has written a fresh cut list, so there
// is nothing to invalidate — and Rewind's own `RewindStore` would `DeleteSplitProposal`, destroying
// the very proposal the re-detect just produced. Same disposition flip, none of the invalidation.
//
// ⚠ **Scope is migration 00050's `WHERE` clause**, for the migration's reason: `split`/`review` is
// the unreachable state — `ListPipelineWork` claims `running` only, so nothing else visits it. A
// `rejected` row keeps its own restore path (`Soft()`), because a re-detect must not quietly
// overturn a refusal the operator can see and argue with; a `running` row has nothing to un-park.
//
// ⚠ The caller must not call this BEFORE detection finishes — see `Propose`'s call site. An
// un-parked row is claimable, and a rung claiming it mid-detection grounds the outgoing segment
// list or re-`Propose`s the same reel concurrently.
func (p *Pipeline) Requeue(ctx context.Context, hash string) (bool, error) {
	row, found, err := p.store.GetClipPipeline(ctx, hash)
	if err != nil {
		return false, err
	}
	if !found || row.Stage != pipelinestate.StageSplit || row.Disposition != pipelinestate.DispositionReview {
		return false, nil
	}
	// The four columns migration 00050 set. Attempts are given back for its reason too: the
	// retries these rows spent were spent losing to a gate that could not be won, and carrying
	// them would exhaust the budget on the way to succeeding.
	now := p.now().UTC()
	row.Disposition, row.Status, row.Attempts = pipelinestate.DispositionRunning, pipelinestate.StatusQueued, 0
	row.StageQueuedAt, row.StageStartedAt = now, time.Time{}
	row.NextRun = time.Time{} // zero is "due now" — ListPipelineWork's `next_run <= ?`
	row.UpdatedAt = now
	if err := p.store.UpsertClipPipeline(ctx, row); err != nil {
		return false, err
	}
	// Best-effort: the clip is only needed to decorate the event. A missing row must not fail an
	// un-park that already succeeded.
	clip, _, _ := p.clips.GetClip(ctx, hash)
	p.publish(row, clip)
	if p.log != nil {
		// ⚠ The success is logged HERE, so the line that distinguishes "the re-detect worked and
		// the reel is moving" from "the reel is stuck" is written by the code that knows it moved
		// something. The caller logs a failure.
		p.log.Info("split: re-detected reel returned to the belt", "clip", hash)
	}
	return true, nil
}

// invalidate clears the derived data owned by every rung at or after `idx`.
func (p *Pipeline) invalidate(ctx context.Context, clip clipstore.Clip, idx int) error {
	now := p.now().UTC()
	at := func(id pipelinestate.StageID) bool { return pipelinestate.StageIndex(id) >= idx }

	if at(pipelinestate.StageTranscode) {
		// The `mezzanine` marker is the gate that would otherwise make the rung skip itself
		// immediately.
		full := filepath.Join(p.clipDir, filepath.FromSlash(clip.Path))
		if tags, ok := asset.ReadSidecarTags(full); ok {
			tags.Mezzanine = ""
			if err := asset.WriteSidecarTags(full, tags, false); err != nil {
				return fmt.Errorf("rewind %s: clearing the encode marker: %w", clip.Path, err)
			}
		}
	}
	if at(pipelinestate.StageSplit) {
		// Else `Propose` replaces a proposal the operator may be mid-edit on.
		props, err := p.rewind.ListSplitProposals(ctx)
		if err != nil {
			return err
		}
		for _, pr := range props {
			if pr.ClipHash == clip.Hash {
				if err := p.rewind.DeleteSplitProposal(ctx, pr.ID); err != nil {
					return err
				}
			}
		}
	}
	if at(pipelinestate.StageLanguage) {
		if err := p.rewind.SetClipLanguage(ctx, clip.Path, "", now); err != nil {
			return err
		}
	}
	if at(pipelinestate.StageTranscribe) {
		if err := p.rewind.SetClipTranscript(ctx, clip.Path, "", now); err != nil {
			return err
		}
	}
	if at(pipelinestate.StageVision) {
		if err := p.rewind.ClearClipVisibleText(ctx, clip.Path, now); err != nil {
			return err
		}
	}
	// StageProbe clears nothing: it has no derived state of its own beyond the measurements it
	// overwrites.
	return nil
}
