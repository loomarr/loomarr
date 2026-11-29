package filler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime/debug"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/logchange"
	
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// The ingest pipeline (§10 V51b): one ordered, per-clip run replacing seven independent cron
// sweeps.
//
// ⚠ **Sequential, one clip at a time, and that is a design choice rather than a simplification.**
// Whisper is ~341s per clip under QEMU (measured; see filler/transcribestage) and ffmpeg
// competes with playout for the GPU (§8.1's eviction note, §9.1's cost-aware admission), so a
// worker pool would turn a catalog import into a live-channel outage. It is also what makes the
// SSE story work: at most one clip is running, so "forty clips × eight stages" never arrives at
// the event bus at once, and the 32-deep subscriber buffer is never the thing under pressure.
//
// The scheduler's River unique-job insert already guarantees one runner per job name across
// replicas, so there is nothing to coordinate beyond it.

// StageCost is what one execution of a stage spends from the per-run budget. A stage declares its
// cost so the budget can be about REAL scarcity (GPU seconds, paid API calls) rather than about
// counting stages.
type StageCost int

const (
	// CostCheap — arithmetic or a metadata read. Bounded only by MaxClips.
	CostCheap StageCost = iota
	CostTranscode
	CostWhisper
	CostVision
	CostSplit
)

// StageResult is what a stage reports back.
type StageResult struct {
	// Clip is the (possibly updated) clip — the transcode stage changes Path/Quality/DurationMs.
	Clip clipstore.Clip
	// Verdict decides whether the clip continues, stops for a human, or is refused.
	Verdict pipelinestate.Verdict
	// Reason + Detail are set when Verdict is VerdictReject: a stable code and the measured fact.
	Reason pipelinestate.RejectReason
	Detail string
	// Spawned carries hashes this stage CREATED (split segments), enrolled at StageProbe so they
	// run the whole ladder themselves.
	Spawned []string
	// Note is the operator-facing sentence persisted on the ladder for a skip or an oddity.
	Note string
	// Doubt marks a VerdictReview that is the check itself failing to reach a verdict about the
	// clip's content, as opposed to a condition of the stage (a lost race, a compilation waiting
	// to be split). A doubtful check on a clip Loomarr found is a fail (#3838 decision 18).
	Doubt bool
}

// Stage is one rung.
type Stage interface {
	ID() pipelinestate.StageID
	// Applies answers "is there work here, for THIS clip, in THIS install?" — WITHOUT executing
	// anything. Returning (false, note) records `skipped` with the note.
	//
	// ⚠ Re-evaluated on every pass, which is what makes a setting change retroactive: flipping
	// `filler.vision.enabled` on picks up clips that already went past that rung, with no
	// migration and no re-sweep.
	Applies(ctx context.Context, c clipstore.Clip) (bool, string)
	// Run does the work for one clip. Progress goes through the context's ProgressFunc.
	Run(ctx context.Context, c clipstore.Clip) (StageResult, error)
	Cost() StageCost
}

// Budget bounds one pass. Every field is a closure so a settings change hot-applies mid-run, the
// the same hot-apply contract as other runtime policy reads.
//
// ⚠ The defaults carry forward the existing per-job batch constants (LanguageBatch 25,
// TranscribeBatch 10, VisionBatch 5, defaultSplitsPerRun 3) rather than inventing new numbers, so
// the "a backlog drains over cycles instead of in one thundering pass" property those constants
// were chosen to defend is preserved exactly.
type Budget struct {
	MaxClips      func() int
	MaxTranscodes func() int
	MaxWhisper    func() int
	MaxVision     func() int
	MaxSplits     func() int
}

// spend tracks what a single pass has used.
type spend struct {
	clips, transcodes, whisper, vision, splits int
	// playbackBusy is set once a media rung has waited out its bound, so the rest of the pass does
	// not wait it out again for every queued clip.
	playbackBusy bool
}

