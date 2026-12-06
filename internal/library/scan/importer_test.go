package scan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/library/inventory"
	mp "github.com/loomarr/loomarr/internal/library/metadataprovider"
	"github.com/loomarr/loomarr/internal/library/metadataprovider/nfo"
	"github.com/loomarr/loomarr/internal/library/metadataprovider/precedence"
	"github.com/loomarr/loomarr/internal/library/scan/progress"
	"github.com/loomarr/loomarr/internal/media/header"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
)

// countingInventory counts snapshot writes on top of the real inventory.
type countingInventory struct {
	inventory.Service
	applied atomic.Int32
	// slow, when set, is how long each write takes.
	slow atomic.Int64
}

func (c *countingInventory) ApplySnapshot(ctx context.Context, s inventory.Snapshot) (inventory.ItemID, error) {
	c.applied.Add(1)
	time.Sleep(time.Duration(c.slow.Load()))
	return c.Service.ApplySnapshot(ctx, s)
}

// fakeLister is an arr's whole library. It counts listings and single-item reads; fetchErr fails
// the reads.
type fakeLister struct {
	records  []mp.Record
	err      error
	fetchErr error
	lists    int
	fetches  int
}

func (l *fakeLister) List(context.Context) ([]mp.Record, error) {
	l.lists++
	return l.records, l.err
}

func (l *fakeLister) Fetch(_ context.Context, ref mp.Ref) (mp.Record, error) {
	l.fetches++
	if l.fetchErr != nil {
		return mp.Record{}, l.fetchErr
	}
	for _, rec := range l.records {
		if rec.Kind == ref.Kind && slices.Contains(rec.IDs, ref.ID) {
			return rec, nil
		}
	}
	return mp.Record{}, mp.ErrNotFound
}

type harness struct {
	t      *testing.T
	root   string
	st     store.Store
	inv    *countingInventory
	im     *Importer
	reads  atomic.Int32
	busy   atomic.Int32
	enable atomic.Bool
}

func newHarness(t *testing.T, managers ...Manager) *harness {
	t.Helper()
	return newHarnessIn(t, t.TempDir(), managers...)
}

