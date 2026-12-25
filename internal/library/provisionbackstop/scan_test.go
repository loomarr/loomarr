package provisionbackstop

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/library/mediaserver"
	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
	"github.com/loomarr/loomarr/internal/proposals/quality"
	"github.com/loomarr/loomarr/internal/testkit"
)

// scannerFake is the Library as the scan reads it: items is "what's in the library", err rides
// with them, and calls counts the reads. Each item it reports is stored in st first, as the
// library's own rows are, so a title it confirms names a real library item.
type scannerFake struct {
	st    store.Store
	items []mediaserver.SearchResult
	err   error
	calls int
}

func (s *scannerFake) RecentlyAdded(ctx context.Context, _ time.Time) ([]mediaserver.SearchResult, error) {
	return s.AllItems(ctx)
}
func (s *scannerFake) AllItems(ctx context.Context) ([]mediaserver.SearchResult, error) {
	s.calls++
	var rows []librarystore.LibraryItem
	for _, it := range s.items {
		rows = append(rows, librarystore.LibraryItem{ID: it.LibraryItemID, Kind: "movie", Name: it.Name, SortName: it.Name})
	}
	if err := s.st.SaveLibraryItems(ctx, rows, now); err != nil {
		return nil, err
	}
	return s.items, s.err
}

// setupScan wires a LibraryScan over a real store + a scannerFake + a capturing emitter,
// mirroring setupWithEmitter.
func setupScan(t *testing.T) (*LibraryScan, store.Store, *scannerFake, *captureEmitter) {
	t.Helper()
	st := testkit.MigratedSQLiteStore(t)
	lib := &scannerFake{st: st}
	emit := &captureEmitter{}
	ls := NewLibraryScan(st, lib, emit, time.Hour, func() time.Time { return now }, slog.New(slog.DiscardHandler))
	return ls, st, lib, emit
}

func getState(t *testing.T, st store.Store, key provision.Key) provision.State {
	t.Helper()
	rec, err := st.GetTitle(context.Background(), key)
	if err != nil {
		t.Fatalf("GetTitle %s: %v", key, err)
	}
	return rec.State
}

// A requested movie that shows up in the library's recently-added is confirmed → available,
// with the LibraryID stamped and a single terminal event emitted.
func TestLibraryScan_ConfirmsRequestedMovie(t *testing.T) {
	ls, st, lib, emit := setupScan(t)
	key := provision.Key("movie:tmdb:90000603")
	put(t, st, key, provision.Requested, 90000603, now.Add(24*time.Hour))
	lib.items = []mediaserver.SearchResult{
		{LibraryItemID: "lib-1", Name: "Marigold Protocol", MediaType: mediaserver.Movie, TMDBID: 90000603},
	}

	n, err := ls.Incremental(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("confirmed %d, want 1", n)
	}
	if got := getState(t, st, key); got != provision.Available {
		t.Errorf("state = %s, want available", got)
	}
	rec, _ := st.GetTitle(context.Background(), key)
	if rec.LibraryID != "lib-1" {
		t.Errorf("LibraryID = %q, want lib-1", rec.LibraryID)
	}
	if len(emit.events) != 1 || emit.events[0].State != provision.Available {
		t.Errorf("events = %+v, want one available event", emit.events)
	}
	// The confirmation is the arrival Home's New this week lists (#1663), stamped by the scan's clock
	// and persisted.
	if !rec.AvailableAt.Equal(now) {
		t.Errorf("AvailableAt = %v, want the scan time %v", rec.AvailableAt, now)
	}
	arrivals, err := st.ListTitlesAvailableSince(context.Background(), now.Add(-time.Hour))
	if err != nil || len(arrivals) != 1 || arrivals[0].Key != key {
		t.Errorf("arrivals since an hour ago = %+v (err %v), want %s", arrivals, err, key)
	}
}

