package fetch

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/loomarr/loomarr/internal/media/bgexec"
)

// EnumeratedItem is one video listed from an operator-authorized YouTube target.
type EnumeratedItem struct {
	// Position is the video's place in the target, counted from 1.
	Position int
	// ID and URL are empty for a place whose video the listing does not identify.
	ID    string
	URL   string
	Title string
	// Description is the start of the video's own, which a flat listing gives for some targets only.
	Description string
	License     string
	ReleaseYear int
	PublishedAt string
	DurationMS  int
	// DurationKnown distinguishes a real zero from absent flat-playlist metadata. Automatic
	// acquisition fails closed on the latter rather than asking the downloader to discover the
	// item's size and shape after it has already been selected.
	DurationKnown bool
	Height        int
	Availability  string
	LiveStatus    string
}

// Span is a run of places in a playlist or channel, First to Last inclusive, counted from 1.
type Span struct{ First, Last int }

// YouTubeEnumerator lists one playlist or channel without downloading media.
// It deliberately accepts one URL only: source registration, rather than this type, owns the
// authorization boundary for what may be enumerated.
type YouTubeEnumerator struct{ ytDlpPath string }

func NewYouTubeEnumerator(ytDlpPath string) *YouTubeEnumerator {
	return &YouTubeEnumerator{ytDlpPath: ytDlpPath}
}

// Enumerate lists what the target holds in the given spans, which are in order and do not overlap. A
// span past the target's end lists nothing. YouTube is paged from its front, so the cost of a listing
// is the depth of its last place, not how much of it is asked for: about a second for each hundred.
//
// It uses yt-dlp's documented flat-playlist JSON listing mode. --no-config prevents an operator's
// ambient yt-dlp configuration from adding downloads, extractors, or other scope.
func (e *YouTubeEnumerator) Enumerate(ctx context.Context, target string, spans ...Span) ([]EnumeratedItem, error) {
	if e.ytDlpPath == "" {
		return nil, fmt.Errorf("yt-dlp is unavailable")
	}
	if target == "" {
		return nil, fmt.Errorf("youtube enumeration target is empty")
	}
	if len(spans) == 0 {
		return nil, fmt.Errorf("youtube enumeration asks for no items")
	}
	selection := make([]string, len(spans))
	for i, span := range spans {
		selection[i] = fmt.Sprintf("%d-%d", span.First, span.Last)
	}
	args := []string{
		"--no-config", "--flat-playlist", "--skip-download", "--dump-single-json",
		"--playlist-items", strings.Join(selection, ","), target,
	}
	out, err := bgexec.Tool(ctx, e.ytDlpPath, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("yt-dlp list %s: %w", target, err)
	}
	var listing struct {
		// RequestedEntries is the place of each entry. yt-dlp leaves it out when the entries are the
		// target's first ones without a gap.
		RequestedEntries []int `json:"requested_entries"`
		Entries          []struct {
			ID           string   `json:"id"`
			URL          string   `json:"url"`
			WebpageURL   string   `json:"webpage_url"`
			Title        string   `json:"title"`
			Description  string   `json:"description"`
			License      string   `json:"license"`
			ReleaseYear  int      `json:"release_year"`
			UploadDate   string   `json:"upload_date"`
			Duration     *float64 `json:"duration"`
			Height       int      `json:"height"`
			Availability string   `json:"availability"`
			LiveStatus   string   `json:"live_status"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(out, &listing); err != nil {
		return nil, fmt.Errorf("decode yt-dlp listing: %w", err)
	}
	places := listing.RequestedEntries
	if places != nil && len(places) != len(listing.Entries) {
		return nil, fmt.Errorf("yt-dlp list %s: %d places for %d entries", target, len(places), len(listing.Entries))
	}
	items := make([]EnumeratedItem, 0, len(listing.Entries))
	for i, entry := range listing.Entries {
		position := i + 1
		if places != nil {
			position = places[i]
		}
		url := entry.WebpageURL
		if url == "" {
			url = entry.URL
		}
		// A private or unavailable flat-playlist entry may retain its stable video id while
		// omitting both URL fields. Keep it so source policy can record the real outcome instead
		// of making the item disappear from the check summary.
		if url == "" && entry.ID != "" {
			url = "https://www.youtube.com/watch?v=" + entry.ID
		}
		durationMS := 0
		if entry.Duration != nil {
			durationMS = int(*entry.Duration * 1000)
		}
		items = append(items, EnumeratedItem{
			Position: position,
			ID:       entry.ID, URL: url, Title: entry.Title, Description: entry.Description, License: entry.License,
			ReleaseYear: entry.ReleaseYear, PublishedAt: entry.UploadDate,
			DurationMS: durationMS, DurationKnown: entry.Duration != nil, Height: entry.Height,
			Availability: entry.Availability, LiveStatus: entry.LiveStatus,
		})
	}
	return items, nil
}
