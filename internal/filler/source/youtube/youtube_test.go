package youtube_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/filler/source/youtube"
	"github.com/loomarr/loomarr/internal/testkit"
)

func video(id string) source.Item {
	return source.Item{
		ID: id, URL: "https://www.youtube.com/watch?v=" + id,
		DurationMS: 30_000, DurationKnown: true,
	}
}

func titled(id, title string, duration time.Duration) source.Item {
	item := video(id)
	item.Title, item.DurationMS = title, int(duration.Milliseconds())
	return item
}

func ids(items []source.Item) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = item.ID
	}
	return out
}

// videos are n items, v1 at the front.
func videos(n int) []source.Item {
	items := make([]source.Item, n)
	for i := range items {
		items[i] = video(fmt.Sprintf("v%d", i+1))
	}
	return items
}

// listOf is a provider over a channel that holds items, recording the spans the last listing asked for.
func listOf(items []source.Item, asked *[]fetch.Span) *youtube.Provider {
	return youtube.New(func(_ context.Context, _ string, spans ...fetch.Span) ([]youtube.Entry, error) {
		if asked != nil {
			*asked = spans
		}
		var out []youtube.Entry
		for _, span := range spans {
			for at := span.First; at <= min(span.Last, len(items)); at++ {
				out = append(out, youtube.Entry{Item: items[at-1], Position: at})
			}
		}
		return out, nil
	})
}

func at(place int) source.Checkpoint { return source.Checkpoint{Cursor: strconv.Itoa(place)} }

func list(t *testing.T, p *youtube.Provider, cp source.Checkpoint, req source.ListRequest) source.Listing {
	t.Helper()
	listing, err := p.List(t.Context(), source.Source{ID: "s", URI: "target", Checkpoint: cp}, req)
	if err != nil {
		t.Fatal(err)
	}
	return listing
}

