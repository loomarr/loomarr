package acquisition_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/filler/source"
	archiveprovider "github.com/loomarr/loomarr/internal/filler/source/archive"
	youtubeprovider "github.com/loomarr/loomarr/internal/filler/source/youtube"
)

type fetchStub struct {
	sources     []acquisition.FetchSource
	paths       []string
	offers      []source.Item
	queued      []string
	queuedIDs   []string
	queuedGaps  []string
	queuedAgain []string // the items asked for although they had been downloaded before
	// queuedRetries are the items queued from the failed-download record rather than a listing.
	queuedRetries []string
	sourceID      string
	sourceKind    string
	calls         int
	listed        []string
	listedKinds   []string
	listLimits    []int
	enumErr       error
	ingestErr     error
	// room is how many items there is room for, no limit when 0. A batch over it is refused whole.
	room int
	// asks is whether the last batch was one whose room fetching asks for itself.
	asks bool
	// stamped records which sources were marked fetched, and when.
	stamped      map[string]time.Time
	checked      map[string]time.Time
	activeChecks map[string]bool
	failedChecks map[string]time.Time
	completions  map[string]acquisition.SourceCheckCompletion
	// waiting is what completed checks left, by source and id, as the store keeps it.
	waiting      map[string]map[string]source.Item
	waitingErr   error
	claimCalls   int
	catalogCalls int
}

func (f *fetchStub) ListFetchSources(context.Context) ([]acquisition.FetchSource, error) {
	return f.sources, nil
}
func (f *fetchStub) CatalogSize(context.Context) (int, error) {
	f.catalogCalls++
	return len(f.paths), nil
}

// list is the raw listing the stub's providers read: what the source offers, however its provider
// then walks it.
func (f *fetchStub) list(source acquisition.FetchSource, limit int) ([]source.Item, error) {
	f.calls++
	f.listed = append(f.listed, source.URI)
	f.listedKinds = append(f.listedKinds, source.Kind)
	f.listLimits = append(f.listLimits, limit)
	return f.offers, f.enumErr
}
func (f *fetchStub) Ingest(_ context.Context, req acquisition.IngestRequest) (string, error) {
	if err := req.Validate(); err != nil {
		return "", err
	}
	if req.Origin() != acquisition.OriginSource {
		return "", fmt.Errorf("the fetcher queued a %q ingest", req.Origin())
	}
	f.asks = req.AsksForRoom()
	targets := req.AcquisitionTargets()
	for _, target := range targets {
		f.queuedIDs = append(f.queuedIDs, target.RemoteID)
		f.queuedGaps = append(f.queuedGaps, target.Gap)
	}
	if len(targets) > 0 {
		f.sourceID = targets[0].SourceID
		f.sourceKind = targets[0].Kind
	}
	if f.ingestErr != nil {
		return "", f.ingestErr
	}
	if f.room > 0 && len(targets) > f.room {
		return "", &fetch.CapacityError{Fitting: f.room, Wanted: int64(len(targets) - f.room)}
	}
	for _, target := range targets {
		f.queued = append(f.queued, target.URL)
		if target.Again {
			f.queuedAgain = append(f.queuedAgain, target.RemoteID)
		}
		if target.Retry {
			f.queuedRetries = append(f.queuedRetries, target.RemoteID)
		}
	}
	return "job-1", nil
}

// queuedNames are the ids of the items that were queued, in order.
func (f *fetchStub) queuedNames() []string {
	names := make([]string, len(f.queued))
	for i, url := range f.queued {
		names[i] = strings.TrimPrefix(url, "https://archive.org/details/")
	}
	return names
}
func (f *fetchStub) MarkFetched(_ context.Context, id string, at time.Time) error {
	if f.stamped == nil {
		f.stamped = map[string]time.Time{}
	}
	f.stamped[id] = at
	return nil
}

func (f *fetchStub) ClaimCheck(_ context.Context, id string, _ time.Time, _, _ time.Time) (bool, error) {
	f.claimCalls++
	if f.activeChecks == nil {
		f.activeChecks = map[string]bool{}
	}
	if f.activeChecks[id] {
		return false, nil
	}
	f.activeChecks[id] = true
	return true, nil
}

func (f *fetchStub) CompleteCheck(_ context.Context, id string, _ time.Time, completion acquisition.SourceCheckCompletion) error {
	if f.checked == nil {
		f.checked = map[string]time.Time{}
	}
	f.checked[id] = completion.CheckedAt
	if f.completions == nil {
		f.completions = map[string]acquisition.SourceCheckCompletion{}
	}
	f.completions[id] = completion
	if f.waiting == nil {
		f.waiting = map[string]map[string]source.Item{}
	}
	if f.waiting[id] == nil {
		f.waiting[id] = map[string]source.Item{}
	}
	for _, settled := range completion.Settled {
		delete(f.waiting[id], settled)
	}
	for _, item := range completion.Waiting {
		f.waiting[id][item.ID] = item
	}
	delete(f.activeChecks, id)
	return nil
}

func (f *fetchStub) ListWaiting(_ context.Context, id string) ([]source.Item, error) {
	items := slices.SortedFunc(maps.Values(f.waiting[id]), func(a, b source.Item) int { return strings.Compare(a.ID, b.ID) })
	return items, f.waitingErr
}

// waitingIDs are the ids of what a source has waiting.
func (f *fetchStub) waitingIDs(id string) []string { return slices.Sorted(maps.Keys(f.waiting[id])) }

func (f *fetchStub) FailCheck(ctx context.Context, id string, _ time.Time, retryAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.failedChecks == nil {
		f.failedChecks = map[string]time.Time{}
	}
	f.failedChecks[id] = retryAt
	delete(f.activeChecks, id)
	return nil
}

func refs(ids ...string) []source.Item {
	out := make([]source.Item, len(ids))
	for i, id := range ids {
		out[i] = source.Item{ID: id, URL: "https://archive.org/details/" + id}
	}
	return out
}

func limits(perRun, catalog int) acquisition.FetchLimits {
	return acquisition.FetchLimits{
		MaxPerRun:         func() int { return perRun },
		MaxProviderPerRun: func() int { return 50 },
		MaxCatalogClips:   func() int { return catalog },
		MinDuration:       func() time.Duration { return 10 * time.Second },
		MaxDuration:       func() time.Duration { return 2 * time.Minute },
	}
}

func newFetcher(t *testing.T, stub *fetchStub, l acquisition.FetchLimits) *acquisition.Fetcher {
	t.Helper()
	return newFetcherWithRemoteStates(t, stub, l, nil)
}

// fetchStoreWithRemoteStates adds the fetch port's typed-state call without turning the shared
// fetch fixture into a second stateful catalog implementation.
type fetchStoreWithRemoteStates struct {
	*fetchStub
	listRemoteStates func(context.Context) (map[string]acquisition.ExistingRemoteState, error)
}

func (s fetchStoreWithRemoteStates) ListAcquisitionRemoteStates(ctx context.Context) (map[string]acquisition.ExistingRemoteState, error) {
	if s.listRemoteStates == nil {
		return nil, nil
	}
	return s.listRemoteStates(ctx)
}

func newFetcherWithRemoteStates(t *testing.T, stub *fetchStub, l acquisition.FetchLimits, states map[string]acquisition.ExistingRemoteState) *acquisition.Fetcher {
	t.Helper()
	return acquisition.NewFetcher(fetchStoreWithRemoteStates{
		fetchStub: stub,
		listRemoteStates: func(context.Context) (map[string]acquisition.ExistingRemoteState, error) {
			return states, nil
		},
	}, providersOver(t, stub.list, nil), stub, l, discardLog())
}

// providersOver is the registry the fetch tests run on: the real YouTube and archive.org
// providers reading what list returns for each source, and the scanned folder and library beside
// them. list receives only what the provider's own call carries, so a source is identified by its
// Kind and URI. search is nil for a catalog that cannot search.
func providersOver(
	t *testing.T,
	list func(source acquisition.FetchSource, limit int) ([]source.Item, error),
	search func(source acquisition.FetchSource, query string, limit int) ([]source.Item, error),
) *source.Registry {
	t.Helper()
	providers, err := source.NewRegistry(
		youtubeprovider.New(func(_ context.Context, target string, spans ...fetch.Span) ([]youtubeprovider.Entry, error) {
			items, err := list(acquisition.FetchSource{Kind: "youtube", URI: target}, spans[len(spans)-1].Last)
			var out []youtubeprovider.Entry
			for _, span := range spans {
				for at := span.First; at <= min(span.Last, len(items)); at++ {
					out = append(out, youtubeprovider.Entry{Item: items[at-1], Position: at})
				}
			}
			return out, err
		}),
		archiveprovider.New(archiveprovider.Config{
			Catalog: archiveCatalogOver{list: list, search: search}, Log: discardLog(),
		}),
		source.Scanned("folder", "Folder", ""),
		source.Scanned("library", "Media library", ""),
	)
	if err != nil {
		t.Fatal(err)
	}
	return providers
}

