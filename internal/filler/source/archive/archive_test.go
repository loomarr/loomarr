package archive_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/filler/source/archive"
)

// fakeCatalog lists items without runtimes, as archive.org's one-request search does, and fills
// them in only when asked for per-item metadata.
type fakeCatalog struct {
	// listed is a collection of one page; pages is a longer one, each page's place being its number.
	listed    []string
	pages     [][]string
	runtimes  map[string]int
	hits      map[string][]string
	searchErr map[string]error
	// down is the place whose page can't be read, "" for none.
	down string
	// spendAll makes the enrichment use up its whole budget, before it reads anything.
	spendAll bool

	rows         int
	searched     []string
	searchLimits []int
	enriched     int
	// measured is every item whose runtime was asked for.
	measured []string
	// allowed is how long the enrichment was given before its deadline.
	allowed time.Duration
}

func (f *fakeCatalog) WalkCollection(_ context.Context, _, after string, rows int) (fetch.CollectionPage, error) {
	f.rows = rows
	if f.down != "" && f.down == after {
		return fetch.CollectionPage{}, errors.New("archive.org down")
	}
	pages := f.pages
	if pages == nil {
		pages = [][]string{f.listed}
	}
	at, _ := strconv.Atoi(after)
	page := fetch.CollectionPage{Items: discovered(pages[at]...).Items}
	if at+1 < len(pages) {
		page.Next = strconv.Itoa(at + 1)
	}
	return page, nil
}

func (f *fakeCatalog) SearchCollection(_ context.Context, ref, query string, limit int) (fetch.DiscoveryResult, error) {
	f.searched = append(f.searched, ref+"?"+query)
	f.searchLimits = append(f.searchLimits, limit)
	return discovered(f.hits[query]...), f.searchErr[query]
}

func (f *fakeCatalog) Enrich(ctx context.Context, items []fetch.DiscoveredItem) {
	f.enriched++
	if deadline, ok := ctx.Deadline(); ok {
		f.allowed = time.Until(deadline)
	}
	if f.spendAll {
		<-ctx.Done()
	}
	for i := range items {
		f.measured = append(f.measured, items[i].ID)
		items[i].DurationMS = f.runtimes[items[i].ID]
	}
}

func discovered(ids ...string) fetch.DiscoveryResult {
	var res fetch.DiscoveryResult
	for _, id := range ids {
		res.Items = append(res.Items, fetch.DiscoveredItem{ID: id, Title: "title " + id, Year: 1990, Height: 480})
	}
	res.Total = len(res.Items)
	return res
}

func ids(items []source.Item) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = item.ID
	}
	return out
}

func list(t *testing.T, p *archive.Provider, cp source.Checkpoint, req source.ListRequest) source.Listing {
	t.Helper()
	listing, err := p.List(t.Context(), source.Source{ID: "s", URI: "coll", Checkpoint: cp}, req)
	if err != nil {
		t.Fatal(err)
	}
	return listing
}

func TestProvider_IsFetchedAndSearchable(t *testing.T) {
	p := archive.New(archive.Config{Catalog: &fakeCatalog{}})
	if p.ID() != "archive" || !p.Describe().Fetched {
		t.Fatalf("provider = %q %+v, want the fetched archive provider", p.ID(), p.Describe())
	}
	var _ source.Lister = p
	var _ source.Searcher = p
}

// A check offers whole pages, several times the budget it will take, so the selection has something
// to choose from; the budget before the pool's shortfall cut sizes it.
func TestList_OffersWholePagesFromTheBudgetBeforeTheShortfallCut(t *testing.T) {
	catalog := &fakeCatalog{pages: [][]string{{"a", "b", "c"}, {"d", "e"}, {"f"}}}
	got := list(t, archive.New(archive.Config{Catalog: catalog}), source.Checkpoint{}, source.ListRequest{Take: 0, List: 1})
	if !reflect.DeepEqual(ids(got.Items), []string{"a", "b", "c", "d", "e"}) {
		t.Fatalf("offered %v, want the pages that reach 4 times the budget", ids(got.Items))
	}
	if got.Items[0].URL != "https://archive.org/details/a" || got.Items[0].ObservedYear != 1990 || got.Items[0].Height != 480 {
		t.Fatalf("item = %+v, want its details page and catalogued metadata", got.Items[0])
	}
}

