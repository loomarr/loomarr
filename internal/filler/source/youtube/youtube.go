// Package youtube is the YouTube source provider: a channel or playlist the operator registers,
// listed through yt-dlp's flat-playlist mode.
//
// The provider owns what is particular to YouTube. A channel can hold thousands of videos, so each
// check reads one page on from where the previous one stopped, and looks at the front for new ones;
// its flat metadata can honestly say whether an item is live, private, unavailable or outside the
// clip envelope before anything is downloaded; and a campaign published in several duration cuts is
// offered as one, the fullest. Filler owns the budget, the lease, the dedupe against what is already
// known, and the selection.
package youtube

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/filler/source"
)

// ID is the provider's persisted identity.
const ID source.ID = "youtube"

const (
	// PageItems is how many places of a source one check reads.
	PageItems = 500
	// FrontItems is how many places from the front every check reads as well, since a channel lists its
	// new uploads there. It is one page of YouTube's own, which a listing of any depth passes through.
	FrontItems = 30
	// DeepestItem is the last place a walk reads. YouTube is paged from its front, so each page costs
	// more than the one before, and this one takes about two minutes.
	DeepestItem = 10_000
)

// Entry is one item at its place in a playlist or channel, counted from 1.
type Entry struct {
	source.Item
	Position int
}

// Enumerator lists what a playlist or channel holds in the given spans, without downloading media. It
// keeps a place whose item it cannot identify, so the places it returns show where the target ends.
type Enumerator func(ctx context.Context, target string, spans ...fetch.Span) ([]Entry, error)

// Provider lists YouTube channels and playlists.
type Provider struct {
	enumerate Enumerator
	finder    source.Finder
}

// New builds the provider over an Enumerator. A nil Enumerator makes every listing fail, as an
// installation without yt-dlp should.
func New(enumerate Enumerator) *Provider {
	return &Provider{enumerate: enumerate}
}

// YtDlp enumerates through yt-dlp's flat-playlist mode.
func YtDlp(e *fetch.YouTubeEnumerator) Enumerator {
	return func(ctx context.Context, target string, spans ...fetch.Span) ([]Entry, error) {
		items, err := e.Enumerate(ctx, target, spans...)
		if err != nil {
			return nil, err
		}
		out := make([]Entry, len(items))
		for i, item := range items {
			out[i] = Entry{Position: item.Position, Item: source.Item{
				ID: item.ID, URL: item.URL, Title: item.Title, Description: item.Description, License: item.License,
				ObservedYear: item.ReleaseYear, PublishedAt: item.PublishedAt,
				DurationMS: item.DurationMS, DurationKnown: item.DurationKnown, Height: item.Height,
				Availability: item.Availability, LiveStatus: item.LiveStatus,
			}}
		}
		return out, nil
	}
}

// ID implements source.Provider.
func (*Provider) ID() source.ID { return ID }

// Describe implements source.Provider.
func (*Provider) Describe() source.Description {
	return source.Description{
		Label: "YouTube", AddressHint: "https://www.youtube.com/@channel/videos", Fetched: true,
		GroupDetail:  "playlists you've added — titles and descriptions are kept for tagging",
		SourceDetail: "New clips are checked before they can play.",
		SearchDown:   "YouTube search isn’t available right now. Paste a channel or playlist URL instead.",
		ResolveDown:  "YouTube couldn’t check that source right now. Try again in a moment.",
		BadAddress: source.Problem{
			Title:  "That doesn't look like a YouTube playlist or channel",
			Detail: "Paste a playlist URL (youtube.com/playlist?list=…) or a channel URL.",
		},
		Blurb:          "Channels and playlists you choose from YouTube.",
		SourceNoun:     "YouTube channel or playlist",
		PreviewHeading: "A few videos from this source",
		Find: source.FindCopy{
			Label:       "Find a YouTube channel or playlist",
			Placeholder: "Search channels or paste a channel or playlist URL",
			Add:         "Add source",
			NoMatches:   "No channels found. Paste a channel or playlist URL to check it.",
			MinQuery:    3,
		},
	}
}

