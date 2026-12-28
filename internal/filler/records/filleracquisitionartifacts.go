package records

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
)

const acquisitionArtifactSelect = `SELECT id, acquisition_id, source_id, provider, source_url, remote_id,
	staging_path, media_path, sidecar_path, media_sha256, media_bytes, clip_hash, state,
	repair_reason, completed_at, updated_at, provider_archive_entry, provider_archive_committed, gap,
	files_gone_at
	FROM filler_acquisition_artifacts`

// UpsertAcquisitionArtifacts records one downloader result atomically. Publication may begin only
// after this returns, so partial manifest persistence can never make only part of a source visible.
// It never writes files_gone_at, which only MarkFilesMoved sets: a caller holding an artifact it read
// before the files went must not clear the mark.
func (s *sqlStore) UpsertAcquisitionArtifacts(ctx context.Context, artifacts []acquisition.Artifact) error {
	for _, artifact := range artifacts {
		if err := artifact.Validate(); err != nil {
			return fmt.Errorf("validate filler acquisition artifact %q: %w", artifact.ID, err)
		}
	}
	if len(artifacts) == 0 {
		return nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin filler acquisition artifact update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	query := s.ph(`INSERT INTO filler_acquisition_artifacts
		(id, acquisition_id, source_id, provider, source_url, remote_id, staging_path, media_path,
		 sidecar_path, media_sha256, media_bytes, clip_hash, state, repair_reason, completed_at, updated_at,
		 provider_archive_entry, provider_archive_committed, gap)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
		 acquisition_id=excluded.acquisition_id, source_id=excluded.source_id,
		 provider=excluded.provider, source_url=excluded.source_url, remote_id=excluded.remote_id,
		 staging_path=excluded.staging_path, media_path=excluded.media_path,
		 sidecar_path=excluded.sidecar_path, media_sha256=excluded.media_sha256,
		 media_bytes=excluded.media_bytes, clip_hash=excluded.clip_hash,
		 state=excluded.state, repair_reason=excluded.repair_reason,
		 completed_at=excluded.completed_at, updated_at=excluded.updated_at,
		 provider_archive_entry=excluded.provider_archive_entry,
		 provider_archive_committed=excluded.provider_archive_committed, gap=excluded.gap`)
	for _, artifact := range artifacts {
		if _, err := tx.ExecContext(ctx, query,
			artifact.ID, artifact.AcquisitionID, artifact.SourceID, artifact.Provider, artifact.SourceURL, artifact.RemoteID,
			artifact.StagingPath, artifact.MediaPath, artifact.SidecarPath, artifact.MediaSHA256,
			artifact.MediaBytes, artifact.ClipHash, string(artifact.State), artifact.RepairReason,
			epoch(artifact.CompletedAt), epoch(artifact.UpdatedAt), artifact.ProviderArchiveEntry,
			artifact.ProviderArchiveCommitted, artifact.Gap); err != nil {
			return fmt.Errorf("upsert filler acquisition artifact %s: %w", artifact.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit filler acquisition artifacts: %w", err)
	}
	return nil
}

func scanAcquisitionArtifact(sc scannable) (acquisition.Artifact, error) {
	var artifact acquisition.Artifact
	var state string
	var completedAt, updatedAt, filesGoneAt int64
	if err := sc.Scan(
		&artifact.ID, &artifact.AcquisitionID, &artifact.SourceID, &artifact.Provider,
		&artifact.SourceURL, &artifact.RemoteID, &artifact.StagingPath, &artifact.MediaPath, &artifact.SidecarPath,
		&artifact.MediaSHA256, &artifact.MediaBytes, &artifact.ClipHash, &state,
		&artifact.RepairReason, &completedAt, &updatedAt, &artifact.ProviderArchiveEntry,
		&artifact.ProviderArchiveCommitted, &artifact.Gap, &filesGoneAt,
	); err != nil {
		return acquisition.Artifact{}, err
	}
	artifact.FilesGoneAt = fromEpoch(filesGoneAt)
	artifact.State = acquisition.ArtifactState(state)
	artifact.CompletedAt = fromEpoch(completedAt)
	artifact.UpdatedAt = fromEpoch(updatedAt)
	return artifact, nil
}

// AcquisitionArtifactForClip resolves ownership from the intended watch path, its paired sidecar,
// or the catalog hash bound before intake moves the file. The sidecar path deliberately retains
// the original publication name until successful consumption; it is therefore the durable retry
// binding when intake has recorded the destination but the filesystem move then fails. Newest wins
// only to tolerate an operator deliberately reusing a filename across separate acquisition runs, and
// one whose files Loomarr let go answers only when no other does.
func (s *sqlStore) AcquisitionArtifactForClip(
	ctx context.Context,
	mediaPath, clipHash string,
) (acquisition.Artifact, bool, error) {
	sidecarPath := strings.TrimSuffix(mediaPath, filepath.Ext(mediaPath)) + ".info.json"
	artifact, err := scanAcquisitionArtifact(s.db.QueryRowContext(ctx, s.ph(acquisitionArtifactSelect+`
		WHERE media_path = ? OR sidecar_path = ? OR (? <> '' AND clip_hash = ?)
		ORDER BY CASE WHEN files_gone_at > 0 THEN 1 ELSE 0 END, updated_at DESC, id DESC LIMIT 1`), mediaPath, sidecarPath, clipHash, clipHash))
	if errors.Is(err, sql.ErrNoRows) {
		return acquisition.Artifact{}, false, nil
	}
	if err != nil {
		return acquisition.Artifact{}, false, fmt.Errorf("resolve filler acquisition artifact: %w", err)
	}
	return artifact, true, nil
}

// AcquiredBytes is the artifact an acquisition downloaded with these exact bytes. One whose files
// Loomarr let go answers only when no other does.
func (s *sqlStore) AcquiredBytes(ctx context.Context, acquisitionID, mediaSHA256 string) (acquisition.Artifact, bool, error) {
	artifact, err := scanAcquisitionArtifact(s.db.QueryRowContext(ctx, s.ph(acquisitionArtifactSelect+`
		WHERE acquisition_id = ? AND media_sha256 = ?
		ORDER BY CASE WHEN files_gone_at > 0 THEN 1 ELSE 0 END, updated_at DESC, id DESC LIMIT 1`), acquisitionID, mediaSHA256))
	if errors.Is(err, sql.ErrNoRows) {
		return acquisition.Artifact{}, false, nil
	}
	if err != nil {
		return acquisition.Artifact{}, false, fmt.Errorf("look up what acquisition %s downloaded: %w", acquisitionID, err)
	}
	return artifact, true, nil
}

// AcquisitionHasArtifacts reports whether any artifact row records the acquisition. None means it
// predates the artifact manifest. An empty id has none.
func (s *sqlStore) AcquisitionHasArtifacts(ctx context.Context, acquisitionID string) (bool, error) {
	if acquisitionID == "" {
		return false, nil
	}
	var one int
	err := s.db.QueryRowContext(ctx, s.ph(
		`SELECT 1 FROM filler_acquisition_artifacts WHERE acquisition_id = ? LIMIT 1`), acquisitionID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look up acquisition %s artifacts: %w", acquisitionID, err)
	}
	return true, nil
}

// ListRecoverableAcquisitionArtifacts returns bounded non-consumed rows for startup and explicit
// repair. It includes repair rows because they retain bytes and an actionable reason.
func (s *sqlStore) ListRecoverableAcquisitionArtifacts(ctx context.Context, limit int) ([]acquisition.Artifact, error) {
	return s.listRecoverableAcquisitionArtifacts(ctx, acquisition.ArtifactCursor{}, limit)
}

// ListRecoverableAcquisitionArtifactsAfter continues a stable oldest-first scan. Recovery may
// update a row's timestamp, so its cursor is captured before processing rather than inferred from
// the row subsequently persisted.
func (s *sqlStore) ListRecoverableAcquisitionArtifactsAfter(ctx context.Context, after acquisition.ArtifactCursor, limit int) ([]acquisition.Artifact, error) {
	return s.listRecoverableAcquisitionArtifacts(ctx, after, limit)
}

func (s *sqlStore) listRecoverableAcquisitionArtifacts(ctx context.Context, after acquisition.ArtifactCursor, limit int) ([]acquisition.Artifact, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	states := []string{string(acquisition.ArtifactStaged), string(acquisition.ArtifactPublished), string(acquisition.ArtifactRepair)}
	rows, err := s.db.QueryContext(ctx, s.ph(acquisitionArtifactSelect+`
		WHERE state IN (?, ?, ?) AND (updated_at > ? OR (updated_at = ? AND id > ?))
		ORDER BY updated_at, id LIMIT ?`), states[0], states[1], states[2], epoch(after.UpdatedAt), epoch(after.UpdatedAt), after.ID, limit)
	if err != nil {
		return nil, fmt.Errorf("list recoverable filler acquisition artifacts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	artifacts := make([]acquisition.Artifact, 0)
	for rows.Next() {
		artifact, err := scanAcquisitionArtifact(rows)
		if err != nil {
			return nil, fmt.Errorf("scan recoverable filler acquisition artifact: %w", err)
		}
		artifacts = append(artifacts, artifact)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list recoverable filler acquisition artifacts: %w", err)
	}
	return artifacts, nil
}

// intakeWait is how long a finished download is expected to take to be catalogued. Intake runs right
// after the download and again on every sync, so a file still waiting after this is one it left in
// place, which never becomes a clip.
const intakeWait = 24 * time.Hour

// clipGap is the gap key a clip's download was recorded with, its reel's for a piece cut from one and
// empty for none. Over `clips c`.
const clipGap = `COALESCE((SELECT MAX(a.gap) FROM filler_acquisition_artifacts a
	WHERE a.clip_hash <> '' AND a.clip_hash IN (c.hash, c.parent_hash)), '')`

// ClipsOnTheWay counts the clips that are neither Ready nor dropped yet, by the gap key their
// download was recorded with (AcquisitionTarget.Gap), so fetching does not ask for the same shortfall
// twice. A clip is on its way while its run has still to download it, while its download
// waits for intake (intakeWait at most), and while the pipeline works on it; a reel counts once until
// it is cut, and then each of its pieces counts for the reel's gap. A clip waiting on a person or on a
// reel's cuts is not on its way: nothing says it will ever arrive.
func (s *sqlStore) ClipsOnTheWay(ctx context.Context, now time.Time) (map[string]int, error) {
	out, err := s.clipsToDownload(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT gap, COUNT(*) FROM (
			SELECT gap FROM filler_acquisition_artifacts WHERE state IN ('staged', 'published') AND updated_at >= ?
			UNION ALL
			SELECT `+clipGap+` AS gap
			FROM filler_clip_pipeline p JOIN clips c ON c.hash = p.clip_hash
			WHERE p.disposition = 'running' AND p.acquisition_id <> '' AND c.removed_at = 0
		) on_the_way GROUP BY gap`), epoch(now.Add(-intakeWait)))
	if err != nil {
		return nil, fmt.Errorf("count filler clips on their way: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var gap string
		var clips int
		if err := rows.Scan(&gap, &clips); err != nil {
			return nil, fmt.Errorf("scan filler clips on their way: %w", err)
		}
		out[gap] += clips
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count filler clips on their way: %w", err)
	}
	return out, nil
}

// clipsToDownload counts what the queued and running runs have still to download, by gap key: what
// each was queued with, less the files it has produced.
func (s *sqlStore) clipsToDownload(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.planned_json, COALESCE(a.gap, ''), COUNT(a.id)
		FROM filler_acquisition_runs r LEFT JOIN filler_acquisition_artifacts a ON a.acquisition_id = r.id
		WHERE r.status IN ('queued', 'running') GROUP BY r.id, r.planned_json, a.gap`)
	if err != nil {
		return nil, fmt.Errorf("count filler clips to download: %w", err)
	}
	defer func() { _ = rows.Close() }()
	left := map[string]map[string]int{}
	for rows.Next() {
		var id, raw, gap string
		var files int
		if err := rows.Scan(&id, &raw, &gap, &files); err != nil {
			return nil, fmt.Errorf("scan filler clips to download: %w", err)
		}
		if left[id] == nil {
			planned := map[string]int{}
			if err := json.Unmarshal([]byte(raw), &planned); err != nil {
				return nil, fmt.Errorf("decode what run %s was queued with: %w", id, err)
			}
			left[id] = planned
		}
		left[id][gap] -= files
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count filler clips to download: %w", err)
	}
	out := map[string]int{}
	for _, gaps := range left {
		for gap, n := range gaps {
			if n > 0 {
				out[gap] += n
			}
		}
	}
	return out, nil
}

// ListAcquisitionRemoteStates is the planner's high-water mark. It reads only identity/state
// columns, not paths or digests, so a large artifact history does not become a large object graph.
func (s *sqlStore) ListAcquisitionRemoteStates(ctx context.Context) (map[string]acquisition.ExistingRemoteState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT provider, source_id, remote_id, state
		FROM filler_acquisition_artifacts WHERE remote_id <> ''`)
	if err != nil {
		return nil, fmt.Errorf("list filler acquisition remote states: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]acquisition.ExistingRemoteState{}
	for rows.Next() {
		var provider, sourceID, remoteID, state string
		if err := rows.Scan(&provider, &sourceID, &remoteID, &state); err != nil {
			return nil, fmt.Errorf("scan filler acquisition remote state: %w", err)
		}
		identity := acquisition.RemoteIdentity{Provider: provider, SourceID: sourceID, RemoteID: remoteID}
		remoteState := acquisition.RemoteQueued
		if acquisition.ArtifactState(state) == acquisition.ArtifactConsumed {
			remoteState = acquisition.RemoteCatalogued
		}
		if out[identity.Key()] != acquisition.RemoteCatalogued {
			out[identity.Key()] = remoteState
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list filler acquisition remote states: %w", err)
	}
	return out, nil
}
