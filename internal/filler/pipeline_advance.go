package filler

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// One clip's walk up the ladder, and the dispositions that end or pause it.

// ladderMove says where the walk goes after one rung.
type ladderMove int

const (
	// moveOn takes the row's current rung next.
	moveOn ladderMove = iota
	// moveTop means the ladder is finished and the row is ready to settle.
	moveTop
	// moveStop ends this pass over the clip with the returned disposition and error.
	moveStop
)

// advance walks the stages for one clip until it blocks, defers, or reaches a terminal state.
func (p *Pipeline) advance(ctx context.Context, row pipelinestate.ClipPipeline, s *spend) (pipelinestate.Disposition, error) {
	clip, found, err := p.clips.GetClip(ctx, row.ClipHash)
	if err != nil {
		return row.Disposition, err
	}
	if !found {
		return p.retireMissing(ctx, row, clip)
	}
	if !clip.RemovedAt.IsZero() {
		return p.retireRemoved(ctx, row, clip)
	}

	// A running row that is ahead of a rung it has no record for (a ladder that predates a rung
	// added later, or a record dropped by a migration) can never satisfy terminal readiness.
	// Rewind it to that rung so the ordinary loop records it, rather than failing publication
	// on every pass.
	// Only a row already parked on the final rung is rewound here; a row still climbing reaches
	// the check before publication in settleLadder.
	if row.Stage == pipelinestate.StageOrder[len(pipelinestate.StageOrder)-1] {
		p.repairLadderGaps(&row)
	}

	for {
		move, disposition, err := p.climbRung(ctx, &row, &clip, s)
		switch move {
		case moveTop:
			return p.settleLadder(ctx, row, clip)
		case moveStop:
			return disposition, err
		}
	}
}

// climbRung resolves the row's current rung: it skips it, waits on it, or runs it and applies the
// outcome. The disposition and error are meaningful only with moveStop. clip follows a stage that
// re-keys or rewrites it.
func (p *Pipeline) climbRung(ctx context.Context, row *pipelinestate.ClipPipeline, clip *clipstore.Clip, s *spend) (ladderMove, pipelinestate.Disposition, error) {
	// ⚠ **A composite skips everything except measuring and cutting, and the rule lives HERE
	// rather than in six `Applies` methods.** A compilation is a CONTAINER of adverts, not an
	// advert: transcoding it burns an encode on a file about to be cut up, and tagging or
	// classifying it would describe "twenty unrelated adverts" as though it were one clip,
	// and publishing it would put the reel its segments are cut from on air.
	//
	// Six copies of that check is six chances for a new rung to forget it, and forgetting it
	// is silent. One rule, stated once, and a new rung inherits it by existing.
	//
	// ⚠ It comes before the deadline and the budgets. A skip costs neither, and by here the split's
	// commit may have filed the reel as complete: stopping would save this running row over that.
	if clip.IsComposite && pipelinestate.StageIndex(row.Stage) >= 0 &&
		row.Stage != pipelinestate.StageProbe && row.Stage != pipelinestate.StageSplit {
		return p.skipRung(row, "a compilation is completed after its segments are prepared"), "", nil
	}

	// ⚠ Persist before handing the deadline back. Rungs resolved EARLIER in this same pass —
	// a skip recorded, a `step` onto the next stage — live only in the local `row` until
	// something saves it, so returning here bare threw that work away and the next pass
	// re-derived it. On a clip with several skips in a row that is the difference between
	// converging and looping.
	if ctx.Err() != nil {
		disposition, err := p.deferRow(ctx, *row, *clip)
		return moveStop, disposition, err
	}
	if pipelinestate.StageIndex(row.Stage) < 0 {
		// An unknown stage (a rename, a downgrade). Restart from the beginning rather than
		// guessing a position — the alternative is silently skipping rungs.
		row.Stage, row.Status, row.Attempts = pipelinestate.StageProbe, pipelinestate.StatusQueued, 0
		return moveOn, "", nil
	}

	stage, known := p.stages[row.Stage]
	if !known {
		// Not wired in this build/install: skip and move on, recorded so the ladder says so.
		return p.skipRung(row, "not available on this install"), "", nil
	}

	if p.budget.exhausted(*s, stage.Cost()) {
		// Out of budget for THIS kind of work. Leave the clip queued — it resumes next pass
		// exactly here, which is what makes a large import drain over cycles.
		return p.leaveQueued(ctx, row, *clip)
	}

	// Rewind is an explicit operator instruction to run THIS rung. Its durable ForceRun bit
	// bypasses only the ordinary applicability shortcut; structural protections above (for
	// example, never classifying a compilation container) still win.
	if applies, note := stage.Applies(ctx, *clip); !applies && !row.ForceRun {
		return p.skipRung(row, note), "", nil
	}

	// Media-heavy rungs yield to live playback (#1512 G5): wait a bounded while, then leave
	// the clip queued at this rung — no attempt spent, exactly as for an exhausted budget.
	overdue := p.yield.overdue(row.StageQueuedAt, p.now().UTC())
	if !p.waitForHeadroom(ctx, s, row.Stage, stage.Cost(), overdue) {
		return p.leaveQueued(ctx, row, *clip)
	}

	return p.runRung(ctx, row, clip, s, stage, overdue)
}