var (
	// youtubeURL is any YouTube or youtu.be address.
	youtubeURL = regexp.MustCompile(`(?i)^(https?://)?((www|m|music)\.)?(youtube\.com|youtu\.be)/`)
	// youtubeHandle is an @handle.
	youtubeHandle = regexp.MustCompile(`(?i)^@[a-z0-9._-]+$`)
	// youtubeChannelID is a channel's UC… identifier.
	youtubeChannelID = regexp.MustCompile(`(?i)^UC[a-z0-9_-]{10,}$`)
	// youtubePlaylistID is a playlist's identifier, whichever prefix its kind carries.
	youtubePlaylistID = regexp.MustCompile(`(?i)^(PL|UU|LL|FL|RD|OLAK5uy_)[a-z0-9_-]{8,}$`)
	// youtubeVideoID is the v= parameter of a watch URL.
	youtubeVideoID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// Recognizes implements source.Recognizer.
func (*Provider) Recognizes(input string) bool {
	input = strings.TrimSpace(input)
	return youtubeURL.MatchString(input) || youtubeHandle.MatchString(input) ||
		youtubeChannelID.MatchString(input) || youtubePlaylistID.MatchString(input)
}

// SourceURL implements source.Linker: a registered source is stored as its URL.
func (*Provider) SourceURL(address string) string { return strings.TrimSpace(address) }

// EmbedURL implements source.Linker: a watch URL plays in the privacy-enhanced embed.
func (*Provider) EmbedURL(itemURL string) string {
	u, err := url.Parse(itemURL)
	if err != nil || strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") != "youtube.com" {
		return ""
	}
	id := u.Query().Get("v")
	if !youtubeVideoID.MatchString(id) {
		return ""
	}
	return "https://www.youtube-nocookie.com/embed/" + url.PathEscape(id) + "?autoplay=1&playsinline=1"
}

// WithFinder gives the provider the means to suggest channels and verify an address. Without one,
// as on an installation without yt-dlp, both fail with acquisition.ErrSourceProvider.
func (p *Provider) WithFinder(finder source.Finder) *Provider {
	p.finder = finder
	return p
}

// Suggest implements source.Finder.
func (p *Provider) Suggest(ctx context.Context, query string, limit int) ([]source.Suggestion, error) {
	if p.finder == nil {
		return nil, fmt.Errorf("%w: yt-dlp is unavailable", acquisition.ErrSourceProvider)
	}
	return p.finder.Suggest(ctx, query, limit)
}

// Resolve implements source.Finder.
func (p *Provider) Resolve(ctx context.Context, input string) (source.Suggestion, error) {
	if p.finder == nil {
		return source.Suggestion{}, fmt.Errorf("%w: yt-dlp is unavailable", acquisition.ErrSourceProvider)
	}
	return p.finder.Resolve(ctx, input)
}

