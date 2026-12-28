package records

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
)

// GetFillerReadyEvent returns the effective publication event for one clip.
func (s *sqlStore) GetFillerReadyEvent(ctx context.Context, clipHash string) (filler.ReadyEvent, bool, error) {
	var event filler.ReadyEvent
	var enrollmentKind, placement string
	var acquisitionID storedb.OptionalID
	var createdAt int64
	err := s.db.QueryRowContext(ctx, s.ph(`SELECT id, clip_hash, acquisition_id, enrollment_kind,
		enrollment_ref, placement, created_at FROM filler_ready_events WHERE clip_hash = ?`), clipHash).
		Scan(&event.ID, &event.ClipHash, &acquisitionID, &enrollmentKind,
			&event.Enrollment.Reference, &placement, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return filler.ReadyEvent{}, false, nil
	}
	if err != nil {
		return filler.ReadyEvent{}, false, fmt.Errorf("get filler ready event %s: %w", clipHash, err)
	}
	event.AcquisitionID = string(acquisitionID)
	event.Enrollment.Kind = filler.EnrollmentKind(enrollmentKind)
	event.Placement = clips.Placement(placement)
	event.CreatedAt = time.Unix(createdAt, 0).UTC()
	return event, true, nil
}

// CommitFillerReady is the sole non-composite catalog-publication transaction. The event,
// placement, hold release, and conveyor settlement either all become visible or none do.
func (s *sqlStore) CommitFillerReady(ctx context.Context, commit filler.ReadyCommit) error {
	e := commit.Event
	p := commit.Pipeline
	if err := commit.Validate(); err != nil {
		return err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin filler ready: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// The event is found by its clip, not its id: a re-key moves it to the new hash and leaves the id
	// naming the old one.
	var existingKind, existingRef, existingPlacement string
	var existingAcquisition storedb.OptionalID
	err = tx.QueryRowContext(ctx, s.ph(`SELECT acquisition_id, enrollment_kind,
		enrollment_ref, placement FROM filler_ready_events WHERE clip_hash = ?`), e.ClipHash).
		Scan(&existingAcquisition, &existingKind, &existingRef, &existingPlacement)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read filler ready event: %w", err)
	}
	sameEvent := err == nil && string(existingAcquisition) == e.AcquisitionID &&
		existingKind == string(e.Enrollment.Kind) && existingRef == e.Enrollment.Reference &&
		existingPlacement == string(e.Placement)

	clips := s.db.Clips(tx)
	clip, err := clips.LockPublication(ctx, e.ClipHash)
	if errors.Is(err, store.ErrNotFound) {
		return err
	} else if err != nil {
		return fmt.Errorf("lock ready clip %s: %w", e.ClipHash, err)
	}

	pipelineQuery := storedb.LockRows(s.dialect, clipPipelineSelect+` WHERE clip_hash = ?`)
	current, err := scanClipPipeline(tx.QueryRowContext(ctx, s.ph(pipelineQuery), e.ClipHash))
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	} else if err != nil {
		return fmt.Errorf("lock ready pipeline %s: %w", e.ClipHash, err)
	}
	// A retry after the original transaction committed is already done only when BOTH persisted
	// sides still describe that published result. The event alone is insufficient: a deliberate
	// restart keeps it while putting the clip on hold and the conveyor back in motion.
	if sameEvent && !clip.Held && !clip.Removed && !clip.Composite && clip.Placement == string(e.Placement) &&
		current.Disposition == pipelinestate.DispositionReady && current.Stage == pipelinestate.StageFinish &&
		current.Status == pipelinestate.StatusDone {
		return nil
	}
	if !clip.Held || clip.Removed || clip.Composite {
		return fmt.Errorf("%w: clip is not a held active non-composite", filler.ErrReadyStale)
	}
	if e.Enrollment.Kind == filler.EnrollmentSource && clip.Source != e.Enrollment.Reference {
		return fmt.Errorf("%w: source enrollment changed", filler.ErrReadyStale)
	}
	if err := commit.ValidateAgainst(current); err != nil {
		return err
	}

	raw, err := json.Marshal(p.Stages)
	if err != nil {
		return fmt.Errorf("marshal ready pipeline ladder: %w", err)
	}
	if len(p.Stages) == 0 {
		raw = []byte("[]")
	}

	published, err := clips.PublishReady(ctx, e.ClipHash, string(e.Placement), e.CreatedAt)
	if err != nil {
		return fmt.Errorf("publish ready clip %s: %w", e.ClipHash, err)
	}
	if !published {
		return fmt.Errorf("%w: clip changed before publication", filler.ErrReadyStale)
	}

	pipelineResult, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET
		stage = ?, status = ?, progress = ?, disposition = ?, reject_reason = ?, reject_detail = ?,
		attempts = ?, force_run = ?, next_run = ?, preparation_attempt = ?, preparation_started_at = ?,
		preparation_start_reason = ?, preparation_progress = ?, stage_queued_at = ?, stage_started_at = ?,
		stages_json = ?, updated_at = ?
		WHERE clip_hash = ? AND acquisition_id IS NOT DISTINCT FROM ? AND stage = ? AND status = ? AND disposition = ?`),
		string(p.Stage), string(p.Status), p.Progress, string(p.Disposition), string(p.RejectReason),
		p.RejectDetail, p.Attempts, p.ForceRun, epoch(p.NextRun), p.PreparationAttempt,
		epoch(p.PreparationStartedAt), string(p.PreparationStartReason), p.PreparationProgress,
		epoch(p.StageQueuedAt), epoch(p.StageStartedAt), string(raw), epoch(p.UpdatedAt),
		p.ClipHash, storedb.OptionalID(current.AcquisitionID), string(current.Stage), string(current.Status), string(current.Disposition))
	if err != nil {
		return fmt.Errorf("settle ready pipeline %s: %w", e.ClipHash, err)
	}
	if n, countErr := pipelineResult.RowsAffected(); countErr != nil || n != 1 {
		if countErr != nil {
			return fmt.Errorf("count ready pipeline %s: %w", e.ClipHash, countErr)
		}
		return fmt.Errorf("%w: conveyor changed before publication", filler.ErrReadyStale)
	}

	// A clip published again on the same authority keeps its first event. Published on another, in
	// another place in the break, or put back by hand after a download brought it, it is a new
	// publication, and there is one event per clip (#5136). A clip re-keyed away from this hash still
	// holds its event under the hash's id, so that event takes the id of the hash its clip has. If a
	// third clip holds that id in turn, the event goes: a record nothing reads must not keep this clip
	// off the air.
	if !sameEvent {
		if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_ready_events SET id = 'ready:' || clip_hash
			WHERE id = ? AND clip_hash <> ? AND NOT EXISTS (SELECT 1 FROM filler_ready_events other
				WHERE other.id = 'ready:' || filler_ready_events.clip_hash)`), e.ID, e.ClipHash); err != nil {
			return fmt.Errorf("free filler ready event id %s: %w", e.ID, err)
		}
		if _, err := tx.ExecContext(ctx, s.ph(`DELETE FROM filler_ready_events WHERE clip_hash = ? OR id = ?`),
			e.ClipHash, e.ID); err != nil {
			return fmt.Errorf("replace filler ready event %s: %w", e.ID, err)
		}
		if _, err := tx.ExecContext(ctx, s.ph(`INSERT INTO filler_ready_events
			(id, clip_hash, acquisition_id, enrollment_kind, enrollment_ref, placement, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`), e.ID, e.ClipHash, storedb.OptionalID(e.AcquisitionID),
			string(e.Enrollment.Kind), e.Enrollment.Reference, string(e.Placement), epoch(e.CreatedAt)); err != nil {
			return fmt.Errorf("record filler ready event %s: %w", e.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit filler ready %s: %w", e.ClipHash, err)
	}
	return nil
}