// A title migrated from before Loomarr read its own folders is available and names no library item,
// so its channel can't play it. The scan links it to the Library's file however long ago that was
// added, without announcing an arrival, and leaves alone a linked title and one the Library lacks.
func TestLibraryScan_RelinksAvailableTitles(t *testing.T) {
	ctx := context.Background()
	ls, st, lib, emit := setupScan(t)
	lib.items = []mediaserver.SearchResult{
		{LibraryItemID: "lib-old", Name: "An older copy", MediaType: mediaserver.Movie, TMDBID: 90000609},
		{LibraryItemID: "lib-1", Name: "Marigold Protocol", MediaType: mediaserver.Movie, TMDBID: 90000603},
		{LibraryItemID: "lib-2", Name: "Harbour Lights", MediaType: mediaserver.Series, TMDBID: 90000701, TVDBID: 90001701},
		{LibraryItemID: "lib-3", Name: "Linked already", MediaType: mediaserver.Movie, TMDBID: 90000604},
	}
	if _, err := lib.AllItems(ctx); err != nil { // store the items, so a title can name one
		t.Fatal(err)
	}
	arrived := now.Add(-90 * 24 * time.Hour)
	for key, libraryID := range map[provision.Key]string{
		"movie:tmdb:90000603": "", "series:tmdb:90000701": "", "movie:tmdb:90000605": "", "movie:tmdb:90000604": "lib-old",
	} {
		rec := provision.Record{Key: key, Title: provision.Title{Name: string(key)}, State: provision.Available,
			LibraryID: libraryID, AvailableAt: arrived}
		if err := st.UpsertTitle(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	if n, err := ls.Incremental(ctx); err != nil || n != 0 {
		t.Fatalf("Incremental = %d, %v; want nothing confirmed: these titles arrived long ago", n, err)
	}
	for key, want := range map[provision.Key]string{
		"movie:tmdb:90000603": "lib-1", "series:tmdb:90000701": "lib-2", "movie:tmdb:90000605": "", "movie:tmdb:90000604": "lib-old",
	} {
		rec, err := st.GetTitle(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if rec.LibraryID != want || rec.State != provision.Available || !rec.AvailableAt.Equal(arrived) {
			t.Errorf("%s = %q, %s, arrived %v; want %q, still available since %v", key, rec.LibraryID, rec.State, rec.AvailableAt, want, arrived)
		}
	}
	if len(emit.events) != 0 {
		t.Errorf("events = %+v, want none", emit.events)
	}
}

// One source of titles down never holds back what another confirmed: the items that rode with the
// error confirm, and the error still reaches the job.
func TestLibraryScan_ConfirmsAPartialAnswer(t *testing.T) {
	down := errors.New("media server down")
	scanner := &scannerFake{items: []mediaserver.SearchResult{
		{LibraryItemID: "lib-1", MediaType: mediaserver.Movie, TMDBID: 90000603},
	}, err: down}
	for _, full := range []bool{false, true} {
		st := testkit.MigratedSQLiteStore(t)
		scanner.st = st
		key := provision.Key("movie:tmdb:90000603")
		put(t, st, key, provision.Requested, 90000603, now.Add(24*time.Hour))
		ls := NewLibraryScan(st, scanner, &captureEmitter{}, time.Hour, func() time.Time { return now }, slog.New(slog.DiscardHandler))
		run := ls.Incremental
		if full {
			run = ls.Full
		}
		if n, err := run(context.Background()); n != 1 || !errors.Is(err, down) {
			t.Errorf("full=%v: confirmed %d, err %v; want 1 with the scanner's error", full, n, err)
		}
		if rec, _ := st.GetTitle(context.Background(), key); rec.State != provision.Available || rec.LibraryID != "lib-1" {
			t.Errorf("full=%v: title = %s %q, want available as lib-1", full, rec.State, rec.LibraryID)
		}
	}
}

func TestLibraryScanRecordsPlayableQualityAfterCommittedConfirmation(t *testing.T) {
	ls, st, lib, _ := setupScan(t)
	sink := &testkit.QualityRecorder{}
	ls.WithQualityRecorder(quality.NewAcquisitionRecorder(sink, testkit.Logger()))
	key := provision.Key("movie:tmdb:90000603")
	if err := st.UpsertTitle(t.Context(), provision.Record{
		Key: key, State: provision.Requested, RequestedAt: now.Add(-45 * time.Minute),
		Deadline: now.Add(24 * time.Hour), Title: provision.Title{MediaType: provision.Movie, TMDBID: 90000603},
	}); err != nil {
		t.Fatal(err)
	}
	lib.items = []mediaserver.SearchResult{
		{LibraryItemID: "lib-1", Name: "Marigold Protocol", MediaType: mediaserver.Movie, TMDBID: 90000603},
	}

	if n, err := ls.Incremental(t.Context()); err != nil || n != 1 {
		t.Fatalf("Incremental = %d, %v", n, err)
	}
	got := sink.Observations()
	if len(got) != 1 || got[0].Stage != quality.StageAcquisition ||
		got[0].Outcome != quality.OutcomePlayable || got[0].Duration != 45*time.Minute {
		t.Fatalf("quality observations = %+v", got)
	}
}

// A downloading series correlates on its TVDB key (series:tvdb:<id>), proving key parity holds
// across the series-prefers-tvdb path.
func TestLibraryScan_ConfirmsSeriesByTVDB(t *testing.T) {
	ls, st, lib, _ := setupScan(t)
	key := provision.Key("series:tvdb:90081189")
	if err := st.UpsertTitle(context.Background(), provision.Record{
		Key: key, State: provision.Downloading, Deadline: now.Add(12 * time.Hour),
		Title: provision.Title{MediaType: provision.Series, TVDBID: 90081189},
	}); err != nil {
		t.Fatal(err)
	}
	lib.items = []mediaserver.SearchResult{
		{LibraryItemID: "lib-2", Name: "Copperline Foundry", MediaType: mediaserver.Series, TVDBID: 90081189},
	}

	n, err := ls.Incremental(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("confirmed %d, want 1", n)
	}
	if got := getState(t, st, key); got != provision.Available {
		t.Errorf("state = %s, want available", got)
	}
}

// The TMDB-only series scenario: a series was added TMDB-only (keyed series:tmdb:<id>, no TVDB id yet —
// the suggester/channel-add path), and its episodes land in the library, which indexes the show
// with BOTH a TVDB and a TMDB id. The scan must still confirm it available by matching on the
// item's TMDB id, even though Title.Key() prefers the item's TVDB id. Without ScanItemKeys
// probing every id, a TMDB-keyed series is stuck `requested`/`downloading` forever despite being
// present (the live bug this fixes).
func TestLibraryScan_ConfirmsTMDBSeriesWhenItemHasBothIDs(t *testing.T) {
	ls, st, lib, _ := setupScan(t)
	key := provision.Key("series:tmdb:90082728") // Snorkelsaurus, TMDB-keyed (no TVDB id on the record)
	if err := st.UpsertTitle(context.Background(), provision.Record{
		Key: key, State: provision.Requested, Deadline: now.Add(12 * time.Hour),
		Title: provision.Title{MediaType: provision.Series, TMDBID: 90082728},
	}); err != nil {
		t.Fatal(err)
	}
	// The library item carries BOTH ids (as Emby does) — Title.Key() would prefer tvdb:90353546.
	lib.items = []mediaserver.SearchResult{
		{LibraryItemID: "lib-snorkelsaurus", Name: "Snorkelsaurus", MediaType: mediaserver.Series, TMDBID: 90082728, TVDBID: 90353546},
	}

	n, err := ls.Incremental(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("confirmed %d, want 1 (TMDB-keyed series must match an item that has both ids)", n)
	}
	if got := getState(t, st, key); got != provision.Available {
		t.Errorf("state = %s, want available", got)
	}
}

// A library item that matches NO in-flight title is ignored — the scan never confirms a title
// that isn't awaiting the library.
func TestLibraryScan_IgnoresUntrackedItems(t *testing.T) {
	ls, st, lib, emit := setupScan(t)
	// One requested title (90000603) awaiting; the library reports a DIFFERENT movie (90000550).
	key := provision.Key("movie:tmdb:90000603")
	put(t, st, key, provision.Requested, 90000603, now.Add(24*time.Hour))
	lib.items = []mediaserver.SearchResult{
		{LibraryItemID: "lib-9", Name: "Lemon Tree Heist", MediaType: mediaserver.Movie, TMDBID: 90000550},
	}

	n, err := ls.Incremental(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("confirmed %d, want 0", n)
	}
	if got := getState(t, st, key); got != provision.Requested {
		t.Errorf("state = %s, want requested (unchanged)", got)
	}
	if len(emit.events) != 0 {
		t.Errorf("events = %+v, want none", emit.events)
	}
}

// A title already available (terminal) is not re-confirmed even if present in the scan — it's
// not in the in-flight set, so the scan never touches it (provision invariant 1).
func TestLibraryScan_SkipsTerminalTitles(t *testing.T) {
	ls, st, lib, emit := setupScan(t)
	key := provision.Key("movie:tmdb:90000603")
	put(t, st, key, provision.Available, 90000603, time.Time{})
	lib.items = []mediaserver.SearchResult{
		{LibraryItemID: "lib-1", Name: "Marigold Protocol", MediaType: mediaserver.Movie, TMDBID: 90000603},
	}

	n, err := ls.Incremental(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("confirmed %d, want 0", n)
	}
	if len(emit.events) != 0 {
		t.Errorf("events = %+v, want none", emit.events)
	}
}

// The full sweep confirms via AllItems the same way the incremental path does.
func TestLibraryScan_FullConfirms(t *testing.T) {
	ls, st, lib, _ := setupScan(t)
	key := provision.Key("movie:tmdb:90000603")
	put(t, st, key, provision.Requested, 90000603, now.Add(24*time.Hour))
	lib.items = []mediaserver.SearchResult{
		{LibraryItemID: "lib-1", Name: "Marigold Protocol", MediaType: mediaserver.Movie, TMDBID: 90000603},
	}

	n, err := ls.Full(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("confirmed %d, want 1", n)
	}
	if got := getState(t, st, key); got != provision.Available {
		t.Errorf("state = %s, want available", got)
	}
}

// With nothing in-flight, the scan short-circuits and confirms nothing even if the library has
// items — the common steady-state case, and it avoids a needless correlation pass.
func TestLibraryScan_NoInflightNoop(t *testing.T) {
	ls, _, lib, emit := setupScan(t)
	lib.items = []mediaserver.SearchResult{
		{LibraryItemID: "lib-1", Name: "Marigold Protocol", MediaType: mediaserver.Movie, TMDBID: 90000603},
	}
	n, err := ls.Incremental(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || len(emit.events) != 0 {
		t.Errorf("confirmed %d / %d events, want 0/0", n, len(emit.events))
	}
	if lib.calls != 0 {
		t.Error("incremental scan read the Library with no in-flight titles")
	}
}