// Address implements source.Addresser: it validates a playlist or channel URL for
// registration and returns the canonical URL to store, or "" if it is not one.
//
// It is deliberately stricter than fetch.KindForURL, which defaults an unknown host to YouTube
// because yt-dlp handles the widest set of sites. That default is right for an ingest, where an
// admin pastes one URL deliberately and watches it work. It is wrong here: a registered source
// persists and is fetched unattended, so a typo'd host would become a permanent row that can never
// fetch, with the failure surfacing much later and far from the mistake.
//
// It accepts the shapes an operator actually pastes — a playlist, a channel, a @handle, a /c/ or
// /user/ URL — on youtube.com (with or without a subdomain) or youtu.be.
func (*Provider) Address(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	// Scheme is optional in what people paste; normalise so the host check is uniform.
	probe := v
	if !strings.Contains(probe, "://") {
		probe = "https://" + probe
	}
	u, err := url.Parse(probe)
	if err != nil {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	// Exact host match, never strings.Contains: "youtube.com.evil.test" contains the string and is
	// a different site. A substring check would register an attacker-chosen host as a trusted
	// source.
	if host != "youtube.com" && host != "m.youtube.com" && host != "music.youtube.com" && host != "youtu.be" {
		return ""
	}
	// A bare host with no path identifies nothing to fetch.
	if strings.Trim(u.Path, "/") == "" && u.RawQuery == "" {
		return ""
	}
	u.Scheme = "https"
	return u.String()
}

// List reads one page of the source, on from where the previous check stopped, and the front of it
// for new uploads. It offers everything there that no rule turns away and req.Known does not have.
// At the source's end the next check starts over, which is what finds a video added at the end of a
// playlist.
//
// The checkpoint's cursor is the last place read. Places move as videos are added and removed: a page
// that comes round again holds items already known, and one that slips past is read on the next walk.
// A cursor that is no place starts the walk.
func (p *Provider) List(ctx context.Context, src source.Source, req source.ListRequest) (source.Listing, error) {
	if p.enumerate == nil {
		return source.Listing{}, fmt.Errorf("youtube enumerator is unavailable")
	}
	read, err := strconv.Atoi(src.Checkpoint.Cursor)
	if err != nil || read < FrontItems {
		read = 0
	}
	page := fetch.Span{First: read + 1, Last: read + PageItems}
	spans := []fetch.Span{page}
	if read > 0 {
		spans = []fetch.Span{{First: 1, Last: FrontItems}, page}
	}
	entries, err := p.enumerate(ctx, src.URI, spans...)
	if err != nil {
		return source.Listing{}, err
	}

	out := source.Listing{ReplaceOutcomes: read == 0, Outcomes: source.Outcomes{}}
	if n := len(entries); n > 0 && entries[n-1].Position == page.Last && page.Last < DeepestItem {
		out.Checkpoint.Cursor = strconv.Itoa(page.Last)
	}
	preferred := preferredCuts(entries, req)
	offered := map[string]bool{}
	for _, entry := range entries {
		outcome, rejected := rejection(entry.Item, req)
		if !rejected {
			cut, variants := preferred[campaignKey(entry.Title)]
			if variants && cut.ID != entry.ID || offered[entry.ID] || req.Known != nil && req.Known(entry.Item) {
				outcome, rejected = source.OutcomeAlreadyKnown, true
			}
		}
		if !rejected {
			item := entry.Item
			item.Front = entry.Position <= FrontItems
			out.Items = append(out.Items, item)
			offered[entry.ID] = true
			continue
		}
		// Every check reads the front, so what it turns away there is counted only by the walk.
		if entry.Position >= page.First {
			out.Outcomes[outcome]++
		}
	}
	return out, nil
}

// rejection is why an item is not offered: the caller's shared rejection, then what the flat
// listing's own metadata rules out.
func rejection(item source.Item, req source.ListRequest) (source.Outcome, bool) {
	if req.Reject != nil {
		if outcome, rejected := req.Reject(item); rejected {
			return outcome, true
		}
	}
	if item.ID == "" || item.URL == "" {
		return source.OutcomeMetadataIncomplete, true
	}
	switch item.Availability {
	case "private":
		return source.OutcomePrivate, true
	case "needs_auth", "premium_only", "subscriber_only", "unavailable":
		return source.OutcomeUnavailable, true
	}
	switch item.LiveStatus {
	case "is_live", "post_live":
		return source.OutcomeLive, true
	case "is_upcoming":
		return source.OutcomeUpcoming, true
	}
	if !item.DurationKnown {
		return source.OutcomeMetadataIncomplete, true
	}
	duration := time.Duration(item.DurationMS) * time.Millisecond
	if duration < req.MinDuration {
		return source.OutcomeTooShort, true
	}
	if req.MaxDuration > 0 && duration > req.MaxDuration {
		return source.OutcomeTooLong, true
	}
	return "", false
}

// preferredCuts is, for each campaign among what one check reads, the duration cut to take, so a :15
// cut and a :30 cut do not both reach the catalog. Cuts a page or more apart are not compared.
func preferredCuts(entries []Entry, req source.ListRequest) map[string]source.Item {
	preferred := map[string]source.Item{}
	for _, entry := range entries {
		if _, rejected := rejection(entry.Item, req); rejected {
			continue
		}
		campaign := campaignKey(entry.Title)
		if campaign == "" {
			continue
		}
		current, found := preferred[campaign]
		if !found || variantBetter(entry.Item, current) {
			preferred[campaign] = entry.Item
		}
	}
	return preferred
}

func variantBetter(candidate, current source.Item) bool {
	if candidate.DurationMS != current.DurationMS {
		return candidate.DurationMS > current.DurationMS
	}
	if candidate.Height != current.Height {
		return candidate.Height > current.Height
	}
	return strings.TrimSpace(candidate.ID) < strings.TrimSpace(current.ID)
}

// campaignKey is a title with its duration cut removed ("Acme :15 sec. spot" and "Acme :30 sec.
// spot" share one), or "" when the title names no cut.
func campaignKey(title string) string {
	fields := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(title)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(fields) == 0 {
		return ""
	}
	durationAt := -1
	for index, field := range fields {
		if !durationToken(field) {
			continue
		}
		beforeTime := index > 0 && timeWord(fields[index-1])
		afterTime := index+1 < len(fields) && timeWord(fields[index+1])
		beforeLanguage := index > 0 && languageWord(fields[index-1]) && index == len(fields)-1
		afterLanguage := index+1 < len(fields) && languageWord(fields[index+1]) && index+2 == len(fields)
		if beforeTime || afterTime || beforeLanguage || afterLanguage {
			durationAt = index
			break
		}
	}
	if durationAt < 0 {
		return ""
	}
	key := make([]string, 0, len(fields)-1)
	for index, field := range fields {
		if index == durationAt || timeWord(field) || field == "spot" {
			continue
		}
		key = append(key, field)
	}
	return strings.Join(key, " ")
}

func durationToken(value string) bool {
	switch value {
	case "5", "10", "15", "20", "30", "45", "60", "90", "120":
		return true
	default:
		return false
	}
}

func timeWord(value string) bool {
	switch value {
	case "s", "sec", "secs", "second", "seconds":
		return true
	default:
		return false
	}
}

func languageWord(value string) bool {
	switch value {
	case "english", "spanish", "french", "german", "italian", "portuguese":
		return true
	default:
		return false
	}
}