// Each check goes on from where the previous one stopped, so the whole of a collection is offered in
// time, and starts over at its end. Its outcomes add up over one walk.
func TestList_WalksTheWholeCollectionAcrossChecks(t *testing.T) {
	catalog := &fakeCatalog{pages: [][]string{{"a", "b", "c", "d"}, {"e", "f", "g", "h"}, {"i"}}}
	p := archive.New(archive.Config{Catalog: catalog})
	var cp source.Checkpoint
	for i, want := range []struct {
		offered []string
		cursor  string
		fresh   bool
	}{
		{[]string{"a", "b", "c", "d"}, "1", true},
		{[]string{"e", "f", "g", "h"}, "2", false},
		{[]string{"i"}, "", false},
		{[]string{"a", "b", "c", "d"}, "1", true},
	} {
		got := list(t, p, cp, source.ListRequest{Take: 1, List: 1})
		if !reflect.DeepEqual(ids(got.Items), want.offered) || got.Checkpoint != (source.Checkpoint{Cursor: want.cursor}) || got.ReplaceOutcomes != want.fresh {
			t.Fatalf("check %d offered %v at %+v fresh=%v, want %+v", i+1, ids(got.Items), got.Checkpoint, got.ReplaceOutcomes, want)
		}
		cp = got.Checkpoint
	}
}

// Items already held are walked past rather than using up the check, and one check reads no more than
// four pages however many are held.
func TestList_WalksPastWhatIsHeld(t *testing.T) {
	catalog := &fakeCatalog{pages: [][]string{{"held1"}, {"held2", "new"}, {"held3"}, {"held4"}, {"unread"}}}
	got := list(t, archive.New(archive.Config{Catalog: catalog}), source.Checkpoint{}, source.ListRequest{
		Take: 1, List: 1, Known: func(item source.Item) bool { return strings.HasPrefix(item.ID, "held") },
	})
	if !reflect.DeepEqual(ids(got.Items), []string{"new"}) || got.Checkpoint.Cursor != "4" {
		t.Fatalf("offered %v at %q, want the new item and the walk after four pages", ids(got.Items), got.Checkpoint.Cursor)
	}
	if got.Outcomes[source.OutcomeAlreadyKnown] != 4 {
		t.Fatalf("outcomes = %v, want the four held items counted", got.Outcomes)
	}
}

// A page that can't be read costs the check only that page: what the earlier ones offered is kept, and
// the walk stays where it stopped. A check whose first page can't be read has nothing to keep and fails.
func TestList_KeepsWhatItReadBeforeAPageFailed(t *testing.T) {
	catalog := &fakeCatalog{pages: [][]string{{"a"}, {"b"}, {"c"}}, down: "1"}
	p := archive.New(archive.Config{Catalog: catalog})
	got := list(t, p, source.Checkpoint{}, source.ListRequest{Take: 1, List: 1})
	if !reflect.DeepEqual(ids(got.Items), []string{"a"}) || got.Checkpoint.Cursor != "1" {
		t.Fatalf("offered %v at %q, want the first page and the walk at the second", ids(got.Items), got.Checkpoint.Cursor)
	}
	if _, err := p.List(t.Context(), source.Source{URI: "coll", Checkpoint: got.Checkpoint}, source.ListRequest{Take: 1, List: 1}); err == nil {
		t.Fatal("a check that could read nothing reported success")
	}
}

// Only the caller's rejection applies: another provider's metadata screen does not, so a title that
// names its length is an ordinary item here.
func TestList_AppliesOnlyTheCallersRejection(t *testing.T) {
	catalog := &fakeCatalog{listed: []string{"reel", "spot"}}
	got := list(t, archive.New(archive.Config{Catalog: catalog}), source.Checkpoint{}, source.ListRequest{
		Take: 5, List: 5, Reject: func(item source.Item) (source.Outcome, bool) {
			return source.OutcomeTooLong, item.ID == "reel"
		},
	})
	if !reflect.DeepEqual(ids(got.Items), []string{"spot"}) || got.Outcomes[source.OutcomeTooLong] != 1 {
		t.Fatalf("got %v %v", ids(got.Items), got.Outcomes)
	}
}

