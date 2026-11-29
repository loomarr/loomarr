package main

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/platform/config"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
)

func databaseCheck(t *testing.T, startup *diagnostics.Startup) diagnostics.StartupCheck {
	t.Helper()
	for _, check := range startup.Snapshot().Checks {
		if check.Key == diagnostics.StartupCheckDatabase {
			return check
		}
	}
	t.Fatal("no database startup check")
	return diagnostics.StartupCheck{}
}

func TestOpenStoreRunsWithoutAStore(t *testing.T) {
	unopenable := "sqlite://" + filepath.Join(t.TempDir(), "missing", "loomarr.db")
	for name, test := range map[string]struct{ url, detail string }{
		"no database URL":      {"", "no store configured"},
		"database cannot open": {unopenable, "database open or migration failed"},
	} {
		t.Run(name, func(t *testing.T) {
			startup := newGenerationHealth(time.Now(), 1)
			live, err := openStore(slog.New(slog.NewTextHandler(io.Discard, nil)),
				&config.Config{DatabaseURL: test.url}, startup, false)
			if err != nil {
				t.Fatal(err)
			}
			if live.st != nil {
				t.Fatal("a store was opened")
			}
			if check := databaseCheck(t, startup); check.Status != diagnostics.StartupFailed || check.Detail != test.detail {
				t.Fatalf("database check = %s %q, want failed %q", check.Status, check.Detail, test.detail)
			}
			if err := live.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOpenStoreReturnsTheOpenFailureOfAMigrationTrial(t *testing.T) {
	unopenable := "sqlite://" + filepath.Join(t.TempDir(), "missing", "loomarr.db")
	_, err := openStore(slog.New(slog.NewTextHandler(io.Discard, nil)),
		&config.Config{DatabaseURL: unopenable}, newGenerationHealth(time.Now(), 1), true)
	if err == nil {
		t.Fatal("openStore on trial swallowed the open failure")
	}
}

func TestCheckCutoverTargetEndsATrialThatDidNotSelectPostgres(t *testing.T) {
	state := &databaseMigrationState{fallbackSQLiteURL: "sqlite:///data/loomarr.db"}
	state.checkCutoverTarget(nil)
	if state.fallbackSQLiteURL != "" || state.lastError == "" {
		t.Fatalf("state = %+v, want the trial ended with an error", state)
	}
}
