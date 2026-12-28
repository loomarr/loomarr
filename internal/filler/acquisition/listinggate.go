package acquisition

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/loomarr/loomarr/internal/filler/language"
	"github.com/loomarr/loomarr/internal/filler/listing"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/source"
)

// OpenSearcher finds listings across a whole provider, outside every registered source (#2059
// decision 10). A short pass asks it only once the enabled sources have had their turn.
type OpenSearcher interface {
	// Provider is the provider whose whole catalog it searches: the provider a hit is acquired
	// from, and whose pass budget its hits spend.
	Provider() source.ID
	OpenSearch(ctx context.Context, query string, limit int) ([]source.Item, error)
	// Gate is the pass's listing gate, read once per pass that searches.
	Gate(ctx context.Context) (ListingGate, error)
}

// OpenSearchSourceID is the source an open-search hit is acquired under. No row has it: an
// open-search hit belongs to no registered source, and "search:" is no source kind.
const OpenSearchSourceID = "search:archive"

// OpenSearchesPerPass bounds the call signs one pass searches the whole provider for, rotating
// hourly like the source searches.
const OpenSearchesPerPass = 2

// ListingGate decides from a listing's title alone whether an open-search hit may be downloaded
// (#2059 decision 11). It is deterministic, since a hit comes from nowhere vetted: no model is
// asked. A hit that passes still runs the whole pipeline, which decides its locality afresh.
type ListingGate struct {
	// Station returns the call sign of the nearby station the title names, held on the title's
	// date. False when the title names none, or a station outside every place's radius.
	Station func(title string) (callSign string, ok bool)
	// Languages are the languages the channels air (language.IntakeSet). Empty airs every language.
	Languages string
}

// Listing gate refusals, for the pass's log.
const (
	ListingUnsafe    = "unsafe"
	ListingLanguage  = "language"
	ListingUndated   = "undated"
	ListingOffEra    = "off_era"
	ListingNoStation = "no_station"
)

// Admit returns the call sign that admitted the listing, or why it was refused. The checks, all
// on the title:
//   - no word from the safety list;
//   - no language named, nor a script written, that no channel airs;
//   - a year, and every year it gives inside one of the eras;
//   - a nearby station's call sign, held in that year.
func (g ListingGate) Admit(ref source.Item, eras []pod.EraRange) (callSign, refused string) {
	title := strings.TrimSpace(ref.Title)
	if unsafeListing(title) {
		return "", ListingUnsafe
	}
	if listing.MayBeForeign(title, language.SplitSet(g.Languages)) {
		return "", ListingLanguage
	}
	years := listingYears.FindAllString(title, -1)
	if len(years) == 0 {
		return "", ListingUndated
	}
	for _, y := range years {
		year, _ := strconv.Atoi(y)
		if !slices.ContainsFunc(eras, func(r pod.EraRange) bool { return r.Contains(year) }) {
			return "", ListingOffEra
		}
	}
	if g.Station == nil {
		return "", ListingNoStation
	}
	sign, ok := g.Station(title)
	if !ok {
		return "", ListingNoStation
	}
	return sign, ""
}

// listingYears are every year a title gives, "1970's" among them: the gate holds each to the eras.
var listingYears = regexp.MustCompile(`\b(19[3-9][0-9]|20[0-3][0-9])\b`)

// unsafeWords refuse a listing outright. Deliberately broad: refusing a harmless hit costs one
// clip of an open search, while airing an unsafe one cannot be taken back.
var unsafeWords = map[string]bool{
	"porn": true, "porno": true, "xxx": true, "nsfw": true, "nude": true, "nudity": true,
	"naked": true, "sex": true, "sexy": true, "erotic": true, "fetish": true, "hentai": true,
	"gore": true, "uncensored": true, "beheading": true, "execution": true, "murder": true,
	"suicide": true, "nazi": true, "hitler": true, "kkk": true, "adult": true, "explicit": true,
}

func unsafeListing(title string) bool {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return slices.ContainsFunc(words, func(word string) bool { return unsafeWords[word] })
}