// A short pass searches the source for the call signs it is short of and takes the hits ahead of
// the listing, each marked with the call sign that found it; a hit also in the listing is offered
// once.
func TestList_PutsStationHitsAheadOfTheListing(t *testing.T) {
	catalog := &fakeCatalog{
		listed: []string{"listed", "waaa-news"},
		hits:   map[string][]string{"WAAA": {"waaa-news", "waaa-ident"}, "WBBB": {"waaa-ident"}},
	}
	got := list(t, archive.New(archive.Config{Catalog: catalog}), source.Checkpoint{}, source.ListRequest{
		Take: 3, List: 3, Stations: []string{"WAAA", "WBBB"}, Now: time.Unix(0, 0),
	})
	if !reflect.DeepEqual(ids(got.Items), []string{"waaa-news", "waaa-ident", "listed"}) {
		t.Fatalf("offered %v, want the hits ahead of the listing, none twice", ids(got.Items))
	}
	stations := map[string]string{}
	for _, item := range got.Items {
		stations[item.ID] = item.Station
	}
	if !reflect.DeepEqual(stations, map[string]string{"waaa-news": "WAAA", "waaa-ident": "WAAA", "listed": ""}) {
		t.Fatalf("stations = %v, want the first call sign to find a hit credited", stations)
	}
	if !reflect.DeepEqual(catalog.searchLimits, []int{3, 3}) {
		t.Fatalf("search limits = %v, want the budget", catalog.searchLimits)
	}
}

// Every check of a walk that searches for a station finds the same hits, so one that is held is counted
// when the walk meets it rather than by each check.
func TestList_CountsAHeldStationHitOnce(t *testing.T) {
	catalog := &fakeCatalog{pages: [][]string{{"a"}, {"b", "waaa-held"}}, hits: map[string][]string{"WAAA": {"waaa-held"}}}
	p := archive.New(archive.Config{Catalog: catalog})
	req := source.ListRequest{Take: 1, List: 0, Stations: []string{"WAAA"}, Known: func(item source.Item) bool { return item.ID == "waaa-held" }}
	first := list(t, p, source.Checkpoint{}, req)
	second := list(t, p, first.Checkpoint, req)
	if first.Outcomes[source.OutcomeAlreadyKnown] != 0 || second.Outcomes[source.OutcomeAlreadyKnown] != 1 {
		t.Fatalf("outcomes = %v then %v, want the held hit counted only where the walk met it", first.Outcomes, second.Outcomes)
	}
}

// The call signs rotate by the hour and are bounded per source, so a long list is worked through
// across passes rather than in one burst.
func TestList_RotatesAndBoundsItsStationSearches(t *testing.T) {
	signs := []string{"W1", "W2", "W3", "W4", "W5", "W6"}
	for _, tc := range []struct {
		hour int64
		want []string
	}{
		{0, []string{"coll?W1", "coll?W2", "coll?W3", "coll?W4"}},
		{4, []string{"coll?W5", "coll?W6", "coll?W1", "coll?W2"}},
	} {
		catalog := &fakeCatalog{}
		list(t, archive.New(archive.Config{Catalog: catalog}), source.Checkpoint{}, source.ListRequest{
			Take: 1, List: 1, Stations: signs, Now: time.Unix(tc.hour*3600, 0),
		})
		if !reflect.DeepEqual(catalog.searched, tc.want) {
			t.Errorf("hour %d searched %v, want %v", tc.hour, catalog.searched, tc.want)
		}
	}
}

// A search that fails costs only its hits: the listing still runs the pass, and the failure is
// logged.
func TestList_ASearchFailureCostsOnlyItsHits(t *testing.T) {
	var logged bytes.Buffer
	catalog := &fakeCatalog{
		listed:    []string{"listed"},
		hits:      map[string][]string{"WBBB": {"wbbb-1"}},
		searchErr: map[string]error{"WAAA": errors.New("archive.org down")},
	}
	p := archive.New(archive.Config{Catalog: catalog, Log: slog.New(slog.NewTextHandler(&logged, nil))})
	got := list(t, p, source.Checkpoint{}, source.ListRequest{
		Take: 2, List: 2, Stations: []string{"WAAA", "WBBB"}, Now: time.Unix(0, 0),
	})
	if !reflect.DeepEqual(ids(got.Items), []string{"wbbb-1", "listed"}) {
		t.Fatalf("offered %v, want the surviving search's hit and the listing", ids(got.Items))
	}
	if !strings.Contains(logged.String(), "WAAA") {
		t.Fatalf("log = %q, want the failed call sign reported", logged.String())
	}
}