// exhausted reports whether the budget for a given cost is spent.
//
// ⚠ **A NIL closure means "use the default"; a closure RETURNING ZERO means "none".** They are
// different states and collapsing them would remove the only way to say "do not transcode anything
// on this box" — the operator control `filler.transcode.backfill` is built on. This is the same
// three-state encoding `FillerSource.FetchEverySeconds` uses (nil = inherit, 0 = never, N = every
// N), and it is written down there for the same reason: a config that cannot express "off"
// silently ignores an operator who asked for it.
func (b Budget) exhausted(s spend, c StageCost) bool {
	limit := func(f func() int, fallback int) int {
		if f == nil {
			return fallback
		}
		return f()
	}
	switch c {
	case CostTranscode:
		return s.transcodes >= limit(b.MaxTranscodes, 3)
	case CostWhisper:
		return s.whisper >= limit(b.MaxWhisper, 10)
	case CostVision:
		return s.vision >= limit(b.MaxVision, 5)
	case CostSplit:
		return s.splits >= limit(b.MaxSplits, 3)
	default:
		return false
	}
}

func (s *spend) charge(c StageCost) {
	switch c {
	case CostTranscode:
		s.transcodes++
	case CostWhisper:
		s.whisper++
	case CostVision:
		s.vision++
	case CostSplit:
		s.splits++
	}
}

// backoff is the delay before a failed stage is retried. Three attempts, then the stage resolves
// (fatal stages reject; the rest skip and let the clip advance).
//
// ⚠ Genuinely new behaviour. The cron jobs had NO retry state — `Work` always returned nil, so a
// failure just waited for the next tick and a permanently-broken clip was retried at full cost
// every hour, forever. That is minutes of Whisper per hour spent on a file that will never decode.
func backoff(attempts int) time.Duration {
	switch {
	case attempts <= 1:
		return 5 * time.Minute
	case attempts == 2:
		return 30 * time.Minute
	default:
		return 2 * time.Hour
	}
}

// MaxAttempts is how many times a stage is retried before it resolves.
const MaxAttempts = 3

// deferYield is how long a clip that could not finish inside a pass waits before it is due again.
//
// ⚠ One pass interval, deliberately — long enough to let the rest of the queue through, short
// enough that a clip which merely met a busy pass is not parked. It is not a penalty: a deferral
// spends no attempt. Without it, the oldest-first work list hands the whole budget back to the same
// unfinishable clip every pass, which starved 84 others in the run that found this.
const deferYield = 2 * time.Minute

// storageHoldWait is how long a clip the storage governor turned away waits before asking again.
// Like deferYield it spends no attempt; it is longer because space frees on a cleanup or an
// operator's change, not within one pass.
const storageHoldWait = 15 * time.Minute

// fatalStages are the ones whose exhausted failure REJECTS the clip rather than skipping it.
//
// ⚠ Only probe and transcode. A file we cannot measure is not a clip, and one we cannot re-encode
// cannot be played — those are facts about the file. Everything else is a fact about a BACKEND
// (whisper missing, the LLM down, a vision call refused), which says nothing about the clip, so
// those stages skip and the clip advances. A missing transcript must never strand a commercial.
var fatalStages = map[pipelinestate.StageID]pipelinestate.RejectReason{
	pipelinestate.StageProbe:     pipelinestate.ReasonUnprobeable,
	pipelinestate.StageTranscode: pipelinestate.ReasonUnplayable,
}