// archiveCatalogOver is an archive.org catalog over listings of provider items. archive.org lists
// an item by its id, so an item's URL is its details page.
type archiveCatalogOver struct {
	list   func(source acquisition.FetchSource, limit int) ([]source.Item, error)
	search func(source acquisition.FetchSource, query string, limit int) ([]source.Item, error)
}

func discovered(items []source.Item) fetch.DiscoveryResult {
	res := fetch.DiscoveryResult{Total: len(items)}
	for _, item := range items {
		res.Items = append(res.Items, fetch.DiscoveredItem{
			ID: item.ID, Title: item.Title, Description: item.Description, License: item.License, Year: item.ObservedYear,
			Date: item.PublishedAt, DurationMS: item.DurationMS, Height: item.Height,
		})
	}
	return res
}

func (c archiveCatalogOver) WalkCollection(_ context.Context, ref, _ string, rows int) (fetch.CollectionPage, error) {
	items, err := c.list(acquisition.FetchSource{Kind: "archive", URI: ref}, rows)
	return fetch.CollectionPage{Items: discovered(items).Items}, err
}

func (c archiveCatalogOver) SearchCollection(_ context.Context, ref, query string, limit int) (fetch.DiscoveryResult, error) {
	if c.search == nil {
		return fetch.DiscoveryResult{}, nil
	}
	items, err := c.search(acquisition.FetchSource{Kind: "archive", URI: ref}, query, limit)
	return discovered(items), err
}

func (archiveCatalogOver) Enrich(context.Context, []fetch.DiscoveredItem) {}

type sourceEnum func(acquisition.FetchSource) []source.Item

func (e sourceEnum) list(source acquisition.FetchSource, _ int) ([]source.Item, error) {
	return e(source), nil
}

func youtubeRef(id string, duration time.Duration) source.Item {
	return source.Item{
		ID: id, URL: "https://youtube.com/watch?v=" + id,
		DurationMS: int(duration.Milliseconds()), DurationKnown: true,
	}
}

func TestFetch_YouTubeRejectsUnusableMediaBeforeQueueing(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{
			ID: "youtube:bounded", Kind: "youtube", URI: "https://youtube.com/@bounded/videos", Enabled: true,
		}},
		offers: []source.Item{
			youtubeRef("eligible", 30*time.Second),
			youtubeRef("short", 9*time.Second),
			youtubeRef("long", 121*time.Second),
			{ID: "unknown", URL: "https://youtube.com/watch?v=unknown"},
			{ID: "live", URL: "https://youtube.com/watch?v=live", DurationKnown: true, DurationMS: 30_000, LiveStatus: "is_live"},
			{ID: "upcoming", URL: "https://youtube.com/watch?v=upcoming", DurationKnown: true, DurationMS: 30_000, LiveStatus: "is_upcoming"},
			{ID: "private", URL: "https://youtube.com/watch?v=private", DurationKnown: true, DurationMS: 30_000, Availability: "private"},
			{ID: "unavailable", URL: "https://youtube.com/watch?v=unavailable", DurationKnown: true, DurationMS: 30_000, Availability: "needs_auth"},
			{ID: "incomplete", DurationKnown: true, DurationMS: 30_000},
		},
	}

	res, err := newFetcher(t, stub, limits(10, 2000)).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 1 || !reflect.DeepEqual(stub.queuedIDs, []string{"eligible"}) {
		t.Fatalf("queued = %d/%v, want only the eligible short video", res.Queued, stub.queuedIDs)
	}
	want := source.Outcomes{
		source.OutcomeQueued: 1, source.OutcomeTooShort: 1,
		source.OutcomeTooLong: 1, source.OutcomeMetadataIncomplete: 2,
		source.OutcomeLive: 1, source.OutcomeUpcoming: 1,
		source.OutcomePrivate: 1, source.OutcomeUnavailable: 1,
	}
	if got := stub.completions["youtube:bounded"].Outcomes; !reflect.DeepEqual(got, want) {
		t.Fatalf("outcomes = %#v, want %#v", got, want)
	}
}

// A check reads a page of a channel and queues up to its cap; the next takes what was uploaded since
// first, then goes on with what the page left, though the walk has moved past it.
func TestFetch_YouTubeReadsOnWhileThePageItLeftIsQueued(t *testing.T) {
	const sourceID = "youtube:resume"
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{
			ID: sourceID, Kind: "youtube", URI: "https://youtube.com/@resume/videos", Enabled: true,
		}},
	}
	for i := range youtubeprovider.PageItems + 200 {
		stub.offers = append(stub.offers, youtubeRef(fmt.Sprintf("video-%03d", i+1), 30*time.Second))
	}
	states := map[string]acquisition.ExistingRemoteState{}
	fetcher := newFetcherWithRemoteStates(t, stub, limits(2, 2000), states)
	check := func() ([]string, acquisition.SourceCheckCompletion) {
		t.Helper()
		stub.queuedIDs = nil
		if _, err := fetcher.RunSource(t.Context(), sourceID); err != nil {
			t.Fatal(err)
		}
		for _, id := range stub.queuedIDs {
			identity := acquisition.RemoteIdentity{Provider: "youtube", SourceID: sourceID, RemoteID: id}
			states[identity.Key()] = acquisition.RemoteQueued
		}
		completion := stub.completions[sourceID]
		stub.sources[0].ScanCheckpoint = completion.Checkpoint
		return stub.queuedIDs, completion
	}

	queued, first := check()
	if !reflect.DeepEqual(queued, []string{"video-001", "video-002"}) || first.Checkpoint == (source.Checkpoint{}) ||
		!first.ReplaceOutcomes || len(first.Waiting) != youtubeprovider.PageItems-2 {
		t.Fatalf("first check queued %v, left %d waiting, checkpoint %+v", queued, len(first.Waiting), first.Checkpoint)
	}

	// The upload ranks first though its id sorts last and the older items say more of themselves.
	stub.offers = append([]source.Item{youtubeRef("video-new", 30*time.Second)}, stub.offers...)
	for i := range stub.offers[1:] {
		stub.offers[i+1].Title, stub.offers[i+1].Height = "Fizzo commercial 1994", 1080
	}
	queued, second := check()
	if !reflect.DeepEqual(queued, []string{"video-new", "video-501"}) ||
		second.Checkpoint != (source.Checkpoint{}) || second.ReplaceOutcomes {
		t.Fatalf("second check queued %v, checkpoint %+v, want the upload, then on, and the walk finished",
			queued, second.Checkpoint)
	}

	if queued, _ = check(); !reflect.DeepEqual(queued, []string{"video-003", "video-004"}) {
		t.Fatalf("third check queued %v, want on with what the first page left", queued)
	}
}

func TestFetch_ScheduledPassCapsAllSourcesFromOneProvider(t *testing.T) {
	stub := &fetchStub{sources: []acquisition.FetchSource{
		{ID: "youtube:one", Kind: "youtube", URI: "one", Enabled: true, MaxPerRun: 3},
		{ID: "youtube:two", Kind: "youtube", URI: "two", Enabled: true, MaxPerRun: 3},
		{ID: "youtube:three", Kind: "youtube", URI: "three", Enabled: true, MaxPerRun: 3},
	}}
	enum := sourceEnum(func(src acquisition.FetchSource) []source.Item {
		return []source.Item{
			youtubeRef(src.URI+":1", 30*time.Second),
			youtubeRef(src.URI+":2", 30*time.Second),
			youtubeRef(src.URI+":3", 30*time.Second),
		}
	})
	l := limits(3, 2000)
	l.MaxProviderPerRun = func() int { return 5 }
	fetcher := acquisition.NewFetcher(fetchStoreWithRemoteStates{fetchStub: stub}, providersOver(t, enum.list, nil), stub, l, discardLog())

	res, err := fetcher.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 5 || res.SourcesPolled != 2 || res.StoppedBy != "provider" {
		t.Fatalf("result = %+v, want five queued from two sources and a reported provider stop", res)
	}
	if _, checked := stub.checked["youtube:three"]; checked {
		t.Fatal("third YouTube source was checked after the provider pass budget was exhausted")
	}
}

func TestFetch_YouTubePrefersDifferentCampaignsOverShortAndLongCuts(t *testing.T) {
	short := youtubeRef("qb-15", 15*time.Second)
	short.Title = "HH X GFL QB Rory :15 sec. spot"
	long := youtubeRef("qb-30", 30*time.Second)
	long.Title = "HH X GFL QB Rory :30 sec. spot"
	other := youtubeRef("hot-takes", 30*time.Second)
	other.Title = "Hot Takes - 30 Sec"
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{
			ID: "youtube:hoagie-hut", Kind: "youtube", URI: "https://youtube.com/@hoagiehut/videos", Enabled: true,
		}},
		offers: []source.Item{short, long, other},
	}

	res, err := newFetcher(t, stub, limits(2, 2000)).RunSource(t.Context(), "youtube:hoagie-hut")
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 2 || !reflect.DeepEqual(stub.queuedIDs, []string{"hot-takes", "qb-30"}) {
		t.Fatalf("queued = %v, want the fuller QB cut and a different campaign", stub.queuedIDs)
	}
}

