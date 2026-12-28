package records

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
)

const acquisitionRunSelect = `SELECT id, trigger, source_id, pull_id, status,
	requested, fetched, skipped, failed, empty_count, error, started_at, completed_at, updated_at, planned_json
	FROM filler_acquisition_runs`

// acquisitionRunInsert writes source_id through a lookup, so a source deleted while its download
// runs stores NULL, as the foreign key's SET NULL already did to the row. The ownership guard in
// UpsertAcquisitionRun then still matches, and the run can finish rather than being stranded.
const acquisitionRunInsert = `INSERT INTO filler_acquisition_runs
		(id, trigger, source_id, pull_id, status, requested, fetched, skipped, failed,
		 empty_count, error, started_at, completed_at, updated_at, planned_json)
		VALUES (?, ?, (SELECT id FROM filler_sources WHERE id = ?), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

func acquisitionRunArgs(run acquisition.AcquisitionRun) []any {
	planned := "{}"
	if len(run.Planned) > 0 {
		raw, _ := json.Marshal(run.Planned) // strings to ints always encode
		planned = string(raw)
	}
	return []any{run.ID, string(run.Trigger), storedb.OptionalID(run.SourceID), storedb.OptionalID(run.PullID), string(run.Status), run.Requested, run.Fetched, run.Skipped, run.Failed, run.Empty, run.Error, epoch(run.StartedAt), epoch(run.CompletedAt), epoch(run.UpdatedAt), planned}
}

// UpsertAcquisitionRun persists one execution snapshot. The app adapter is the single writer and
// rewrites the whole snapshot as the job moves queued -> running -> success/error, except what the
// run was queued with (Planned), which is written once.
func (s *sqlStore) UpsertAcquisitionRun(ctx context.Context, run acquisition.AcquisitionRun) error {
	// Only the approval transaction may create a pull-bound run. Updates may also
	// settle historical runs, whose audit predates the unique decision binding.
	if run.PullID != "" {
		var existing int
		if err := s.db.QueryRowContext(ctx, s.ph(`SELECT COUNT(*) FROM filler_acquisition_runs WHERE id = ? AND pull_id = ?`), run.ID, run.PullID).Scan(&existing); err != nil {
			return fmt.Errorf("read pull acquisition ownership: %w", err)
		}
		if existing != 1 {
			return fmt.Errorf("pull-bound acquisition requires an atomic approval commit")
		}
	}
	result, err := s.db.ExecContext(ctx, s.ph(acquisitionRunInsert+`
		ON CONFLICT(id) DO UPDATE SET
		 status=excluded.status, requested=excluded.requested, fetched=excluded.fetched,
		 skipped=excluded.skipped, failed=excluded.failed, empty_count=excluded.empty_count,
		 error=excluded.error, started_at=excluded.started_at,
		 completed_at=excluded.completed_at, updated_at=excluded.updated_at
  WHERE filler_acquisition_runs.trigger = excluded.trigger
   AND filler_acquisition_runs.source_id IS NOT DISTINCT FROM excluded.source_id
   AND filler_acquisition_runs.pull_id IS NOT DISTINCT FROM excluded.pull_id`),
		acquisitionRunArgs(run)...)
	if err != nil {
		return fmt.Errorf("upsert filler acquisition %s: %w", run.ID, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count acquisition update: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("acquisition ownership cannot change")
	}
	return nil
}

// RecoverInterruptedAcquisitionRuns closes jobs whose in-memory worker disappeared with the
// previous process. Without this, a restart turns queued/running into a permanent false promise.
func (s *sqlStore) RecoverInterruptedAcquisitionRuns(ctx context.Context, at time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx, s.ph(`UPDATE filler_acquisition_runs
		SET status = ?, error = ?, completed_at = ?, updated_at = ?
		WHERE status IN (?, ?)`),
		string(acquisition.RunError), "application restarted before the acquisition completed",
		epoch(at), epoch(at), string(acquisition.RunQueued), string(acquisition.RunRunning))
	if err != nil {
		return 0, fmt.Errorf("recover interrupted filler acquisitions: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count interrupted filler acquisitions: %w", err)
	}
	return int(n), nil
}

func scanAcquisitionRun(sc scannable) (acquisition.AcquisitionRun, error) {
	var run acquisition.AcquisitionRun
	var trigger, status string
	var sourceID, pullID storedb.OptionalID
	var startedAt, completedAt, updatedAt int64
	var planned string
	if err := sc.Scan(&run.ID, &trigger, &sourceID, &pullID, &status,
		&run.Requested, &run.Fetched, &run.Skipped, &run.Failed, &run.Empty, &run.Error,
		&startedAt, &completedAt, &updatedAt, &planned); err != nil {
		return acquisition.AcquisitionRun{}, err
	}
	if err := json.Unmarshal([]byte(planned), &run.Planned); err != nil {
		return acquisition.AcquisitionRun{}, fmt.Errorf("decode what run %s was queued with: %w", run.ID, err)
	}
	run.SourceID, run.PullID = string(sourceID), string(pullID)
	run.Trigger = acquisition.Trigger(trigger)
	run.Status = acquisition.RunStatus(status)
	run.StartedAt = fromEpoch(startedAt)
	run.CompletedAt = fromEpoch(completedAt)
	run.UpdatedAt = fromEpoch(updatedAt)
	return run, nil
}

// GetAcquisitionRun returns one run plus its current pipeline outcomes. An unknown id is
// ErrNotFound, matching pulls and sources rather than leaking sql.ErrNoRows through the API seam.
func (s *sqlStore) GetAcquisitionRun(ctx context.Context, id string, at time.Time) (acquisition.AcquisitionRun, error) {
	run, err := scanAcquisitionRun(s.db.QueryRowContext(ctx, s.ph(acquisitionRunSelect+` WHERE id = ?`), id))
	if errors.Is(err, sql.ErrNoRows) {
		return acquisition.AcquisitionRun{}, store.ErrNotFound
	}
	if err != nil {
		return acquisition.AcquisitionRun{}, fmt.Errorf("get filler acquisition %s: %w", id, err)
	}
	runs := []acquisition.AcquisitionRun{run}
	if err := s.attachAcquisitionOutcomes(ctx, runs, at); err != nil {
		return acquisition.AcquisitionRun{}, err
	}
	return runs[0], nil
}

// ListAcquisitionRuns returns newest first and bounded. A non-positive limit uses the UI-sized
// default; callers cannot accidentally materialise an unbounded execution history.
func (s *sqlStore) ListAcquisitionRuns(ctx context.Context, limit int, at time.Time) ([]acquisition.AcquisitionRun, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, s.ph(acquisitionRunSelect+` ORDER BY started_at DESC, id DESC LIMIT ?`), limit)
	if err != nil {
		return nil, fmt.Errorf("list filler acquisitions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	runs := make([]acquisition.AcquisitionRun, 0)
	for rows.Next() {
		run, err := scanAcquisitionRun(rows)
		if err != nil {
			return nil, fmt.Errorf("scan filler acquisition: %w", err)
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list filler acquisitions: %w", err)
	}
	if err := s.attachAcquisitionOutcomes(ctx, runs, at); err != nil {
		return nil, err
	}
	return runs, nil
}

// attachAcquisitionOutcomes batches pipeline attribution for the bounded run page, then delegates
// every ownership decision to acquisition.OutcomeFrom. SQL selects; the domain classifies.
func (s *sqlStore) attachAcquisitionOutcomes(ctx context.Context, runs []acquisition.AcquisitionRun, at time.Time) error {
	if len(runs) == 0 {
		return nil
	}
	placeholders := make([]string, len(runs))
	args := make([]any, len(runs))
	byID := make(map[string][]pipelinestate.ClipPipeline, len(runs))
	for i := range runs {
		placeholders[i] = "?"
		args[i] = runs[i].ID
	}
	rows, err := s.db.QueryContext(ctx, s.ph(clipPipelineSelect+` WHERE acquisition_id IN (`+
		strings.Join(placeholders, ",")+`) ORDER BY acquisition_id, clip_hash`), args...)
	if err != nil {
		return fmt.Errorf("list acquisition pipelines: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		row, err := scanClipPipeline(rows)
		if err != nil {
			return fmt.Errorf("scan acquisition pipeline: %w", err)
		}
		byID[row.AcquisitionID] = append(byID[row.AcquisitionID], row)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list acquisition pipelines: %w", err)
	}
	for i := range runs {
		runs[i].Outcome = acquisition.OutcomeFrom(byID[runs[i].ID], at)
	}
	artifactRows, err := s.db.QueryContext(ctx, s.ph(acquisitionArtifactSelect+` WHERE acquisition_id IN (`+
		strings.Join(placeholders, ",")+`) ORDER BY acquisition_id, updated_at DESC, id DESC`), args...)
	if err != nil {
		return fmt.Errorf("list acquisition artifacts: %w", err)
	}
	defer func() { _ = artifactRows.Close() }()
	artifactsByID := make(map[string][]acquisition.Artifact, len(runs))
	for artifactRows.Next() {
		artifact, err := scanAcquisitionArtifact(artifactRows)
		if err != nil {
			return fmt.Errorf("scan acquisition artifact: %w", err)
		}
		artifactsByID[artifact.AcquisitionID] = append(artifactsByID[artifact.AcquisitionID], artifact)
	}
	if err := artifactRows.Err(); err != nil {
		return fmt.Errorf("list acquisition artifacts: %w", err)
	}
	parents, err := s.acquisitionSplitParents(ctx, placeholders, args)
	if err != nil {
		return err
	}
	for i := range runs {
		runs[i].Artifacts = acquisition.ArtifactOutcomeFrom(artifactsByID[runs[i].ID])
		runs[i].GapYield = acquisition.GapYieldFrom(artifactsByID[runs[i].ID], byID[runs[i].ID], parents, at)
	}
	return nil
}

// acquisitionSplitParents maps each clip the runs enrolled that was split out of a compilation to
// that compilation's hash, so a gap's yield counts the spots its download was cut into (#749).
func (s *sqlStore) acquisitionSplitParents(ctx context.Context, placeholders []string, args []any) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT c.hash, c.parent_hash FROM clips c
		JOIN filler_clip_pipeline p ON p.clip_hash = c.hash
		WHERE c.parent_hash <> '' AND p.acquisition_id IN (`+strings.Join(placeholders, ",")+`)`), args...)
	if err != nil {
		return nil, fmt.Errorf("list acquisition split lineage: %w", err)
	}
	defer func() { _ = rows.Close() }()
	parents := map[string]string{}
	for rows.Next() {
		var hash, parent string
		if err := rows.Scan(&hash, &parent); err != nil {
			return nil, fmt.Errorf("scan acquisition split lineage: %w", err)
		}
		parents[hash] = parent
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list acquisition split lineage: %w", err)
	}
	return parents, nil
}