// Registration is stricter than ingest: a registered source is fetched unattended, so a typo'd or
// look-alike host must be refused rather than stored as a row that can never fetch.
func TestProvider_AddressAcceptsOnlyYouTubeHosts(t *testing.T) {
	p := youtube.New(nil)
	for _, tc := range []struct{ in, want string }{
		{"https://www.youtube.com/playlist?list=PL123", "https://www.youtube.com/playlist?list=PL123"},
		{"youtube.com/@vault/videos", "https://youtube.com/@vault/videos"},
		{"https://youtu.be/abc", "https://youtu.be/abc"},
		{"  https://m.youtube.com/channel/UC1  ", "https://m.youtube.com/channel/UC1"},

		{"", ""},
		{"https://example.com/playlist?list=PL123", ""},
		{"https://youtube.com.evil.test/playlist?list=PL123", ""},
		{"https://www.youtube.com/", ""},
	} {
		if got := p.Address(tc.in); got != tc.want {
			t.Errorf("Address(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// Without yt-dlp the provider still answers, naming the sentinel the API turns into advice.
func TestProvider_FinderFailsWithTheProviderSentinelWhenUnavailable(t *testing.T) {
	p := youtube.New(nil)
	if _, err := p.Suggest(t.Context(), "retro", 3); !errors.Is(err, acquisition.ErrSourceProvider) {
		t.Errorf("Suggest without a finder = %v, want acquisition.ErrSourceProvider", err)
	}
	if _, err := p.Resolve(t.Context(), "https://www.youtube.com/@vault"); !errors.Is(err, acquisition.ErrSourceProvider) {
		t.Errorf("Resolve without a finder = %v, want acquisition.ErrSourceProvider", err)
	}
}

func TestProvider_IsFetched(t *testing.T) {
	p := youtube.New(nil)
	if p.ID() != "youtube" || !p.Describe().Fetched {
		t.Fatalf("provider = %q %+v, want the fetched youtube provider", p.ID(), p.Describe())
	}
	var _ source.Lister = p
}

func TestList_FailsWhenTheListingCannotBeRead(t *testing.T) {
	boom := errors.New("yt-dlp failed")
	failing := youtube.New(func(context.Context, string, ...fetch.Span) ([]youtube.Entry, error) { return nil, boom })
	if _, err := failing.List(t.Context(), source.Source{URI: "x"}, source.ListRequest{List: 1}); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the listing's own", err)
	}
	if _, err := youtube.New(nil).List(t.Context(), source.Source{URI: "x"}, source.ListRequest{List: 1}); err == nil {
		t.Fatal("a provider without an enumerator listed")
	}
}

// Every item of a source longer than a page is offered once in a walk, which then starts over.
func TestList_WalksTheWholeSourceAcrossChecks(t *testing.T) {
	const page = youtube.PageItems
	items := videos(2*page + 200)
	had := map[string]bool{}
	req := source.ListRequest{List: 2, Known: func(item source.Item) bool { return had[item.ID] }}
	var cp source.Checkpoint
	for i, want := range []struct {
		offered, known int
		cp             source.Checkpoint
	}{
		{offered: page, cp: at(page)},
		{offered: page, cp: at(2 * page)},
		{offered: 200},
		{known: page, cp: at(page)},
	} {
		got := list(t, listOf(items, nil), cp, req)
		if len(got.Items) != want.offered || got.Checkpoint != want.cp ||
			got.Outcomes[source.OutcomeAlreadyKnown] != want.known || got.ReplaceOutcomes != (cp == source.Checkpoint{}) {
			t.Fatalf("check %d offered %d, left %+v, counted %v, replace=%v; want %+v",
				i+1, len(got.Items), got.Checkpoint, got.Outcomes, got.ReplaceOutcomes, want)
		}
		for _, item := range got.Items {
			had[item.ID] = true
		}
		cp = got.Checkpoint
	}
	if len(had) != len(items) {
		t.Fatalf("a walk offered %d of %d items", len(had), len(items))
	}
}

// A check deep in a channel still finds what was uploaded since, and does not count the front's other
// items, which the walk counts when it passes them.
func TestList_LooksAtTheFrontFromAnywhereInTheWalk(t *testing.T) {
	items := append([]source.Item{video("new"), titled("new-short", "", time.Second)}, videos(youtube.PageItems+10)...)
	var asked []fetch.Span
	got := list(t, listOf(items, &asked), at(youtube.PageItems), source.ListRequest{
		MinDuration: 10 * time.Second,
		Known:       func(item source.Item) bool { return item.ID != "new" && item.ID != "v501" },
	})
	want := []fetch.Span{{First: 1, Last: youtube.FrontItems}, {First: youtube.PageItems + 1, Last: 2 * youtube.PageItems}}
	if !reflect.DeepEqual(asked, want) {
		t.Fatalf("read %v, want the front and the next page %v", asked, want)
	}
	if !reflect.DeepEqual(ids(got.Items), []string{"new", "v501"}) ||
		!reflect.DeepEqual(got.Outcomes, source.Outcomes{source.OutcomeAlreadyKnown: 11}) {
		t.Fatalf("offered %v, counted %v; want the upload and the page's new item, and the page's 11 known ones", ids(got.Items), got.Outcomes)
	}
}

// Videos that leave a channel move the rest forward. A source that ends before the place a walk has
// reached starts over.
func TestList_StartsOverWhenTheSourceEndsBeforeItsPlace(t *testing.T) {
	got := list(t, listOf(videos(40), nil), at(youtube.PageItems), source.ListRequest{
		Known: func(source.Item) bool { return true },
	})
	if len(got.Items) != 0 || got.Checkpoint != (source.Checkpoint{}) {
		t.Fatalf("offered %v, left %+v, want the walk at its start", ids(got.Items), got.Checkpoint)
	}
}

func TestList_TurnsBackAtTheDeepestItem(t *testing.T) {
	items := videos(youtube.DeepestItem + 100)
	got := list(t, listOf(items, nil), at(youtube.DeepestItem-youtube.PageItems), source.ListRequest{})
	if got.Checkpoint != (source.Checkpoint{}) {
		t.Fatalf("left %+v, want the walk at its start", got.Checkpoint)
	}
}

// A cursor that names no place, such as a video's id, starts the walk, and its outcomes replace the
// earlier ones.
func TestList_StartsOverFromACursorThatIsNoPlace(t *testing.T) {
	for _, cursor := range []string{"dQw4w9WgXcQ", "0", "-500"} {
		var asked []fetch.Span
		got := list(t, listOf(videos(2), &asked), source.Checkpoint{Cursor: cursor}, source.ListRequest{})
		if !reflect.DeepEqual(ids(got.Items), []string{"v1", "v2"}) || !got.ReplaceOutcomes ||
			!reflect.DeepEqual(asked, []fetch.Span{{First: 1, Last: youtube.PageItems}}) {
			t.Fatalf("cursor %q: read %v, offered %v, replace=%v; want a walk from the front", cursor, asked, ids(got.Items), got.ReplaceOutcomes)
		}
	}
}

// A place whose video the listing does not identify is counted and does not end the walk.
func TestList_WalksPastAPlaceWithNoVideo(t *testing.T) {
	items := videos(youtube.PageItems + 1)
	items[youtube.PageItems-1] = source.Item{}
	got := list(t, listOf(items, nil), source.Checkpoint{}, source.ListRequest{})
	if got.Checkpoint != at(youtube.PageItems) || got.Outcomes[source.OutcomeMetadataIncomplete] != 1 {
		t.Fatalf("left %+v, counted %v, want the walk to go on", got.Checkpoint, got.Outcomes)
	}
}

// A playlist can hold one video twice.
func TestList_OffersAVideoOnce(t *testing.T) {
	got := list(t, listOf([]source.Item{video("v1"), video("v2"), video("v1")}, nil), source.Checkpoint{}, source.ListRequest{})
	if !reflect.DeepEqual(ids(got.Items), []string{"v1", "v2"}) || got.Outcomes[source.OutcomeAlreadyKnown] != 1 {
		t.Fatalf("got = %v %v, want each video once", ids(got.Items), got.Outcomes)
	}
}

func TestList_CountsWhatTheCallerHasAsKnown(t *testing.T) {
	items := []source.Item{video("v1"), video("v2"), video("v3")}
	got := list(t, listOf(items, nil), source.Checkpoint{}, source.ListRequest{
		List: 1, Known: func(item source.Item) bool { return item.ID != "v3" },
	})
	if !reflect.DeepEqual(ids(got.Items), []string{"v3"}) || got.Outcomes[source.OutcomeAlreadyKnown] != 2 {
		t.Fatalf("got = %v %v, want the one unknown item after two known ones", ids(got.Items), got.Outcomes)
	}
}

// The flat listing's own metadata rules an item out before anything is downloaded, each for a
// reason the operator can read.
func TestList_ScreensItemsByTheirMetadata(t *testing.T) {
	items := []source.Item{
		video("eligible"),
		titled("short", "", 9*time.Second),
		titled("long", "", 121*time.Second),
		{ID: "unknown", URL: "u"},
		{ID: "live", URL: "u", DurationKnown: true, DurationMS: 30_000, LiveStatus: "is_live"},
		{ID: "past-live", URL: "u", DurationKnown: true, DurationMS: 30_000, LiveStatus: "post_live"},
		{ID: "upcoming", URL: "u", DurationKnown: true, DurationMS: 30_000, LiveStatus: "is_upcoming"},
		{ID: "private", URL: "u", DurationKnown: true, DurationMS: 30_000, Availability: "private"},
		{ID: "gated", URL: "u", DurationKnown: true, DurationMS: 30_000, Availability: "needs_auth"},
		{ID: "no-url", DurationKnown: true, DurationMS: 30_000},
		{ID: "", URL: "u", DurationKnown: true, DurationMS: 30_000},
	}
	got := list(t, listOf(items, nil), source.Checkpoint{}, source.ListRequest{
		List: 20, MinDuration: 10 * time.Second, MaxDuration: 2 * time.Minute,
	})
	want := source.Outcomes{
		source.OutcomeTooShort: 1, source.OutcomeTooLong: 1,
		source.OutcomeMetadataIncomplete: 3, source.OutcomeLive: 2,
		source.OutcomeUpcoming: 1, source.OutcomePrivate: 1, source.OutcomeUnavailable: 1,
	}
	if !reflect.DeepEqual(ids(got.Items), []string{"eligible"}) || !reflect.DeepEqual(got.Outcomes, want) {
		t.Fatalf("got = %v %v, want only the eligible item and %v", ids(got.Items), got.Outcomes, want)
	}
}

// The caller's rejection comes first: its outcome is the one counted, and the item is not offered.
func TestList_AsksTheCallersRejectionFirst(t *testing.T) {
	reel := titled("reel", "", 30*time.Minute)
	got := list(t, listOf([]source.Item{reel, video("spot")}, nil), source.Checkpoint{}, source.ListRequest{
		List: 5, Reject: func(item source.Item) (source.Outcome, bool) {
			return source.OutcomeTooLong, item.ID == "reel"
		},
	})
	if !reflect.DeepEqual(ids(got.Items), []string{"spot"}) || got.Outcomes[source.OutcomeTooLong] != 1 {
		t.Fatalf("got = %v %v", ids(got.Items), got.Outcomes)
	}
}

// One campaign published as several duration cuts is offered as its fullest cut, whichever part of
// what a check reads holds each.
func TestList_OffersOneCutPerCampaign(t *testing.T) {
	short := titled("qb-15", "HH X GFL QB Rory :15 sec. spot", 15*time.Second)
	long := titled("qb-30", "HH X GFL QB Rory :30 sec. spot", 30*time.Second)
	other := titled("hot-takes", "Hot Takes - 30 Sec", 30*time.Second)
	items := []source.Item{short, other, long}

	got := list(t, listOf(items, nil), source.Checkpoint{}, source.ListRequest{List: 5})
	if !reflect.DeepEqual(ids(got.Items), []string{"hot-takes", "qb-30"}) ||
		got.Outcomes[source.OutcomeAlreadyKnown] != 1 {
		t.Fatalf("got = %v %v, want the fuller QB cut and the other campaign, the :15 cut counted known", ids(got.Items), got.Outcomes)
	}

	// The :15 cut is at the front, the :30 on the page the check has reached.
	items = append(append([]source.Item{short}, videos(youtube.PageItems-1)...), long)
	deep := list(t, listOf(items, nil), at(youtube.PageItems), source.ListRequest{
		Known: func(item source.Item) bool { return item.Title == "" },
	})
	if !reflect.DeepEqual(ids(deep.Items), []string{"qb-30"}) {
		t.Fatalf("the check offered %v, want the QB campaign once, as its fuller cut", ids(deep.Items))
	}
}

func TestList_TiesBetweenCutsBreakOnHeightThenID(t *testing.T) {
	a := titled("a", "Acme :30 sec spot", 30*time.Second)
	b := titled("b", "Acme :30 sec spot", 30*time.Second)
	b.Height = 1080
	c := titled("c", "Acme :30 sec spot", 30*time.Second)
	c.Height = 1080
	got := list(t, listOf([]source.Item{a, c, b}, nil), source.Checkpoint{}, source.ListRequest{List: 5})
	if !reflect.DeepEqual(ids(got.Items), []string{"b"}) {
		t.Fatalf("got %v, want the tallest cut, the lowest id among equals", ids(got.Items))
	}
}

// The listing of a source that reads through yt-dlp carries every field the provider screens on, and the
// description its items are chosen by.
func TestYtDlp_ReadsTheFlatListing(t *testing.T) {
	ytdlp := testkit.Executable(t, "yt-dlp", `#!/bin/sh
case "$*" in
  *--no-config*--flat-playlist*--skip-download*--dump-single-json*--playlist-items\ 4-7*https://www.youtube.com/@retroads/videos) ;;
  *) exit 9 ;;
esac
printf '%s\n' '{"requested_entries":[4],"entries":[{"id":"one","webpage_url":"https://www.youtube.com/watch?v=one","description":"Taped off air.","duration":31.5,"availability":"public","live_status":"not_live"}]}'
`)
	items, err := youtube.YtDlp(fetch.NewYouTubeEnumerator(ytdlp))(t.Context(), "https://www.youtube.com/@retroads/videos", fetch.Span{First: 4, Last: 7})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Position != 4 || items[0].ID != "one" || items[0].URL != "https://www.youtube.com/watch?v=one" ||
		items[0].Description != "Taped off air." || !items[0].DurationKnown || items[0].DurationMS != 31_500 ||
		items[0].Availability != "public" || items[0].LiveStatus != "not_live" {
		t.Fatalf("items = %+v, want bounded YouTube result", items)
	}
}

// A finder given an address checks it; given words it searches. The provider draws the line.
func TestProvider_RecognizesAddressesNotWords(t *testing.T) {
	p := youtube.New(nil)
	for in, want := range map[string]bool{
		"https://www.youtube.com/@vault/videos": true,
		"youtu.be/abc":                          true,
		"@vault":                                true,
		"UCabcdefghijklmnop":                    true,
		"PLabcdefghij":                          true,
		"retro ads":                             false,
		"vault":                                 false,
		"https://example.com/watch":             false,
	} {
		if got := p.Recognizes(in); got != want {
			t.Errorf("Recognizes(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestProvider_LinksToItsOwnPages(t *testing.T) {
	p := youtube.New(nil)
	if got := p.SourceURL(" https://www.youtube.com/@vault "); got != "https://www.youtube.com/@vault" {
		t.Errorf("SourceURL = %q", got)
	}
	if got := p.EmbedURL("https://www.youtube.com/watch?v=abc_123"); got != "https://www.youtube-nocookie.com/embed/abc_123?autoplay=1&playsinline=1" {
		t.Errorf("EmbedURL = %q", got)
	}
	for _, refused := range []string{"https://youtube.com.evil.test/watch?v=abc", "https://www.youtube.com/watch?v=a/../b", "https://www.youtube.com/watch", "::"} {
		if got := p.EmbedURL(refused); got != "" {
			t.Errorf("EmbedURL(%q) = %q, want none", refused, got)
		}
	}
}