func TestFetch_YouTubeDurationVariantsDoNotReturnOnTheNextCheck(t *testing.T) {
	const sourceID = "youtube:hoagie-hut"
	short := youtubeRef("qb-15", 15*time.Second)
	short.Title = "HH X GFL QB Rory :15 sec. spot"
	long := youtubeRef("qb-30", 30*time.Second)
	long.Title = "HH X GFL QB Rory :30 sec. spot"
	firstOther := youtubeRef("hot-takes", 30*time.Second)
	firstOther.Title = "Hot Takes - 30 Sec"
	secondOther := youtubeRef("remember", 30*time.Second)
	secondOther.Title = "Remember Get It Before Its Gone - 30 Sec"
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{
			ID: sourceID, Kind: "youtube", URI: "https://youtube.com/@hoagiehut/videos", Enabled: true,
		}},
		offers: []source.Item{short, firstOther, secondOther, long},
	}
	states := map[string]acquisition.ExistingRemoteState{}
	fetcher := newFetcherWithRemoteStates(t, stub, limits(2, 2000), states)

	first, err := fetcher.RunSource(t.Context(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	completion := stub.completions[sourceID]
	for _, id := range stub.queuedIDs {
		states[(acquisition.RemoteIdentity{Provider: "youtube", SourceID: sourceID, RemoteID: id}).Key()] = acquisition.RemoteQueued
	}
	stub.sources[0].ScanCheckpoint = completion.Checkpoint

	second, err := fetcher.RunSource(t.Context(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(stub.queuedIDs)
	if first.Queued != 2 || second.Queued != 1 || !reflect.DeepEqual(stub.queuedIDs, []string{"hot-takes", "qb-30", "remember"}) {
		t.Fatalf("checks queued %d then %d, in all %v, want each campaign once, the QB one as its fuller cut",
			first.Queued, second.Queued, stub.queuedIDs)
	}
}

func TestFetch_ManualCheckRetainsTheProviderPassCap(t *testing.T) {
	items := make([]source.Item, 60)
	for i := range items {
		items[i] = youtubeRef(fmt.Sprintf("video-%02d", i), 30*time.Second)
	}
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{
			ID: "youtube:manual-cap", Kind: "youtube", URI: "manual-cap", Enabled: true, MaxPerRun: 100,
		}},
		offers: items,
	}

	res, err := newFetcher(t, stub, limits(100, 2000)).RunSource(t.Context(), "youtube:manual-cap")
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 50 || res.MaxPerCheck != 50 || res.StoppedBy != "provider" {
		t.Fatalf("manual result = %+v, want effective provider-bounded cap of 50", res)
	}
}

func TestFetch_QueueFailureDoesNotAdvanceTheYouTubeCheckpoint(t *testing.T) {
	now := time.Date(2026, 9, 19, 15, 0, 0, 0, time.UTC)
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{
			ID: "youtube:retry", Kind: "youtube", URI: "retry", Enabled: true,
			ScanCheckpoint: source.Checkpoint{Cursor: "500"},
		}},
		offers:    []source.Item{youtubeRef("new-video", 30*time.Second)},
		ingestErr: errors.New("temporary queue failure"),
	}

	_, err := newFetcher(t, stub, limits(2, 2000)).WithClock(func() time.Time { return now }).RunSource(t.Context(), "youtube:retry")
	if err == nil {
		t.Fatal("manual check hid the queue failure")
	}
	if _, completed := stub.completions["youtube:retry"]; completed {
		t.Fatal("failed queue advanced the source checkpoint")
	}
	if got := stub.failedChecks["youtube:retry"]; !got.Equal(now.Add(time.Minute)) {
		t.Fatalf("retry = %v, want %v", got, now.Add(time.Minute))
	}
}

// A nearly full disk takes the part of a batch it has room for. The rest waits with the source, is not
// counted as fetched, and is taken once there is room (#5142).
func TestFetch_TakesWhatThereIsRoomForAndLeavesTheRestWaiting(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers:  refs("a", "b", "c"), room: 2,
	}
	fetcher := newFetcher(t, stub, limits(3, 2000))
	res, err := fetcher.RunSource(t.Context(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stub.queuedNames(), []string{"a", "b"}) || res.Queued != 2 || res.Outcomes[source.OutcomeQueued] != 2 {
		t.Fatalf("queued %v, result %+v, want the two there was room for", stub.queuedNames(), res)
	}
	if !slices.Equal(stub.waitingIDs("s1"), []string{"c"}) || !stub.failedChecks["s1"].IsZero() || res.StoppedBy != "room" {
		t.Fatalf("waiting %v, failed checks %v, stopped by %q, want the third item waiting for room and no failure",
			stub.waitingIDs("s1"), stub.failedChecks, res.StoppedBy)
	}
	// Nothing fetches the rest unless a set needs it, so nothing is let go to make room for it.
	if got := fetcher.WaitingForRoom().Bytes; got != 0 {
		t.Fatalf("a person's own check waits for %d bytes of room, want 0", got)
	}

	// The next listing has moved past it, so it comes back from what waits.
	stub.offers, stub.queued, stub.room = nil, nil, 0
	if _, err := fetcher.RunSource(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stub.queuedNames(), []string{"c"}) || len(stub.waitingIDs("s1")) != 0 {
		t.Fatalf("queued %v with %v waiting, want the item that waited for room", stub.queuedNames(), stub.waitingIDs("s1"))
	}
}

// Fetching waits for the room of what the sets are short of, and only while they are: once the batch is
// served, no set is short or the source is off, making more room would let ads go for nothing.
func TestFetch_WaitsForRoomOnlyWhileASetNeedsIt(t *testing.T) {
	for name, end := range map[string]func(*fetchStub, *acquisition.CoverageGaps){
		"the batch is served":        func(s *fetchStub, _ *acquisition.CoverageGaps) { s.room = 0 },
		"nothing suits any more":     func(s *fetchStub, _ *acquisition.CoverageGaps) { s.offers, s.waiting = nil, nil },
		"no set is short":            func(_ *fetchStub, g *acquisition.CoverageGaps) { *g = gapsOf() },
		"the source is switched off": func(s *fetchStub, _ *acquisition.CoverageGaps) { s.sources[0].Enabled = false },
		"it is checked by hand only": func(s *fetchStub, _ *acquisition.CoverageGaps) { s.sources[0].NeverFetch = true },
	} {
		stub := &fetchStub{
			sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
			offers:  refs("a", "b", "c", "d", "e"), room: 2,
		}
		gaps := gapsOf(ads(nineties, 9))
		now := time.Unix(1_800_000_000, 0).UTC()
		fetcher := newFetcher(t, stub, limits(5, 2000)).WithClock(func() time.Time { return now }).
			WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) { return gaps, nil })
		if _, err := fetcher.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := fetcher.WaitingForRoom(); got != (acquisition.Room{Bytes: 3}) {
			t.Fatalf("%s: waiting for %+v before that, want the room of 3 items", name, got)
		}
		end(stub, &gaps)
		now = now.Add(24 * time.Hour)
		if _, err := fetcher.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := fetcher.WaitingForRoom(); got != (acquisition.Room{}) {
			t.Errorf("%s: still waiting for %+v", name, got)
		}
	}
}

// The room of an unattended batch rests while most of the last downloads for what the sets lack took no
// place in them (#5172), and wakes with the pass that finds they do. A pass that can't read the sets
// changes neither the room nor the rest. Nor does a person's own check, which leaves the room it lacks to
// the storage governor, as no ask of its own is kept.
func TestFetch_RoomRestsWhileWhatComesFitsNoSet(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers:  refs("a", "b", "c", "d", "e"),
	}
	gaps := gapsOf(ads(nineties, 9))
	var unread error
	now := time.Unix(1_800_000_000, 0).UTC()
	fetcher := newFetcher(t, stub, limits(5, 2000)).WithClock(func() time.Time { return now }).
		WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) { return gaps, unread })
	arrived := func(placed, spare int) {
		gaps = gapsOf(ads(nineties, 9))
		gaps.CountArrivals(map[string]int{"era:1994": placed}, map[string]int{"era:1994": spare})
	}
	for _, step := range []struct {
		name          string
		placed, spare int
		byHand        bool
		unread        error
		room          int // of the five items, how many there is room for
		want          acquisition.Room
	}{
		{name: "the sets can't be read at first", spare: 5, unread: errors.New("no channels"), room: 2},
		{name: "fewer than a batch missed", spare: 4, room: 2, want: acquisition.Room{Bytes: 3}},
		{name: "a batch missed", spare: 5, room: 2, want: acquisition.Room{Bytes: 3, Rest: true}},
		{name: "a person checks the source", placed: 9, byHand: true, room: 1, want: acquisition.Room{Bytes: 3, Rest: true}},
		{name: "the sets can't be read", placed: 9, unread: errors.New("no channels"), room: 1, want: acquisition.Room{Bytes: 3, Rest: true}},
		{name: "as many took a place", placed: 5, spare: 5, room: 1, want: acquisition.Room{Bytes: 4}},
		{name: "the sets can't be read again", spare: 9, unread: errors.New("no channels"), room: 2, want: acquisition.Room{Bytes: 4}},
	} {
		stub.queued, stub.waiting, stub.room = nil, nil, step.room
		arrived(step.placed, step.spare)
		unread = step.unread
		now = now.Add(24 * time.Hour)
		var err error
		if step.byHand {
			_, err = fetcher.RunSource(t.Context(), "s1")
		} else {
			_, err = fetcher.Run(t.Context())
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := fetcher.WaitingForRoom(); got != step.want {
			t.Errorf("%s: waiting for %+v, want %+v", step.name, got, step.want)
		}
		if stub.asks == step.byHand {
			t.Errorf("%s: the batch says fetching asks for its room: %v", step.name, stub.asks)
		}
	}
}

