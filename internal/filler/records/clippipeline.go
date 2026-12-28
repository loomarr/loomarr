package records

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/platform/store/operationstore"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
)

// The per-clip ingest pipeline's persistence (§10 V51b, migration 00044).
//
// ⚠ **A sibling table, and the folder scan never touches it.** `clips` is a synced cache that has
// been dropped and recreated twice; this table records that ~341s of Whisper and a paid vision
// call have already been spent on a clip. Keeping it out of the cache is what makes that fact
// survive an identity change — and it makes the single-writer rule STRUCTURAL rather than a
// convention `UpsertClip`'s DO UPDATE list has to remember.

const clipPipelineSelect = `SELECT clip_hash, acquisition_id, stage, status, progress, disposition,
	reject_reason, reject_detail, attempts, force_run, next_run,
	preparation_attempt, preparation_started_at, preparation_start_reason, preparation_progress,
	stage_queued_at, stage_started_at, stages_json, enrolled_at, updated_at, files_deleted_at,
	files_moved_at
	FROM filler_clip_pipeline`

// scanClipPipeline reads one row, decoding the ladder.
//
// ⚠ A corrupt ladder is REPORTED, never silently emptied. An empty ladder renders as "this clip
// has done nothing", which is a specific and false claim about a clip that may have been through
// every stage — the same call `ListSplitProposals` makes about corrupt segments.
func scanClipPipeline(sc scannable) (pipelinestate.ClipPipeline, error) {
	var (
		p                      pipelinestate.ClipPipeline
		stage                  string
		status                 string
		dispo                  string
		reason                 string
		raw                    string
		acquisitionID          storedb.OptionalID
		nextRun                int64
		preparationStartedAt   int64
		preparationStartReason string
		stageQueuedAt          int64
		stageStartedAt         int64
		enrolledAt             int64
		updatedAt              int64
		filesDeletedAt         int64
		filesMovedAt           int64
	)
	if err := sc.Scan(&p.ClipHash, &acquisitionID, &stage, &status, &p.Progress, &dispo,
		&reason, &p.RejectDetail, &p.Attempts, &p.ForceRun, &nextRun,
		&p.PreparationAttempt, &preparationStartedAt, &preparationStartReason, &p.PreparationProgress,
		&stageQueuedAt, &stageStartedAt, &raw, &enrolledAt, &updatedAt, &filesDeletedAt,
		&filesMovedAt); err != nil {
		return pipelinestate.ClipPipeline{}, err
	}
	p.AcquisitionID = string(acquisitionID)
	p.Stage = pipelinestate.StageID(stage)
	p.Status = pipelinestate.StageStatus(status)
	p.Disposition = pipelinestate.Disposition(dispo)
	p.RejectReason = pipelinestate.RejectReason(reason)
	p.NextRun = fromEpoch(nextRun)
	p.PreparationStartedAt = fromEpoch(preparationStartedAt)
	p.PreparationStartReason = pipelinestate.PreparationStartReason(preparationStartReason)
	p.StageQueuedAt = fromEpoch(stageQueuedAt)
	p.StageStartedAt = fromEpoch(stageStartedAt)
	p.EnrolledAt = fromEpoch(enrolledAt)
	p.UpdatedAt = fromEpoch(updatedAt)
	p.FilesDeletedAt = fromEpoch(filesDeletedAt)
	p.FilesMovedAt = fromEpoch(filesMovedAt)
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &p.Stages); err != nil {
			return pipelinestate.ClipPipeline{}, fmt.Errorf("pipeline ladder for %s is corrupt: %w", p.ClipHash, err)
		}
	}
	return p, nil
}

// UpsertClipPipeline writes a clip's ordinary runner transition.
//
// ⚠ **This file is the ONLY writer of this table**, which is what keeps the state machine in one place. Unlike
// `UpsertClip` there is no omission list to maintain here: the row is authored by exactly one
// component (`filler.Pipeline`), so every column rides the update and none of them can be blanked
// by a caller that did not know about them. The exceptions are `files_deleted_at` and
// `files_moved_at`, which only the Retire methods, `MarkFilesMoved` and `ReadmitClip` set: a runner
// write carrying a row read before the files went must not clear them. The `idle_` columns
// (`MarkIdleClips`, idleclips.go), the `listed_` columns (`MarkListedClips`, turnover.go) and `fresh`
// (turnover.go) are upkeep's, and `compared` (turnover.go)
// is the identity job's: a new row starts out fresh and not compared, and a runner write to one that
// exists leaves them all alone. So it does `plays_before`, which `ReadmitClip`, a re-key and a merge set.
func (s *sqlStore) UpsertClipPipeline(ctx context.Context, p pipelinestate.ClipPipeline) error {
	if err := s.writeClipPipeline(ctx, s.db, p); err != nil {
		return fmt.Errorf("upsert clip pipeline %s: %w", p.ClipHash, err)
	}
	return nil
}

type pipelineExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s *sqlStore) writeClipPipeline(ctx context.Context, exec pipelineExecer, p pipelinestate.ClipPipeline) error {
	raw, err := json.Marshal(p.Stages)
	if err != nil {
		return fmt.Errorf("marshal pipeline ladder: %w", err)
	}
	if len(p.Stages) == 0 {
		raw = []byte("[]")
	}
	// acquisition_id is looked up rather than written as given: enrolment reads it from the file's
	// sidecar, which can name a run that is purged or that this database never had. Such a row
	// names no run, and the checks that read acquisition_id don't count it as Loomarr's download.
	_, err = exec.ExecContext(ctx, s.ph(
		`INSERT INTO filler_clip_pipeline (clip_hash, acquisition_id, stage, status, progress, disposition,
		   reject_reason, reject_detail, attempts, force_run, next_run,
		   preparation_attempt, preparation_started_at, preparation_start_reason, preparation_progress,
		   stage_queued_at, stage_started_at, stages_json, enrolled_at, updated_at, fresh)
		 VALUES (?, (SELECT id FROM filler_acquisition_runs WHERE id = ?), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(clip_hash) DO UPDATE SET
		   acquisition_id=excluded.acquisition_id,
		   stage=excluded.stage, status=excluded.status, progress=excluded.progress,
		   disposition=excluded.disposition, reject_reason=excluded.reject_reason,
		   reject_detail=excluded.reject_detail, attempts=excluded.attempts,
		   force_run=excluded.force_run,
		   preparation_attempt=excluded.preparation_attempt,
		   preparation_started_at=excluded.preparation_started_at,
		   preparation_start_reason=excluded.preparation_start_reason,
		   preparation_progress=excluded.preparation_progress,
		   stage_queued_at=excluded.stage_queued_at,
		   stage_started_at=excluded.stage_started_at,
		   next_run=excluded.next_run, stages_json=excluded.stages_json,
		   updated_at=excluded.updated_at`),
		p.ClipHash, storedb.OptionalID(p.AcquisitionID), string(p.Stage), string(p.Status), p.Progress, string(p.Disposition),
		string(p.RejectReason), p.RejectDetail, p.Attempts, p.ForceRun, epoch(p.NextRun),
		p.PreparationAttempt, epoch(p.PreparationStartedAt), string(p.PreparationStartReason), p.PreparationProgress,
		epoch(p.StageQueuedAt), epoch(p.StageStartedAt), string(raw), epoch(p.EnrolledAt), epoch(p.UpdatedAt), true)
	if err != nil {
		return err
	}
	return nil
}

// advancePipelineTx moves the clip's pipeline row from one disposition to the next, leaving its
// status and schedule alone, and reports whether it moved. Split confirmation completes the reel's
// row and starts its children's.
func (s *sqlStore) advancePipelineTx(ctx context.Context, tx storedb.Tx, hash string, from, to pipelinestate.Disposition, at time.Time) (bool, error) {
	return affectedOne(tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET disposition = ?, updated_at = ?
		WHERE clip_hash = ? AND disposition = ?`),
		string(to), epoch(at), hash, string(from)))
}

// affectedOne reports whether a statement changed exactly one row.
func affectedOne(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("inspect affected rows: %w", err)
	}
	return affected == 1, nil
}

// RetryClipPipeline commits the cross-table recovery boundary. A terminal execution failure has
// been tombstoned; it must become present and queued together, and it remains held until the
// terminal ready commit admits it. If invalidation failed, the caller never reaches this method.
func (s *sqlStore) RetryClipPipeline(ctx context.Context, failed, p pipelinestate.ClipPipeline, restore bool) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin clip pipeline retry: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if restore {
		restored, err := s.db.Clips(tx).RestoreForRetry(ctx, p.ClipHash, p.UpdatedAt)
		if err != nil {
			return fmt.Errorf("hold restored retry clip %s: %w", p.ClipHash, err)
		}
		if !restored {
			return fmt.Errorf("restore retry clip %s: clip is not in the catalog", p.ClipHash)
		}
	}
	raw, err := json.Marshal(p.Stages)
	if err != nil {
		return fmt.Errorf("marshal retry pipeline ladder: %w", err)
	}
	if len(p.Stages) == 0 {
		raw = []byte("[]")
	}
	res, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET
		stage = ?, status = ?, progress = ?, disposition = ?, reject_reason = ?, reject_detail = ?,
		attempts = ?, force_run = ?, next_run = ?, preparation_attempt = ?, preparation_started_at = ?,
		preparation_start_reason = ?, preparation_progress = ?, stage_queued_at = ?, stage_started_at = ?,
		stages_json = ?, updated_at = ?
		WHERE clip_hash = ? AND stage = ? AND status = ? AND disposition = ?
		  AND reject_reason = ? AND attempts = ? AND updated_at = ?`),
		string(p.Stage), string(p.Status), p.Progress, string(p.Disposition), string(p.RejectReason),
		p.RejectDetail, p.Attempts, p.ForceRun, epoch(p.NextRun), p.PreparationAttempt,
		epoch(p.PreparationStartedAt), string(p.PreparationStartReason), p.PreparationProgress,
		epoch(p.StageQueuedAt), epoch(p.StageStartedAt), string(raw), epoch(p.UpdatedAt),
		failed.ClipHash, string(failed.Stage), string(failed.Status), string(failed.Disposition),
		string(failed.RejectReason), failed.Attempts, epoch(failed.UpdatedAt))
	if err != nil {
		return fmt.Errorf("retry clip pipeline %s: %w", p.ClipHash, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("count retry clip pipeline %s: %w", p.ClipHash, err)
	} else if n != 1 {
		return fmt.Errorf("%w: clip %s changed before retry", filler.ErrPipelineNotRetryable, p.ClipHash)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit clip pipeline retry %s: %w", p.ClipHash, err)
	}
	return nil
}