// PipelineStore is the slice of the store the pipeline needs (the sync.go/splitjob.go pattern —
// declared here so `filler` does not import `store`; `app` bridges them).
//
// ⚠ PipelineStore is the ONLY writer of this table, which is what keeps the state machine
// in one module. Every other filler column keeps its existing owner (SetClipLanguage,
// SetClipTranscript, ApplyClipVision, HoldClips, …) — this phase adds no second writer to any
// of them, which is why the 1600-line store conformance suite needs no rework to accept it.
type PipelineStore interface {
	// ListPipelineWork returns non-terminal rows due at or before `now`, oldest first.
	ListPipelineWork(ctx context.Context, now time.Time, limit int) ([]pipelinestate.ClipPipeline, error)
	// PipelineOverview returns one lifecycle-classified snapshot for API and run telemetry.
	PipelineOverview(ctx context.Context, at time.Time) (pipelinestate.PipelineOverview, error)
	// ListClipsWithoutPipeline returns catalogued clips that have no pipeline row yet — the
	// lazy enrolment the pipeline self-heals with, instead of a data migration.
	ListClipsWithoutPipeline(ctx context.Context, limit int) ([]clipstore.Clip, error)
	GetClipPipeline(ctx context.Context, hash string) (pipelinestate.ClipPipeline, bool, error)
	ListClipPipelines(ctx context.Context, f pipelinestate.PipelineFilter) ([]pipelinestate.ClipPipeline, error)
	UpsertClipPipeline(ctx context.Context, p pipelinestate.ClipPipeline) error
	// RetryClipPipeline atomically returns a failed row to the conveyor. When restore is true it
	// also clears the rejection tombstone while holding the clip.
	RetryClipPipeline(ctx context.Context, failed, retry pipelinestate.ClipPipeline, restore bool) error
}

// ClipStore is the slice of the store the pipeline needs beyond PipelineStore.
type ClipStore interface {
	GetClip(ctx context.Context, id string) (clipstore.Clip, bool, error)
	// HoldClips keeps every review verdict out of rotation, including a previously-Ready clip that
	// was not already held when a later quality check asked for help.
	HoldClips(ctx context.Context, paths []string, at time.Time) (int, error)
	// SetClipsRemoved tombstones a refused clip. ⚠ A TOMBSTONE, not a delete: `clips` is a synced
	// cache, so a hard delete would be undone by the next scan finding the file still on disk and
	// the clip would air again.
	SetClipsRemoved(ctx context.Context, paths []string, at time.Time) (int, error)
}

// Notifier receives every state change so it can be published (SSE) — best-effort, never
// load-bearing. The persisted row is the truth; this is the latency optimisation (§8).
type Notifier func(p pipelinestate.ClipPipeline, c clipstore.Clip)

// Pipeline runs clips through the stages.
type Pipeline struct {
	store PipelineStore
	clips ClipStore
	ready *TerminalReady
	// rewind + clipDir back `Rewind` (pipelinerewind.go). Optional: an install that never re-runs
	// a stage does not need them, and `Rewind` refuses rather than half-working without them.
	rewind  RewindStore
	clipDir string
	// airWindows backs the air-window sweep (airwindow.go). nil measures none, and clips air whole.
	airWindows AirWindowStore
	stages     map[pipelinestate.StageID]Stage
	budget     Budget
	notify     Notifier
	now        func() time.Time
	log        *slog.Logger
	// failures suppresses a clip's repeated identical failure warning across passes.
	failures *logchange.Throttle
	// splitReviewsResumed gates the once-per-process scan that returns review proposals the split
	// stage can now progress without a person (see requeueResumableSplitReviews). Persisted Looked
	// markers make the data self-healing across restarts; this bool merely avoids re-reading a
	// settled queue every pass.
	splitReviewsResumed bool
	// nextDedupRecheck is when reviews holding an unchecked duplicate comparison are next offered
	// back to the split stage (see dedupRecheckEvery).
	nextDedupRecheck time.Time
	// headroom lets media-heavy rungs yield to live playback; nil never waits.
	headroom PlaybackHeadroom
	yield    PlaybackYield
	// reencode re-encodes the airing library onto the current profile on idle passes; nil never
	// does (WithLibraryReencode).
	reencode *libraryReencode
}

// NewPipeline builds a runner over the given stages. Stages absent from the list are treated as
// permanently skipped, which is how an install without an LLM or without ffmpeg degrades: the
// ladder still renders every rung and says why each one did not run.
func NewPipeline(store PipelineStore, clips ClipStore, stages []Stage, budget Budget, notify Notifier, now func() time.Time, log *slog.Logger) *Pipeline {
	if now == nil {
		now = time.Now
	}
	byID := make(map[pipelinestate.StageID]Stage, len(stages))
	for _, s := range stages {
		byID[s.ID()] = s
	}
	p := &Pipeline{store: store, clips: clips, stages: byID, budget: budget, notify: notify, now: now, log: log,
		failures: logchange.New(logRepeatInterval)}
	if repository, ok := store.(ReadyRepository); ok {
		p.ready = NewTerminalReady(repository, now)
	}
	return p
}