func TestList_WithoutStationsSearchesNothing(t *testing.T) {
	catalog := &fakeCatalog{listed: []string{"a"}}
	list(t, archive.New(archive.Config{Catalog: catalog}), source.Checkpoint{}, source.ListRequest{Take: 1, List: 1})
	if len(catalog.searched) != 0 {
		t.Fatalf("searched %v, want none", catalog.searched)
	}
}

// #1773: with compilations held back, a listing is enriched with runtimes before selection, since
// the search carries none and the gate can only hold back what it can measure. With compilations
// taken, the listing stays one request.
func TestList_ReadsRuntimesOnlyWhileCompilationsWait(t *testing.T) {
	for _, hold := range []bool{true, false} {
		catalog := &fakeCatalog{listed: []string{"reel", "spot"}, runtimes: map[string]int{"reel": 30 * 60 * 1000, "spot": 45 * 1000}}
		p := archive.New(archive.Config{Catalog: catalog, Runtimes: func() bool { return hold }})
		got := list(t, p, source.Checkpoint{}, source.ListRequest{Take: 5, List: 5})
		runtimes := map[string]int{}
		for _, item := range got.Items {
			runtimes[item.ID] = item.DurationMS
		}
		if hold && (catalog.enriched != 1 || runtimes["reel"] != 30*60*1000 || runtimes["spot"] != 45*1000) {
			t.Errorf("compilations held back: enriched %d times, runtimes %v; want one enrichment and both runtimes", catalog.enriched, runtimes)
		}
		if !hold && catalog.enriched != 0 {
			t.Errorf("compilations taken: enriched %d times, want the listing left at one request", catalog.enriched)
		}
	}
}