// A person who leaves the page during a manual check ends it, and the source can be checked again.
func TestFetch_ACheckCutShortReleasesItsSource(t *testing.T) {
	ctx, leave := context.WithCancel(t.Context())
	stub := &fetchStub{sources: []acquisition.FetchSource{{ID: "s1", Kind: "youtube", URI: "u", Enabled: true}}}
	list := func(acquisition.FetchSource, int) ([]source.Item, error) {
		leave()
		return nil, ctx.Err()
	}
	store := fetchStoreWithRemoteStates{fetchStub: stub, listRemoteStates: func(context.Context) (map[string]acquisition.ExistingRemoteState, error) {
		return nil, nil
	}}
	fetcher := acquisition.NewFetcher(store, providersOver(t, list, nil), stub, limits(2, 2000), discardLog())
	if _, err := fetcher.RunSource(ctx, "s1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the check's own end", err)
	}
	if _, failed := stub.failedChecks["s1"]; !failed {
		t.Fatal("the source stayed leased")
	}
}

// ⚠ THE bound that makes auto-fetch safe to enable by default: an archive.org collection is
// thousands of items, and without this "add a source" means "download all of it tonight".
func TestFetch_StopsAtMaxPerRun(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers:  refs("a", "b", "c", "d", "e", "f", "g", "h"),
	}
	res, err := newFetcher(t, stub, limits(3, 2000)).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 3 || len(stub.queued) != 3 {
		t.Fatalf("queued %d (%v), want 3 — max_per_run is what stops a collection arriving at once",
			res.Queued, stub.queued)
	}
	if stub.sourceID != "s1" {
		t.Errorf("queued source id = %q, want s1 — admission provenance was dropped", stub.sourceID)
	}
	if len(stub.queuedIDs) != 3 {
		t.Fatalf("queued remote ids = %v, want exact identities retained", stub.queuedIDs)
	}
}

// #1773: until automatic splitting is certified, a scheduled pass leaves compilation reels (known
// to run longer than the longest single clip) where they are, and takes them once the setting is
// on. An item of unknown length can't be judged before download, so it is still taken; probe
// marks it a compilation if it is one.
func TestFetch_CompilationsWaitUntilTheSettingTakesThem(t *testing.T) {
	offers := []source.Item{
		{ID: "reel", URL: "https://archive.org/details/reel", DurationMS: 30 * 60 * 1000},
		{ID: "spot", URL: "https://archive.org/details/spot", DurationMS: 45 * 1000},
		{ID: "unknown", URL: "https://archive.org/details/unknown"},
	}
	for _, tc := range []struct {
		take bool
		want []string
	}{
		{take: false, want: []string{"spot", "unknown"}},
		{take: true, want: []string{"reel", "spot", "unknown"}},
	} {
		stub := &fetchStub{
			sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
			offers:  offers,
		}
		l := limits(10, 2000)
		take := tc.take
		l.Compilations = acquisition.CompilationGate{
			Take: func() bool { return take },
			Over: func() time.Duration { return 2 * time.Minute },
		}
		if _, err := newFetcher(t, stub, l).Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		got := append([]string(nil), stub.queuedIDs...)
		sort.Strings(got)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("compilations taken=%v: queued %v, want %v", tc.take, got, tc.want)
		}
		if !tc.take {
			if n := stub.completions["s1"].Outcomes[source.OutcomeTooLong]; n != 1 {
				t.Errorf("compilations off: too_long outcomes = %d, want the reel counted once", n)
			}
		}
	}
}

// The pass result explains what every source it checked saw, summed: it is what a manual run
// reports, so a source's outcomes stored but not added to the pass would leave the operator with
// "nothing happened".
func TestFetch_ResultSumsEachSourcesOutcomes(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "s1", Kind: "archive", URI: "coll-1", Enabled: true},
			{ID: "s2", Kind: "archive", URI: "coll-2", Enabled: true},
		},
		offers: []source.Item{
			{ID: "reel", URL: "https://archive.org/details/reel", DurationMS: 30 * 60 * 1000},
			{ID: "spot", URL: "https://archive.org/details/spot", DurationMS: 45 * 1000},
		},
	}
	l := limits(10, 2000)
	l.Compilations = acquisition.CompilationGate{
		Take: func() bool { return false },
		Over: func() time.Duration { return 2 * time.Minute },
	}
	res, err := newFetcher(t, stub, l).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := source.Outcomes{source.OutcomeTooLong: 2, source.OutcomeQueued: 2}
	if !maps.Equal(res.Outcomes, want) {
		t.Fatalf("pass outcomes = %v, want %v — one reel held back and one spot queued per source", res.Outcomes, want)
	}
}

// Choosing one duration cut per campaign is YouTube's: its cursor can split one listing across
// checks. Another provider has no preferred cut, so a title that names its length ("30 second
// spot") is an ordinary item, not one already known. Until this was scoped, every such archive.org
// item was skipped as already_known, and never fetched (#1375 to here).
func TestFetch_ANonYouTubeTitleThatNamesItsLengthIsStillTaken(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers: []source.Item{
			{ID: "cola", URL: "https://archive.org/details/cola", Title: "Acme Cola 30 second spot", DurationMS: 30 * 1000},
			{ID: "plain", URL: "https://archive.org/details/plain", Title: "Acme Cola spot", DurationMS: 30 * 1000},
		},
	}
	res, err := newFetcher(t, stub, limits(10, 2000)).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := append([]string(nil), stub.queuedIDs...)
	sort.Strings(got)
	if strings.Join(got, ",") != "cola,plain" || res.Skipped != 0 {
		t.Fatalf("queued %v with %d skipped, want cola and plain and nothing skipped", got, res.Skipped)
	}
}

func TestFetch_RanksMetadataInsteadOfTakingProviderOrder(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers: []source.Item{
			{ID: "first-low", URL: "https://archive.org/details/first-low", Height: 240},
			{ID: "second-hd", URL: "https://archive.org/details/second-hd", Height: 1080, License: "cc-by"},
		},
	}
	res, err := newFetcher(t, stub, limits(1, 2000)).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 1 || len(stub.queuedIDs) != 1 || stub.queuedIDs[0] != "second-hd" {
		t.Fatalf("scheduled selection queued %v, want the declared-rights HD item", stub.queuedIDs)
	}
}

func TestFetch_EnumeratesTheRegisteredProviderKind(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "youtube:kids", Kind: "youtube", URI: "https://youtube.com/@kids/videos", Enabled: true}},
		offers:  []source.Item{youtubeRef("video-1", 30*time.Second)},
	}
	if _, err := newFetcher(t, stub, limits(2, 2000)).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(stub.listedKinds) != 1 || stub.listedKinds[0] != "youtube" {
		t.Fatalf("enumerated kinds = %v, want the registered YouTube lane", stub.listedKinds)
	}
	if stub.sourceKind != "youtube" {
		t.Fatalf("queued source kind = %q, want the registered YouTube kind", stub.sourceKind)
	}
}

func TestFetch_ScheduledSelectionKeepsProviderNamespacesDistinct(t *testing.T) {
	stub := &fetchStub{sources: []acquisition.FetchSource{
		{ID: "archive:classic", Kind: "archive", URI: "https://archive.org/details/classic", Enabled: true},
		{ID: "youtube:classic", Kind: "youtube", URI: "https://youtube.com/@classic/videos", Enabled: true},
	}}
	enum := sourceEnum(func(src acquisition.FetchSource) []source.Item {
		if src.Kind == "youtube" {
			item := youtubeRef("abcdef12345", 30*time.Second)
			item.Height = 1080
			return []source.Item{item}
		}
		return []source.Item{{ID: "abcdef12345", URL: "https://archive.org/details/abcdef12345", Height: 1080}}
	})
	f := acquisition.NewFetcher(fetchStoreWithRemoteStates{fetchStub: stub}, providersOver(t, enum.list, nil), stub, limits(1, 2000), discardLog())
	res, err := f.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 2 || len(stub.queued) != 2 {
		t.Fatalf("queued=%d urls=%v, want both provider-specific candidates", res.Queued, stub.queued)
	}
}

