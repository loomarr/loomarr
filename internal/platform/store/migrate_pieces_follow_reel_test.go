package store

import (
	"context"
	"database/sql"
	"testing"
)

// Migration 00268 gives every piece already cut from a fetched reel the reel's download (#5136), so
// it can be let go like any other clip Loomarr fetched. Whatever a person added stays theirs.
func TestPiecesFollowTheirReelMigrationSQLite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := openSQLite(ctx, sqliteFileAt(t, 267, storeConnections))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	testPiecesFollowTheirReelMigration(t, s, "migrations/sqlite")
}

func testPiecesFollowTheirReelMigration(t *testing.T, s *sqlStore, migrationDir string) {
	t.Helper()
	ctx := context.Background()
	provider, err := newMigrationProvider(s.db, s.dialect, migrationDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 267); err != nil {
		t.Fatalf("migrate through 267: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO filler_acquisition_runs (id, trigger, started_at, updated_at)
		VALUES ('run-1', 'url', 1, 1), ('run-2', 'url', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	clips := map[string]struct{ parent, run, want string }{
		"fetched reel":            {run: "run-1", want: "run-1"},
		"its piece":               {parent: "fetched reel", want: "run-1"},
		"its piece, already told": {parent: "fetched reel", run: "run-2", want: "run-2"},
		"reel by hand":            {},
		"piece of reel by hand":   {parent: "reel by hand"},
		"piece of a missing reel": {parent: "nowhere"},
		"single by hand":          {},
	}
	for hash, c := range clips {
		if _, err := s.db.ExecContext(ctx, s.ph(`INSERT INTO clips
			(hash, path, name, role, duration_ms, parent_hash, created_at, updated_at)
			VALUES (?, ?, ?, 'commercial', 30000, ?, 1, 1)`), hash, hash+".mp4", hash, c.parent); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, s.ph(`INSERT INTO filler_clip_pipeline
			(clip_hash, acquisition_id, stage, status, disposition, enrolled_at, updated_at)
			VALUES (?, ?, 'finish', 'done', 'ready', 1, 1)`), hash, sql.NullString{String: c.run, Valid: c.run != ""}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := provider.UpTo(ctx, 268); err != nil {
		t.Fatalf("apply 268: %v", err)
	}
	for hash, c := range clips {
		var got sql.NullString
		if err := s.db.QueryRowContext(ctx, s.ph(`SELECT acquisition_id FROM filler_clip_pipeline WHERE clip_hash = ?`), hash).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got.String != c.want || got.Valid != (c.want != "") {
			t.Errorf("%s names download %+v after 268, want %q", hash, got, c.want)
		}
	}
}