// RetireRejectedClip commits to deleting the files of a clip Loomarr fetched and rejected no later
// than rejectedBy (#3855, decision 12 of #3838). In one transaction it re-checks the row is still
// that reject (a retry since the caller listed it wins), that no channel pins the clip, and that the
// clip is held; then it reaps the clip and stamps the row's files_deleted_at. The row keeps its
// reason. It reports whether it retired the clip; the caller deletes the files after it commits.
func (s *sqlStore) RetireRejectedClip(ctx context.Context, hash string, rejectedBy, at time.Time) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin retire rejected clip %s: %w", hash, err)
	}
	defer func() { _ = tx.Rollback() }()
	clipTx := s.db.Clips(tx)
	// The clip row is locked first, as a retry locks it (RetryClipPipeline), so the two cannot
	// deadlock on Postgres.
	if _, err := clipTx.LockPublication(ctx, hash); errors.Is(err, clipstore.ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("lock rejected clip %s: %w", hash, err)
	}
	query := storedb.LockRows(s.dialect, `SELECT clip_hash FROM filler_clip_pipeline
		WHERE clip_hash = ? AND disposition = ? AND acquisition_id <> '' AND files_deleted_at = 0
		  AND updated_at <= ?`)
	var found string
	err = tx.QueryRowContext(ctx, s.ph(query), hash, string(pipelinestate.DispositionRejected), epoch(rejectedBy)).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock rejected clip %s: %w", hash, err)
	}
	if pinned, err := clipTx.Pinned(ctx, hash); err != nil {
		return false, fmt.Errorf("retire rejected clip %s: %w", hash, err)
	} else if pinned {
		return false, nil
	}
	if reaped, err := clipTx.Reap(ctx, hash, rejectedBy, at); err != nil {
		return false, fmt.Errorf("reap rejected clip %s: %w", hash, err)
	} else if !reaped {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET files_deleted_at = ? WHERE clip_hash = ?`),
		epoch(at), hash); err != nil {
		return false, fmt.Errorf("mark rejected clip %s files deleted: %w", hash, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit retire rejected clip %s: %w", hash, err)
	}
	return true, nil
}

// RetireReadyClip commits to deleting the files of a clip Loomarr fetched that is on air: no channel
// could air it for a week (#5135), or a full budget evicts it for room (#3855). In one transaction it
// re-checks the row is still Ready, fetched and not yet let go, and that no channel pins it; then it
// removes and reaps the clip and stamps the row's files_deleted_at. The row, its fingerprint and its
// airings stay, and the consumed acquisition blocks a re-download until ListRestedAds offers the clip.
// It reports whether it retired the clip; the caller deletes the files after it commits.
func (s *sqlStore) RetireReadyClip(ctx context.Context, hash string, at time.Time) (bool, error) {
	return s.retireReadyClip(ctx, hash, "", at)
}

// retireReadyClip is RetireReadyClip and, when fresh is set, RetireWornClip. It locks the clip's row,
// then the pipeline rows by hash, then the channels (Pinned). A merge and a re-key take them in the same
// order, so none of them deadlocks with it.
func (s *sqlStore) retireReadyClip(ctx context.Context, hash, fresh string, at time.Time) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin retire ready clip %s: %w", hash, err)
	}
	defer func() { _ = tx.Rollback() }()
	clipTx := s.db.Clips(tx)
	if _, err := clipTx.LockPublication(ctx, hash); errors.Is(err, clipstore.ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("lock ready clip %s: %w", hash, err)
	}
	if err := s.db.Clips(tx).LockPipelineRows(ctx, hash, fresh); err != nil {
		return false, fmt.Errorf("retire ready clip %s: %w", hash, err)
	}
	query := `SELECT clip_hash FROM filler_clip_pipeline
		WHERE clip_hash = ? AND disposition = ? AND acquisition_id <> '' AND files_deleted_at = 0`
	var found string
	err = tx.QueryRowContext(ctx, s.ph(query), hash, string(pipelinestate.DispositionReady)).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock ready clip %s: %w", hash, err)
	}
	if fresh != "" {
		if settled, err := affectedOne(tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET fresh = ?
			WHERE clip_hash = ? AND fresh = ? AND disposition = ? AND files_deleted_at = 0
			  AND EXISTS (SELECT 1 FROM clips c WHERE c.hash = filler_clip_pipeline.clip_hash AND c.removed_at = 0)`),
			false, fresh, true, string(pipelinestate.DispositionReady))); err != nil {
			return false, fmt.Errorf("settle clip %s in the place of %s: %w", fresh, hash, err)
		} else if !settled {
			return false, nil
		}
	}
	if pinned, err := clipTx.Pinned(ctx, hash); err != nil {
		return false, fmt.Errorf("retire ready clip %s: %w", hash, err)
	} else if pinned {
		return false, nil
	}
	if retired, err := clipTx.RetireReady(ctx, hash, at); err != nil {
		return false, fmt.Errorf("retire ready clip %s: %w", hash, err)
	} else if !retired {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET files_deleted_at = ? WHERE clip_hash = ?`),
		epoch(at), hash); err != nil {
		return false, fmt.Errorf("mark ready clip %s files deleted: %w", hash, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit retire ready clip %s: %w", hash, err)
	}
	return true, nil
}

// settledReelWhere is a split reel Loomarr fetched whose file may be let go (#4421): off the belt,
// not let go yet, no split proposal left, and every piece cut from it that is still present is in a
// final state. A piece still running or waiting on a person keeps its reel, as does one with no
// pipeline row. Over `clips c` joined to its row `p`; binds is_composite as one argument.
const settledReelWhere = `p.disposition = 'complete' AND p.acquisition_id <> '' AND p.files_deleted_at = 0
	AND c.is_composite = ? AND c.removed_at = 0 AND c.reaped_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM filler_split_proposals s WHERE s.clip_hash = c.hash)
	AND NOT EXISTS (SELECT 1 FROM clips k LEFT JOIN filler_clip_pipeline kp ON kp.clip_hash = k.hash
		WHERE k.parent_hash = c.hash AND k.removed_at = 0
		  AND (kp.clip_hash IS NULL OR kp.disposition NOT IN ('ready', 'rejected', 'dismissed', 'complete')))`

// ListSettledReels lists the split reels Loomarr fetched whose file may be let go (#4421), by hash.
func (s *sqlStore) ListSettledReels(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT c.hash FROM clips c
		JOIN filler_clip_pipeline p ON p.clip_hash = c.hash
		WHERE `+settledReelWhere+` ORDER BY c.hash`), true)
	if err != nil {
		return nil, fmt.Errorf("list settled reels: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, fmt.Errorf("scan settled reel: %w", err)
		}
		out = append(out, hash)
	}
	return out, rows.Err()
}