func TestFetch_PreservesCaseSensitiveYouTubeItemIdentity(t *testing.T) {
	upperRef, lowerRef := youtubeRef("AbCd123", 30*time.Second), youtubeRef("abcd123", 30*time.Second)
	upperRef.Title, lowerRef.Title = "Upper title", "Lower title"
	stub := &fetchStub{sources: []acquisition.FetchSource{{ID: "youtube:case", Kind: "youtube", URI: "https://youtube.com/@case/videos", Enabled: true}}, offers: []source.Item{upperRef, lowerRef}}
	res, err := newFetcher(t, stub, limits(2, 2000)).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 2 || !reflect.DeepEqual(stub.queuedIDs, []string{"AbCd123", "abcd123"}) {
		t.Fatalf("queued=%d ids=%v, want both case-sensitive IDs", res.Queued, stub.queuedIDs)
	}
}

func TestFetch_TypedRemoteStatesExcludeOnlyExactIdentity(t *testing.T) {
	upper := acquisition.RemoteIdentity{Provider: "youtube", SourceID: "youtube:case", RemoteID: "AbCd123"}
	stub := &fetchStub{sources: []acquisition.FetchSource{{ID: upper.SourceID, Kind: upper.Provider, URI: "https://youtube.com/@case/videos", Enabled: true}}, offers: []source.Item{youtubeRef(upper.RemoteID, 30*time.Second), youtubeRef("abcd123", 30*time.Second)}}
	res, err := newFetcherWithRemoteStates(t, stub, limits(2, 2000), map[string]acquisition.ExistingRemoteState{upper.Key(): acquisition.RemoteCatalogued}).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 || len(stub.queued) != 1 || stub.queued[0] != "https://youtube.com/watch?v=abcd123" {
		t.Fatalf("result=%+v queued=%v, want only unrelated identity URL", res, stub.queued)
	}
}

func TestFetch_FailedQueueLeavesIdentityEligibleForHealthyRetry(t *testing.T) {
	states := map[string]acquisition.ExistingRemoteState{}
	stub := &fetchStub{sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}}, offers: refs("retry"), ingestErr: errors.New("temporary")}
	f := newFetcherWithRemoteStates(t, stub, limits(2, 2000), states)
	if _, err := f.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(states) != 0 {
		t.Fatalf("states mutated after failed queue: %v", states)
	}
	stub.ingestErr = nil
	res, err := f.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 1 || len(stub.queued) != 1 {
		t.Fatalf("retry result=%+v queued=%v, want healthy retry", res, stub.queued)
	}
}

// A disabled source is not polled. The Sources switch claims Loomarr "stops scanning, searching
// and downloading" from it; auto-fetch honouring anything less makes that copy false.
func TestFetch_SkipsDisabledSources(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: false}},
		offers:  refs("a", "b"),
	}
	res, _ := newFetcher(t, stub, limits(10, 2000)).Run(context.Background())
	if res.SourcesPolled != 0 || len(stub.queued) != 0 {
		t.Errorf("a switched-off source was polled (%d) and queued %v", res.SourcesPolled, stub.queued)
	}
	if stub.calls != 0 {
		t.Error("a switched-off source was still listed upstream — the switch must stop the request")
	}
}

func TestFetch_ManualCheckRefusesADisabledSource(t *testing.T) {
	stub := &fetchStub{sources: []acquisition.FetchSource{{
		ID: "off", Kind: "archive", URI: "collection", Enabled: false,
	}}}

	_, err := newFetcher(t, stub, limits(10, 2000)).RunSource(t.Context(), "off")
	if !errors.Is(err, cliplibrary.ErrSourceDisabled) || stub.catalogCalls != 0 || stub.calls != 0 {
		t.Fatalf("disabled manual check = %v, catalog/provider calls = %d/%d; want refusal before work",
			err, stub.catalogCalls, stub.calls)
	}
}

// The config-backed rows are SCANNED, not fetched. They have no URI, and polling them would be a
// request to nowhere.
func TestFetch_SkipsFolderAndLibraryRows(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "folder", Kind: "folder", URI: "", Enabled: true},
			{ID: "library", Kind: "library", URI: "", Enabled: true},
		},
		offers: refs("a"),
	}
	res, _ := newFetcher(t, stub, limits(10, 2000)).Run(context.Background())
	if res.SourcesPolled != 0 || len(stub.queued) != 0 {
		t.Error("a config-backed row was polled — those are scanned, not downloaded from")
	}
}

// A source whose provider is not registered is inert: a scheduled pass skips it, says so once, and
// leaves the row to be fetched again when the provider is back. A scanned provider's source, even
// one with an address, is never fetched either, and a manual check of either polls nothing.
func TestFetch_ASourceWhoseProviderIsNotFetchedIsInert(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "vimeo-src", Kind: "vimeo", URI: "https://vimeo.com/channels/x", Enabled: true},
			{ID: "scanned-src", Kind: "folder", URI: "/media/clips", Enabled: true},
			{ID: "s1", Kind: "archive", URI: "coll", Enabled: true},
		},
		offers: refs("a"),
	}
	var logged bytes.Buffer
	fetcher := acquisition.NewFetcher(fetchStoreWithRemoteStates{fetchStub: stub}, providersOver(t, stub.list, nil), stub, limits(10, 2000),
		slog.New(slog.NewTextHandler(&logged, nil)))

	for range 2 {
		res, err := fetcher.Run(t.Context())
		if err != nil {
			t.Fatalf("a scheduled pass failed on an inert source: %v", err)
		}
		if res.SourcesPolled != 1 || res.Queued != 1 {
			t.Fatalf("pass = %+v, want only the archive source polled", res)
		}
		delete(stub.checked, "s1")
	}
	if stub.claimCalls != 2 || !reflect.DeepEqual(stub.listed, []string{"coll", "coll"}) {
		t.Fatalf("claims=%d listed=%v, want only the archive source claimed and listed, once per pass", stub.claimCalls, stub.listed)
	}
	if n := strings.Count(logged.String(), "provider is not registered or not fetched"); n != 1 {
		t.Fatalf("logged %d inert reports over two passes, want one:\n%s", n, logged.String())
	}

	for _, id := range []string{"vimeo-src", "scanned-src"} {
		if res, err := fetcher.RunSource(t.Context(), id); err != nil || res.SourcesPolled != 0 {
			t.Errorf("manual check of %s = %+v, %v, want nothing polled and no error", id, res, err)
		}
	}
	if stub.claimCalls != 2 {
		t.Fatalf("a manual check of an inert source claimed it (%d claims)", stub.claimCalls)
	}
	if status, err := fetcher.Status(t.Context()); err != nil || !status.Enabled {
		t.Fatalf("status = %+v, %v, want fetching on: the archive source is fetched", status, err)
	}
}

// A wake whose only enabled sources are inert reads source state and nothing else: it neither
// claims them nor walks the catalog, so an unregistered provider costs no more than an idle wake.
func TestFetch_AWakeWithOnlyInertSourcesStaysCheap(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "vimeo-src", Kind: "vimeo", URI: "https://vimeo.com/channels/x", Enabled: true},
			{ID: "scanned-src", Kind: "folder", URI: "/media/clips", Enabled: true},
		},
	}
	fetcher := acquisition.NewFetcher(fetchStoreWithRemoteStates{fetchStub: stub}, providersOver(t, stub.list, nil), stub,
		limits(10, 2000), nil)
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatalf("pass: %v", err)
	}
	if stub.catalogCalls != 0 || stub.claimCalls != 0 {
		t.Fatalf("catalog reads=%d claims=%d, want neither for a wake with only inert sources",
			stub.catalogCalls, stub.claimCalls)
	}
}

// ⚠ Without dedupe the job re-downloads its own output on every pass, forever. The typed remote
// state is the high-water mark; paths still count toward the catalog ceiling but cannot prove
// provider/source identity.
func TestFetch_SkipsWhatIsAlreadyInTheCatalog(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		paths:   []string{"a.mp4", "nested/b.mp4"},
		offers:  refs("a", "b", "c"),
	}
	res, _ := newFetcherWithRemoteStates(t, stub, limits(10, 2000), map[string]acquisition.ExistingRemoteState{
		(acquisition.RemoteIdentity{Provider: "archive", SourceID: "s1", RemoteID: "a"}).Key(): acquisition.RemoteCatalogued,
		(acquisition.RemoteIdentity{Provider: "archive", SourceID: "s1", RemoteID: "b"}).Key(): acquisition.RemoteCatalogued,
	}).Run(context.Background())
	if res.Skipped != 2 {
		t.Errorf("skipped %d, want 2 — a catalogued clip must be recognised as the item it came from", res.Skipped)
	}
	if len(stub.queued) != 1 || stub.queued[0] != "https://archive.org/details/c" {
		t.Errorf("queued %v, want only the new item", stub.queued)
	}
}