// runRung spends an attempt on the rung's stage and applies what came back.
func (p *Pipeline) runRung(ctx context.Context, row *pipelinestate.ClipPipeline, clip *clipstore.Clip, s *spend, stage Stage, overdue bool) (ladderMove, pipelinestate.Disposition, error) {
	row.Status, row.Attempts = pipelinestate.StatusRunning, row.Attempts+1
	row.StageStartedAt = p.now().UTC()
	row.Progress = 0
	if err := p.save(ctx, *row, *clip); err != nil {
		return moveStop, row.Disposition, err
	}

	stageCtx := pipelinestate.WithProgress(ctx, p.stageProgress(ctx, row, *clip))
	out, runErr := p.runYielding(stageCtx, s, stage, *clip, overdue)
	s.charge(stage.Cost())

	if runErr != nil {
		return p.disposeRunError(ctx, row, *clip, runErr)
	}
	p.adoptOutput(ctx, row, clip, out)
	return p.disposeVerdict(ctx, row, *clip, out)
}

// disposeRunError decides what a stage error costs the clip: nothing for a deadline, a yield, a
// full disk or an unavailable AI backend, and an attempt otherwise.
func (p *Pipeline) disposeRunError(ctx context.Context, row *pipelinestate.ClipPipeline, clip clipstore.Clip, runErr error) (ladderMove, pipelinestate.Disposition, error) {
	// ⚠ **Running out of TIME is not failing, and conflating the two is what made a slow
	// rung permanent.** A cancelled context means the pass's budget ended mid-work — the
	// clip did nothing wrong, so it must not spend an attempt or take a backoff it has not
	// earned. It goes back to `queued` and resumes next pass, which is exactly how an
	// exhausted budget behaves.
	//
	// ⚠ The attempt is ROLLED BACK, because it was counted before the work began. That
	// pre-increment is deliberate and protective — a process killed mid-run still burns an
	// attempt, so a crash loop stays bounded — but a deadline is our own doing, and
	// charging the clip for it is what let `attempts` climb without limit.
	// A stage may also yield deliberately after persisting a bounded batch. That is the
	// content-sized counterpart of the pass deadline: split-time classification can inspect
	// sixty segments, checkpoint them, and let the queue take a turn without pretending the
	// sixty-first segment failed. Both paths share the same no-attempt, due-next-pass state.
	if ctx.Err() != nil || errors.Is(runErr, ErrDeferred) {
		row.Status = pipelinestate.StatusQueued
		refundAttempt(row)
		// ⚠ **A deferral YIELDS, and this was found by watching it not.** The work list is
		// oldest-first, so a clip that cannot fit a pass sits at the head and consumes the
		// whole budget again on the very next one. Observed live: a 2.4-hour recording's
		// whisper rescue took every pass, and the other **84 clips were never reached** —
		// `advanced=0 completed=0 failed=0`, a run that looks idle and is starving.
		//
		// ⚠ This is NOT the backoff a failure earns; it is a turn-taking rule. The clip is
		// not being punished (no attempt spent) — it is being asked to let the queue
		// through. One pass interval is enough: it comes back promptly, but behind work
		// that can actually finish.
		row.NextRun = p.now().UTC().Add(deferYield)
		disposition, err := p.deferRow(ctx, *row, clip)
		return moveStop, disposition, err
	}
	// ⚠ **No room is not a broken file.** The storage governor declining the work says
	// nothing about the clip, so it must never reach onFailure, whose fatal transcode rung
	// would reject it as `unplayable` after MaxAttempts (#2031). Same no-attempt shape as
	// the deferral above, with the reason recorded so the ladder says why it is waiting.
	var hold *storagegovernor.PauseError
	if errors.As(runErr, &hold) {
		return p.holdRung(ctx, row, clip, "waiting for filler storage: "+runErr.Error(), storageHoldWait)
	}
	// An unavailable AI backend waits the same way: no attempt, the reason on the ladder.
	if errors.Is(runErr, ErrAIUnavailable) {
		return p.holdRung(ctx, row, clip, "waiting for the AI backend: "+runErr.Error(), aiHoldWait)
	}
	if resolved := p.onFailure(row, runErr); !resolved {
		return moveStop, row.Disposition, p.persist(ctx, *row, clip)
	}
	return p.stepRung(row), "", nil
}

