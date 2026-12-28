package store

import (
	"context"
	"testing"
)

// Migration 00276 declares a clip's fresh and compared as flags. A clip keeps the answers it has, and
// SQLite refuses one that is neither yes nor no.
func TestFillerPipelineFlagsMigrationSQLite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := openSQLite(ctx, sqliteFileAt(t, 275, storeConnections))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	provider, err := newMigrationProvider(s.db, s.dialect, "migrations/sqlite")
	if err != nil {
		t.Fatal(err)
	}
	type flags struct{ fresh, compared bool }
	clips := map[string]flags{
		"arrived":           {fresh: true},
		"arrived, compared": {fresh: true, compared: true},
		"placed":            {compared: true},
		"neither":           {},
	}
	for hash, f := range clips {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO filler_clip_pipeline
			(clip_hash, stage, status, disposition, enrolled_at, updated_at, fresh, compared)
			VALUES (?, 'probe', 'done', 'ready', 1, 1, ?, ?)`, hash, f.fresh, f.compared); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := provider.UpTo(ctx, 276); err != nil {
		t.Fatalf("apply 276: %v", err)
	}
	for hash, want := range clips {
		var got flags
		if err := s.db.QueryRowContext(ctx, `SELECT fresh, compared FROM filler_clip_pipeline
			WHERE clip_hash = ?`, hash).Scan(&got.fresh, &got.compared); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s after 276 = %+v; want %+v", hash, got, want)
		}
	}
	for _, column := range []string{"fresh", "compared"} {
		if _, err := s.db.ExecContext(ctx, `UPDATE filler_clip_pipeline SET `+column+` = 2`); err == nil {
			t.Errorf("%s accepts 2; want only yes or no", column)
		}
	}
}
