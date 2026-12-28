package fetch_test

import (
	"testing"

	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/testkit"
)

const retroAds = "https://www.youtube.com/@retroads/videos"

// listing is a yt-dlp that answers a listing of the selected places with out, and refuses any other call.
func listing(t *testing.T, selection, out string) *fetch.YouTubeEnumerator {
	t.Helper()
	return fetch.NewYouTubeEnumerator(testkit.Executable(t, "yt-dlp", `#!/bin/sh
case "$*" in
  "--no-config --flat-playlist --skip-download --dump-single-json --playlist-items `+selection+` `+retroAds+`") ;;
  *) exit 9 ;;
esac
printf '%s\n' '`+out+`'
`))
}

func TestYouTubeEnumeratorListsOnlyTheBoundedAuthorizedTarget(t *testing.T) {
	items, err := listing(t, "1-2", `{"playlist_count":3,"entries":[{"id":"one","url":"https://www.youtube.com/watch?v=one","title":"One reel","description":"Taped off air.","license":"Creative Commons","release_year":1987,"upload_date":"20260831","duration":92.5,"height":720,"availability":"public","live_status":"not_live"},{"id":"two","availability":"private","live_status":"is_upcoming"}]}`).
		Enumerate(t.Context(), retroAds, fetch.Span{First: 1, Last: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "one" || items[1].ID != "two" {
		t.Fatalf("items = %+v, want the two bounded playlist entries", items)
	}
	if items[0].URL != "https://www.youtube.com/watch?v=one" || items[1].URL != "https://www.youtube.com/watch?v=two" {
		t.Fatalf("item URLs = %+v, want downloadable per-item URLs", items)
	}
	if items[0].Title != "One reel" || items[0].Description != "Taped off air." || items[0].License != "Creative Commons" ||
		items[0].ReleaseYear != 1987 || items[0].PublishedAt != "20260831" ||
		items[0].DurationMS != 92_500 || !items[0].DurationKnown || items[0].Height != 720 ||
		items[0].Availability != "public" || items[0].LiveStatus != "not_live" {
		t.Fatalf("metadata = %+v, want flat-playlist observations", items[0])
	}
	if items[1].DurationKnown || items[1].Availability != "private" || items[1].LiveStatus != "is_upcoming" {
		t.Fatalf("private/upcoming metadata = %+v, want an unknown duration retained for policy", items[1])
	}
	// yt-dlp leaves the places out of a listing that starts at the front and has no gap.
	if items[0].Position != 1 || items[1].Position != 2 {
		t.Fatalf("positions = %d, %d, want 1 and 2", items[0].Position, items[1].Position)
	}
}

func TestYouTubeEnumeratorPlacesEachItemOfSeveralSpans(t *testing.T) {
	spans := []fetch.Span{{First: 1, Last: 1}, {First: 501, Last: 1000}}
	items, err := listing(t, "1-1,501-1000", `{"requested_entries":[1,501,502],"entries":[{"id":"one"},{"id":"far"},null]}`).
		Enumerate(t.Context(), retroAds, spans...)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || items[0].Position != 1 || items[1].Position != 501 || items[1].ID != "far" {
		t.Fatalf("items = %+v, want each at the place yt-dlp gives it", items)
	}
	if items[2].Position != 502 || items[2].ID != "" || items[2].URL != "" {
		t.Fatalf("unidentified item = %+v, want its place kept", items[2])
	}
}

func TestYouTubeEnumeratorRefusesPlacesThatDoNotMatchTheEntries(t *testing.T) {
	if items, err := listing(t, "1-9", `{"requested_entries":[1,4],"entries":[{"id":"one"}]}`).
		Enumerate(t.Context(), retroAds, fetch.Span{First: 1, Last: 9}); err == nil {
		t.Fatalf("items = %+v, want an error rather than guessed places", items)
	}
}

func TestYouTubeEnumeratorRefusesAnUnavailableTool(t *testing.T) {
	if _, err := fetch.NewYouTubeEnumerator("").Enumerate(
		t.Context(), "https://www.youtube.com/playlist?list=PL1", fetch.Span{First: 1, Last: 2}); err == nil {
		t.Fatal("enumeration succeeded without yt-dlp")
	}
}
