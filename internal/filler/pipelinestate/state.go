// Package pipelinestate is the vocabulary and persisted state machine of the per-clip ingest
// pipeline: which stage a clip is at, how that stage is going, what the clip's outcome was, why
// it was refused, and the lifecycle classification clients read. It holds no execution; the
// filler root's Pipeline and its stages drive these types.
package pipelinestate

import (
	"slices"
	"time"
)

// The per-clip ingest pipeline's STATE (§10 V51b) — what stage a clip is at, how that stage is
// going, and what the clip's outcome was.
//
// ⚠ This lives in a table beside `clips`, never on it. `clips` is a synced cache of the
// drop-folder that has been dropped and recreated twice; this records that ~341s of Whisper and a
// paid vision call have ALREADY been spent, which is exactly the kind of fact a cache rebuild must
// not silently discard. Migration 00044 carries the full argument.

// StageID names one rung of the pipeline.
type StageID string

const (
	StageProbe      StageID = "probe"
	StageTranscode  StageID = "transcode"
	StageSplit      StageID = "split"
	StageScreen     StageID = "screen"
	StageDefects    StageID = "defects"
	StageLanguage   StageID = "language"
	StageTranscribe StageID = "transcribe"
	StageVision     StageID = "vision"
	StageFinish     StageID = "finish"
)

// StageOrder is the pipeline, in order. It is the ONE definition of the sequence: the runner
// advances through it, the ladder is rendered from it, and `Rewind` resets a suffix of it.
//
// ⚠ Order is not arbitrary. `probe` measures the file everything else reasons about; `transcode`
// rewrites bytes so it must precede anything that hashes or reads frames; `split` spawns new
// clips, so it runs before the per-clip metadata rungs that those children will each need;
// `screen` evaluates only those children after their final transcode and before enrichment;
// `defects` waits for the floor's verdict on the bytes that air, before enrichment spends anything
// on a copy that fails (#2036); `transcribe` must precede `tag` because the transcript is one of the text signals `tag` grounds
// against (running them the other way round is what the cron schedule did, and why a clip could
// be classified against a transcript that arrived ten minutes later); `finish` is the final rung.
// It always runs, so the ready commit has one known terminal rung to anchor on, after which terminal
// readiness owns the effective publication transition.
var StageOrder = []StageID{
	StageProbe, StageTranscode, StageSplit, StageScreen, StageDefects, StageLanguage,
	StageTranscribe, StageVision, StageFinish,
}

// StageIndex returns a stage's position in StageOrder, or -1 when it is not a stage.
//
// ⚠ Returns -1 rather than 0 for an unknown id. 0 is a real, meaningful position (probe), so a
// zero-value fallback would silently rewind an unknown stage to the very beginning of the
// pipeline — re-running a transcode and every expensive rung after it.
func StageIndex(id StageID) int {
	for i, s := range StageOrder {
		if s == id {
			return i
		}
	}
	return -1
}

// FailureRest is how long failed work rests once it has used its attempts (decision 12 of #3838):
// a download that failed three times in a day, and a clip whose terminal commit keeps being refused
// as stale, are tried again no sooner. Nothing is rejected or deleted for resting.
const FailureRest = 30 * 24 * time.Hour

// StageStatus is how the CURRENT stage is going.
type StageStatus string

const (
	StatusQueued  StageStatus = "queued"
	StatusRunning StageStatus = "running"
	StatusDone    StageStatus = "done"
	StatusFailed  StageStatus = "failed"
	// StatusSkipped means the stage did not APPLY during this readiness run — vision with
	// `filler.vision.enabled` off, transcription for a clip whose description already says enough.
	// It remains distinct from `done` so the ladder truthfully records what actually ran. Once a
	// Clip is Ready, later capability changes use progressive enrichment rather than reopening the
	// readiness conveyor (#1251).
	StatusSkipped StageStatus = "skipped"
)

// Disposition is the CLIP-level outcome — what the operator sees.
type Disposition string

const (
	DispositionRunning Disposition = "running"
	DispositionReview  Disposition = "review"
	DispositionReady   Disposition = "ready"
	// DispositionComplete is terminal processing for a non-playable container. It is deliberately
	// distinct from Ready: a Composite can leave the conveyor without ever entering a Pod.
	DispositionComplete Disposition = "complete"
	DispositionRejected Disposition = "rejected"
	// DispositionDismissed — the OPERATOR said no (§10 V54). Distinct from `rejected`, which is
	// the quality gate refusing.
	//
	// ⚠ The two are not the same fact and must not share a value. `rejected` carries a stable
	// `RejectReason` code plus the measured detail behind it, and whether it may be undone is
	// decided per reason by `Soft()`. A dismissal has no code — the reason is "a person said so" —
	// no measurement, and is always reversible. Folding it into `rejected` would need a reason
	// meaning "no reason" and a `Soft()` case that is unconditionally true: two exceptions so one
	// enumeration could carry two subjects. `reject.go` (this package) makes the same argument for keeping
	// `RejectReason` and `AutoSplitReject` apart.
	//
	// ⚠ It is deliberately absent from the refusals list ("Loomarr didn't use N clips"), which is
	// the audit of what the appliance decided WITHOUT the operator.
	DispositionDismissed Disposition = "dismissed"
)