// holdRung queues the rung behind a condition that says nothing about the clip, with the reason
// on the ladder and no attempt spent.
func (p *Pipeline) holdRung(ctx context.Context, row *pipelinestate.ClipPipeline, clip clipstore.Clip, why string, wait time.Duration) (ladderMove, pipelinestate.Disposition, error) {
	refundAttempt(row)
	row.Record(row.Stage, pipelinestate.StatusQueued, why, row.Attempts, p.now().UTC())
	row.NextRun = p.now().UTC().Add(wait)
	disposition, err := p.deferRow(ctx, *row, clip)
	return moveStop, disposition, err
}

// adoptOutput follows a stage that re-keyed or rewrote the clip, and enrols what it spawned.
func (p *Pipeline) adoptOutput(ctx context.Context, row *pipelinestate.ClipPipeline, clip *clipstore.Clip, out StageResult) {
	if out.Clip.Hash != "" {
		previousHash := clip.Hash
		*clip = out.Clip
		if clip.Hash != previousHash {
			// A byte-changing stage re-keys the durable pipeline row together with the clip.
			// Keep the in-memory row on that identity too; otherwise the next save recreates the
			// old hash and the following pass looks up bytes that no longer exist.
			row.ClipHash = clip.Hash
		}
	}
	for _, spawned := range out.Spawned {
		// ⚠ A failed enrolment is logged, not fatal. The segment EXISTS in the catalog by this
		// point — the cut succeeded — so failing the parent here would leave the reel looking
		// unsplit while its adverts sit in the catalog. `enrolMissing` picks the segment up on
		// the next pass, which is exactly what that self-healing sweep is for.
		if err := p.Enrol(ctx, spawned); err != nil && p.log != nil {
			p.log.Warn("filler pipeline: could not enrol a spawned clip", "clip", spawned, "err", err)
		}
	}
}