// A catalogued artifact remains excluded even when its stored path uses Archive's output template.
func TestFetch_SkipsCataloguedArchiveOutputTemplatePath(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		paths:   []string{"HearthpotsSoupAdvert - Hearthpot's Soup Advert 1993.mp4"},
		offers:  refs("HearthpotsSoupAdvert", "new-ad"),
	}
	res, err := newFetcherWithRemoteStates(t, stub, limits(10, 2000), map[string]acquisition.ExistingRemoteState{
		(acquisition.RemoteIdentity{Provider: "archive", SourceID: "s1", RemoteID: "HearthpotsSoupAdvert"}).Key(): acquisition.RemoteCatalogued,
	}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 {
		t.Fatalf("skipped %d, want catalogued Archive item skipped", res.Skipped)
	}
	if len(stub.queued) != 1 || stub.queued[0] != "https://archive.org/details/new-ad" {
		t.Fatalf("queued = %v, want only the new Archive item", stub.queued)
	}
}

func TestFetch_DoesNotTreatAnOrdinaryNameAsArchiveOutput(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		paths:   []string{"An ordinary catalog name - not an Archive item ID.mp4"},
		offers:  refs("An ordinary catalog name"),
	}
	res, err := newFetcher(t, stub, limits(10, 2000)).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 0 || len(stub.queued) != 1 {
		t.Fatalf("result = %+v; queued = %v, want ordinary name left unmatched", res, stub.queued)
	}
}

// A catalogued artifact remains excluded even when its stored path uses yt-dlp's output template.
func TestFetch_SkipsCataloguedYouTubeOutputTemplatePath(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "youtube:retro", Kind: "youtube", URI: "https://youtube.com/@retro/videos", Enabled: true}},
		paths:   []string{"Title for a catalogued clip [video-id].mp4"},
		offers:  []source.Item{youtubeRef("video-id", 30*time.Second)},
	}
	res, err := newFetcherWithRemoteStates(t, stub, limits(10, 2000), map[string]acquisition.ExistingRemoteState{
		(acquisition.RemoteIdentity{Provider: "youtube", SourceID: "youtube:retro", RemoteID: "video-id"}).Key(): acquisition.RemoteCatalogued,
	}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 || len(stub.queued) != 0 {
		t.Fatalf("result = %+v; queued = %v, want catalogued YouTube video skipped", res, stub.queued)
	}
	if _, stamped := stub.stamped["youtube:retro"]; stamped {
		t.Fatal("stamped a source whose catalogued YouTube video was not queued")
	}
}

// The catalog ceiling stops the pass and SAYS SO. An operator whose catalog stopped growing must
// be able to see which limit stopped it (§10) — a crawler that quietly does nothing is
// indistinguishable from one that is broken.
func TestFetch_StopsAndReportsAtTheCatalogCeiling(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		paths:   []string{"x.mp4", "y.mp4", "z.mp4"},
		offers:  refs("a"),
	}
	res, _ := newFetcher(t, stub, limits(10, 3)).Run(context.Background())
	if res.StoppedBy != "catalog" {
		t.Errorf("StoppedBy = %q, want catalog", res.StoppedBy)
	}
	if len(stub.queued) != 0 {
		t.Errorf("queued %v at the ceiling", stub.queued)
	}
}

func TestFetch_ManualCheckReportsItsCapWhenCapacityStopsIt(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{
			ID: "selected", Kind: "archive", URI: "collection", Enabled: true, MaxPerRun: 3,
		}},
		paths: []string{"a", "b"},
	}

	res, err := newFetcher(t, stub, limits(10, 2)).RunSource(t.Context(), "selected")
	if err != nil {
		t.Fatal(err)
	}
	if res.StoppedBy != "catalog" || res.MaxPerCheck != 3 || stub.calls != 0 {
		t.Fatalf("manual capacity result = %+v, provider calls = %d; want catalog stop with source cap 3",
			res, stub.calls)
	}
}

// fullCatalog is a fetcher whose catalog is at its limit of five while a set is short, after the pass
// that found it so.
func fullCatalog(t *testing.T) (*fetchStub, *acquisition.CoverageGaps, *acquisition.Fetcher) {
	t.Helper()
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		paths:   []string{"1", "2", "3", "4", "5"},
	}
	gaps := gapsOf(ads(nineties, 9))
	fetcher := newFetcher(t, stub, limits(3, 5)).
		WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) { return gaps, nil })
	if res, err := fetcher.Run(t.Context()); err != nil || res.StoppedBy != "catalog" {
		t.Fatalf("setup: Run = %+v, %v, want it stopped at the catalog limit", res, err)
	}
	return stub, &gaps, fetcher
}

// A full catalog waits for places for one source's check, or for what the sets lack when that is less.
// Once the places are there no more are asked for, whether or not another pass has run (#5152). They rest
// while most of the last downloads for what the sets lack took no place, once those are a check's worth.
func TestFetch_WaitsForPlacesInAFullCatalog(t *testing.T) {
	stub, gaps, fetcher := fullCatalog(t)
	waits := func(what string, want acquisition.Places) {
		t.Helper()
		if got, err := fetcher.WaitingForPlaces(t.Context()); err != nil || got != want {
			t.Errorf("%s: waiting for %+v, %v, want %+v", what, got, err, want)
		}
	}
	waits("a batch of three", acquisition.Places{Leave: 3})
	stub.paths = append(stub.paths, "6", "7")
	waits("two clips over the limit", acquisition.Places{Leave: 5, Over: 2})
	stub.paths = stub.paths[:3]
	waits("two places made", acquisition.Places{Leave: 1})
	stub.paths = stub.paths[:2]
	waits("all three made", acquisition.Places{})

	stub.paths = []string{"1", "2", "3", "4", "5"}
	pass := func(needs acquisition.CoverageGaps, placed, unplaced map[string]int) {
		t.Helper()
		needs.CountArrivals(placed, unplaced)
		*gaps = needs
		if _, err := fetcher.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	pass(gapsOf(ads(nineties, 2)), nil, nil)
	waits("the sets lack two", acquisition.Places{Leave: 2})
	pass(gapsOf(ads(nineties, 9)), nil, map[string]int{"era:1994": 2, "era:1984": 5, "role:psa:1994": 5})
	waits("two missed, and others were for something else", acquisition.Places{Leave: 3})
	pass(gapsOf(ads(nineties, 9)), map[string]int{"era:1994": 2, "era:1984": 5}, map[string]int{"era:1994": 2, "": 1})
	waits("three missed, one of them undated, and two took a place", acquisition.Places{Leave: 3, Rest: true})
	pass(gapsOf(ads(nineties, 9)), map[string]int{"era:1994": 3}, map[string]int{"era:1994": 2, "": 1})
	waits("as many took a place as missed", acquisition.Places{Leave: 3})
}

// Places are waited for only while a set needs them and something would fetch for it, and only then is
// the limit named as too small.
func TestFetch_WaitsForPlacesOnlyWhileASetNeedsThem(t *testing.T) {
	for name, tc := range map[string]struct {
		end    func(*fetchStub, *acquisition.CoverageGaps)
		hand   bool // it is a person's own check that follows
		unread bool // the sets can't be read
		want   int
	}{
		"nothing changed":            {end: func(*fetchStub, *acquisition.CoverageGaps) {}, want: 3},
		"a person checks a source":   {end: func(*fetchStub, *acquisition.CoverageGaps) {}, hand: true, want: 3},
		"the sets can't be read":     {end: func(*fetchStub, *acquisition.CoverageGaps) {}, unread: true, want: 3},
		"no set is short":            {end: func(_ *fetchStub, g *acquisition.CoverageGaps) { *g = gapsOf() }},
		"the source is switched off": {end: func(s *fetchStub, _ *acquisition.CoverageGaps) { s.sources[0].Enabled = false }},
		"it is checked by hand only": {end: func(s *fetchStub, _ *acquisition.CoverageGaps) { s.sources[0].NeverFetch = true }},
		"the catalog has a place":    {end: func(s *fetchStub, _ *acquisition.CoverageGaps) { s.paths = s.paths[:4] }},
		"no source is due": {end: func(s *fetchStub, _ *acquisition.CoverageGaps) {
			s.sources[0].LastCheckedAt, s.sources[0].Every = time.Now(), 7*24*time.Hour
		}},
	} {
		t.Run(name, func(t *testing.T) {
			stub, gaps, fetcher := fullCatalog(t)
			fetcher.PlacesMissing(3)
			tc.end(stub, gaps)
			if tc.unread {
				fetcher.WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) {
					return acquisition.CoverageGaps{}, errors.New("no channels")
				})
			}
			var err error
			if tc.hand {
				_, err = fetcher.RunSource(t.Context(), "s1")
			} else {
				_, err = fetcher.Run(t.Context())
			}
			if err != nil {
				t.Fatal(err)
			}
			// Full again, with the source back on, before another pass has run.
			stub.paths = []string{"1", "2", "3", "4", "5"}
			stub.sources[0].Enabled, stub.sources[0].NeverFetch = true, false
			got, err := fetcher.WaitingForPlaces(t.Context())
			if err != nil || got.Leave != tc.want {
				t.Errorf("waiting for %+v, %v, want %d clips to leave", got, err, tc.want)
			}
			status, err := fetcher.Status(t.Context())
			if named := status.StoppedBy == "catalog"; err != nil || named != (tc.want > 0) {
				t.Errorf("status = %+v, %v; want the limit named only while places are waited for", status, err)
			}
		})
	}
}