// WithTerminalReady supplies the publication boundary when the pipeline state store and Ready
// repository are separate adapters. NewPipeline discovers a combined production store itself.
func (p *Pipeline) WithTerminalReady(repository ReadyRepository) *Pipeline {
	p.ready = NewTerminalReady(repository, p.now)
	return p
}

// EnrolMissing puts newly catalogued clips onto the durable conveyor without running a stage.
// Download completion uses this narrow nudge so Incoming becomes truthful immediately without
// making an HTTP-triggered ingest pay for an arbitrary pre-existing transcode/Whisper backlog.
// The scheduled RunOnce remains the sole budgeted stage driver.
func (p *Pipeline) EnrolMissing(ctx context.Context) (int, error) {
	if p == nil || p.store == nil {
		return 0, nil
	}
	return p.enrolMissing(ctx)
}

// PipelineResult summarises one pass.
type PipelineResult struct {
	Enrolled  int
	Requeued  int
	Advanced  int
	Completed int
	Rejected  int
	Failed    int
	// Deferred counts clips whose pass ended before the rung did — the budget ran out, not the
	// clip. ⚠ Counted SEPARATELY from Failed on purpose: these were logged as failures, so a reel
	// too slow for one pass produced a WARN every two minutes forever and the run summary blamed
	// the clip. A number that says "we ran out of time" is the one an operator can act on (raise
	// the schedule, raise the budget); "failed" sends them looking at the file.
	Deferred int
	// Reencoded counts airing clips switched to a re-encode onto the current profile (#2121).
	Reencoded int
	Overview  pipelinestate.PipelineOverview
	// NoAdvanceReason is empty after productive work and otherwise explains who owns the ending
	// backlog or which clock it is waiting on.
	NoAdvanceReason string
}

// ErrDeferred marks a pass that ended before the stage did. It is NOT a failure: no attempt is
// spent, no backoff is taken, and the clip resumes exactly where it stopped on the next pass.
var ErrDeferred = errors.New("filler pipeline: the pass ended before this stage finished")

// ErrConditioningOwnershipMismatch means durable conditioning publication evidence no longer
// belongs to the catalog transition it claims. This is a safe review outcome; infrastructure
// failures must remain errors so the pipeline retries them.
var ErrConditioningOwnershipMismatch = errors.New("filler: conditioning publication ownership mismatch")

// ErrAIUnavailable marks a stage that could not reach its AI backend: the model is down, busy, or
// out of its spending cap. It says nothing about the clip, so the rung waits (aiHoldWait) without
// spending an attempt, and the clip is neither skipped past the rung nor failed.
var ErrAIUnavailable = errors.New("filler pipeline: the AI backend is unavailable")

// aiHoldWait is how long a rung whose AI backend was unavailable waits before asking again.
const aiHoldWait = 15 * time.Minute