// disposeVerdict applies a successful stage's verdict: reject, review, defer, or carry on.
func (p *Pipeline) disposeVerdict(ctx context.Context, row *pipelinestate.ClipPipeline, clip clipstore.Clip, out StageResult) (ladderMove, pipelinestate.Disposition, error) {
	switch out.Verdict {
	case pipelinestate.VerdictReject:
		return p.rejectRung(ctx, row, clip, out.Note, out.Reason, out.Detail)
	case pipelinestate.VerdictReview:
		if out.Doubt && p.foundByLoomarr(*row, clip) {
			// A check that cannot decide is a fail for a clip Loomarr found: nobody is asked,
			// and the clip rests as a reject until upkeep lets it go (decision 18).
			return p.rejectRung(ctx, row, clip, out.Note, pipelinestate.ReasonUndecided, out.Note)
		}
		row.Record(row.Stage, pipelinestate.StatusDone, out.Note, row.Attempts, p.now().UTC())
		row.ForceRun = false
		row.Disposition = pipelinestate.DispositionReview
		return moveStop, row.Disposition, p.persist(ctx, *row, clip)
	case pipelinestate.VerdictDefer:
		// ⚠ `StatusQueued`, not `StatusDone` — the rung is coming back to this clip. Recording
		// the note is the one thing the DEADLINE deferral does not do, and it is what
		// makes the ladder say "looked at 60 of 142 cuts" instead of going quiet for the
		// several passes a large reel needs.
		row.Record(row.Stage, pipelinestate.StatusQueued, out.Note, row.Attempts, p.now().UTC())
		// No attempt is spent: progress is not failure, and a reel needing six passes must not
		// exhaust its retries on the way to succeeding.
		row.NextRun = p.now().UTC().Add(deferYield)
		// ErrDeferred so `RunOnce` counts this as deferred rather than logging it as a failure
		// — the same machinery the deadline path uses.
		disposition, err := p.deferRow(ctx, *row, clip)
		return moveStop, disposition, err
	}

	row.Record(row.Stage, pipelinestate.StatusDone, out.Note, row.Attempts, p.now().UTC())
	return p.stepRung(row), "", nil
}

// rejectRung records the rung done and settles the row as rejected.
func (p *Pipeline) rejectRung(ctx context.Context, row *pipelinestate.ClipPipeline, clip clipstore.Clip, note string, reason pipelinestate.RejectReason, detail string) (ladderMove, pipelinestate.Disposition, error) {
	row.Record(row.Stage, pipelinestate.StatusDone, note, row.Attempts, p.now().UTC())
	row.ForceRun = false
	row.Disposition = pipelinestate.DispositionRejected
	row.RejectReason, row.RejectDetail = reason, detail
	return moveStop, row.Disposition, p.persist(ctx, *row, clip)
}

// skipRung records why the rung does not run and steps past it.
func (p *Pipeline) skipRung(row *pipelinestate.ClipPipeline, note string) ladderMove {
	row.Record(row.Stage, pipelinestate.StatusSkipped, note, row.Attempts, p.now().UTC())
	return p.stepRung(row)
}

// stepRung steps to the next rung and says whether the ladder is finished.
func (p *Pipeline) stepRung(row *pipelinestate.ClipPipeline) ladderMove {
	if done := p.step(row, p.now().UTC()); done {
		return moveTop
	}
	return moveOn
}

// leaveQueued ends the pass with the clip waiting at its current rung.
func (p *Pipeline) leaveQueued(ctx context.Context, row *pipelinestate.ClipPipeline, clip clipstore.Clip) (ladderMove, pipelinestate.Disposition, error) {
	row.Status = pipelinestate.StatusQueued
	return moveStop, row.Disposition, p.persist(ctx, *row, clip)
}

// deferRow persists the row and reports ErrDeferred, or the persistence error.
func (p *Pipeline) deferRow(ctx context.Context, row pipelinestate.ClipPipeline, clip clipstore.Clip) (pipelinestate.Disposition, error) {
	if err := p.persist(ctx, row, clip); err != nil {
		return row.Disposition, err
	}
	return row.Disposition, ErrDeferred
}

// refundAttempt gives back the attempt counted before work that did not judge the clip.
func refundAttempt(row *pipelinestate.ClipPipeline) {
	if row.Attempts > 0 {
		row.Attempts--
	}
}