// A person's own check of a source that finds the catalog full asks for no place: nothing fetches for it
// later.
func TestFetch_APersonsCheckWaitsForNoPlace(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		paths:   []string{"1", "2", "3"},
	}
	fetcher := newFetcher(t, stub, limits(3, 3)).WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) {
		return gapsOf(ads(nineties, 9)), nil
	})
	if _, err := fetcher.RunSource(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	if got, err := fetcher.WaitingForPlaces(t.Context()); err != nil || got != (acquisition.Places{}) {
		t.Errorf("waiting for %+v, %v, want no place", got, err)
	}
}

// The limit is named too once a day has gone by in which upkeep could not tell what may go, as while
// Tunarr is away: fetching is stopped, and nothing else on the page says so. Hearing from upkeep, or no
// longer waiting, starts the day again.
func TestFetchStatus_NamesTheLimitAfterADayWithoutAnAnswer(t *testing.T) {
	stub, gaps, f := fullCatalog(t)
	now := time.Now()
	f.WithClock(func() time.Time { return now })
	after := func(d time.Duration, what, want string) {
		t.Helper()
		now = now.Add(d)
		if _, err := f.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if status, err := f.Status(t.Context()); err != nil || status.StoppedBy != want {
			t.Errorf("%s: status = %+v, %v, want stopped by %q", what, status, err, want)
		}
	}
	after(23*time.Hour, "most of a day without a word", "")
	f.PlacesMissing(0)
	after(23*time.Hour, "most of a day since upkeep spoke", "")
	after(2*time.Hour, "over a day since", "catalog")
	*gaps = gapsOf()
	after(time.Hour, "no set is short", "")
	*gaps = gapsOf(ads(nineties, 9))
	after(time.Hour, "a set is short again", "")
	after(25*time.Hour, "a day later", "catalog")
	if len(stub.queued) != 0 {
		t.Errorf("%v queued at the limit, want nothing", stub.queued)
	}
}

// The limit is named as what stops fetching once no clip could make way, and not before: until then
// clips make way for the ones the sets lack.
func TestFetchStatus_NamesTheLimitOnceNoClipCanMakeWay(t *testing.T) {
	stub, _, f := fullCatalog(t)
	calls := stub.calls
	stopped := func(what, want string) {
		t.Helper()
		status, err := f.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !status.Enabled || status.StoppedBy != want || status.CatalogClips != len(stub.paths) || status.MaxCatalog != 5 {
			t.Errorf("%s: status = %+v, want %d of 5 clips and stopped by %q", what, status, len(stub.paths), want)
		}
	}
	stopped("before upkeep has looked", "")
	f.PlacesMissing(0)
	stopped("with the places made", "")
	f.PlacesMissing(2)
	stopped("with two that cannot be", "catalog")
	if _, err := f.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	stopped("after another pass at the limit", "catalog")
	if stub.calls != calls || len(stub.queued) != 0 {
		t.Error("status check performed fetch work")
	}
	stub.paths = stub.paths[:4]
	stopped("with a clip removed", "")
	stub.paths = append(stub.paths, "5")

	stub.sources[0].NeverFetch = true
	status, err := f.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.Enabled || status.StoppedBy != "" {
		t.Errorf("disabled status = %+v, want no active stop reason", status)
	}
}

// ⚠ A polled source must be STAMPED, or the Sources tab reads "never fetched" forever while
// auto-fetch downloads from it every six hours — a row describing a source nobody has touched,
// on an install actively using it. `MarkFillerSourceFetched` shipped in V33 with no production
// caller, which is how it stayed easy to forget.
func TestFetch_StampsASourceItQueuedFrom(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers:  refs("a"),
	}
	at := time.Unix(1_800_000_000, 0).UTC()
	f := newFetcher(t, stub, limits(10, 2000)).WithClock(func() time.Time { return at })
	if _, err := f.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, ok := stub.stamped["s1"]; !ok || !got.Equal(at) {
		t.Errorf("stamped = %v (present=%v), want %v", got, ok, at)
	}
}

// ⚠ ...but only when something was ACTUALLY queued. "Last fetched" must mean "last brought
// something in": a source polled fruitlessly for a week would otherwise read as freshly
// productive, which is the opposite of what the timestamp is for.
func TestFetch_DoesNotStampASourceThatBroughtNothingIn(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		paths:   []string{"a.mp4"},
		offers:  refs("a"),
	}
	states := map[string]acquisition.ExistingRemoteState{
		(acquisition.RemoteIdentity{Provider: "archive", SourceID: "s1", RemoteID: "a"}).Key(): acquisition.RemoteCatalogued,
	}
	if _, err := newFetcherWithRemoteStates(t, stub, limits(10, 2000), states).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := stub.stamped["s1"]; ok {
		t.Error("stamped a source that queued nothing — the row would claim a productive fetch")
	}
}

// ⚠ A source may opt OUT of unattended fetching while staying ON (§10 V38c). The two are
// deliberately different: an enabled source is still searched and its clips still count, and
// collapsing them would make "stop auto-downloading from this one" require switching it off
// entirely — which also stops search.
func TestFetch_SkipsASourceThatOptedOutButStaysEnabled(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "opted-out", Kind: "archive", URI: "a", Enabled: true, NeverFetch: true},
			{ID: "normal", Kind: "archive", URI: "b", Enabled: true},
		},
		offers: refs("x"),
	}
	res, _ := newFetcher(t, stub, limits(10, 2000)).Run(context.Background())
	if res.SourcesPolled != 1 {
		t.Errorf("polled %d sources, want 1 — the opted-out source must be skipped", res.SourcesPolled)
	}
	if _, ok := stub.stamped["opted-out"]; ok {
		t.Error("an opted-out source was fetched from")
	}
}

// A source's own per-run cap beats the global. A busy collection and a small playlist want
// different numbers, which one figure served badly.
func TestFetch_PrefersASourcesOwnPerRunCap(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true, MaxPerRun: 2}},
		offers:  refs("a", "b", "c", "d", "e"),
	}
	// The global says 10; this source says 2.
	res, _ := newFetcher(t, stub, limits(10, 2000)).Run(context.Background())
	if res.Queued != 2 {
		t.Errorf("queued %d, want 2 — the source's own cap must beat the global 10", res.Queued)
	}
}

// ...and an unset override falls back to the global rather than to zero. ⚠ The failure this
// guards is a source with no override silently fetching NOTHING, which looks identical to a
// working install whose sources have all run dry.
func TestFetch_FallsBackToTheGlobalCapWhenUnset(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers:  refs("a", "b", "c", "d", "e"),
	}
	res, _ := newFetcher(t, stub, limits(3, 2000)).Run(context.Background())
	if res.Queued != 3 {
		t.Errorf("queued %d, want the global 3 — an unset override must inherit, not zero out", res.Queued)
	}
}

// A globally inherited `filler.fetch.every = 0` resolves each inheriting source to NeverFetch.
// Nothing is polled and nothing is queued, while a source with an explicit interval may still run.
func TestFetch_DisabledDoesNothing(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true, NeverFetch: true}},
		offers:  refs("a", "b"),
	}
	f := newFetcher(t, stub, limits(10, 2000))
	res, err := f.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.SourcesPolled != 0 || len(stub.queued) != 0 || stub.calls != 0 {
		t.Errorf("disabled auto-fetch still ran: polled=%d queued=%v calls=%d",
			res.SourcesPolled, stub.queued, stub.calls)
	}
}