// A page whose runtimes the check had no time to read might be all reels, so it is left for the next
// check. The first page is offered even so, or a slow provider would stop the walk.
func TestList_LeavesThePageItHadNoTimeToMeasure(t *testing.T) {
	catalog := &fakeCatalog{pages: [][]string{{"a"}, {"b"}, {"c"}}, spendAll: true}
	p := archive.New(archive.Config{Catalog: catalog, Runtimes: func() bool { return true }})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	got, err := p.List(ctx, source.Source{URI: "coll"}, source.ListRequest{Take: 1, List: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids(got.Items), []string{"a"}) || got.Checkpoint.Cursor != "1" {
		t.Fatalf("offered %v at %q, want the first page and the walk still at the second", ids(got.Items), got.Checkpoint.Cursor)
	}
	if catalog.rows >= fetch.MaxCollectionRows {
		t.Fatalf("read pages of %d, want small ones while runtimes are read", catalog.rows)
	}
}

// Runtimes are read for the items on offer, so a held one costs nothing, and a page whose runtimes are
// all known is offered though the time to read them has run out.
func TestList_ReadsRuntimesOnlyForWhatItOffers(t *testing.T) {
	catalog := &fakeCatalog{
		pages: [][]string{{"held", "a"}, {"b"}, {"c"}}, spendAll: true, runtimes: map[string]int{"a": 1000, "b": 1000},
	}
	p := archive.New(archive.Config{Catalog: catalog, Runtimes: func() bool { return true }})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	got, err := p.List(ctx, source.Source{URI: "coll"}, source.ListRequest{
		Take: 1, List: 1, Known: func(item source.Item) bool { return item.ID == "held" },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(catalog.measured, []string{"a", "b", "c"}) {
		t.Errorf("read the runtimes of %v, want only the items on offer", catalog.measured)
	}
	if !reflect.DeepEqual(ids(got.Items), []string{"a", "b"}) || got.Checkpoint.Cursor != "2" {
		t.Errorf("offered %v at %q, want the pages with known runtimes and the walk at the third", ids(got.Items), got.Checkpoint.Cursor)
	}
}

// Reading runtimes never spends more than half of what is left of the caller's deadline, so a
// planned pull over many sources can't fail its own deadline on runtimes.
func TestList_RuntimesLeaveTheCallerTime(t *testing.T) {
	catalog := &fakeCatalog{listed: []string{"a"}}
	p := archive.New(archive.Config{Catalog: catalog, Runtimes: func() bool { return true }})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := p.List(ctx, source.Source{URI: "coll"}, source.ListRequest{Take: 1, List: 1}); err != nil {
		t.Fatal(err)
	}
	if catalog.allowed <= 0 || catalog.allowed > 5*time.Second {
		t.Fatalf("runtimes were given %s of a 10 s deadline, want at most half", catalog.allowed)
	}
}

func TestSearch_FindsItemsInsideOneSource(t *testing.T) {
	catalog := &fakeCatalog{hits: map[string][]string{"WAAA": {"hit"}}}
	got, err := archive.New(archive.Config{Catalog: catalog}).Search(t.Context(), source.Source{URI: "coll"}, "WAAA", 7)
	if err != nil || !reflect.DeepEqual(ids(got), []string{"hit"}) || !reflect.DeepEqual(catalog.searchLimits, []int{7}) {
		t.Fatalf("got %v, %v (limits %v)", ids(got), err, catalog.searchLimits)
	}
}

func TestProvider_IsDiscoverableAndAddable(t *testing.T) {
	var p source.Provider = archive.New(archive.Config{})
	for name, ok := range map[string]bool{
		"Finder":    func() bool { _, ok := p.(source.Finder); return ok }(),
		"Addresser": func() bool { _, ok := p.(source.Addresser); return ok }(),
		"Searcher":  func() bool { _, ok := p.(source.Searcher); return ok }(),
	} {
		if !ok {
			t.Errorf("the archive provider does not implement %s", name)
		}
	}
	if p.Describe().BadAddress.Title == "" {
		t.Error("the archive provider does not say what address it accepts")
	}
}

// What an operator pastes into "Add a source" is not consistent, and the three shapes below are
// all things people really paste. Anything else must be REFUSED rather than guessed at: a row
// built from an unparseable string is a source that can never fetch and never explains why.
func TestProvider_AddressReadsTheShapesAnOperatorPastes(t *testing.T) {
	p := archive.New(archive.Config{})
	for _, tc := range []struct{ in, want string }{
		{"classic_tv_commercials", "classic_tv_commercials"},
		{"https://archive.org/details/classic_tv_commercials", "classic_tv_commercials"},
		{"http://archive.org/details/classic_tv_commercials/", "classic_tv_commercials"},
		{"archive.org/details/classic_tv_commercials?sort=date", "classic_tv_commercials"},
		{"/details/classic_tv_commercials", "classic_tv_commercials"},
		{"  classic_tv_commercials  ", "classic_tv_commercials"},

		// Refused. Each of these would otherwise become a row that looks registered.
		{"", ""},
		{"https://example.com/some/page", ""},
		{"not an id", ""},
		{"https://archive.org/", ""},
		{"archive.org/details/", ""},
	} {
		if got := p.Address(tc.in); got != tc.want {
			t.Errorf("Address(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A finder given an address checks it; given words it searches. A bare word is a valid
// identifier and also a search, so only a separated slug or a URL counts as an address.
func TestProvider_RecognizesAddressesNotWords(t *testing.T) {
	p := archive.New(archive.Config{})
	for in, want := range map[string]bool{
		"https://archive.org/details/classic_tv_commercials": true,
		"archive.org/metadata/classic_tv":                    true,
		"classic_tv_commercials":                             true,
		"classic-tv":                                         true,
		"cartoons":                                           false,
		"classic tv commercials":                             false,
		"https://example.com/details/x_y":                    false,
	} {
		if got := p.Recognizes(in); got != want {
			t.Errorf("Recognizes(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestProvider_LinksToItsOwnPages(t *testing.T) {
	p := archive.New(archive.Config{})
	for in, want := range map[string]string{
		"classic_tv":                    "https://archive.org/details/classic_tv",
		"https://archive.org/details/x": "https://archive.org/details/x",
		"  ":                            "",
	} {
		if got := p.SourceURL(in); got != want {
			t.Errorf("SourceURL(%q) = %q, want %q", in, got, want)
		}
	}
	if got := p.EmbedURL("https://archive.org/details/break_one"); got != "https://archive.org/embed/break_one?autoplay=1" {
		t.Errorf("EmbedURL = %q", got)
	}
	for _, refused := range []string{"https://archive.org/details/a/b", "https://evil.test/details/a", "https://archive.org/search?q=x"} {
		if got := p.EmbedURL(refused); got != "" {
			t.Errorf("EmbedURL(%q) = %q, want none", refused, got)
		}
	}
}