// settleLadder ends a finished walk: it keeps a disposition already reached, completes a
// composite, or publishes the clip as ready.
func (p *Pipeline) settleLadder(ctx context.Context, row pipelinestate.ClipPipeline, clip clipstore.Clip) (pipelinestate.Disposition, error) {
	if row.Disposition != pipelinestate.DispositionRunning {
		return row.Disposition, p.persist(ctx, row, clip)
	}
	if clip.IsComposite {
		// A completed container leaves the conveyor but never becomes Ready or playable.
		row.Disposition = pipelinestate.DispositionComplete
		return row.Disposition, p.persist(ctx, row, clip)
	}
	// The terminal write is detached like ordinary persistence: finishing the ladder before the
	// pass context expires must not re-spend the expensive rungs. The repository transaction owns
	// the Ready event, Placement, hold release, and pipeline settlement together.
	if p.repairLadderGaps(&row) {
		// A rung was passed without leaving a record; publication would refuse the row forever.
		// Persist the rewind and let the next pass run the missing rung.
		return row.Disposition, p.persist(ctx, row, clip)
	}
	if settled, ok := settleReleased(row, clip, p.now().UTC()); ok {
		return settled.Disposition, p.persist(ctx, settled, clip)
	}
	readyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	settled, err := p.ready.Commit(readyCtx, clip, row)
	if err != nil {
		return pipelinestate.DispositionRunning, p.onReadyFailure(ctx, row, clip, err)
	}
	p.publish(settled, clip)
	return settled.Disposition, nil
}

// retireMissing ends the row of a clip that is gone (pruned, or its file removed), rather than
// retrying a lookup that will never succeed.
func (p *Pipeline) retireMissing(ctx context.Context, row pipelinestate.ClipPipeline, clip clipstore.Clip) (pipelinestate.Disposition, error) {
	row.Disposition = pipelinestate.DispositionRejected
	row.RejectReason = pipelinestate.ReasonUnprobeable
	row.RejectDetail = "the clip is no longer in the catalog"
	return row.Disposition, p.persist(ctx, row, clip)
}

// retireRemoved ends a running row whose clip was taken out of rotation while it ran. Publication
// requires a clip that is not removed, so the finish rung refused it as stale on every attempt and
// rested it a month at a time, forever, because a removed clip never stops being removed.
// Nothing on the conveyor can bring it back, so it retires like a clip gone from the catalog.
func (p *Pipeline) retireRemoved(ctx context.Context, row pipelinestate.ClipPipeline, clip clipstore.Clip) (pipelinestate.Disposition, error) {
	row.Disposition = pipelinestate.DispositionRejected
	row.RejectReason = pipelinestate.ReasonUnprobeable
	row.RejectDetail = "the clip was removed from the catalog while it was being prepared"
	row.ForceRun = false
	return row.Disposition, p.persist(ctx, row, clip)
}

// foundByLoomarr reports whether Loomarr fetched this clip itself, which is what makes a doubt a
// drop rather than a question for a person (decision 18). A piece cut from a fetched reel is found
// too (#4409): its row carries no acquisition, which stays with the reel, but its sidecar names
// the reel's. A piece of a reel the operator added is theirs, and their doubts stay with them.
func (p *Pipeline) foundByLoomarr(row pipelinestate.ClipPipeline, clip clipstore.Clip) bool {
	if row.AcquisitionID != "" {
		return true
	}
	if !clip.IsSegment() || clip.Path == "" || p.clipDir == "" {
		return false
	}
	tags, ok := asset.ReadSidecarTags(filepath.Join(p.clipDir, filepath.FromSlash(clip.Path)))
	return ok && tags.AcquisitionID != ""
}