// RunOnce is the cron driver: enrol anything new, then advance as much due work as the budget
// allows.
func (p *Pipeline) RunOnce(ctx context.Context) (PipelineResult, error) {
	var res PipelineResult
	if p.store == nil {
		return res, nil
	}

	n, err := p.enrolMissing(ctx)
	res.Enrolled = n
	if err != nil {
		// ⚠ Not fatal. Enrolment is a convenience that self-heals next pass; failing the whole run
		// because it stumbled would also stop the clips already enrolled from advancing.
		if p.log != nil {
			p.log.Warn("filler pipeline: enrolment failed", "err", err)
		}
	}
	// Every pass, and cheap when there is nothing to do: one query for clips with no window yet.
	// Not fatal, like enrolment: a clip without a window airs whole until the next pass.
	if measured, err := p.measureAirWindows(ctx); err != nil {
		if p.log != nil {
			p.log.Warn("filler pipeline: measuring air windows failed", "err", err)
		}
	} else if measured > 0 && p.log != nil {
		p.log.Info("filler pipeline: measured air windows", "clips", measured)
	}
	if !p.splitReviewsResumed {
		n, resumeErr := p.requeueResumableSplitReviews(ctx)
		res.Requeued = n
		if resumeErr != nil {
			if p.log != nil {
				p.log.Warn("filler pipeline: split review resume failed", "err", resumeErr)
			}
		} else {
			p.splitReviewsResumed = true
			p.nextDedupRecheck = p.now().Add(dedupRecheckEvery)
		}
	} else if !p.now().Before(p.nextDedupRecheck) {
		// Reviews held back because their duplicate check could not run are offered to the split
		// stage again on a slow cadence, so a segment is released once the tooling is back rather
		// than waiting for the next restart. The interval bounds the cost while it stays down.
		p.nextDedupRecheck = p.now().Add(dedupRecheckEvery)
		n, recheckErr := p.requeueSplitReviews(ctx, func(s SplitReviewStage) (map[string]struct{}, error) {
			return s.UncheckedReviewHashes(ctx)
		})
		res.Requeued = n
		if recheckErr != nil && p.log != nil {
			p.log.Warn("filler pipeline: split dedup re-check requeue failed", "err", recheckErr)
		}
	}

	maxClips := 25
	if p.budget.MaxClips != nil {
		if v := p.budget.MaxClips(); v > 0 {
			maxClips = v
		}
	}
	work, err := p.store.ListPipelineWork(ctx, p.now(), maxClips)
	if err != nil {
		return res, err
	}

	var s spend
	for _, row := range work {
		// ⚠ The pass ending is not the JOB failing. This returned the bare context error, so the
		// scheduler logged "scheduled job failed" every two minutes for a run that had worked
		// through as many clips as it could — which is the pipeline doing exactly its job. The
		// summary below still logs, carrying `deferred`, so the run is visible as partial rather
		// than as broken.
		if ctx.Err() != nil {
			res.Deferred += len(work) - res.Advanced - res.Failed - res.Deferred
			break
		}
		if s.clips >= maxClips {
			break
		}
		s.clips++
		outcome, err := p.advance(ctx, row, &s)
		if err != nil {
			// ⚠ A deferral is not a failure and must not be logged as one. Before this, a reel too
			// slow for one pass produced an identical WARN every two minutes indefinitely — twelve
			// of them for the clip that exposed this — while the row showed no sign of trouble.
			if errors.Is(err, ErrDeferred) {
				res.Deferred++
				continue
			}
			res.Failed++
			// ⚠ Warn on a NEW or CHANGED failure only. An identical failure repeating every pass
			// (25 clips × 15 passes in production) is one condition, not 375 events; the repeats
			// stay visible at DEBUG and in the `failed` count of the summary line below.
			p.failures.Warn(p.log, row.ClipHash, err.Error(), "filler pipeline: clip failed",
				"clip", row.ClipHash, "err", err)
			continue
		}
		res.Advanced++
		switch outcome {
		case pipelinestate.DispositionRejected:
			res.Rejected++
		case pipelinestate.DispositionReady, pipelinestate.DispositionComplete, pipelinestate.DispositionReview:
			res.Completed++
		}
	}
	if len(work) == 0 && ctx.Err() == nil && p.reencodeIdle(ctx, &s) {
		res.Reencoded++
	}
	summaryCtx, cancelSummary := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelSummary()
	if overview, overviewErr := p.store.PipelineOverview(summaryCtx, p.now().UTC()); overviewErr != nil {
		if p.log != nil {
			p.log.Warn("filler pipeline: ending overview failed", "err", overviewErr)
		}
	} else {
		res.Overview = overview
		res.NoAdvanceReason = overview.NoAdvanceReason(res.Advanced)
	}
	if p.log != nil {
		// ⚠ `deferred` is HERE because leaving it out was worse than the failure count it replaced.
		// Observed live: `advanced=0 completed=0 rejected=0 failed=0` on every pass, while one
		// clip's whisper rescue consumed the whole budget — an all-zero line that reads as a
		// healthy idle run and is in fact the job achieving nothing, repeatedly. The old code at
		// least said "failed". A number removed from a log is a number an operator stops being
		// able to act on.
		p.log.Info("filler pipeline run", "enrolled", res.Enrolled, "requeued", res.Requeued, "advanced", res.Advanced,
			"completed", res.Completed, "rejected", res.Rejected, "failed", res.Failed,
			"deferred", res.Deferred, "reencoded", res.Reencoded, "runnable", res.Overview.Runnable,
			"in_progress", res.Overview.InProgress, "scheduled", res.Overview.Scheduled,
			"needs_decision", res.Overview.NeedsDecision, "awaiting_split", res.Overview.AwaitingSplit,
			"rejected", res.Overview.Rejected,
			"ready", res.Overview.Ready, "complete", res.Overview.Complete,
			"dismissed", res.Overview.Dismissed,
			"no_advance_reason", res.NoAdvanceReason)
	}
	return res, nil
}

