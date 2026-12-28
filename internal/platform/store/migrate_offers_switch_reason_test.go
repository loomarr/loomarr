package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/loomarr/loomarr/internal/platform/store/storedb"
)

// offersSwitchReasonMigration makes a curated offer say why its source's switch is as it is (#5142).
const offersSwitchReasonMigration = 272

func TestOffersSwitchReasonMigration(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "offers.db")+"?_pragma=foreign_keys(on)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	testOffersSwitchReasonMigration(t, db, storedb.DialectSQLite, "migrations/sqlite")
}

// testOffersSwitchReasonMigration proves a source Loomarr has on for a nearby station stays
// Loomarr's, and that every switch the operator set, or may have set, becomes theirs.
func testOffersSwitchReasonMigration(t *testing.T, db *sql.DB, dialect storedb.Dialect, dir string) {
	t.Helper()
	ctx := context.Background()
	provider, err := newMigrationProvider(db, dialect, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, offersSwitchReasonMigration-1); err != nil {
		t.Fatalf("migrate through %d: %v", offersSwitchReasonMigration-1, err)
	}
	for _, stmt := range []string{
		`INSERT INTO filler_sources (id, kind, uri, created_at, enabled, last_checked_at) VALUES
			('nearby', 'archive', 'nearby', 7, TRUE, 5),
			('nearby-off', 'archive', 'nearby-off', 7, FALSE, 5),
			('theirs', 'archive', 'theirs', 7, TRUE, 5),
			('stays-off', 'archive', 'stays-off', 7, FALSE, 5),
			('tried', 'archive', 'tried', 7, FALSE, 5),
			('switched-on', 'archive', 'switched-on', 7, TRUE, 0),
			('added-first', 'archive', 'added-first', 1, FALSE, 0),
			('failed', 'archive', 'failed', 7, FALSE, 0),
			('untouched', 'archive', 'untouched', 7, FALSE, 0)`,
		`UPDATE filler_sources SET check_failure_count = 4 WHERE id = 'failed'`,
		`INSERT INTO filler_curated_offers (source_id, list_version, offered_at, stations, local_state) VALUES
			('nearby', 'v1', 7, 'fcc:1,fcc:2', 'on'),
			('nearby-off', 'v1', 7, 'fcc:1', 'on'),
			('theirs', 'v1', 7, 'fcc:1', 'operator'),
			('stays-off', 'v1', 7, 'fcc:1', 'off'),
			('tried', 'v1', 7, '', ''),
			('switched-on', 'v1', 7, '', ''),
			('added-first', 'v1', 7, '', ''),
			('failed', 'v1', 7, '', ''),
			('untouched', 'v1', 7, '', ''),
			('deleted', 'v1', 7, '', ''),
			('deleted-on', 'v1', 7, 'fcc:1', 'on')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed before %d: %v", offersSwitchReasonMigration, err)
		}
	}
	if _, err := provider.UpTo(ctx, offersSwitchReasonMigration); err != nil {
		t.Fatalf("apply %d: %v", offersSwitchReasonMigration, err)
	}

	want := map[string]string{
		"nearby": "place", "nearby-off": "operator", "theirs": "operator", "stays-off": "operator",
		"tried": "operator", "switched-on": "operator", "added-first": "operator", "failed": "operator", "untouched": "",
		"deleted": "operator", "deleted-on": "operator",
	}
	rows, err := db.QueryContext(ctx, `SELECT source_id, switch_reason, list_version, offered_at FROM filler_curated_offers`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	seen := 0
	for rows.Next() {
		var id, reason, version string
		var offeredAt int64
		if err := rows.Scan(&id, &reason, &version, &offeredAt); err != nil {
			t.Fatal(err)
		}
		seen++
		if reason != want[id] || version != "v1" || offeredAt != 7 {
			t.Errorf("%s = %q from %s at %d, want %q from v1 at 7", id, reason, version, offeredAt, want[id])
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if seen != len(want) {
		t.Errorf("%d offers after the migration, want all %d kept", seen, len(want))
	}
	var stations string
	if err := db.QueryRowContext(ctx, `SELECT stations FROM filler_curated_offers WHERE source_id = 'nearby'`).Scan(&stations); err != nil {
		t.Fatal(err)
	}
	if stations != "fcc:1,fcc:2" {
		t.Errorf("stations = %q, want them kept", stations)
	}
	if _, err := db.ExecContext(ctx, `UPDATE filler_curated_offers SET switch_reason = 'on' WHERE source_id = 'nearby'`); err == nil {
		t.Error("a state outside the list was accepted, want a CHECK failure")
	}
}