// RetireSettledReel commits to letting go of a split reel's file (#4421). In one transaction it
// re-checks the reel is still settled, then reaps it and stamps its row's files_deleted_at. The row
// stays present for provenance and every piece's parent_hash, and the sync's prune spares a reaped
// row. It reports whether it retired the reel; the caller moves the files after it commits.
func (s *sqlStore) RetireSettledReel(ctx context.Context, hash string, at time.Time) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin retire settled reel %s: %w", hash, err)
	}
	defer func() { _ = tx.Rollback() }()
	clipTx := s.db.Clips(tx)
	if _, err := clipTx.LockPublication(ctx, hash); errors.Is(err, clipstore.ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("lock settled reel %s: %w", hash, err)
	}
	if retired, err := s.retireReelTx(ctx, tx, clipTx, hash, at); err != nil || !retired {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit retire settled reel %s: %w", hash, err)
	}
	return true, nil
}

// RetireUncutReel commits to letting go of the file of a reel whose split was given up on at
// gaveUpAt, so a full budget can evict it (#5126). In one transaction it drops the reel's split
// proposal, then retires it as a settled reel, so a refusal keeps the proposal a retry resumes from.
// It refuses a reel whose row has changed since the caller read it, one a person has removed or
// released, one whose proposal is newer than the giving up or is being worked, and any reel
// RetireSettledReel would refuse. It also refuses one a person has asked to split again since: that
// detection resumes an unfinished proposal under its old created_at and takes no claim, and only the
// recorded operation shows it. It returns the dropped proposal's id, empty when it refused.
func (s *sqlStore) RetireUncutReel(ctx context.Context, hash string, gaveUpAt, at time.Time) (string, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin retire uncut reel %s: %w", hash, err)
	}
	defer func() { _ = tx.Rollback() }()
	clipTx := s.db.Clips(tx)
	if pub, err := clipTx.LockPublication(ctx, hash); errors.Is(err, clipstore.ErrNotFound) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("lock uncut reel %s: %w", hash, err)
	} else if !pub.Held {
		return "", nil
	}
	var proposal string
	err = tx.QueryRowContext(ctx, s.ph(`DELETE FROM filler_split_proposals
		WHERE clip_hash = ? AND created_at <= ? AND (claim_token = '' OR claim_expires_at <= ?)
		  AND EXISTS (SELECT 1 FROM filler_clip_pipeline p
			WHERE p.clip_hash = filler_split_proposals.clip_hash AND p.updated_at = ?)
		  AND NOT EXISTS (SELECT 1 FROM interactive_operations o
			WHERE o.kind = ? AND o.subject = filler_split_proposals.clip_hash AND o.started_at >= ?)
		RETURNING id`), hash, epoch(gaveUpAt), epoch(at), epoch(gaveUpAt),
		string(operationstore.InteractiveOperationFillerSplit), epoch(gaveUpAt)).Scan(&proposal)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("drop uncut reel %s split proposal: %w", hash, err)
	}
	if retired, err := s.retireReelTx(ctx, tx, clipTx, hash, at); err != nil || !retired {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit retire uncut reel %s: %w", hash, err)
	}
	return proposal, nil
}

