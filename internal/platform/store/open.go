package store

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// seedAfterMigrate runs idempotent boot seeds that must live in Go rather than SQL (the taxonomy, so
// its graph and its shipped forest cannot drift — §10 V45a). Each is guarded to no-op when already
// present, so it is safe on every open including test stores.
func seedAfterMigrate(ctx context.Context, s *sqlStore) error {
	return clipstore.SeedCatalog(ctx, s.catalogCluster, time.Now())
}

// Open selects and opens a backend from the DATABASE_URL scheme (§5) and, when
// autoMigrate is set, runs forward-only migrations (with the downgrade guard).
// Fails fast on an unknown scheme.
//
//	sqlite:///data/loomarr.db   -> SQLite (modernc, WAL)
//	postgres://user:pass@host/db -> Postgres (Phase 4)
func Open(ctx context.Context, databaseURL string, autoMigrate bool) (Store, error) {
	switch {
	case strings.HasPrefix(databaseURL, "sqlite://"):
		path := strings.TrimPrefix(databaseURL, "sqlite://")
		// sqlite:///data/x.db -> /data/x.db ; sqlite://./x.db -> ./x.db
		s, err := openSQLite(ctx, path)
		if err != nil {
			return nil, err
		}
		if autoMigrate {
			if err := ensureIncrementalVacuum(ctx, s.db); err != nil {
				_ = s.Close()
				return nil, err
			}
			// An upgrade first keeps the database as it was, so it can be undone (#4383).
			keep := func(ctx context.Context, from, to int64) error {
				snap, err := snapshotBeforeMigrate(ctx, s.db, path, from, to, time.Now())
				if err != nil {
					return err
				}
				slog.InfoContext(ctx, "database copied before migrating; to go back, put it in the database's place and start the previous release",
					"event", "store.premigration_snapshot", "from", from, "to", to, "snapshot", snap)
				if _, err := prunePreMigrationSnapshots(preMigrationDir(path), PreMigrationSnapshotsKept); err != nil {
					slog.WarnContext(ctx, "older pre-migration snapshots could not all be removed",
						"event", "store.premigration_prune_failed", "err", err)
				}
				return nil
			}
			if err := migrateWith(ctx, s.db, "sqlite", "migrations/sqlite", keep); err != nil {
				_ = s.Close()
				return nil, err
			}
			if err := seedAfterMigrate(ctx, s); err != nil {
				_ = s.Close()
				return nil, err
			}
		}
		// Planner statistics, after migrations so new tables and indexes are included. Not fatal:
		// see optimizeSQLite.
		_ = optimizeSQLite(ctx, s.db)
		return s, nil

	case strings.HasPrefix(databaseURL, "postgres://"), strings.HasPrefix(databaseURL, "postgresql://"):
		s, err := openPostgres(ctx, databaseURL)
		if err != nil {
			return nil, err
		}
		if autoMigrate {
			if err := migrate(ctx, s.db, "postgres", "migrations/postgres"); err != nil {
				_ = s.Close()
				return nil, err
			}
			if err := seedAfterMigrate(ctx, s); err != nil {
				_ = s.Close()
				return nil, err
			}
			if err := commentPostgresSchema(ctx, s.db); err != nil {
				_ = s.Close()
				return nil, err
			}
		}
		return s, nil

	default:
		scheme := databaseURL
		if i := strings.Index(databaseURL, "://"); i >= 0 {
			scheme = databaseURL[:i]
		}
		return nil, fmt.Errorf("unknown DATABASE_URL scheme %q (want sqlite:// or postgres://)", scheme)
	}
}

// openPostgresForDataMigration builds only the SQL schema. Unlike a normal boot it
// deliberately does not run seedAfterMigrate: the SQLite source owns every application
// row, including the taxonomy, and seeding Go-owned rows into the target would make the
// target non-empty before the copy begins.
func openPostgresForDataMigration(ctx context.Context, dsn string) (*sqlStore, error) {
	s, err := openPostgres(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, s.db, "postgres", "migrations/postgres"); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}