// A row-level Fetch now is a deliberate action, not the global crawler. It must fetch exactly the
// selected enabled source, even when unattended timing is off, while retaining the ordinary cap.
func TestFetch_RunSourceFetchesOnlyTheSelectedSource(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "first", Kind: "archive", URI: "one", Enabled: true},
			{ID: "selected", Kind: "archive", URI: "two", Enabled: true, NeverFetch: true},
		},
		offers: refs("a", "b", "c"),
	}
	f := newFetcher(t, stub, limits(2, 2000))
	res, err := f.RunSource(context.Background(), "selected")
	if err != nil {
		t.Fatal(err)
	}
	if res.SourcesPolled != 1 || res.Queued != 2 {
		t.Fatalf("result = %+v, want one selected source and its bounded two items", res)
	}
	if len(stub.listed) != 1 || stub.listed[0] != "two" {
		t.Fatalf("listed = %v, want only the selected source", stub.listed)
	}
	if _, ok := stub.stamped["first"]; ok {
		t.Fatal("the unselected source was stamped as fetched")
	}
}

func TestFetch_ScheduledRunChecksOnlySourcesWhoseEffectiveIntervalIsDue(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "due", Kind: "archive", URI: "due", Enabled: true, Every: 6 * time.Hour, LastCheckedAt: now.Add(-6 * time.Hour)},
			{ID: "not-due", Kind: "archive", URI: "not-due", Enabled: true, Every: 12 * time.Hour, LastCheckedAt: now.Add(-6 * time.Hour)},
			{ID: "custom-while-global-off", Kind: "archive", URI: "custom", Enabled: true, Every: time.Hour, LastCheckedAt: now.Add(-2 * time.Hour)},
		},
		offers: refs("a"),
	}
	f := newFetcher(t, stub, limits(1, 2000)).WithClock(func() time.Time { return now })
	res, err := f.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.SourcesPolled != 2 || !reflect.DeepEqual(stub.listed, []string{"due", "custom"}) {
		t.Fatalf("result/listed = %+v / %v, want only the two due sources", res, stub.listed)
	}
}

func TestFetch_ScheduledRunWithNothingDueDoesNotReadCapacity(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	stub := &fetchStub{sources: []acquisition.FetchSource{{
		ID: "later", Kind: "archive", URI: "collection", Enabled: true,
		Every: 6 * time.Hour, LastCheckedAt: now.Add(-time.Hour),
	}}}

	res, err := newFetcher(t, stub, limits(10, 2000)).WithClock(func() time.Time { return now }).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.SourcesPolled != 0 || stub.catalogCalls != 0 || stub.calls != 0 {
		t.Fatalf("idle wake = %+v, catalog/provider calls = %d/%d; want a source-state-only no-op",
			res, stub.catalogCalls, stub.calls)
	}
}

func TestFetch_SuccessfulEmptyCheckAdvancesDueTimeWithoutClaimingAFetch(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "empty", Kind: "archive", URI: "empty", Enabled: true, Every: 6 * time.Hour}},
	}
	f := newFetcher(t, stub, limits(10, 2000)).WithClock(func() time.Time { return now })
	if _, err := f.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := stub.checked["empty"]; !got.Equal(now) {
		t.Fatalf("last check = %v, want %v", got, now)
	}
	if _, ok := stub.stamped["empty"]; ok {
		t.Fatal("an empty check claimed that it fetched an item")
	}
}

func TestFetch_NextAutomaticCheckCombinesCadenceRetryAndLease(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	base := acquisition.FetchSource{
		ID: "source", Kind: "archive", URI: "collection", Enabled: true,
		Every: 6 * time.Hour, LastCheckedAt: now.Add(-4 * time.Hour),
	}
	if got, ok := base.NextAutomaticCheck(now); !ok || !got.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("cadence next check = %v/%v, want %v/true", got, ok, now.Add(2*time.Hour))
	}
	base.CheckRetryAt = now.Add(5 * time.Hour)
	if got, _ := base.NextAutomaticCheck(now); !got.Equal(base.CheckRetryAt) {
		t.Fatalf("retry next check = %v, want %v", got, base.CheckRetryAt)
	}
	base.CheckLeaseUntil = now.Add(10 * time.Hour)
	if got, _ := base.NextAutomaticCheck(now); !got.Equal(base.CheckLeaseUntil) {
		t.Fatalf("lease next check = %v, want %v", got, base.CheckLeaseUntil)
	}
	base.NeverFetch = true
	if _, ok := base.NextAutomaticCheck(now); ok {
		t.Fatal("opted-out source projected an automatic check")
	}
}

func TestFetch_ProviderFailureUsesDurableBoundedBackoff(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{
			ID: "failing", Kind: "archive", URI: "collection", Enabled: true,
			CheckFailureCount: 2,
		}},
		enumErr: errors.New("provider unavailable"),
	}
	res, err := newFetcher(t, stub, limits(10, 2000)).WithClock(func() time.Time { return now }).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.SourcesPolled != 1 || !stub.failedChecks["failing"].Equal(now.Add(15*time.Minute)) {
		t.Fatalf("failure result/retry = %+v / %v, want third-failure 15m backoff", res, stub.failedChecks)
	}
	if got := acquisition.SourceCheckRetryDelay(20); got != time.Hour {
		t.Fatalf("retry cap = %v, want 1h", got)
	}
}

func TestFetch_ScheduledBackoffIsSkippedButManualCheckBypassesIt(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{
			ID: "retrying", Kind: "archive", URI: "collection", Enabled: true,
			CheckRetryAt: now.Add(time.Hour), MaxPerRun: 3,
		}},
		offers: refs("a"),
	}
	fetcher := newFetcher(t, stub, limits(10, 2000)).WithClock(func() time.Time { return now })
	if res, err := fetcher.Run(t.Context()); err != nil || res.SourcesPolled != 0 || stub.calls != 0 {
		t.Fatalf("scheduled backoff result = %+v calls=%d err=%v", res, stub.calls, err)
	}
	res, err := fetcher.RunSource(t.Context(), "retrying")
	if err != nil || res.SourcesPolled != 1 || res.MaxPerCheck != 3 || stub.calls != 1 {
		t.Fatalf("manual retry result = %+v calls=%d err=%v", res, stub.calls, err)
	}
}

func TestFetch_ManualCheckRefusesAnActiveSourceClaim(t *testing.T) {
	stub := &fetchStub{
		sources:      []acquisition.FetchSource{{ID: "active", Kind: "archive", URI: "collection", Enabled: true}},
		activeChecks: map[string]bool{"active": true},
	}
	_, err := newFetcher(t, stub, limits(10, 2000)).RunSource(t.Context(), "active")
	if !errors.Is(err, acquisition.ErrSourceCheckInProgress) || stub.calls != 0 {
		t.Fatalf("active check error/calls = %v/%d, want in-progress and no provider call", err, stub.calls)
	}
}

func TestFetch_ManualCheckRejectsAnUnknownSource(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "known", Kind: "archive", URI: "collection", Enabled: true}},
	}
	_, err := newFetcher(t, stub, limits(10, 2000)).RunSource(t.Context(), "missing")
	if !errors.Is(err, acquisition.ErrFetchSourceNotFound) || stub.catalogCalls != 0 || stub.calls != 0 {
		t.Fatalf("unknown source error/catalog/provider calls = %v/%d/%d, want not-found and no work", err, stub.catalogCalls, stub.calls)
	}
}

// Scheduled fetching is resilient across independently failing sources, but Fetch now is a direct
// admin request and must not return success when its selected source could not queue anything.
func TestFetch_RunSourceReportsQueueFailure(t *testing.T) {
	want := errors.New("ingest tooling unavailable")
	stub := &fetchStub{
		sources:   []acquisition.FetchSource{{ID: "selected", Kind: "archive", URI: "two", Enabled: true}},
		offers:    refs("a"),
		ingestErr: want,
	}

	_, err := newFetcher(t, stub, limits(2, 2000)).RunSource(context.Background(), "selected")
	if !errors.Is(err, want) {
		t.Fatalf("RunSource error = %v, want wrapped queue failure", err)
	}
}

func TestFetch_ScheduledRunKeepsQueueFailureBestEffort(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "first", Kind: "archive", URI: "one", Enabled: true},
			{ID: "second", Kind: "archive", URI: "two", Enabled: true},
		},
		offers:    refs("a"),
		ingestErr: errors.New("one source cannot queue"),
	}

	res, err := newFetcher(t, stub, limits(2, 2000)).Run(context.Background())
	if err != nil {
		t.Fatalf("scheduled Run error = %v, want per-source failure isolated", err)
	}
	if res.SourcesPolled != 2 || res.Queued != 0 {
		t.Fatalf("scheduled result = %+v, want both sources attempted and none queued", res)
	}
}

func TestFetch_AsksHomeSourcesBeforeFallbackCountries(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "au", Kind: "archive", URI: "au", Enabled: true, Region: 2},
			{ID: "us", Kind: "archive", URI: "us", Enabled: true},
			{ID: "gb", Kind: "archive", URI: "gb", Enabled: true, Region: 1},
		},
		offers: refs("a"),
	}
	if _, err := newFetcher(t, stub, limits(1, 2000)).Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"us", "gb", "au"}; !slices.Equal(stub.listed, want) {
		t.Fatalf("listed %v, want %v", stub.listed, want)
	}
}