// newHarnessIn is newHarness with its root at root, made if it is not there: a root named as a
// shelf ("…/TV") is read as one.
func newHarnessIn(t *testing.T, root string, managers ...Manager) *harness {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, root: root, st: openStore(t)}
	h.enable.Store(true)
	h.inv = &countingInventory{Service: inventory.New(h.st)}
	resolver, err := precedence.New("US")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.AddLibraryRoot(context.Background(), librarystore.LibraryRootCheck{Path: h.root, Readable: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.im = &Importer{
		Store: h.st, Inventory: h.inv, Disk: fakeDisk{readable: map[string]bool{h.root: true}},
		Managers: func() []Manager { return managers },
		NFO:      nfo.New(), Resolver: resolver, Keys: fakeCatalogKeys,
		Header: func(_ context.Context, path string) (header.Header, error) {
			h.reads.Add(1)
			return header.Header{Container: "matroska,webm", DurationMillis: 1_320_000, Streams: []inventory.Stream{
				{Index: 0, Kind: inventory.StreamVideo, Codec: "h264", Width: 1920, Height: 1080},
				{Index: 1, Kind: inventory.StreamAudio, Codec: "aac", Channels: 2, Language: "eng"},
			}}, nil
		},
		Busy:    func() bool { return h.busy.Add(-1) >= 0 },
		Enabled: h.enable.Load,
		Poll:    time.Millisecond,
		Tracker: progress.NewTracker(nil, nil),
	}
	return h
}

// paused reports whether the import shows a pause for watching.
func (h *harness) paused() bool { return h.im.Tracker.Snapshot(time.Now()).Paused }

func (h *harness) file(rel string, size int) string {
	h.t.Helper()
	p := filepath.Join(h.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *harness) run() {
	h.t.Helper()
	if err := h.im.Run(context.Background()); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) item(origin inventory.OriginKey) inventory.Item {
	h.t.Helper()
	item, ok, err := h.inv.Item(context.Background(), inventory.ItemRef{Origin: &origin})
	if err != nil || !ok {
		h.t.Fatalf("item %v: ok=%v err=%v", origin, ok, err)
	}
	return item
}

func (h *harness) origin(item inventory.Item, key inventory.OriginKey) inventory.ItemOrigin {
	h.t.Helper()
	for _, o := range item.Origins {
		if o.Key == key {
			return o
		}
	}
	h.t.Fatalf("origin %v not on item", key)
	return inventory.ItemOrigin{}
}

// fileRow is the library_files row the last pass left for path.
func (h *harness) fileRow(path string) librarystore.LibraryFile {
	h.t.Helper()
	rows, err := h.st.LibraryFiles(context.Background(), h.root)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, r := range rows {
		if r.Path == path {
			return r
		}
	}
	h.t.Fatalf("no file row for %s", path)
	return librarystore.LibraryFile{}
}

func hasID(ids []inventory.ExternalID, ns, value string) bool {
	for _, id := range ids {
		if id.Namespace == ns && id.Value == value {
			return true
		}
	}
	return false
}

// A pass writes each media file once, with its identity from its names and its header facts; a
// second pass over unchanged files opens nothing and writes nothing.
func TestImportWritesOnceAndSkipsUnchanged(t *testing.T) {
	h := newHarness(t)
	h.file("Alpha Movie (2001) {tmdb-90000603}/Alpha Movie (2001).mkv", 10)
	h.file("Alpha Movie (2001) {tmdb-90000603}/Alpha Movie (2001)-trailer.mkv", 4)
	h.file("Bravo Show {tvdb-90081189}/Season 01/Bravo Show S01E02.mkv", 12)
	h.file("Bravo Show {tvdb-90081189}/Season 01/Bravo Show S01E03-E04.mkv", 12)
	h.run()

	movie := h.item(fileOrigin(h.root, "Alpha Movie (2001) {tmdb-90000603}/Alpha Movie (2001).mkv"))
	if movie.Kind != kindMovie || !hasID(movie.ExternalIDs, "tmdb", "90000603") {
		t.Fatalf("movie = %+v", movie)
	}
	if len(movie.Sources) != 1 || movie.Sources[0].Origins[0].Observation.Coverage["streams"] != inventory.CoveragePresent {
		t.Fatalf("movie sources = %+v", movie.Sources)
	}
	if got := movie.Sources[0].Origins[0].Observation.Facts.DurationMillis; got != 1_320_000 {
		t.Errorf("duration = %d", got)
	}

	episode := h.item(fileOrigin(h.root, "Bravo Show {tvdb-90081189}/Season 01/Bravo Show S01E03-E04.mkv"))
	facts := h.origin(episode, fileOrigin(h.root, "Bravo Show {tvdb-90081189}/Season 01/Bravo Show S01E03-E04.mkv")).Observation.Facts
	if episode.Kind != kindEpisode || facts.SeasonNumber != 1 || facts.EpisodeNumber != 3 || facts.EpisodeEnd != 4 {
		t.Fatalf("episode = %+v %+v", episode.Kind, facts)
	}
	if len(facts.Relationships) != 1 || facts.Relationships[0].ExternalID != "tvdb:90081189" {
		t.Errorf("episode relationships = %+v", facts.Relationships)
	}
	series := h.item(seriesOrigin(h.root, "Bravo Show {tvdb-90081189}"))
	if series.Kind != kindSeries || !hasID(series.ExternalIDs, "tvdb", "90081189") {
		t.Errorf("series = %+v", series)
	}
	// The trailer is no title: nothing is written for it and its header is never read.
	trailer := fileOrigin(h.root, "Alpha Movie (2001) {tmdb-90000603}/Alpha Movie (2001)-trailer.mkv")
	if _, ok, err := h.inv.Item(context.Background(), inventory.ItemRef{Origin: &trailer}); err != nil || ok {
		t.Errorf("trailer written: ok=%v err=%v", ok, err)
	}
	if h.reads.Load() != 3 {
		t.Errorf("header reads = %d, want 3", h.reads.Load())
	}

	h.inv.applied.Store(0)
	h.reads.Store(0)
	h.run()
	if h.inv.applied.Load() != 0 || h.reads.Load() != 0 {
		t.Errorf("unchanged pass: %d writes, %d reads", h.inv.applied.Load(), h.reads.Load())
	}

	// New bytes are a new revision: written and read again.
	time.Sleep(10 * time.Millisecond)
	h.file("Alpha Movie (2001) {tmdb-90000603}/Alpha Movie (2001).mkv", 11)
	h.run()
	if h.reads.Load() != 1 {
		t.Errorf("changed file reads = %d, want 1", h.reads.Load())
	}
}

// Library → Items lists the movie and the series a pass wrote, with the series counting its
// episodes and a skipped trailer counting toward nothing; once headers are read nothing is getting
// ready.
// Each pass records whether a root held anything, so a share that comes unmounted (its mount point
// left empty) shows on the folder's card, and one mounted again clears it.
func TestImportRecordsAnEmptyRoot(t *testing.T) {
	h := newHarness(t)
	h.im.Disk = OSDisk{}
	changed := 0
	h.im.RootsChanged = func() { changed++ }
	empty := func() bool {
		all, err := h.st.LibraryRoots(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return StatusOf(all).Empty == 1
	}

	h.run()
	if !empty() {
		t.Fatal("a pass over an empty root did not record it as empty")
	}
	h.file("Movies/Golf (2013)/Golf (2013).mkv", 10)
	h.run()
	if empty() {
		t.Fatal("a pass over a root with a film in it still records it as empty")
	}
	// The harness's root was recorded readable and not empty, so both passes changed it, and the
	// folders' screen heard each; a pass that changes nothing says nothing.
	h.run()
	if changed != 2 {
		t.Fatalf("RootsChanged heard %d changes, want 2 (emptied, filled)", changed)
	}
}

func TestImportListsMoviesAndSeries(t *testing.T) {
	h := newHarness(t)
	h.file("Alpha Movie (2001) {tmdb-90000603}/Alpha Movie (2001).mkv", 10)
	h.file("Alpha Movie (2001) {tmdb-90000603}/Alpha Movie (2001)-trailer.mkv", 4)
	h.file("Bravo Show {tvdb-90081189}/Season 01/Bravo Show S01E02.mkv", 12)
	h.file("Bravo Show {tvdb-90081189}/Season 01/Bravo Show S01E03.mkv", 12)
	h.run()

	page, err := h.st.ListLibraryItems(context.Background(), librarystore.LibraryItemQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 {
		t.Fatalf("items = %+v, want the movie and the series", page.Items)
	}
	movie := h.item(fileOrigin(h.root, "Alpha Movie (2001) {tmdb-90000603}/Alpha Movie (2001).mkv"))
	series := h.item(seriesOrigin(h.root, "Bravo Show {tvdb-90081189}"))
	got := map[string]librarystore.LibraryItemSummary{}
	for _, it := range page.Items {
		got[it.ID] = it
	}
	if m := got[string(movie.ID)]; m.Kind != "movie" || m.Name == "" || m.Files != 1 || m.Pending != 0 {
		t.Errorf("movie row = %+v", m)
	}
	if s := got[string(series.ID)]; s.Kind != "series" || s.Name != "Bravo Show" || s.Files != 2 || s.Pending != 0 {
		t.Errorf("series row = %+v", s)
	}

	// A row written before items were listed has no item: the next pass writes it again.
	rows, err := h.st.LibraryFiles(context.Background(), h.root)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		rows[i].ItemID, rows[i].SeriesID = "", ""
	}
	if err := h.st.SaveLibraryFiles(context.Background(), rows); err != nil {
		t.Fatal(err)
	}
	h.run()
	if again, err := h.st.ListLibraryItems(context.Background(), librarystore.LibraryItemQuery{}); err != nil || again.Total != 2 {
		t.Fatalf("after relinking = %+v, %v", again, err)
	}
}

// Episodes loose at a root's top, or in a season folder there, are the shows their names give: two
// shows' loose episodes are two named shows, each episode linked to its own, and "Season 1" names
// none.
func TestImportLooseEpisodesAreTheShowsTheirNamesGive(t *testing.T) {
	h := newHarness(t)
	h.file("Charlie.Show.S01E01.mkv", 12)
	h.file("Season 1/Charlie.Show.S01E02.mkv", 12)
	h.file("Delta Show - S02E01.mkv", 12)
	h.run()

	page, err := h.st.ListLibraryItems(context.Background(), librarystore.LibraryItemQuery{})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]int{}
	for _, it := range page.Items {
		if it.Kind == "series" {
			names[it.Name] = it.Files
		}
	}
	if len(names) != 2 || names["Charlie Show"] != 2 || names["Delta Show"] != 1 {
		t.Fatalf("shows = %v, want Charlie Show with 2 files and Delta Show with 1", names)
	}
	rows, err := h.st.LibraryFiles(context.Background(), h.root)
	if err != nil {
		t.Fatal(err)
	}
	charlie := h.item(seriesOrigin(h.root, "Charlie Show"))
	for _, row := range rows {
		if strings.HasPrefix(filepath.Base(row.Path), "Charlie") && row.SeriesID != string(charlie.ID) {
			t.Errorf("%s series = %q, want %q", row.Path, row.SeriesID, charlie.ID)
		}
	}
}

// A multi-episode file is one item that carries every episode's own ids, so a catalog that keys the
// file by any of its episodes finds it: from Sonarr's episode records, or an NFO's further
// episodedetails when no arr manages the show.
func TestImportMultiEpisodeFileCarriesEveryEpisodeID(t *testing.T) {
	sonarr := &fakeLister{}
	h := newHarness(t, Manager{Authority: "sonarr", Lister: sonarr})
	ctx := context.Background()
	if err := h.st.RecordLibraryRootDiscovery(ctx, librarystore.LibraryRootDiscovery{
		Found: []librarystore.LibraryRootPath{{Authority: "sonarr", AuthorityPath: "/tv", RootPath: h.root}}, Complete: []string{"sonarr"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	managedRel := "Echo Show/Season 01/Echo Show S01E03-E04.mkv"
	h.file(managedRel, 10)
	episode := func(n int, tvdb string) mp.Record {
		return mp.Record{
			Source: mp.Source{Provider: mp.IDSonarr, Basis: mp.BasisManager}, Kind: mp.KindEpisode,
			IDs:       []mp.ExternalID{{Namespace: mp.NamespaceTVDB, Value: tvdb}},
			Numbering: &mp.Numbering{Season: 1, Episode: n},
			Files:     []mp.FileRef{{Path: "/tv/" + managedRel}},
		}
	}
	sonarr.records = []mp.Record{{
		Source: mp.Source{Provider: mp.IDSonarr, Basis: mp.BasisManager}, Kind: mp.KindSeries,
		IDs:      []mp.ExternalID{{Namespace: mp.NamespaceTVDB, Value: "90081190"}},
		Children: []mp.Record{episode(3, "90090103"), episode(4, "90090104")},
	}}

	sidecarRel := "Foxtrot Show/Season 02/Foxtrot Show S02E05-E06.mkv"
	h.file(sidecarRel, 10)
	doc := `<episodedetails><title>Part One</title><season>2</season><episode>5</episode>` +
		`<uniqueid type="tvdb" default="true">90090205</uniqueid></episodedetails>` +
		`<episodedetails><title>Part Two</title><season>2</season><episode>6</episode>` +
		`<uniqueid type="tvdb" default="true">90090206</uniqueid></episodedetails>`
	if err := os.WriteFile(filepath.Join(h.root, "Foxtrot Show", "Season 02", "Foxtrot Show S02E05-E06.nfo"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	h.run()

	for _, tc := range []struct {
		rel         string
		first, last string
		from, to    int
	}{
		{managedRel, "90090103", "90090104", 3, 4},
		{sidecarRel, "90090205", "90090206", 5, 6},
	} {
		origin := fileOrigin(h.root, tc.rel)
		item := h.item(origin)
		if !hasID(item.ExternalIDs, "tvdb", tc.first) || !hasID(item.ExternalIDs, "tvdb", tc.last) {
			t.Errorf("%s ids = %+v, want both episodes' %s and %s", tc.rel, item.ExternalIDs, tc.first, tc.last)
		}
		facts := h.origin(item, origin).Observation.Facts
		if facts.EpisodeNumber != tc.from || facts.EpisodeEnd != tc.to {
			t.Errorf("%s numbering = E%d-E%d, want E%d-E%d", tc.rel, facts.EpisodeNumber, facts.EpisodeEnd, tc.from, tc.to)
		}
	}
}

// A changed NFO rewrites the item without reading the header again; its ids join the item.
func TestImportSidecarChangeRewritesIdentityOnly(t *testing.T) {
	h := newHarness(t)
	h.file("Charlie/Charlie.mkv", 10)
	h.run()
	origin := fileOrigin(h.root, "Charlie/Charlie.mkv")
	if ids := h.item(origin).ExternalIDs; len(ids) != 0 {
		t.Fatalf("ids before sidecar = %+v", ids)
	}

	nfoPath := filepath.Join(h.root, "Charlie", "Charlie.nfo")
	doc := `<movie><title>Charlie Feature</title><uniqueid type="tmdb" default="true">90000611</uniqueid></movie>`
	if err := os.WriteFile(nfoPath, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	h.reads.Store(0)
	h.run()
	item := h.item(origin)
	if !hasID(item.ExternalIDs, "tmdb", "90000611") || h.origin(item, origin).Observation.Facts.Name != "Charlie Feature" {
		t.Fatalf("item after sidecar = %+v", item)
	}
	if h.reads.Load() != 0 {
		t.Errorf("identity-only change read %d headers", h.reads.Load())
	}
	if item.Sources[0].Origins[0].Observation.Coverage["streams"] != inventory.CoveragePresent {
		t.Errorf("identity rewrite dropped header facts: %+v", item.Sources[0].Origins[0].Observation.Coverage)
	}
}

// A folder reached through a symlink that sorts first is recorded under its real path (#3227): a
// full walk, a folder pass naming the real folder, and another full walk leave one row per file,
// never marked missing. A video link to a video inside the root is the target, not a second file.
func TestImportSymlinkedFolderKeepsOnePath(t *testing.T) {
	h := newHarness(t)
	h.file("Z-Real/Zulu.mkv", 10)
	h.file("Movie/Movie.mkv", 12)
	if err := os.Symlink(filepath.Join(h.root, "Z-Real"), filepath.Join(h.root, "A-Link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(h.root, "Movie", "Movie.mkv"), filepath.Join(h.root, "Movie Link.mkv")); err != nil {
		t.Fatal(err)
	}
	check := func(step string) {
		t.Helper()
		rows, err := h.st.LibraryFiles(context.Background(), h.root)
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, r := range rows {
			if !r.MissingAt.IsZero() {
				t.Errorf("%s: %s marked missing", step, r.Path)
			}
			paths = append(paths, r.Path)
		}
		slices.Sort(paths)
		want := []string{filepath.Join(h.root, "Movie", "Movie.mkv"), filepath.Join(h.root, "Z-Real", "Zulu.mkv")}
		if !slices.Equal(paths, want) {
			t.Fatalf("%s: rows %v, want %v", step, paths, want)
		}
	}
	h.run()
	check("full walk")
	if err := h.im.RunFolders(context.Background(), h.root, []string{filepath.Join(h.root, "Z-Real")}); err != nil {
		t.Fatal(err)
	}
	check("folder pass on the real folder")
	if err := h.im.RunFolders(context.Background(), h.root, []string{filepath.Join(h.root, "A-Link")}); err != nil {
		t.Fatal(err)
	}
	check("folder pass on the link")
	h.run()
	check("second full walk")
}

// A show's own tvshow.nfo is part of each episode's identity (#3226): giving it a TMDB id grounds
// the show on the next pass, a full walk or a folder pass over one season, with no episode file
// touched and no header read again. The folder pass knows the other season only from its row, and
// still reads the show's folder for the season it walks.
func TestImportSeriesNFOChangeRewritesTheShow(t *testing.T) {
	for _, pass := range []string{"full", "season folder"} {
		t.Run(pass, func(t *testing.T) {
			h := newHarness(t)
			h.file("Example Show (2001)/Season 1/Example Show S01E01.mkv", 10)
			h.file("Example Show (2001)/Season 2/Example Show S02E01.mkv", 10)
			h.run()
			origin := seriesOrigin(h.root, "Example Show (2001)")
			if ids := h.item(origin).ExternalIDs; len(ids) != 0 {
				t.Fatalf("show ids before tvshow.nfo = %+v", ids)
			}

			doc := `<tvshow><title>Example Show</title><uniqueid type="tmdb" default="true">90000621</uniqueid></tvshow>`
			if err := os.WriteFile(filepath.Join(h.root, "Example Show (2001)", "tvshow.nfo"), []byte(doc), 0o644); err != nil {
				t.Fatal(err)
			}
			h.reads.Store(0)
			if pass == "full" {
				h.run()
			} else if err := h.im.RunFolders(context.Background(), h.root,
				[]string{filepath.Join(h.root, "Example Show (2001)", "Season 1")}); err != nil {
				t.Fatal(err)
			}
			if item := h.item(origin); !hasID(item.ExternalIDs, "tmdb", "90000621") {
				t.Fatalf("show after tvshow.nfo = %+v", item)
			}
			if h.reads.Load() != 0 {
				t.Errorf("a tvshow.nfo change read %d headers", h.reads.Load())
			}
		})
	}
}

// An arr connected after the folders were set up has none of its folders recorded: the next full
// pass asks for them first, so its files meet its records without anyone pressing "Check again".
// Once they are recorded it does not ask again, and an arr with no connection is never asked.
func TestImportAsksForANewlyConnectedArrsFolders(t *testing.T) {
	radarr := &fakeLister{records: []mp.Record{{
		Source: mp.Source{Provider: mp.IDRadarr, Basis: mp.BasisManager}, Kind: mp.KindMovie,
		IDs:   []mp.ExternalID{{Namespace: mp.NamespaceTMDB, Value: "90000613"}},
		Files: []mp.FileRef{{Path: "/movies/Echo (2001)/Echo.mkv"}},
	}}}
	h := newHarness(t,
		Manager{Authority: "radarr", Lister: radarr, Address: func() string { return "http://radarr.invalid" }},
		Manager{Authority: "sonarr", Lister: &fakeLister{}, Address: func() string { return "" }},
	)
	h.file("Echo (2001)/Echo.mkv", 10)
	var asked int
	h.im.Discover = func(ctx context.Context) error {
		asked++
		return h.st.RecordLibraryRootDiscovery(ctx, librarystore.LibraryRootDiscovery{
			Found: []librarystore.LibraryRootPath{{Authority: "radarr", AuthorityPath: "/movies", RootPath: h.root}}, Complete: []string{"radarr"},
		}, time.Now())
	}
	h.run()
	if item := h.item(fileOrigin(h.root, "Echo (2001)/Echo.mkv")); asked != 1 || !hasID(item.ExternalIDs, "tmdb", "90000613") {
		t.Fatalf("asked %d times, ids %+v; want one ask and Radarr's identity", asked, item.ExternalIDs)
	}
	h.run()
	if asked != 1 {
		t.Errorf("asked %d times; an arr whose folders are recorded is not asked again", asked)
	}
}

// Two episodes whose NFOs carry one TVDB id, one of them copied beside the wrong file, are two
// titles at their own numbers, not one with an extra copy to remove; a second copy of an episode
// is still one title.
func TestEpisodesSharingAnNFOsIDStayApart(t *testing.T) {
	h := newHarness(t)
	dir := "Iron Works/Season 02/"
	for _, name := range []string{"Iron Works - S02E06 - Cathedrals", "Iron Works - S02E18 - Tunnels", "Iron Works - S02E06 - Cathedrals 720p"} {
		h.file(dir+name+".mkv", 10)
		episode := strings.TrimPrefix(name[len("Iron Works - S02E"):len("Iron Works - S02E06")], "0")
		doc := `<episodedetails><title>Tunnels</title><season>2</season><episode>` + episode +
			`</episode><uniqueid type="tvdb" default="true">90090906</uniqueid></episodedetails>`
		if err := os.WriteFile(filepath.Join(h.root, filepath.FromSlash(dir+name+".nfo")), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h.run()
	item := func(name string) inventory.Item { return h.item(fileOrigin(h.root, dir+name+".mkv")) }
	sixth, eighteenth := item("Iron Works - S02E06 - Cathedrals"), item("Iron Works - S02E18 - Tunnels")
	if sixth.ID == eighteenth.ID {
		t.Fatal("the 6th and the 18th are one title")
	}
	if got := item("Iron Works - S02E06 - Cathedrals 720p").ID; got != sixth.ID {
		t.Fatalf("the 6th's second copy is %q, want the 6th's title %q", got, sixth.ID)
	}
}

// An NFO read in full gives the title its tags, audience score and people; an older scraper's
// bare <id> grounds it (decision 59).
func TestImportReadsTheWholeNFO(t *testing.T) {
	h := newHarness(t)
	h.file("Delta/Delta.mkv", 10)
	doc := `<movie><title>Delta Feature</title><id>90000612</id><tag>Heist</tag>` +
		`<ratings><rating name="imdb" max="10" default="true"><value>6.8</value></rating></ratings>` +
		`<actor><name>Invented Lead</name><role>The Planner</role><order>0</order></actor>` +
		`<director>Invented Director</director></movie>`
	if err := os.WriteFile(filepath.Join(h.root, "Delta", "Delta.nfo"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	h.run()
	origin := fileOrigin(h.root, "Delta/Delta.mkv")
	item := h.item(origin)
	facts := h.origin(item, origin).Observation.Facts
	wantPeople := []inventory.Person{{Name: "Invented Lead", Role: "actor", Character: "The Planner"},
		{Name: "Invented Director", Role: "director"}}
	if !hasID(item.ExternalIDs, "tmdb", "90000612") || !reflect.DeepEqual(facts.Tags, []string{"Heist"}) ||
		facts.CommunityScore != 6.8 || !reflect.DeepEqual(facts.People, wantPeople) {
		t.Fatalf("ids %+v, tags %v, score %v, people %+v", item.ExternalIDs, facts.Tags, facts.CommunityScore, facts.People)
	}
}

// An arr's file is identified by the arr, through the path map; an arr that fails to list leaves
// the last identity in place rather than demoting the file.
func TestImportArrIdentityThroughPathMap(t *testing.T) {
	radarr := &fakeLister{}
	h := newHarness(t, Manager{Authority: "radarr", Lister: radarr})
	h.file("Delta (1999)/Delta.mkv", 10)
	ctx := context.Background()
	if err := h.st.RecordLibraryRootDiscovery(ctx, librarystore.LibraryRootDiscovery{
		Found: []librarystore.LibraryRootPath{{Authority: "radarr", AuthorityPath: "/movies", RootPath: h.root}}, Complete: []string{"radarr"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	radarr.records = []mp.Record{{
		Source: mp.Source{Provider: mp.IDRadarr, Basis: mp.BasisManager}, Kind: mp.KindMovie,
		IDs:         []mp.ExternalID{{Namespace: mp.NamespaceTMDB, Value: "90000612"}},
		Files:       []mp.FileRef{{Path: "/movies/Delta (1999)/Delta.mkv"}},
		Descriptive: &mp.Descriptive{Title: "Delta", Year: 1999},
		Page:        "http://radarr.invalid/movie/90000612",
	}}
	h.run()
	origin := fileOrigin(h.root, "Delta (1999)/Delta.mkv")
	item := h.item(origin)
	if !hasID(item.ExternalIDs, "tmdb", "90000612") {
		t.Fatalf("arr identity = %+v", item.ExternalIDs)
	}
	// Radarr decides what it is, and "Wrong title?" opens its page there.
	listed, err := h.st.LibraryItem(ctx, string(item.ID))
	if err != nil {
		t.Fatal(err)
	}
	want := librarystore.LibraryMatch{Basis: "manager", App: "radarr", Page: "http://radarr.invalid/movie/90000612"}
	if listed.Match != want {
		t.Fatalf("match = %+v, want %+v", listed.Match, want)
	}

	radarr.err = errors.New("radarr is down")
	radarr.records = nil
	h.inv.applied.Store(0)
	h.run()
	if h.inv.applied.Load() != 0 {
		t.Errorf("arr outage rewrote %d items", h.inv.applied.Load())
	}
	if !h.im.Progress().ArrIncomplete {
		t.Error("progress does not report the arr outage")
	}
}

// A file whose name is not UTF-8 can't be kept, but it is not lost in silence: the pass lists it,
// as near its name as text allows, for the maintainer to rename. A pass over another folder keeps
// it listed; one over its own folder, once it is renamed, drops it.
func TestANameThatIsNotUTF8IsListed(t *testing.T) {
	if err := os.WriteFile(filepath.Join(t.TempDir(), "\xe9"), nil, 0o600); errors.Is(err, syscall.EILSEQ) {
		t.Skip("the filesystem refuses a name that is not UTF-8 (APFS)")
	}
	h := newHarness(t)
	h.file("Movies/Kettle Bay (2001).mkv", 5)
	bad := h.file("Movies/Ferrow Lane (1999)/Ferrow \xe9t\xe9 (1999).mkv", 5)
	h.file("Other/Ashgrove (2015).mkv", 5)
	h.run()
	want := "Movies/Ferrow Lane (1999)/Ferrow �t� (1999).mkv"
	if r := h.im.Progress().Roots; len(r) != 1 || !slices.Equal(r[0].Unreadable, []string{want}) {
		t.Fatalf("roots = %+v, want the name listed", r)
	}
	if err := h.im.RunFolders(context.Background(), h.root, []string{filepath.Join(h.root, "Other")}); err != nil {
		t.Fatal(err)
	}
	if r := h.im.Progress().Roots; !slices.Equal(r[0].Unreadable, []string{want}) {
		t.Fatalf("after a pass over another folder = %+v, want the name still listed", r[0].Unreadable)
	}
	if err := os.Rename(bad, filepath.Join(filepath.Dir(bad), "Ferrow Lane (1999).mkv")); err != nil {
		t.Fatal(err)
	}
	if err := h.im.RunFolders(context.Background(), h.root, []string{filepath.Dir(bad)}); err != nil {
		t.Fatal(err)
	}
	if r := h.im.Progress().Roots; len(r[0].Unreadable) != 0 {
		t.Fatalf("after renaming = %+v, want none listed", r[0].Unreadable)
	}
}

// A file that comes back as it went, its size and time unchanged (a drive plugged back in after
// its titles were let go), is present again at once and not opened again: its header is the one
// read before. One that comes back changed is read again.
func TestAFileBackAsItWentIsNotReadAgain(t *testing.T) {
	h := newHarness(t)
	var paths []string
	for i := range 20 {
		paths = append(paths, h.file("Show/Season 1/Show S01E"+twoDigits(i+1)+".mkv", 5))
	}
	h.run()
	aside := filepath.Join(t.TempDir(), "aside")
	for _, p := range paths[:2] {
		if err := os.Rename(p, aside+filepath.Base(p)); err != nil {
			t.Fatal(err)
		}
	}
	h.run()
	gone := fileOrigin(h.root, "Show/Season 1/Show S01E01.mkv")
	if o := h.origin(h.item(gone), gone); o.MissingAt.IsZero() {
		t.Fatal("the removal was not applied")
	}
	reads := h.reads.Load()
	for _, p := range paths[:2] {
		if err := os.Rename(aside+filepath.Base(p), p); err != nil {
			t.Fatal(err)
		}
	}
	// The second comes back with other bytes.
	if err := os.WriteFile(paths[1], make([]byte, 6), 0o644); err != nil {
		t.Fatal(err)
	}
	h.run()
	if o := h.origin(h.item(gone), gone); !o.MissingAt.IsZero() {
		t.Fatal("the file that came back is still missing")
	}
	if row := h.fileRow(paths[0]); row.Header != librarystore.LibraryHeaderRead || !row.MissingAt.IsZero() {
		t.Errorf("returned file = %+v, want present with its header read", row)
	}
	if got := h.reads.Load() - reads; got != 1 {
		t.Errorf("headers read = %d, want only the changed file's", got)
	}
}

// A walk that would remove more than a tenth of a root's files is held; confirming applies it.
// A small removal applies at once.
func TestImportRemovalGuard(t *testing.T) {
	h := newHarness(t)
	var paths []string
	for i := range 20 {
		paths = append(paths, h.file("Show/Season 1/Show S01E"+twoDigits(i+1)+".mkv", 5))
	}
	h.run()

	if err := os.Remove(paths[0]); err != nil {
		t.Fatal(err)
	}
	h.run()
	gone := fileOrigin(h.root, "Show/Season 1/Show S01E01.mkv")
	if o := h.origin(h.item(gone), gone); o.MissingAt.IsZero() {
		t.Fatal("a 1-in-20 removal was not applied")
	}

	for _, p := range paths[1:6] {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	h.run()
	held := fileOrigin(h.root, "Show/Season 1/Show S01E02.mkv")
	if o := h.origin(h.item(held), held); !o.MissingAt.IsZero() {
		t.Fatal("a 5-in-19 removal was applied without confirmation")
	}
	if r := h.im.Progress().Roots; len(r) != 1 || r[0].State != RootHeld || r[0].Held != 5 {
		t.Fatalf("roots = %+v", r)
	}
	counts, err := h.st.LibraryFileCounts(context.Background())
	if err != nil || len(counts.Held) != 1 || counts.Held[0].Count != 5 || counts.Held[0].Kind != "episode" {
		t.Fatalf("counts = %+v, %v", counts, err)
	}

	lib := &Library{Scanner: NewScanner(h.im, 0)}
	if err := lib.ConfirmRemovals(context.Background(), h.root); err != nil {
		t.Fatal(err)
	}
	h.run() // the pass the confirmation asked for
	if o := h.origin(h.item(held), held); o.MissingAt.IsZero() {
		t.Error("confirmed removal not applied")
	}
	kept := fileOrigin(h.root, "Show/Season 1/Show S01E10.mkv")
	if o := h.origin(h.item(kept), kept); !o.MissingAt.IsZero() {
		t.Error("a present file was marked missing")
	}
	if err := lib.ConfirmRemovals(context.Background(), h.root); !errors.Is(err, ErrNothingHeld) {
		t.Errorf("second confirm = %v", err)
	}
}

// A folder that can't be read keeps what it holds, but a file deleted from elsewhere in the root is
// still marked missing: one locked folder doesn't freeze the whole root's removals.
func TestAnUnreadableFolderHoldsOnlyItself(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	h := newHarness(t)
	h.file("Echo/Echo.mkv", 10)
	h.file("Foxtrot/Foxtrot.mkv", 10)
	h.file("Golf/Golf.mkv", 10)
	h.file("Hotel Show/Season 1/Hotel Show S01E01.mkv", 10)
	// Enough else stays that one removal is under the share a pass holds for confirmation.
	for i := range 10 {
		name := fmt.Sprintf("India %d", i)
		h.file(name+"/"+name+".mkv", 10)
	}
	h.run()
	locked := []string{filepath.Join(h.root, "Foxtrot"), filepath.Join(h.root, "Hotel Show", "Season 1")}
	for _, dir := range locked {
		if err := os.Chmod(dir, 0o000); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, dir := range locked {
			_ = os.Chmod(dir, 0o755)
		}
	})
	if err := os.Remove(filepath.Join(h.root, "Golf", "Golf.mkv")); err != nil {
		t.Fatal(err)
	}
	h.run()
	gone := fileOrigin(h.root, "Golf/Golf.mkv")
	if o := h.origin(h.item(gone), gone); o.MissingAt.IsZero() {
		t.Error("a file deleted outside the unreadable folder was not marked missing")
	}
	for _, rel := range []string{"Echo/Echo.mkv", "Foxtrot/Foxtrot.mkv", "Hotel Show/Season 1/Hotel Show S01E01.mkv"} {
		origin := fileOrigin(h.root, rel)
		if o := h.origin(h.item(origin), origin); !o.MissingAt.IsZero() {
			t.Errorf("%s was marked missing", rel)
		}
	}
	series := seriesOrigin(h.root, "Hotel Show")
	if o := h.origin(h.item(series), series); !o.MissingAt.IsZero() {
		t.Error("the series whose season can't be read was marked unseen")
	}
	if r := h.im.Progress().Roots; r[0].State != RootIncomplete {
		t.Errorf("state = %s", r[0].State)
	}
}

// Problem files that are gone never count toward a hold: clearing out disc images the maintainer
// couldn't play anyway leaves one deleted movie under the share a pass holds, so it goes missing.
func TestGoneProblemFilesDontHoldARemoval(t *testing.T) {
	h := newHarness(t)
	for i := range 20 {
		name := fmt.Sprintf("Juliet %02d", i)
		h.file(name+"/"+name+".mkv", 10)
	}
	for i := range 15 {
		h.file(fmt.Sprintf("Discs/Kilo %02d.iso", i), 10)
	}
	h.run()
	for i := range 15 {
		if err := os.Remove(filepath.Join(h.root, "Discs", fmt.Sprintf("Kilo %02d.iso", i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(h.root, "Juliet 00", "Juliet 00.mkv")); err != nil {
		t.Fatal(err)
	}
	h.run()
	gone := fileOrigin(h.root, "Juliet 00/Juliet 00.mkv")
	if o := h.origin(h.item(gone), gone); o.MissingAt.IsZero() {
		t.Error("one deleted movie in 20 was held because 15 disc images went with it")
	}
	if r := h.im.Progress().Roots; r[0].State == RootHeld {
		t.Errorf("roots = %+v, want nothing held", r)
	}
}

// An unreadable root is an incomplete scan: nothing under it is marked missing.
func TestImportUnreadableRootMarksNothing(t *testing.T) {
	h := newHarness(t)
	var heard []bool
	h.im.RootReadability = func(_ context.Context, root string, readable bool) {
		if root != h.root {
			t.Errorf("heard about %s", root)
		}
		heard = append(heard, readable)
	}
	h.file("Echo/Echo.mkv", 10)
	h.run()
	disk := h.im.Disk
	h.im.Disk = fakeDisk{}
	if err := os.Remove(filepath.Join(h.root, "Echo", "Echo.mkv")); err != nil {
		t.Fatal(err)
	}
	h.run()
	h.run() // still offline: heard once, not per pass
	origin := fileOrigin(h.root, "Echo/Echo.mkv")
	if o := h.origin(h.item(origin), origin); !o.MissingAt.IsZero() {
		t.Error("unreadable root marked a file missing")
	}
	if r := h.im.Progress().Roots; r[0].State != RootUnreadable {
		t.Errorf("state = %s", r[0].State)
	}
	if roots, _ := h.st.LibraryRoots(context.Background()); roots.Roots[0].Readable {
		t.Error("the status strip still reads the offline root as readable")
	}
	h.im.Disk = disk
	h.run()
	if !slices.Equal(heard, []bool{false, true}) {
		t.Errorf("heard %v, want offline then back", heard)
	}
}

// Header reads wait while playout is live, and the kill switch stops a pass before it starts.
func TestImportYieldsAndKillSwitch(t *testing.T) {
	h := newHarness(t)
	h.file("Foxtrot/Foxtrot.mkv", 10)
	h.busy.Store(3)
	h.run()
	if h.reads.Load() != 1 || h.busy.Load() >= 0 {
		t.Fatalf("reads = %d, busy polls left = %d", h.reads.Load(), h.busy.Load())
	}

	h.enable.Store(false)
	h.file("Golf/Golf.mkv", 10)
	h.inv.applied.Store(0)
	h.run()
	if h.inv.applied.Load() != 0 {
		t.Error("a disabled scanner wrote")
	}
}

// Releasing a root forgets its files and marks them unseen.
func TestImportReleasedRootIsForgotten(t *testing.T) {
	h := newHarness(t)
	h.file("Hotel/Hotel.mkv", 10)
	h.run()
	if err := h.st.SetLibraryRootInUse(context.Background(), h.root, false); err != nil {
		t.Fatal(err)
	}
	h.run()
	origin := fileOrigin(h.root, "Hotel/Hotel.mkv")
	if o := h.origin(h.item(origin), origin); o.MissingAt.IsZero() {
		t.Error("released root's file not marked missing")
	}
	if roots, err := h.st.LibraryFileRoots(context.Background()); err != nil || len(roots) != 0 {
		t.Errorf("file roots = %v, %v", roots, err)
	}
}

// While an arr is down a new file waits rather than being written without the arr's ids, and
// nothing is marked missing; once the arr answers, both happen.
func TestImportArrOutageDefersWritesAndRemovals(t *testing.T) {
	radarr := &fakeLister{}
	h := newHarness(t, Manager{Authority: "radarr", Lister: radarr})
	ctx := context.Background()
	if err := h.st.RecordLibraryRootDiscovery(ctx, librarystore.LibraryRootDiscovery{
		Found: []librarystore.LibraryRootPath{{Authority: "radarr", AuthorityPath: "/movies", RootPath: h.root}}, Complete: []string{"radarr"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for i := range 11 {
		h.file(fmt.Sprintf("Filler %02d/Filler %02d.mkv", i, i), 5)
	}
	gone := h.file("Delta (1999)/Delta.mkv", 10)
	h.run()

	radarr.err = errors.New("radarr is down")
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	h.file("Echo (2003)/Echo.mkv", 10)
	h.run()
	echo := fileOrigin(h.root, "Echo (2003)/Echo.mkv")
	if _, ok, err := h.inv.Item(ctx, inventory.ItemRef{Origin: &echo}); err != nil || ok {
		t.Fatalf("a new file was written while the arr was down: ok=%v err=%v", ok, err)
	}
	delta := fileOrigin(h.root, "Delta (1999)/Delta.mkv")
	if o := h.origin(h.item(delta), delta); !o.MissingAt.IsZero() {
		t.Fatal("a file was marked missing while the arr was down")
	}
	// Its file row too: playout reads only present files, so a missing row would take the title
	// off the air.
	if r := h.fileRow(gone); !r.MissingAt.IsZero() {
		t.Fatal("a file row was marked missing while the arr was down")
	}

	radarr.err = nil
	radarr.records = []mp.Record{{
		Source: mp.Source{Provider: mp.IDRadarr, Basis: mp.BasisManager}, Kind: mp.KindMovie,
		IDs:   []mp.ExternalID{{Namespace: mp.NamespaceTMDB, Value: "90000613"}},
		Files: []mp.FileRef{{Path: "/movies/Echo (2003)/Echo.mkv"}},
	}}
	h.run()
	if item := h.item(echo); !hasID(item.ExternalIDs, "tmdb", "90000613") {
		t.Errorf("echo after recovery = %+v", item.ExternalIDs)
	}
	if o := h.origin(h.item(delta), delta); o.MissingAt.IsZero() {
		t.Error("the removal was not applied once the arr answered")
	}
	if r := h.fileRow(gone); r.MissingAt.IsZero() {
		t.Error("the file row's removal was not applied once the arr answered")
	}
}

// A down arr holds back only the files in the folders it manages: a new file in a folder no arr
// manages is written at once. Folder passes don't ask the down arr again until arrRetry has passed.
func TestImportArrOutageHoldsOnlyItsOwnFolders(t *testing.T) {
	radarr := &fakeLister{}
	h := newHarness(t, Manager{Authority: "radarr", Lister: radarr})
	ctx := context.Background()
	movies := t.TempDir()
	h.im.Disk = fakeDisk{readable: map[string]bool{h.root: true, movies: true}}
	if err := h.st.AddLibraryRoot(ctx, librarystore.LibraryRootCheck{Path: movies, Readable: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := h.st.RecordLibraryRootDiscovery(ctx, librarystore.LibraryRootDiscovery{
		Found: []librarystore.LibraryRootPath{{Authority: "radarr", AuthorityPath: "/movies", RootPath: movies}}, Complete: []string{"radarr"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1_800_000_000, 0)
	h.im.Now = func() time.Time { return at }
	radarr.err = errors.New("radarr is down")

	h.file("Golf (2015)/Golf.mkv", 10)
	held := filepath.Join(movies, "Hotel (2016)", "Hotel.mkv")
	if err := os.MkdirAll(filepath.Dir(held), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(held, make([]byte, 10), 0o644); err != nil {
		t.Fatal(err)
	}
	h.run()
	golf := fileOrigin(h.root, "Golf (2015)/Golf.mkv")
	if _, ok, err := h.inv.Item(ctx, inventory.ItemRef{Origin: &golf}); err != nil || !ok {
		t.Fatalf("a new file in a folder no arr manages waited for the down arr: ok=%v err=%v", ok, err)
	}
	hotel := fileOrigin(movies, "Hotel (2016)/Hotel.mkv")
	if _, ok, err := h.inv.Item(ctx, inventory.ItemRef{Origin: &hotel}); err != nil || ok {
		t.Fatalf("a new file in the down arr's folder was written: ok=%v err=%v", ok, err)
	}

	lists := radarr.lists
	for range 5 {
		h.file("India (2017)/India.mkv", 10)
		if err := h.im.RunFolders(ctx, h.root, []string{filepath.Join(h.root, "India (2017)")}); err != nil {
			t.Fatal(err)
		}
	}
	if radarr.lists != lists {
		t.Errorf("folder passes asked the down arr %d more times within a minute; want none", radarr.lists-lists)
	}
	at = at.Add(arrRetry)
	if err := h.im.RunFolders(ctx, h.root, []string{filepath.Join(h.root, "India (2017)")}); err != nil {
		t.Fatal(err)
	}
	if radarr.lists != lists+1 {
		t.Errorf("after arrRetry, a folder pass asked the down arr %d times; want once", radarr.lists-lists)
	}
}

// An arr with no connection is not a manager: its silence holds nothing back.
func TestImportUnconfiguredArrIsNoOutage(t *testing.T) {
	sonarr := &fakeLister{err: fmt.Errorf("sonarr: %w", mp.ErrNotConfigured)}
	h := newHarness(t, Manager{Authority: "sonarr", Lister: sonarr})
	h.file("Foxtrot (2011)/Foxtrot.mkv", 10)
	h.run()
	foxtrot := fileOrigin(h.root, "Foxtrot (2011)/Foxtrot.mkv")
	if _, ok, err := h.inv.Item(context.Background(), inventory.ItemRef{Origin: &foxtrot}); err != nil || !ok {
		t.Fatalf("the file waited on an arr with no connection: ok=%v err=%v", ok, err)
	}
	if h.im.Progress().ArrIncomplete {
		t.Error("an arr with no connection reads as incomplete")
	}
}

// A file first written with no ids follows them to the item they name once an arr gives them,
// rather than becoming an identity conflict for good.
func TestImportOriginFollowsLaterIDs(t *testing.T) {
	radarr := &fakeLister{}
	h := newHarness(t, Manager{Authority: "radarr", Lister: radarr})
	ctx := context.Background()
	if err := h.st.RecordLibraryRootDiscovery(ctx, librarystore.LibraryRootDiscovery{
		Found: []librarystore.LibraryRootPath{{Authority: "radarr", AuthorityPath: "/movies", RootPath: h.root}}, Complete: []string{"radarr"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.file("Papa/Papa.mkv", 10)
	h.run()
	other, err := h.inv.ApplySnapshot(ctx, inventory.Snapshot{
		Origin: inventory.OriginKey{Authority: "test", ExternalItemID: "papa"}, Kind: kindMovie,
		Observation: inventory.Observation[inventory.ItemFacts]{SchemaVersion: 1, ObservedAt: time.Now(),
			Facts: inventory.ItemFacts{Name: "Papa"}},
		ExternalIDs: []inventory.ExternalID{{Namespace: "tmdb", Value: "90000614"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	radarr.records = []mp.Record{{
		Source: mp.Source{Provider: mp.IDRadarr, Basis: mp.BasisManager}, Kind: mp.KindMovie,
		IDs:   []mp.ExternalID{{Namespace: mp.NamespaceTMDB, Value: "90000614"}},
		Files: []mp.FileRef{{Path: "/movies/Papa/Papa.mkv"}},
	}}
	h.run()
	papa := fileOrigin(h.root, "Papa/Papa.mkv")
	if item := h.item(papa); item.ID != other {
		t.Errorf("file's item = %v, want the item its ids name, %v", item.ID, other)
	}
	if counts, err := h.st.LibraryFileCounts(ctx); err != nil || counts.Problems != 0 {
		t.Errorf("counts = %+v, %v", counts, err)
	}
}

// A root inside another in-use root is walked once, as part of the outer one.
func TestImportNestedRootIsWalkedOnce(t *testing.T) {
	h := newHarness(t)
	inner := filepath.Join(h.root, "Kids")
	h.file("Kids/Quebec/Quebec.mkv", 10)
	if err := h.st.AddLibraryRoot(context.Background(), librarystore.LibraryRootCheck{Path: inner, Readable: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.run()
	h.item(fileOrigin(h.root, "Kids/Quebec/Quebec.mkv"))
	nested := fileOrigin(inner, "Quebec/Quebec.mkv")
	if _, ok, err := h.inv.Item(context.Background(), inventory.ItemRef{Origin: &nested}); err != nil || ok {
		t.Errorf("the nested root wrote its own origin: ok=%v err=%v", ok, err)
	}
	states := map[string]RootState{}
	for _, r := range h.im.Progress().Roots {
		states[r.Root] = r.State
	}
	if states[h.root] != RootScanned || states[inner] != RootNested {
		t.Errorf("roots = %v", states)
	}
}

// A header the share could not give back leaves the file pending for the next pass, rather than
// marking it failed for good.
func TestImportShareFaultKeepsHeaderPending(t *testing.T) {
	h := newHarness(t)
	h.file("Romeo/Romeo.mkv", 10)
	read := h.im.Header
	h.im.Header = func(context.Context, string) (header.Header, error) {
		return header.Header{}, &fs.PathError{Op: "read", Path: "Romeo.mkv", Err: syscall.EIO}
	}
	h.run()
	rows, err := h.st.LibraryFiles(context.Background(), h.root)
	if err != nil || len(rows) != 1 || rows[0].Header != librarystore.LibraryHeaderPending {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	h.im.Header = read
	h.run()
	if h.reads.Load() != 1 {
		t.Errorf("reads after the share recovered = %d, want 1", h.reads.Load())
	}
}

// A file the share cannot give back, gone between the walk and its read, stays pending and holds
// back no other: every other file of the stage is read, however many readers there are.
func TestHeaderStageReadsOnPastAFileItCannotOpen(t *testing.T) {
	h := newHarness(t)
	const files = 3 * headerConcurrency
	gone := map[string]bool{}
	for i := range files {
		p := h.file(fmt.Sprintf("Film %02d (2001)/Film %02d.mkv", i, i), 10)
		gone[p] = i%headerConcurrency == 0
	}
	read := h.im.Header
	h.im.Header = func(ctx context.Context, path string) (header.Header, error) {
		if gone[path] {
			return header.Header{}, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
		}
		return read(ctx, path)
	}
	h.run()
	rows, err := h.st.LibraryFiles(context.Background(), h.root)
	if err != nil || len(rows) != files {
		t.Fatalf("%d rows, %v; want %d", len(rows), err, files)
	}
	for _, row := range rows {
		want := librarystore.LibraryHeaderRead
		if gone[row.Path] {
			want = librarystore.LibraryHeaderPending
		}
		if row.Header != want {
			t.Errorf("%s header = %q, want %q", filepath.Base(row.Path), row.Header, want)
		}
	}
}

// A folder that replaces the folders in use inside it keeps the headers they read: its first pass
// opens only a file whose bytes changed since, not the whole library again.
func TestReplacingInnerFoldersKeepsTheirReads(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inner := filepath.Join(h.root, "Films")
	h.im.Disk = fakeDisk{readable: map[string]bool{h.root: true, inner: true}}
	if err := h.st.SetLibraryRootInUse(ctx, h.root, false); err != nil {
		t.Fatal(err)
	}
	if err := h.st.AddLibraryRoot(ctx, librarystore.LibraryRootCheck{Path: inner, Readable: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.file("Films/Mike (2002)/Mike.mkv", 10)
	changed := h.file("Films/November (2003)/November.mkv", 10)
	h.run()
	if got := h.reads.Load(); got != 2 {
		t.Fatalf("the inner folder read %d headers, want 2", got)
	}

	// Replace: the outer folder is used, and the inner one stops being.
	if err := h.st.AddLibraryRoot(ctx, librarystore.LibraryRootCheck{Path: h.root, Readable: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := h.st.SetLibraryRootInUse(ctx, inner, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(changed, make([]byte, 20), 0o644); err != nil {
		t.Fatal(err)
	}
	h.reads.Store(0)
	h.run()
	if got := h.reads.Load(); got != 1 {
		t.Fatalf("the outer folder read %d headers, want only the changed file's", got)
	}
	rows, err := h.st.LibraryFiles(ctx, h.root)
	if err != nil || len(rows) != 2 {
		t.Fatalf("outer rows = %d, %v; want 2", len(rows), err)
	}
	for _, row := range rows {
		if row.Header != librarystore.LibraryHeaderRead {
			t.Errorf("%s header = %q, want read", filepath.Base(row.Path), row.Header)
		}
	}
}

// A full pass lists a root without the import's lock, so a folder pass runs while it lists (one
// that waited on it would never return here), and the full pass then leaves what that pass wrote
// as it wrote it: a file deleted since the listing stays gone, one added since stays.
func TestAFullPassLeavesWhatAFolderPassWroteWhileItListed(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	gone := h.file("Mike (2002)/Mike.mkv", 10)
	// Enough others that one file gone is under the removal guard's share.
	for i := range 20 {
		h.file(fmt.Sprintf("Film %02d (2001)/Film %02d.mkv", i, i), 10)
	}
	h.run()
	var added string
	var after map[string]librarystore.LibraryFile
	h.im.listed = func(root string) {
		h.im.listed = nil
		if err := os.RemoveAll(filepath.Dir(gone)); err != nil {
			t.Fatal(err)
		}
		added = h.file("Papa (2005)/Papa.mkv", 10)
		if err := h.im.RunFolders(ctx, root, []string{filepath.Dir(gone), filepath.Dir(added)}); err != nil {
			t.Fatal(err)
		}
		after = map[string]librarystore.LibraryFile{gone: h.fileRow(gone), added: h.fileRow(added)}
	}
	h.run()
	if after == nil {
		t.Fatal("the pass never listed its root")
	}
	if after[added].ItemID == "" {
		t.Fatalf("the folder pass did not write %s", added)
	}
	for path, want := range after {
		if got := h.fileRow(path); got.ItemID != want.ItemID || got.MissingAt.IsZero() != want.MissingAt.IsZero() {
			t.Errorf("%s = item %q missing %v after the full pass, want it as the folder pass left it: item %q missing %v",
				path, got.ItemID, !got.MissingAt.IsZero(), want.ItemID, !want.MissingAt.IsZero())
		}
	}
	// Each file's origin on its item says the same: the deleted one gone, the added one there.
	for path, gone := range map[string]bool{gone: true, added: false} {
		rel, _ := filepath.Rel(h.root, path)
		o := fileOrigin(h.root, filepath.ToSlash(rel))
		if missing := !h.origin(h.item(o), o).MissingAt.IsZero(); missing != gone {
			t.Errorf("%s's origin missing = %v, want %v", path, missing, gone)
		}
	}
}

// A folder released while a full pass lists it is not written back once the listing is done.
func TestAFolderReleasedWhileListedIsNotWrittenBack(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.file("Mike (2002)/Mike.mkv", 10)
	h.run()
	h.file("Oscar (2004)/Oscar.mkv", 10)
	h.im.listed = func(string) {
		h.im.listed = nil
		if err := h.st.SetLibraryRootInUse(ctx, h.root, false); err != nil {
			t.Fatal(err)
		}
		if err := h.im.ForgetReleased(ctx); err != nil {
			t.Fatal(err)
		}
	}
	h.run()
	if rows, err := h.st.LibraryFiles(ctx, h.root); err != nil || len(rows) != 0 {
		t.Fatalf("the released folder has %d rows, %v; want none", len(rows), err)
	}
}

// A folder released while a full pass lists another is not walked once the pass reaches it: the
// pass read its roots before the release, and its files are forgotten already. A folder never
// walked yet, released during the household's first import, has no files to forget and is not
// walked either; nor is one released while it is listed itself.
func TestAFolderReleasedWhileAnotherIsListedIsNotWalked(t *testing.T) {
	for _, c := range []struct {
		name           string
		walked, itself bool
	}{
		{"walked before", true, false},
		{"first import", false, false},
		{"first import, while listed itself", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			h := newHarness(t)
			other := filepath.Join(filepath.Dir(h.root), "second")
			h.im.Disk = fakeDisk{readable: map[string]bool{h.root: true, other: true}}
			if err := h.st.AddLibraryRoot(ctx, librarystore.LibraryRootCheck{Path: other, Readable: true}, time.Now()); err != nil {
				t.Fatal(err)
			}
			h.file("Mike (2002)/Mike.mkv", 10)
			for _, rel := range []string{"Oscar (2004)/Oscar.mkv", "Papa (2005)/Papa.mkv"} {
				p := filepath.Join(other, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, make([]byte, 10), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if c.walked {
				h.run()
			}
			released := ""
			h.im.listed = func(root string) {
				h.im.listed = nil
				// Whichever root the pass lists first, it or the other is released meanwhile.
				released = root
				if !c.itself {
					released = other
					if root == other {
						released = h.root
					}
				}
				if err := h.st.SetLibraryRootInUse(ctx, released, false); err != nil {
					t.Fatal(err)
				}
				if err := h.im.ForgetReleased(ctx); err != nil {
					t.Fatal(err)
				}
			}
			h.run()
			if released == "" {
				t.Fatal("the pass never listed a root")
			}
			if rows, err := h.st.LibraryFiles(ctx, released); err != nil || len(rows) != 0 {
				t.Fatalf("the folder released mid-pass has %d rows, %v; want none", len(rows), err)
			}
		})
	}
}

// releaseAtFirstWrite stops using a root at the first title the import writes for it, and stops
// its walk as ForgetReleased does at once, before it waits for the import's lock.
type releaseAtFirstWrite struct {
	inventory.Service
	authority inventory.AuthorityID
	release   func()
	done      bool
}

func (r *releaseAtFirstWrite) ApplySnapshot(ctx context.Context, s inventory.Snapshot) (inventory.ItemID, error) {
	id, err := r.Service.ApplySnapshot(ctx, s)
	if s.Origin.Authority == r.authority && !r.done {
		r.done = true
		r.release()
	}
	return id, err
}

// A folder never walked before, released while the first import writes its titles, keeps none of
// them: the import writes each title as it goes and the folder's file rows only at its end, so
// what it wrote is forgotten by the folder, not by its rows.
func TestAFolderReleasedWhileItsTitlesAreWrittenKeepsNone(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	other := filepath.Join(filepath.Dir(h.root), "second")
	h.im.Disk = fakeDisk{readable: map[string]bool{h.root: true, other: true}}
	if err := h.st.AddLibraryRoot(ctx, librarystore.LibraryRootCheck{Path: other, Readable: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.file("Mike (2002)/Mike.mkv", 10)
	rels := []string{"Oscar (2004)/Oscar.mkv", "Papa (2005)/Papa.mkv", "Quebec (2006)/Quebec.mkv"}
	for _, rel := range rels {
		p := filepath.Join(other, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, 10), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	plain := h.im.Inventory
	h.im.Inventory = &releaseAtFirstWrite{Service: plain, authority: inventory.AuthorityID(Authority(other)), release: func() {
		if err := h.st.SetLibraryRootInUse(ctx, other, false); err != nil {
			t.Error(err)
		}
		h.im.mu.Lock()
		if cancel := h.im.walking[other]; cancel != nil {
			cancel(errReleased)
		}
		h.im.mu.Unlock()
	}}
	h.run()
	if err := h.im.ForgetReleased(ctx); err != nil {
		t.Fatal(err)
	}
	for _, rel := range rels {
		o := fileOrigin(other, rel)
		item, ok, err := plain.Item(ctx, inventory.ItemRef{Origin: &o})
		if err != nil {
			t.Fatal(err)
		}
		for _, io := range item.Origins {
			if ok && io.Key == o && io.MissingAt.IsZero() {
				t.Errorf("%s is still present in the released folder", rel)
			}
		}
	}
}

// A folder released and then added again keeps the headers it read: its files are forgotten while
// it is out of use, but the pass that finds them again opens only a file whose bytes changed.
func TestAFolderAddedAgainKeepsItsReads(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.file("Mike (2002)/Mike.mkv", 10)
	changed := h.file("November (2003)/November.mkv", 10)
	h.run()
	if got := h.reads.Load(); got != 2 {
		t.Fatalf("the first pass read %d headers, want 2", got)
	}

	if err := h.st.SetLibraryRootInUse(ctx, h.root, false); err != nil {
		t.Fatal(err)
	}
	if err := h.im.ForgetReleased(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, err := h.st.LibraryFiles(ctx, h.root); err != nil || len(rows) != 0 {
		t.Fatalf("released rows = %d, %v; want none", len(rows), err)
	}
	if err := h.st.AddLibraryRoot(ctx, librarystore.LibraryRootCheck{Path: h.root, Readable: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(changed, make([]byte, 20), 0o644); err != nil {
		t.Fatal(err)
	}
	h.reads.Store(0)
	h.run()
	if got := h.reads.Load(); got != 1 {
		t.Fatalf("the folder added again read %d headers, want only the changed file's", got)
	}
	rows, err := h.st.LibraryFiles(ctx, h.root)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %d, %v; want 2", len(rows), err)
	}
	for _, row := range rows {
		if row.Header != librarystore.LibraryHeaderRead {
			t.Errorf("%s header = %q, want read", filepath.Base(row.Path), row.Header)
		}
	}
}

// A folder released while its files are read is forgotten for good: the stage reads no more of
// them, and the reads already done are not saved back, so the files don't return to the Library.
func TestReleasingAFolderStopsItsReads(t *testing.T) {
	h := newHarness(t)
	const files = 6 * headerConcurrency
	for i := range files {
		h.file(fmt.Sprintf("Film %02d (2001)/Film %02d.mkv", i, i), 10)
	}
	read := h.im.Header
	var (
		mu sync.Mutex
		// after counts the reads begun once the folder was forgotten.
		reads, after int
		forgotten    bool
	)
	h.im.Header = func(ctx context.Context, path string) (header.Header, error) {
		mu.Lock()
		reads++
		first := reads == 1
		if forgotten {
			after++
		}
		mu.Unlock()
		if first {
			// "Stop using" lands, and a pass forgets the folder, while the stage reads.
			if err := h.st.SetLibraryRootInUse(ctx, h.root, false); err != nil {
				t.Error(err)
			}
			h.im.run.Lock()
			err := h.im.forgetReleased(ctx, map[string]bool{})
			h.im.run.Unlock()
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			forgotten = true
			mu.Unlock()
		}
		return read(ctx, path)
	}
	h.run()
	rows, err := h.st.LibraryFiles(context.Background(), h.root)
	if err != nil || len(rows) != 0 {
		t.Fatalf("%d of the forgotten folder's files saved back, %v", len(rows), err)
	}
	// A reader already past its file's check when the folder was forgotten still reads it; no
	// other read starts.
	if after > headerConcurrency-1 {
		t.Fatalf("%d reads began after the folder was forgotten, of %d files", after, files)
	}
}

// A share that gives no file back stops the stage after headerFaultLimit files in a row, so a
// share that went away is not asked for every file of a library. Every file stays pending.
func TestHeaderStageStopsWhenTheShareGivesNothingBack(t *testing.T) {
	h := newHarness(t)
	const files = 3 * headerFaultLimit
	for i := range files {
		h.file(fmt.Sprintf("Film %02d (2001)/Film %02d.mkv", i, i), 10)
	}
	var tried atomic.Int64
	h.im.Header = func(_ context.Context, path string) (header.Header, error) {
		tried.Add(1)
		return header.Header{}, &fs.PathError{Op: "read", Path: path, Err: syscall.EIO}
	}
	h.run()
	// Readers already holding a file when the limit is reached still try theirs.
	if n := tried.Load(); n < headerFaultLimit || n > headerFaultLimit+headerConcurrency+1 {
		t.Fatalf("tried %d of %d files, want the stage to stop at about %d", n, files, headerFaultLimit)
	}
	rows, err := h.st.LibraryFiles(context.Background(), h.root)
	if err != nil || len(rows) != files {
		t.Fatalf("%d rows, %v; want %d", len(rows), err, files)
	}
	for _, row := range rows {
		if row.Header != librarystore.LibraryHeaderPending {
			t.Errorf("%s header = %q, want pending", filepath.Base(row.Path), row.Header)
		}
	}
}

// A read that never returns is given up on after the stall: the pass ends, the file stays pending,
// and its root reads as stalled until the read does return. The pass after that reads the file.
func TestHeaderReadThatNeverReturnsIsGivenUpOn(t *testing.T) {
	h := newHarness(t)
	stuck := h.file("Victor (2004)/Victor.mkv", 10)
	read := h.im.Header
	release := make(chan struct{})
	h.im.HeaderStall = 20 * time.Millisecond
	h.im.Header = func(ctx context.Context, path string) (header.Header, error) {
		<-release
		return read(ctx, path)
	}
	pass := make(chan error, 1)
	go func() { pass <- h.im.Run(context.Background()) }()
	select {
	case err := <-pass:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("the pass never gave up on the read")
	}
	if got := h.fileRow(stuck).Header; got != librarystore.LibraryHeaderPending {
		t.Fatalf("header = %q after the read was given up on, want pending", got)
	}
	if !h.im.stalled(h.root) {
		t.Fatal("the root does not read as stalled while the read is still out")
	}
	if !h.im.Progress().CompletedAt.IsZero() {
		t.Fatal("a pass that left its folder unread says it completed")
	}

	close(release)
	for deadline := time.Now().Add(5 * time.Second); h.im.stalled(h.root); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the root still reads as stalled after the read returned")
		}
	}
	h.run()
	if got := h.fileRow(stuck).Header; got != librarystore.LibraryHeaderRead {
		t.Fatalf("header = %q on the pass after, want read", got)
	}
}

// One slow read, given up on, holds up its folder only until it returns: the folder's other files
// wait, then are read in the same pass, the slow one again with them, and the pass completes.
func TestASlowReadHoldsUpItsFolderOnlyUntilItReturns(t *testing.T) {
	h := newHarness(t)
	slow := h.file("Alpha (2001)/Alpha.mkv", 10)
	const files = 20
	for i := range files {
		h.file(fmt.Sprintf("Film %02d (2001)/Film %02d.mkv", i, i), 10)
	}
	read := h.im.Header
	h.im.HeaderStall = 50 * time.Millisecond
	var once sync.Once
	h.im.Header = func(ctx context.Context, path string) (header.Header, error) {
		if path == slow {
			stuck := false
			once.Do(func() { stuck = true })
			if stuck {
				time.Sleep(80 * time.Millisecond) // past the stall, then the share answers within another
			}
		}
		return read(ctx, path)
	}
	h.run()
	rows, err := h.st.LibraryFiles(context.Background(), h.root)
	if err != nil || len(rows) != files+1 {
		t.Fatalf("%d rows, %v; want %d", len(rows), err, files+1)
	}
	for _, row := range rows {
		if row.Header != librarystore.LibraryHeaderRead {
			t.Errorf("%s header = %q, want read in the same pass", filepath.Base(row.Path), row.Header)
		}
	}
	if h.im.Progress().CompletedAt.IsZero() {
		t.Fatal("the pass read every file, yet does not say it completed")
	}
}

// Files an arr renamed between the walk and their reads are gone from a folder still there: a run
// of them says nothing of the share, and the files after them are read.
func TestFilesRenamedAwayDoNotStopTheReads(t *testing.T) {
	h := newHarness(t)
	const gone, kept = 3 * headerFaultLimit, 10
	for i := range gone {
		h.file(fmt.Sprintf("Show/Season 01/Show S01E%02d.mkv", i+1), 10)
	}
	// Named after the show, the films are read after the run of gone files.
	for i := range kept {
		h.file(fmt.Sprintf("Zulu %02d (2001)/Zulu %02d.mkv", i, i), 10)
	}
	read := h.im.Header
	h.im.Header = func(ctx context.Context, path string) (header.Header, error) {
		if strings.Contains(path, "Season 01") {
			return header.Header{}, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
		}
		return read(ctx, path)
	}
	h.run()
	for i := range kept {
		path := filepath.Join(h.root, fmt.Sprintf("Zulu %02d (2001)/Zulu %02d.mkv", i, i))
		if got := h.fileRow(path).Header; got != librarystore.LibraryHeaderRead {
			t.Errorf("%s header = %q, want read", filepath.Base(path), got)
		}
	}
}

// Header reads wait while someone watches, but the walk never does (decision 11): a folder pass
// made while the header stage waits writes its new file at once, and the waiting stage reads its
// header once playback ends.
func TestHeaderWaitHoldsUpNoPass(t *testing.T) {
	h := newHarness(t)
	var live atomic.Bool
	live.Store(true)
	h.im.Busy = live.Load
	h.file("Whiskey (2001)/Whiskey.mkv", 10)
	ctx := context.Background()
	full := make(chan error, 1)
	go func() { full <- h.im.Run(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); !h.paused(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the header stage never waited for playback")
		}
	}

	added := h.file("Xray (2002)/Xray.mkv", 10)
	folders := make(chan error, 1)
	go func() { folders <- h.im.RunFolders(ctx, h.root, []string{filepath.Dir(added)}) }()
	select {
	case err := <-folders:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a folder pass waited for playback to end")
	}
	h.item(fileOrigin(h.root, "Xray (2002)/Xray.mkv"))
	if r := h.fileRow(added); r.Header != librarystore.LibraryHeaderPending {
		t.Errorf("new file's header = %q while playback runs, want pending", r.Header)
	}

	live.Store(false)
	if err := <-full; err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{added, filepath.Join(h.root, "Whiskey (2001)", "Whiskey.mkv")} {
		if r := h.fileRow(path); r.Header != librarystore.LibraryHeaderRead {
			t.Errorf("%s header = %q after playback, want read", filepath.Base(path), r.Header)
		}
	}
	if n := h.reads.Load(); n != 2 {
		t.Errorf("header reads = %d, want 2", n)
	}
}

// A pass made while the header stage waits finds the files the stage already holds still pending,
// and queues them again. The stage takes none of them twice: step 2 counts each file once however
// many passes run, rather than growing by the library's size with each (a 33k-file library read
// 81k, and held every pass's queue until the stage's own ran out).
func TestPassesDuringAStageDoNotCountItsFilesAgain(t *testing.T) {
	h := newHarness(t)
	var live atomic.Bool
	live.Store(true)
	h.im.Busy = live.Load
	h.file("Bravo (2007)/Bravo.mkv", 10)
	h.file("Charlie (2008)/Charlie.mkv", 10)
	ctx := context.Background()
	full := make(chan error, 1)
	go func() { full <- h.im.Run(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); !h.paused(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the header stage never waited for playback")
		}
	}

	for range 3 {
		if err := h.im.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := h.im.Tracker.Snapshot(time.Now()); got.Step != progress.StepReading || got.Total != 2 {
		t.Errorf("step %v total = %d after three passes, want reading 2", got.Step, got.Total)
	}
	h.im.mu.Lock()
	held := len(h.im.handoff)
	h.im.mu.Unlock()
	if held != 0 {
		t.Errorf("%d files waiting to be handed over that the stage already holds, want 0", held)
	}

	live.Store(false)
	if err := <-full; err != nil {
		t.Fatal(err)
	}
	if n := h.reads.Load(); n != 2 {
		t.Errorf("header reads = %d, want 2", n)
	}
}

// A pass that arrives while a stage is still starting (ordering its files) hands its files over
// too, rather than waiting out the stage it would otherwise queue behind.
func TestAPassDuringAStageStartIsNotHeldUp(t *testing.T) {
	h := newHarness(t)
	var live atomic.Bool
	live.Store(true)
	h.im.Busy = live.Load
	ordering, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.im.Wanted = func(context.Context) []inventory.ExternalID {
		once.Do(func() {
			close(ordering)
			<-release
		})
		return nil
	}
	h.file("Zulu (2005)/Zulu.mkv", 10)
	ctx := context.Background()
	full := make(chan error, 1)
	go func() { full <- h.im.Run(ctx) }()
	<-ordering

	added := h.file("Alpha (2006)/Alpha.mkv", 10)
	folders := make(chan error, 1)
	go func() { folders <- h.im.RunFolders(ctx, h.root, []string{filepath.Dir(added)}) }()
	select {
	case err := <-folders:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("a folder pass waited for a starting stage")
	}
	close(release)
	live.Store(false)
	if err := <-full; err != nil {
		t.Fatal(err)
	}
	if r := h.fileRow(added); r.Header != librarystore.LibraryHeaderRead {
		t.Errorf("handed-over file's header = %q, want read", r.Header)
	}
}

// A file replaced while the header stage waits is read once, as the newer import wrote it: the
// read the older import queued is dropped rather than written over it.
func TestHeaderReadOfAReplacedFileIsDropped(t *testing.T) {
	h := newHarness(t)
	var live atomic.Bool
	live.Store(true)
	h.im.Busy = live.Load
	path := h.file("Yankee (2004)/Yankee.mkv", 10)
	ctx := context.Background()
	full := make(chan error, 1)
	go func() { full <- h.im.Run(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); !h.paused(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the header stage never waited for playback")
		}
	}
	h.file("Yankee (2004)/Yankee.mkv", 20)
	if err := h.im.RunFolders(ctx, h.root, []string{filepath.Dir(path)}); err != nil {
		t.Fatal(err)
	}
	live.Store(false)
	if err := <-full; err != nil {
		t.Fatal(err)
	}
	if r := h.fileRow(path); r.Size != 20 || r.Header != librarystore.LibraryHeaderRead {
		t.Errorf("row = size %d header %q, want 20 read", r.Size, r.Header)
	}
	if n := h.reads.Load(); n != 1 {
		t.Errorf("header reads = %d, want 1", n)
	}
}

// A disc image that is gone stops being listed as a problem.
func TestImportGoneDiscImageIsNoLongerAProblem(t *testing.T) {
	h := newHarness(t)
	h.file("Sierra/Sierra.mkv", 10)
	iso := h.file("Tango/Tango.iso", 10)
	h.run()
	ctx := context.Background()
	if counts, err := h.st.LibraryFileCounts(ctx); err != nil || counts.Problems != 1 {
		t.Fatalf("counts = %+v, %v", counts, err)
	}
	if err := os.Remove(iso); err != nil {
		t.Fatal(err)
	}
	h.run()
	if counts, err := h.st.LibraryFileCounts(ctx); err != nil || counts.Problems != 0 || len(counts.Held) != 0 {
		t.Errorf("counts after removal = %+v, %v", counts, err)
	}
}

// A pass over one folder writes what is new in it and removes what is gone from it, and leaves
// everything outside it as it was, gone or not.
func TestImportFoldersPassStaysInItsFolders(t *testing.T) {
	h := newHarness(t)
	for i := range 6 {
		h.file(fmt.Sprintf("Uniform/Season 1/Uniform S01E%02d.mkv", i+1), 5)
		h.file(fmt.Sprintf("Victor/Season 1/Victor S01E%02d.mkv", i+1), 5)
	}
	h.run()
	ctx := context.Background()

	h.file("Uniform/Season 1/Uniform S01E07.mkv", 5)
	if err := os.Remove(filepath.Join(h.root, "Uniform", "Season 1", "Uniform S01E01.mkv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(h.root, "Victor", "Season 1", "Victor S01E01.mkv")); err != nil {
		t.Fatal(err)
	}
	h.inv.applied.Store(0)
	if err := h.im.RunFolders(ctx, h.root, []string{filepath.Join(h.root, "Uniform", "Season 1")}); err != nil {
		t.Fatal(err)
	}
	h.item(fileOrigin(h.root, "Uniform/Season 1/Uniform S01E07.mkv"))
	gone := fileOrigin(h.root, "Uniform/Season 1/Uniform S01E01.mkv")
	if o := h.origin(h.item(gone), gone); o.MissingAt.IsZero() {
		t.Error("a file gone from the folder was not removed")
	}
	outside := fileOrigin(h.root, "Victor/Season 1/Victor S01E01.mkv")
	if o := h.origin(h.item(outside), outside); !o.MissingAt.IsZero() {
		t.Error("a pass over one folder removed a file outside it")
	}
	kept := fileOrigin(h.root, "Victor/Season 1/Victor S01E02.mkv")
	if o := h.origin(h.item(kept), kept); !o.MissingAt.IsZero() {
		t.Error("a pass over one folder marked a present file outside it missing")
	}
	series := seriesOrigin(h.root, "Victor")
	if o := h.origin(h.item(series), series); !o.MissingAt.IsZero() {
		t.Error("a pass over one folder marked another series missing")
	}
	// The new episode on the walk and again with its header, and its series: nothing outside.
	if got := h.inv.applied.Load(); got != 3 {
		t.Errorf("writes = %d, want 3", got)
	}

	// A folder deleted with everything in it is a change to the folder above.
	if err := os.RemoveAll(filepath.Join(h.root, "Victor")); err != nil {
		t.Fatal(err)
	}
	if err := h.im.RunFolders(ctx, h.root, []string{filepath.Join(h.root, "Victor", "Season 1")}); err != nil {
		t.Fatal(err)
	}
	if o := h.origin(h.item(kept), kept); o.MissingAt.IsZero() && h.im.Progress().Roots[0].State != RootHeld {
		t.Error("a deleted folder's files were neither removed nor held")
	}
}

func twoDigits(n int) string { return fmt.Sprintf("%02d", n) }

// A title waiting for its catalog record is written once: a later pass before the record is cached
// finds it as the last one wrote it and leaves it, so the header read the first pass queued for it
// stays its own, not thrown away for a read at the back of the second pass's queue. A pass once
// the record is cached writes it again (TestEnricherNamesEpisodesWhoseSeasonArrivesWhileTheirPassWrites).
func TestATitleWaitingForItsRecordIsNotWrittenAgainUntilItComes(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.im.Catalog = h.st
	for i := range 4 {
		h.file(fmt.Sprintf("Movies/Fen Lark %d (2001) {tmdb-930000%d}/Fen Lark %d (2001).mkv", i, i, i), 10)
	}
	read1, err := h.im.Walk(ctx)
	if err != nil {
		t.Fatal(err)
	}
	written := h.inv.applied.Load()
	read2, err := h.im.Walk(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again := h.inv.applied.Load() - written; again != 0 {
		t.Fatalf("a second pass wrote %d waiting titles again", again)
	}
	before := h.reads.Load()
	if err := read1(); err != nil {
		t.Fatal(err)
	}
	if got := h.reads.Load() - before; got != 4 {
		t.Fatalf("the first pass's queue read %d of its 4 files; the rest were thrown away", got)
	}
	if err := read2(); err != nil {
		t.Fatal(err)
	}
	written = h.inv.applied.Load()
	h.run()
	if again := h.inv.applied.Load() - written; again != 0 {
		t.Fatalf("a pass after the reads wrote %d waiting titles again", again)
	}
}

// Faults count per share, in a row within it: the faults one root's share ends on and the next
// root's share begins with are not one run. Each share here fails its first and last
// headerFaultLimit/2 files, under the limit, so neither stops, and every other file is read.
func TestOneSharesFaultsCountOnlyAgainstItself(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	other := t.TempDir()
	h.im.Disk = fakeDisk{readable: map[string]bool{h.root: true, other: true}}
	if err := h.st.AddLibraryRoot(ctx, librarystore.LibraryRootCheck{Path: other, Readable: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	const half, good = headerFaultLimit / 2, 2 * headerFaultLimit
	for _, root := range []string{h.root, other} {
		var names []string
		for i := range half {
			names = append(names, fmt.Sprintf("A%02d (2001)", i), fmt.Sprintf("Z%02d (2001)", i))
		}
		for i := range good {
			names = append(names, fmt.Sprintf("M%02d (2001)", i))
		}
		for _, n := range names {
			p := filepath.Join(root, n, n+".mkv")
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, make([]byte, 10), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	var read atomic.Int64
	h.im.Header = func(_ context.Context, path string) (header.Header, error) {
		// A fault comes back at once and a read takes a while, so the faults at one share's end
		// and the next's start come back between no reads.
		if b := filepath.Base(path); b[0] == 'A' || b[0] == 'Z' {
			return header.Header{}, &fs.PathError{Op: "read", Path: path, Err: syscall.EIO}
		}
		time.Sleep(20 * time.Millisecond)
		read.Add(1)
		return header.Header{Container: "matroska,webm", DurationMillis: 1_320_000}, nil
	}
	h.run()
	if n := read.Load(); n != 2*good {
		t.Errorf("read %d of the shares' %d good files: a share was stopped by faults not its own", n, 2*good)
	}
}

// A folder released while step 1 walks and writes it stops at once: the import writes no more of
// it, forgets what it wrote, and goes on to the next folder, rather than walking and writing the
// released one in full first.
func TestAFolderReleasedMidWalkStopsAtOnce(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	other := t.TempDir()
	h.im.Disk = fakeDisk{readable: map[string]bool{h.root: true, other: true}}
	if err := h.st.AddLibraryRoot(ctx, librarystore.LibraryRootCheck{Path: other, Readable: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	const files = 200
	for i := range files {
		h.file(fmt.Sprintf("Film %03d (2001)/Film %03d.mkv", i, i), 10)
	}
	kept := filepath.Join(other, "Kilo (2010)", "Kilo (2010).mkv")
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, make([]byte, 10), 0o644); err != nil {
		t.Fatal(err)
	}
	h.inv.slow.Store(int64(5 * time.Millisecond))
	released := make(chan error, 1)
	go func() {
		for h.inv.applied.Load() < 10 {
			time.Sleep(time.Millisecond)
		}
		if err := h.st.SetLibraryRootInUse(ctx, h.root, false); err != nil {
			released <- err
			return
		}
		released <- h.im.ForgetReleased(ctx)
	}()
	h.run()
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	if n := h.inv.applied.Load(); n > files/2 {
		t.Fatalf("wrote %d of the released folder's %d files", n, files)
	}
	if rows, err := h.st.LibraryFiles(ctx, h.root); err != nil || len(rows) != 0 {
		t.Fatalf("%d of the released folder's rows kept, %v", len(rows), err)
	}
	if rows, err := h.st.LibraryFiles(ctx, other); err != nil || len(rows) != 1 {
		t.Fatalf("the other folder has %d rows, %v; want its file", len(rows), err)
	}
}