// Terminal reports whether the pipeline is finished with this clip. A terminal clip is not picked
// up by the work list again unless `Rewind` puts it back.
//
// ⚠ `review` is TERMINAL for the pipeline even though it is not terminal for the operator. The
// pipeline has done everything it can and is waiting on a person; leaving it in the work list
// would mean re-running the whole ladder against a clip whose only missing input is a human
// decision.
func (d Disposition) Terminal() bool {
	return d == DispositionReady || d == DispositionComplete || d == DispositionRejected || d == DispositionReview ||
		d == DispositionDismissed
}

// StageRecord is one finished rung on a clip's ladder — what the Incoming tab renders as history.
type StageRecord struct {
	Stage  StageID     `json:"stage"`
	Status StageStatus `json:"status"`
	// Note is the operator-facing sentence for a skip or a failure ("the description already says
	// enough"). Empty for an ordinary success — a row that needs no explanation gets none.
	Note      string    `json:"note,omitempty"`
	Attempts  int       `json:"attempts,omitempty"`
	StartedAt time.Time `json:"startedAt,omitempty"`
	At        time.Time `json:"at"`
}

// PreparationStartReason explains why the current whole-preparation attempt began. It is
// deliberately separate from a stage's retry count.
type PreparationStartReason string

const (
	PreparationStartedByEnrollment PreparationStartReason = "enrollment"
	PreparationStartedByRestart    PreparationStartReason = "restart"
)

// ClipPipeline is one clip's pipeline row.
type ClipPipeline struct {
	ClipHash string
	// AcquisitionID ties this row to the durable fetch/pull run that produced its bytes. Empty is
	// honest for operator-dropped and pre-V59 clips. It survives retries and rewinds unchanged.
	AcquisitionID string
	Stage         StageID
	Status        StageStatus
	Progress      int
	Disposition   Disposition
	// RejectReason is a stable code; RejectDetail is the measured fact behind it.
	RejectReason RejectReason
	RejectDetail string
	Attempts     int
	// ForceRun bypasses the current stage's ordinary Applies check. Rewind sets it because the
	// operator explicitly asked that rung to run again; step clears it before moving on. It is
	// durable so a restart between the click and the worker does not turn the request into a skip.
	ForceRun bool
	// NextRun is when this row is next eligible. Zero means "now".
	NextRun time.Time
	// PreparationAttempt is the durable generation of the whole run toward Ready. Zero identifies
	// rows created before measurement existed; their preparation progress remains unavailable.
	PreparationAttempt     int
	PreparationStartedAt   time.Time
	PreparationStartReason PreparationStartReason
	// PreparationProgress is the persisted monotonic whole-attempt percentage. -1 is unknown.
	PreparationProgress int
	// StageQueuedAt and StageStartedAt describe only the current bounded rung.
	StageQueuedAt  time.Time
	StageStartedAt time.Time
	Stages         []StageRecord
	EnrolledAt     time.Time
	UpdatedAt      time.Time
	// FilesDeletedAt is when Loomarr deleted a rejected clip's files (#3855). The row stays as the
	// record of why; with the bytes gone there is nothing to retry or restore. Zero while kept.
	FilesDeletedAt time.Time
	// FilesMovedAt is when the files of a clip let go had all gone to quarantine (#5129). Until then
	// upkeep still owes the move; after it, a file at the clip's path is one somebody added back.
	FilesMovedAt time.Time
}

// IdleClip is a clip Loomarr fetched that is on air and fits no channel (#5135).
type IdleClip struct {
	Hash   string
	Reason string    // why, as a pod.FitReason
	Since  time.Time // when it was first found to fit none, with no channel able to air it since
}

// IdleCount is how many idle clips wait to be let go for one reason.
type IdleCount struct {
	Reason string
	Clips  int
}

// Enrolled is the row of a clip starting its first run up the ladder, queued at the first rung.
func Enrolled(hash, acquisitionID string, at time.Time) ClipPipeline {
	return ClipPipeline{
		ClipHash: hash, AcquisitionID: acquisitionID, Stage: StageProbe, Status: StatusQueued,
		Disposition: DispositionRunning, EnrolledAt: at, UpdatedAt: at,
		PreparationAttempt: 1, PreparationStartedAt: at,
		PreparationStartReason: PreparationStartedByEnrollment, PreparationProgress: 0,
		StageQueuedAt: at,
	}
}

// OwesFileMove reports whether the clip has been let go and its files are still to be moved.
func (p ClipPipeline) OwesFileMove() bool {
	return !p.FilesDeletedAt.IsZero() && p.FilesMovedAt.IsZero()
}

// LetGo is where a clip Loomarr let go stands (#5129). A clip that was not let go has none.
type LetGo string