// enrolMissing gives every catalogued clip a pipeline row.
//
// ⚠ **Enrolled at `probe/queued`, with NO derived backfill**, and that is the deliberate
// simplification. The obvious alternative — infer each stage's state from what the clip already
// carries (`Language != ""` ⇒ language done, `VisibleText != ""` ⇒ vision done, …) — is guesswork about
// work done by earlier versions of the pipeline, cannot be tested against a fresh install, and
// has one silent failure mode per row.
//
// It costs nothing to skip, because each stage's `Applies` reads the clip's own state: a clip that
// already has a transcript skips `transcribe` on its own say-so. So re-enrolment is cheap where
// the work was done and correct where it was not, without a second copy of that judgement living
// in a migration.
func (p *Pipeline) enrolMissing(ctx context.Context) (int, error) {
	const enrolBatch = 500
	clips, err := p.store.ListClipsWithoutPipeline(ctx, enrolBatch)
	if err != nil {
		return 0, err
	}
	now := p.now().UTC()
	n := 0
	for _, c := range clips {
		if c.Hash == "" {
			continue // not addressable; the scan will re-file it
		}
		row := pipelinestate.ClipPipeline{
			ClipHash: c.Hash, Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusQueued,
			Disposition: pipelinestate.DispositionRunning, EnrolledAt: now, UpdatedAt: now,
			PreparationAttempt: 1, PreparationStartedAt: now,
			PreparationStartReason: pipelinestate.PreparationStartedByEnrollment, PreparationProgress: 0,
			StageQueuedAt: now,
		}
		if p.clipDir != "" && c.Path != "" {
			if tags, ok := asset.ReadSidecarTags(filepath.Join(p.clipDir, filepath.FromSlash(c.Path))); ok {
				row.AcquisitionID = tags.AcquisitionID
			}
		}
		if err := p.store.UpsertClipPipeline(ctx, row); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// runStage contains a broken rung to one clip. The scheduler also recovers panics, but that
// boundary aborts the WHOLE pass before the pipeline can persist failure/backoff state; the same
// clip is then left `running` at the head of the queue and every later clip starves. A stage panic
// is an execution failure, not evidence that the media is bad, so the ordinary retry policy below
// remains the single place that decides whether to retry, skip, or reject it.
func (p *Pipeline) runStage(ctx context.Context, stage Stage, clip clipstore.Clip) (out StageResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("stage %s panicked: %v", stage.ID(), recovered)
			if p.log != nil {
				p.log.Error("filler pipeline: stage panicked", "stage", stage.ID(), "clip", clip.Hash,
					"panic", recovered, "stack", string(debug.Stack()))
			}
		}
	}()
	return stage.Run(ctx, clip)
}

// step advances to the next stage, returning true when the ladder is finished.
func (p *Pipeline) step(row *pipelinestate.ClipPipeline, at time.Time) bool {
	row.ForceRun = false
	idx := pipelinestate.StageIndex(row.Stage)
	if idx < 0 || idx+1 >= len(pipelinestate.StageOrder) {
		row.Status = pipelinestate.StatusDone
		return true
	}
	row.Stage = pipelinestate.StageOrder[idx+1]
	row.Status = pipelinestate.StatusQueued
	row.Attempts = 0
	row.Progress = 0
	row.StageQueuedAt = at
	row.StageStartedAt = time.Time{}
	return false
}

