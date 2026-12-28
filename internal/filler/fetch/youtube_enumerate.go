package fetch

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/loomarr/loomarr/internal/media/bgexec"
)

// EnumeratedItem is one video listed from an operator-authorized YouTube target.
type EnumeratedItem struct {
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

// YouTubeEnumerator lists one playlist or channel without downloading media.
// It deliberately accepts one URL only: source registration, rather than this type, owns the
// authorization boundary for what may be enumerated.
type YouTubeEnumerator struct{ ytDlpPath string }

func NewYouTubeEnumerator(ytDlpPath string) *YouTubeEnumerator {
	return &YouTubeEnumerator{ytDlpPath: ytDlpPath}
}

// Enumerate uses yt-dlp's documented flat-playlist JSON listing mode. --no-config prevents an
// operator's ambient yt-dlp configuration from adding downloads, extractors, or other scope.
func (e *YouTubeEnumerator) Enumerate(ctx context.Context, target string, limit int) ([]EnumeratedItem, int, error) {
	if e.ytDlpPath == "" {
		return nil, 0, fmt.Errorf("yt-dlp is unavailable")
	}
	if target == "" {
		return nil, 0, fmt.Errorf("youtube enumeration target is empty")
	}
	if limit < 1 {
		return []EnumeratedItem{}, 0, nil
	}
	args := []string{
		"--no-config", "--flat-playlist", "--skip-download", "--dump-single-json",
		"--playlist-end", fmt.Sprint(limit), target,
	}
	out, err := bgexec.Tool(ctx, e.ytDlpPath, args...).Output()
	if err != nil {
		return nil, 0, fmt.Errorf("yt-dlp list %s: %w", target, err)
	}
	var listing struct {
		PlaylistCount int `json:"playlist_count"`
		Entries       []struct {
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
		return nil, 0, fmt.Errorf("decode yt-dlp listing: %w", err)
	}
	items := make([]EnumeratedItem, 0, len(listing.Entries))
	for _, entry := range listing.Entries {
		url := entry.WebpageURL
		if url == "" {
			url = entry.URL
		}
		if entry.ID == "" {
			continue
		}
		// A private or unavailable flat-playlist entry may retain its stable video id while
		// omitting both URL fields. Keep it so source policy can record the real outcome instead
		// of making the item disappear from the check summary.
		if url == "" {
			url = "https://www.youtube.com/watch?v=" + entry.ID
		}
		durationMS := 0
		if entry.Duration != nil {
			durationMS = int(*entry.Duration * 1000)
		}
		items = append(items, EnumeratedItem{
			ID: entry.ID, URL: url, Title: entry.Title, Description: entry.Description, License: entry.License,
			ReleaseYear: entry.ReleaseYear, PublishedAt: entry.UploadDate,
			DurationMS: durationMS, DurationKnown: entry.Duration != nil, Height: entry.Height,
			Availability: entry.Availability, LiveStatus: entry.LiveStatus,
		})
		if len(items) == limit {
			break
		}
	}
	total := listing.PlaylistCount
	if total == 0 {
		total = len(items)
	}
	return items, total, nil
}