// settleReleased closes a finished conveyor row whose clip an older path already published (#1445):
// present, same hash, not removed, not composite, and no longer held. TerminalReady.Commit requires
// a held clip, so such a row failed every attempt and only ever backed off. The clip is already
// playable, so nothing is republished and Kind/placement stay as they are; only the row settles,
// with a note saying why. Any other identity mismatch is left for Commit to refuse as stale.
func settleReleased(row pipelinestate.ClipPipeline, clip clipstore.Clip, at time.Time) (pipelinestate.ClipPipeline, bool) {
	if clip.Hash == "" || clip.Path == "" || row.ClipHash != clip.Hash || clip.Held ||
		!clip.RemovedAt.IsZero() || clip.IsComposite || row.Disposition != pipelinestate.DispositionRunning ||
		validateCompletedReadyLadder(row) != nil {
		return row, false
	}
	row.Record(pipelinestate.StageFinish, pipelinestate.StatusDone, "clip was already released to the catalog; settled without republishing", row.Attempts, at)
	row.Disposition = pipelinestate.DispositionReady
	row.Status = pipelinestate.StatusDone
	row.Progress = 100
	row.PreparationProgress = 100
	row.NextRun = time.Time{}
	row.ForceRun = false
	return row, true
}

// repairLadderGaps rewinds a running row to its first rung that has no record, dropping the
// records from that rung on and keeping the rest in StageOrder. The rung then runs (or records
// itself skipped, as screening does for a non-segment) through the normal loop, and its attempt
// counter starts fresh instead of inheriting the livelocked row's.
// It reports whether it rewound the row.
func (p *Pipeline) repairLadderGaps(row *pipelinestate.ClipPipeline) bool {
	current := pipelinestate.StageIndex(row.Stage)
	if row.Disposition != pipelinestate.DispositionRunning || current < 0 {
		return false
	}
	recorded := make(map[pipelinestate.StageID]bool, len(row.Stages))
	for _, record := range row.Stages {
		recorded[record.Stage] = true
	}
	gap := -1
	for i := 0; i < current; i++ {
		if !recorded[pipelinestate.StageOrder[i]] {
			gap = i
			break
		}
	}
	if gap < 0 {
		return false
	}
	kept := make([]pipelinestate.StageRecord, 0, gap)
	for _, stage := range pipelinestate.StageOrder[:gap] {
		for _, record := range row.Stages {
			if record.Stage == stage {
				kept = append(kept, record)
				break
			}
		}
	}
	row.Stages = kept
	row.Stage, row.Status, row.Attempts, row.Progress = pipelinestate.StageOrder[gap], pipelinestate.StatusQueued, 0, 0
	row.StageQueuedAt, row.StageStartedAt = p.now().UTC(), time.Time{}
	row.NextRun = time.Time{}
	return true
}

// onReadyFailure gives a failed terminal commit the same treatment as a failed stage: the error
// is recorded on the final rung, the attempt count is bounded at MaxAttempts and the row is
// persisted with a backoff. Without it the row stayed running with next_run=0, sorted first, and
// took a work slot on every pass (#1392). The row is never skipped past the finish rung, since
// readiness requires it to have completed, so a cause that is the install's (the catalog could not
// be written) keeps retrying at the longest backoff — the same fail-closed shape screening uses.
// A commit refused as stale (ErrReadyStale: the clip or its row changed under the pipeline) is the
// clip's own state, which a retry minutes later does not change, so after MaxAttempts it rests
// pipelinestate.FailureRest. Nothing is rejected: the clip stays as it is and is tried once more
// when the rest ends (#3855).
func (p *Pipeline) onReadyFailure(ctx context.Context, row pipelinestate.ClipPipeline, clip clipstore.Clip, cause error) error {
	now := p.now().UTC()
	if row.Attempts > MaxAttempts {
		row.Attempts = MaxAttempts
	}
	row.Record(row.Stage, pipelinestate.StatusFailed, "publishing failed: "+cause.Error(), row.Attempts, now)
	row.NextRun = now.Add(backoff(row.Attempts))
	if errors.Is(cause, ErrReadyStale) && row.Attempts >= MaxAttempts {
		row.NextRun = now.Add(pipelinestate.FailureRest)
		// The rest ends with a fresh set of attempts.
		row.Attempts = 0
	}
	if err := p.persist(ctx, row, clip); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}