// retireReelTx reaps a settled reel whose clip row the caller has locked and stamps its row's
// files_deleted_at. It reports false, having written nothing, when the reel is not settled.
func (s *sqlStore) retireReelTx(ctx context.Context, tx storedb.Tx, clipTx clipstore.ClipTx, hash string, at time.Time) (bool, error) {
	query := storedb.LockRows(s.dialect, `SELECT p.clip_hash FROM filler_clip_pipeline p
		JOIN clips c ON c.hash = p.clip_hash
		WHERE p.clip_hash = ? AND `+settledReelWhere)
	var found string
	err := tx.QueryRowContext(ctx, s.ph(query), hash, true).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock reel %s: %w", hash, err)
	}
	if reaped, err := clipTx.ReapComposite(ctx, hash, at); err != nil {
		return false, fmt.Errorf("reap reel %s: %w", hash, err)
	} else if !reaped {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET files_deleted_at = ? WHERE clip_hash = ?`),
		epoch(at), hash); err != nil {
		return false, fmt.Errorf("mark reel %s files deleted: %w", hash, err)
	}
	return true, nil
}

// filedMediaPath matches where intake files a clip (cliplibrary.ClipRelPath) and where its original is
// kept: both name the file by a hash of its bytes, under two levels of its first characters.
var filedMediaPath = "%__/__/" + strings.Repeat("_", 64) + ".%"

// MarkFilesMoved records that the files of a clip let go have all gone to quarantine (#5129). The
// first mark stands, and a clip that was not let go is left alone. The downloads that delivered those
// files are marked in the same transaction, so they never claim a file somebody adds later, whatever
// becomes of the clip's own row. One whose file is still outside the clip folder is not: it has yet
// to deliver it, or is held there for repair. One that was filed and not yet consumed has delivered.
func (s *sqlStore) MarkFilesMoved(ctx context.Context, hash string, at time.Time) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin mark clip %s files moved: %w", hash, err)
	}
	defer func() { _ = tx.Rollback() }()
	if marked, err := affectedOne(tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET files_moved_at = ?
		WHERE clip_hash = ? AND files_deleted_at > 0 AND files_moved_at = 0`), epoch(at), hash)); err != nil {
		return fmt.Errorf("mark clip %s files moved: %w", hash, err)
	} else if !marked {
		return nil
	}
	if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_acquisition_artifacts SET files_gone_at = ?,
		state = CASE WHEN state = ? THEN ? ELSE state END
		WHERE clip_hash = ? AND files_gone_at = 0 AND (state = ? OR media_path LIKE ?)`),
		epoch(at), string(acquisition.ArtifactPublished), string(acquisition.ArtifactConsumed),
		hash, string(acquisition.ArtifactConsumed), filedMediaPath); err != nil {
		return fmt.Errorf("mark the downloads of clip %s: %w", hash, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit mark clip %s files moved: %w", hash, err)
	}
	return nil
}

// ListLetGoClips is where every clip Loomarr has let go stands, by hash.
func (s *sqlStore) ListLetGoClips(ctx context.Context) (map[string]pipelinestate.LetGo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT clip_hash, files_moved_at
		FROM filler_clip_pipeline WHERE files_deleted_at > 0`)
	if err != nil {
		return nil, fmt.Errorf("list clips let go: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]pipelinestate.LetGo{}
	for rows.Next() {
		var hash string
		var movedAt int64
		if err := rows.Scan(&hash, &movedAt); err != nil {
			return nil, fmt.Errorf("scan clip let go: %w", err)
		}
		out[hash] = pipelinestate.LetGoGone
		if movedAt == 0 {
			out[hash] = pipelinestate.LetGoMoving
		}
	}
	return out, rows.Err()
}

// ReadmitClip takes back a clip Loomarr let go whose file is in the clip folder again (#5129). In
// one transaction the clip is present and held once more and its row starts the ladder over, except
// a split reel's, which stays off the belt with the outcome it had: its pieces are already in the
// catalog, and only a person splits it again. acquisitionID is the download that brought the file
// back. With none somebody added it, so the clip is theirs: its row names no acquisition, which is
// what keeps upkeep from ever letting it go. Like any arrival it is fresh, enrolled at the time it came,
// to be compared with the ads the library holds by then, and worn only by what it airs from now on. It
// reports false, having written nothing,
// for a clip that is not let go or whose own files are still to be moved.
func (s *sqlStore) ReadmitClip(ctx context.Context, hash, acquisitionID string, at time.Time) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin readmit clip %s: %w", hash, err)
	}
	defer func() { _ = tx.Rollback() }()
	clipTx := s.db.Clips(tx)
	// The clip row is locked first, as every retire locks it.
	pub, err := clipTx.LockPublication(ctx, hash)
	if errors.Is(err, clipstore.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock clip %s to readmit: %w", hash, err)
	}
	if cleared, err := affectedOne(tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET
		files_deleted_at = 0, files_moved_at = 0, idle_since = 0, idle_seen = 0, idle_reason = '', updated_at = ?, enrolled_at = ?, fresh = ?, compared = ?,
		plays_before = (SELECT play_count FROM clips WHERE hash = clip_hash), listed_seconds = 0, listed_seen = 0,
		acquisition_id = (SELECT id FROM filler_acquisition_runs WHERE id = ?)
		WHERE clip_hash = ? AND files_deleted_at > 0 AND files_moved_at > 0`),
		epoch(at), epoch(at), true, false, storedb.OptionalID(acquisitionID), hash)); err != nil {
		return false, fmt.Errorf("readmit clip %s pipeline row: %w", hash, err)
	} else if !cleared {
		return false, nil
	}
	if !pub.Composite {
		if err := s.writeClipPipeline(ctx, tx, pipelinestate.Enrolled(hash, acquisitionID, at)); err != nil {
			return false, fmt.Errorf("enrol readmitted clip %s: %w", hash, err)
		}
	}
	if readmitted, err := clipTx.Readmit(ctx, hash, at); err != nil {
		return false, fmt.Errorf("readmit clip %s: %w", hash, err)
	} else if !readmitted {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit readmit clip %s: %w", hash, err)
	}
	return true, nil
}

// GetClipPipeline reads one row. Absence is not an error — an un-enrolled clip is ordinary.
func (s *sqlStore) GetClipPipeline(ctx context.Context, hash string) (pipelinestate.ClipPipeline, bool, error) {
	p, err := scanClipPipeline(s.db.QueryRowContext(ctx, s.ph(clipPipelineSelect+` WHERE clip_hash = ?`), hash))
	if errors.Is(err, sql.ErrNoRows) {
		return pipelinestate.ClipPipeline{}, false, nil
	}
	if err != nil {
		return pipelinestate.ClipPipeline{}, false, fmt.Errorf("get clip pipeline %s: %w", hash, err)
	}
	return p, true, nil
}

// MarkPipelineComplete takes a composite OFF the belt (§10 V54) — the split sweep's step 1.
//
// ⚠ **This is what stops the sweep becoming a churn loop.** A swept composite is still marked
// `is_composite` and still enrolled, so leaving its row `running` means the split rung re-detects
// it on the very next pass — propose → partly confirm → leftovers → sweep → re-propose, burning a
// boundary scan every cycle and never converging. `ListPipelineWork` claims only `running`, so
// `complete` says the reel finished processing without claiming it is Ready or playable.
//
// A missing row is not an error: a clip catalogued before the pipeline existed has none, and there
// is nothing to take off a belt it was never on.
func (s *sqlStore) MarkPipelineComplete(ctx context.Context, hash string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, s.ph(
		`UPDATE filler_clip_pipeline SET disposition = ?, updated_at = ? WHERE clip_hash = ?`),
		string(pipelinestate.DispositionComplete), epoch(at), hash)
	if err != nil {
		return fmt.Errorf("mark pipeline complete %s: %w", hash, err)
	}
	return nil
}

// ListPipelineWork returns the non-terminal rows that are due, oldest first.
//
// ⚠ Ordered by `next_run` then `clip_hash`. The tie-break is not cosmetic: without a total order
// the engine may return the same row on consecutive passes while another never surfaces, so one
// clip would be worked repeatedly and another would starve. `ListFillerSources` records the same
// hazard for a list an operator merely reads; here it decides what work happens.
func (s *sqlStore) ListPipelineWork(ctx context.Context, now time.Time, limit int) ([]pipelinestate.ClipPipeline, error) {
	q := clipPipelineSelect + ` WHERE disposition = ? AND next_run <= ? ORDER BY next_run, clip_hash`
	args := []any{string(pipelinestate.DispositionRunning), epoch(now)}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, s.ph(q), args...)
	if err != nil {
		return nil, fmt.Errorf("list pipeline work: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return collectClipPipelines(rows)
}

// PipelineOverview groups storage facts, then lets the domain classify each group. SQL knows how
// to aggregate; it does not gain a second copy of the lifecycle state machine. Grouping on whether
// next_run is in the future keeps the result bounded regardless of catalog size.
func (s *sqlStore) PipelineOverview(ctx context.Context, at time.Time) (pipelinestate.PipelineOverview, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT disposition, status, stage, reject_reason,
		CASE WHEN next_run > ? THEN 1 ELSE 0 END AS scheduled,
		CASE WHEN files_deleted_at > 0 THEN 1 ELSE 0 END AS deleted, COUNT(*)
		FROM filler_clip_pipeline
		GROUP BY 1, 2, 3, 4, 5, 6`), epoch(at))
	if err != nil {
		return pipelinestate.PipelineOverview{}, fmt.Errorf("pipeline overview: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out pipelinestate.PipelineOverview
	for rows.Next() {
		var disposition, status, stage, rejectReason string
		var scheduled, deleted, count int
		if err := rows.Scan(&disposition, &status, &stage, &rejectReason, &scheduled, &deleted, &count); err != nil {
			return pipelinestate.PipelineOverview{}, fmt.Errorf("scan pipeline overview: %w", err)
		}
		row := pipelinestate.ClipPipeline{
			Disposition:  pipelinestate.Disposition(disposition),
			Status:       pipelinestate.StageStatus(status),
			Stage:        pipelinestate.StageID(stage),
			RejectReason: pipelinestate.RejectReason(rejectReason),
		}
		if scheduled != 0 {
			row.NextRun = at.Add(time.Second)
		}
		if deleted != 0 {
			row.FilesDeletedAt = at
		}
		out.AddLifecycle(row.Lifecycle(at), count)
	}
	if err := rows.Err(); err != nil {
		return pipelinestate.PipelineOverview{}, fmt.Errorf("pipeline overview rows: %w", err)
	}
	return out, nil
}

// ListClipPipelines reads pipeline rows for the Incoming read model.
func (s *sqlStore) ListClipPipelines(ctx context.Context, f pipelinestate.PipelineFilter) ([]pipelinestate.ClipPipeline, error) {
	where, args, err := clipPipelineWhere(f, true)
	if err != nil {
		return nil, err
	}
	q := clipPipelineSelect + where
	// Newest first: the rejected list is an audit feed, and what was just refused is what an
	// operator is looking for. The hash tie-break keeps paging stable on Postgres.
	q += ` ORDER BY updated_at DESC, clip_hash`
	if f.Limit > 0 {
		q += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, s.ph(q), args...)
	if err != nil {
		return nil, fmt.Errorf("list clip pipelines: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return collectClipPipelines(rows)
}

// CountClipPipelines answers the same filtered question without materialising an audit feed.
// Incoming uses it to report an honest total while keeping the returned rows to one page.
func (s *sqlStore) CountClipPipelines(ctx context.Context, f pipelinestate.PipelineFilter) (int, error) {
	where, args, err := clipPipelineWhere(f, false)
	if err != nil {
		return 0, err
	}
	q := `SELECT COUNT(*) FROM filler_clip_pipeline` + where
	var n int
	if err := s.db.QueryRowContext(ctx, s.ph(q), args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count clip pipelines: %w", err)
	}
	return n, nil
}

// ListPreparationWork keeps the pipeline read and its coarse duration join bounded without an
// N+1 catalog lookup. Order remains ListClipPipelines' stable newest-first order.
func (s *sqlStore) ListPreparationWork(ctx context.Context, f pipelinestate.PipelineFilter) ([]filler.PreparationWork, error) {
	pipelines, err := s.ListClipPipelines(ctx, f)
	if err != nil || len(pipelines) == 0 {
		return nil, err
	}
	placeholders := make([]string, len(pipelines))
	args := make([]any, len(pipelines))
	for i, pipeline := range pipelines {
		placeholders[i], args[i] = "?", pipeline.ClipHash
	}
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT hash, duration_ms FROM clips WHERE hash IN (`+strings.Join(placeholders, `, `)+`)`), args...)
	if err != nil {
		return nil, fmt.Errorf("list preparation durations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	durations := make(map[string]int64, len(pipelines))
	for rows.Next() {
		var hash string
		var duration int64
		if err := rows.Scan(&hash, &duration); err != nil {
			return nil, fmt.Errorf("scan preparation duration: %w", err)
		}
		durations[hash] = duration
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]filler.PreparationWork, 0, len(pipelines))
	for _, pipeline := range pipelines {
		duration, ok := durations[pipeline.ClipHash]
		if ok {
			out = append(out, filler.PreparationWork{Pipeline: pipeline, DurationMs: duration})
		}
	}
	return out, nil
}

func clipPipelineWhere(f pipelinestate.PipelineFilter, includeCursor bool) (string, []any, error) {
	var where []string
	var args []any
	if len(f.Dispositions) > 0 {
		placeholders := make([]string, 0, len(f.Dispositions))
		for _, disposition := range f.Dispositions {
			placeholders = append(placeholders, `?`)
			args = append(args, string(disposition))
		}
		where = append(where, `disposition IN (`+strings.Join(placeholders, `, `)+`)`)
	}
	if !f.UpdatedAtOrAfter.IsZero() {
		where = append(where, `updated_at >= ?`)
		args = append(args, epoch(f.UpdatedAtOrAfter))
	}
	if includeCursor && (!f.BeforeUpdatedAt.IsZero() || f.BeforeClipHash != "") {
		if f.BeforeUpdatedAt.IsZero() || f.BeforeClipHash == "" {
			return "", nil, fmt.Errorf("pipeline cursor requires updated time and clip hash")
		}
		at := epoch(f.BeforeUpdatedAt)
		where = append(where, `(updated_at < ? OR (updated_at = ? AND clip_hash > ?))`)
		args = append(args, at, at, f.BeforeClipHash)
	}
	if len(where) > 0 {
		return ` WHERE ` + strings.Join(where, ` AND `), args, nil
	}
	return "", args, nil
}

// ListClipsWithoutPipeline returns catalogued clips with no pipeline row yet, in hash order.
//
// It picks the batch's hashes here, where the pipeline table is, and reads the clips themselves
// through the core's ListClips, which owns how a clip row is read. `NOT EXISTS` rather than a join
// keeps the pick to one column. The batch is bounded by limit, so the Hashes read stays far below
// Postgres's 65535-parameter cap.
//
// ⚠ Removed clips are excluded. A tombstoned clip is not work: enrolling it would run the whole
// ladder against something deliberately taken out of rotation. Held clips and composites are
// work, so the read includes them.
func (s *sqlStore) ListClipsWithoutPipeline(ctx context.Context, limit int) ([]clipstore.Clip, error) {
	q := `SELECT hash FROM clips WHERE removed_at = 0 AND NOT EXISTS (
			SELECT 1 FROM filler_clip_pipeline p WHERE p.clip_hash = clips.hash)
		ORDER BY hash`
	var args []any
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, s.ph(q), args...)
	if err != nil {
		return nil, fmt.Errorf("list clips without pipeline: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var hashes []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, fmt.Errorf("scan clip without pipeline: %w", err)
		}
		hashes = append(hashes, hash)
	}
	if err := rows.Err(); err != nil || len(hashes) == 0 {
		return nil, err
	}
	clips, err := s.core.ListClips(ctx, clipstore.ClipFilter{Hashes: hashes, IncludeHeld: true, IncludeComposites: true})
	if err != nil {
		return nil, fmt.Errorf("list clips without pipeline: %w", err)
	}
	sort.Slice(clips, func(i, j int) bool { return clips[i].Hash < clips[j].Hash })
	out := make([]clipstore.Clip, 0, len(clips))
	for _, c := range clips {
		out = append(out, clipstore.Clip{Clip: c.Clip, UpdatedAt: c.UpdatedAt})
	}
	return out, nil
}

// pruneOrphanPipelines deletes pipeline rows whose clip is gone.
//
// ⚠ `filler_clip_pipeline` is a sibling of `clips` with no foreign key — deliberately, so it
// survives a `clips` rebuild — and the price of that independence is that nothing else will ever
// clean it up. An orphan row is not inert either: `ListPipelineWork` would keep returning it,
// `advance` would fail to find the clip, and it would be re-tombstoned as "no longer in the
// catalog" on every pass, forever.
//
// ⚠ Called from `DeleteClipsNotIn`, which is the sync's prune — the one place clips disappear in
// bulk. It is written as "no matching clip" rather than "not in the keep set" so it stays correct
// whichever branch of the prune ran, and so a clip deleted by any other route is covered too.
//
// Errors are swallowed by the caller on purpose: the clips ARE pruned by the time this runs, and
// failing the sync over some leftover bookkeeping would turn a tidy-up into an outage. A surviving
// orphan is picked up by the next prune.
func (s *sqlStore) pruneOrphanPipelines(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM filler_clip_pipeline WHERE NOT EXISTS (
			SELECT 1 FROM clips c WHERE c.hash = filler_clip_pipeline.clip_hash)`)
	if err != nil {
		return fmt.Errorf("prune orphan pipeline rows: %w", err)
	}
	return nil
}

func collectClipPipelines(rows *sql.Rows) ([]pipelinestate.ClipPipeline, error) {
	var out []pipelinestate.ClipPipeline
	for rows.Next() {
		p, err := scanClipPipeline(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