// persist writes the row through a context DETACHED from the caller's.
//
// ⚠ **This exists because the bookkeeping for a timeout was being written through the context whose
// expiry caused it.** `onFailure` computes the failure record, the backoff and the `MaxAttempts`
// resolution — and every one of them was discarded, because `p.save(ctx, …)` fails on a cancelled
// context. The only write that survived was the one made BEFORE the work started
// (`status=running`, `attempts++`), which is why a clip could reach 12 attempts against a
// `MaxAttempts` of 3 and never leave `running`.
//
// ⚠ Measured live (§10 V51g): one 16m47s reel looped every two minutes for twelve passes, the row
// animating as though it were progressing. **Any rung that ever times out loops forever** — split
// was simply the first to be slow enough to prove it.
//
// The timeout is short and fixed: this is one row write, and if the store cannot take it in five
// seconds the next pass re-derives the same state anyway.
func (p *Pipeline) persist(ctx context.Context, row pipelinestate.ClipPipeline, clip clipstore.Clip) error {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return p.save(saveCtx, row, clip)
}

// onFailure records a stage failure and decides whether the clip can move on. Returns true when
// the stage has RESOLVED (exhausted its retries and been skipped) so the caller advances.
func (p *Pipeline) onFailure(row *pipelinestate.ClipPipeline, err error) bool {
	now := p.now().UTC()
	// Screening persistence is fail-closed when it produces a configured effective result.
	if row.Stage == pipelinestate.StageScreen && row.Attempts >= MaxAttempts {
		row.Attempts = MaxAttempts
		row.NextRun = now.Add(backoff(MaxAttempts))
		row.Record(row.Stage, pipelinestate.StatusFailed, err.Error(), row.Attempts, now)
		return false
	}
	if row.Attempts < MaxAttempts {
		// ⚠ No `row.Status = StatusFailed` here: `Record` owns it now (see its doc comment). The
		// assignment was correct but it was ALSO the reason the same omission on the verdict paths
		// read as deliberate — two writers, one of which was easy to forget.
		row.NextRun = now.Add(backoff(row.Attempts))
		row.Record(row.Stage, pipelinestate.StatusFailed, err.Error(), row.Attempts, now)
		return false
	}
	if reason, fatal := fatalStages[row.Stage]; fatal {
		row.Record(row.Stage, pipelinestate.StatusFailed, err.Error(), row.Attempts, now)
		row.ForceRun = false
		row.Disposition = pipelinestate.DispositionRejected
		row.RejectReason = reason
		row.RejectDetail = err.Error()
		return false
	}
	// Non-fatal: the backend failed, which says nothing about the clip. Skip and carry on.
	row.Record(row.Stage, pipelinestate.StatusSkipped, "gave up after "+fmt.Sprint(row.Attempts)+" attempts: "+err.Error(), row.Attempts, now)
	return true
}

// Enrol puts a clip at the start of the pipeline.
//
// Exported because the MANUAL split-confirm path needs it too: a segment an operator cut by hand
// must run the same ladder as one the split rung cut unattended, or the two paths produce
// different clips from the same reel.
func (p *Pipeline) Enrol(ctx context.Context, hash string) error {
	if hash == "" {
		return nil
	}
	now := p.now().UTC()
	return p.store.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
		ClipHash: hash, Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionRunning, EnrolledAt: now, UpdatedAt: now,
		PreparationAttempt: 1, PreparationStartedAt: now,
		PreparationStartReason: pipelinestate.PreparationStartedByEnrollment, PreparationProgress: 0,
		StageQueuedAt: now,
	})
}

// ErrUnknownStage is returned by Rewind for a stage id that is not in StageOrder.
var ErrUnknownStage = errors.New("unknown pipeline stage")