const (
	// LetGoMoving: the clip is let go and its own files may still be in place.
	LetGoMoving LetGo = "moving"
	// LetGoGone: its files have all gone, so a file with its identity is a new arrival.
	LetGoGone LetGo = "gone"
)

// RestoreRefusal returns a refused row — a machine rejection or an operator dismissal — to review:
// the pipeline half of a catalog restore (§10 V51b, V54). It deliberately re-runs nothing, because
// the rule that refused the clip would refuse it again; review is the honest destination, since the
// machine has done all it can. It reports whether the row changed.
func (p *ClipPipeline) RestoreRefusal(at time.Time) bool {
	if p.Disposition != DispositionRejected && p.Disposition != DispositionDismissed {
		return false
	}
	if !p.FilesDeletedAt.IsZero() {
		return false // nothing left to restore; the row is the record of why it went
	}
	p.Disposition = DispositionReview
	p.RejectReason, p.RejectDetail = "", ""
	p.UpdatedAt = at
	return true
}

// SettleByOperator records an operator's decision (§10 V54). The row moves to `to` only from one of
// the listed dispositions; any other is skipped, never coerced — a running row finishes its own
// ladder, so an early operator verb cannot abandon its remaining rungs. It reports whether the row
// changed.
func (p *ClipPipeline) SettleByOperator(to Disposition, at time.Time, from ...Disposition) bool {
	if !slices.Contains(from, p.Disposition) {
		return false
	}
	p.Disposition = to
	p.UnscheduleIfTerminal()
	p.UpdatedAt = at
	return true
}

// SplitGaveUp reports whether a reel finished without its split resolving: the stage spent its
// attempts, was skipped, and the reel walked on to complete with its recording still on disk. A reel
// the stage cut or settled has its split done instead.
func (p ClipPipeline) SplitGaveUp() bool {
	if p.Disposition != DispositionComplete || !p.FilesDeletedAt.IsZero() {
		return false
	}
	return slices.ContainsFunc(p.Stages, func(rec StageRecord) bool {
		return rec.Stage == StageSplit && rec.Status == StatusSkipped
	})
}

// UnscheduleIfTerminal zeroes a terminal row's schedule so the work list cannot re-pick it on a
// clock skew. Every writer that settles a row applies it: the pipeline's own save and an operator's.
func (p *ClipPipeline) UnscheduleIfTerminal() {
	if p.Disposition.Terminal() {
		p.NextRun = time.Time{}
	}
}

// Record appends (or replaces) this stage's entry on the ladder, and moves the row's own Status
// to match when the rung being recorded is the CURRENT one.
//
// ⚠ Replaces in place when the stage is already present, so a retry does not append a second row
// for the same rung. The ladder is a picture of the pipeline, not a log of attempts — the attempt
// COUNT carries that, and a ladder that grew a row per retry would push the useful rungs off the
// operator's screen for exactly the clips that are struggling.
//
// ⚠ **Record is the ONLY writer of `Status` once a rung resolves, and that is the fix for a defect
// the whole suite was green over.** `Status` is the CURRENT rung's state; `Disposition` is the
// clip's. The verdict paths set `Disposition` and recorded the rung, but left `Status` at the
// `running` written on entry — so a clip handed to a person persisted as `split/running, 0%`
// while its own ladder entry said `done`. One row disagreeing with itself. Nothing FUNCTIONAL
// broke, which is why no test caught it: every store predicate keys on `disposition`, never on
// `status`. It broke only the picture — `ClipPipeline.resolve` on the frontend prefers
// `row.stage`/`row.status` over the visited ladder (correctly: a rung mid-run has no entry yet),
// so the pip pulsed "in progress" forever and the reject note was never shown. Measured live
// (§10 V51g): eight reels, one of them WAGA-5, all finished within seconds and all drawn as
// though still working. Keeping the two in step HERE means the next verdict path cannot
// reintroduce it by forgetting a line.
func (p *ClipPipeline) Record(stage StageID, status StageStatus, note string, attempts int, at time.Time) {
	if stage == p.Stage {
		p.Status = status
	}
	for i := range p.Stages {
		if p.Stages[i].Stage == stage {
			p.Stages[i] = StageRecord{Stage: stage, Status: status, Note: note, Attempts: attempts, StartedAt: p.StageStartedAt, At: at}
			return
		}
	}
	p.Stages = append(p.Stages, StageRecord{Stage: stage, Status: status, Note: note, Attempts: attempts, StartedAt: p.StageStartedAt, At: at})
}

// PipelineFilter narrows a pipeline listing.
type PipelineFilter struct {
	// Dispositions is the exact clip-level outcome set for a read model.
	Dispositions []Disposition
	// UpdatedAtOrAfter bounds recent lifecycle reads. BeforeUpdatedAt + BeforeClipHash continue
	// the stable newest-first order; both cursor fields must be supplied together.
	UpdatedAtOrAfter time.Time
	BeforeUpdatedAt  time.Time
	BeforeClipHash   string
	// Limit caps the rows returned; 0 means unbounded.
	Limit int
}
