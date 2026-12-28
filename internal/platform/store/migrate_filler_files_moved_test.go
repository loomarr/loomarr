package store

import (
	"context"
	"strings"
	"testing"
)

// Migration 00266 counts every clip already let go as one whose files have moved, and the downloads
// that delivered it as ones whose files are gone, so a file somebody added back before the upgrade is
// theirs rather than swept up by the first pass after it (#5129). Everything else is left with
// nothing recorded.
func TestFillerFilesMovedMigrationSQLite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := openSQLite(ctx, sqliteFileAt(t, 265, storeConnections))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	testFillerFilesMovedMigration(t, s, "migrations/sqlite")
}

func testFillerFilesMovedMigration(t *testing.T, s *sqlStore, migrationDir string) {
	t.Helper()
	ctx := context.Background()
	provider, err := newMigrationProvider(s.db, s.dialect, migrationDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 265); err != nil {
		t.Fatalf("migrate through 265: %v", err)
	}
	const letGoAt = 1_700_000_000
	for hash, deletedAt := range map[string]int64{"let-go": letGoAt, "kept": 0} {
		if _, err := s.db.ExecContext(ctx, s.ph(`INSERT INTO filler_clip_pipeline
			(clip_hash, stage, status, disposition, enrolled_at, updated_at, files_deleted_at)
			VALUES (?, 'probe', 'done', 'rejected', ?, ?, ?)`), hash, letGoAt, letGoAt, deletedAt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO filler_acquisition_runs (id, trigger, started_at, updated_at)
		VALUES ('run', 'url', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	filed := "ab/cd/" + strings.Repeat("ab", 32) + ".mp4"
	for id, artifact := range map[string][3]string{
		"delivered":        {"let-go", "consumed", "one.mp4"},
		"filed, in repair": {"let-go", "repair", ".loomarr-media/masters/" + filed},
		"filed":            {"let-go", "published", filed},
		"held for repair":  {"let-go", "repair", "one.mp4"},
		"on its way":       {"let-go", "published", "one.mp4"},
		"kept":             {"kept", "consumed", filed},
		"never catalogued": {"", "consumed", "one.mp4"},
	} {
		if _, err := s.db.ExecContext(ctx, s.ph(`INSERT INTO filler_acquisition_artifacts
			(id, acquisition_id, provider, source_url, media_path, media_sha256, media_bytes, clip_hash, state, completed_at, updated_at)
			VALUES (?, 'run', 'archive', 'https://archive.example/details/one', ?, 'digest', 1, ?, ?, 1, 1)`),
			id, artifact[2], artifact[0], artifact[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := provider.UpTo(ctx, 266); err != nil {
		t.Fatalf("apply 266: %v", err)
	}
	for hash, want := range map[string]int64{"let-go": letGoAt, "kept": 0} {
		var movedAt int64
		if err := s.db.QueryRowContext(ctx, s.ph(`SELECT files_moved_at FROM filler_clip_pipeline
			WHERE clip_hash = ?`), hash).Scan(&movedAt); err != nil {
			t.Fatal(err)
		}
		if movedAt != want {
			t.Fatalf("%s after 266: files_moved_at=%d; want %d", hash, movedAt, want)
		}
	}
	type download struct {
		goneAt int64
		state  string
	}
	for id, want := range map[string]download{
		"delivered": {letGoAt, "consumed"}, "filed, in repair": {letGoAt, "repair"}, "filed": {letGoAt, "consumed"},
		"held for repair": {0, "repair"}, "on its way": {0, "published"},
		"kept": {0, "consumed"}, "never catalogued": {0, "consumed"},
	} {
		var got download
		if err := s.db.QueryRowContext(ctx, s.ph(`SELECT files_gone_at, state FROM filler_acquisition_artifacts
			WHERE id = ?`), id).Scan(&got.goneAt, &got.state); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("the download %s after 266 = %+v; want %+v", id, got, want)
		}
	}
}
