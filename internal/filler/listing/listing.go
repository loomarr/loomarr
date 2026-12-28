// Package listing reads what a provider's listing says of an item before it is downloaded: what it is,
// the years it is from, and the country and language it is for (#5142).
//
// It reads the title and description with the rules enrichment applies to them on arrival, so an item
// is chosen as what it will be filed as. It adds what helps a choice and would not be evidence about a
// clip: a decade, the provider's own year. A fact the listing doesn't state stays unknown, which is
// common and never a mismatch. A word that only might state one is read as nothing, since an item
// wrongly passed over waits for a need it doesn't fit.
package listing

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/enrichment"
	"github.com/loomarr/loomarr/internal/filler/pod"
)

// Text is what a provider lists about an item.
type Text struct {
	Title       string
	Description string
	// Year is the provider's own year field, 0 for none.
	Year int
}

// Facts are what a listing states. Each zero value means it does not say.
type Facts struct {
	// Role is what the item is, clips.Unclassified when unknown. "" is a listing that wasn't read.
	Role clips.Role
	// Programme is whether the title is for a programme or an event rather than something a break airs.
	Programme bool
	// Era is the years the item may be from: one year, or the range its words give.
	Era pod.EraRange
	// Country is the one the item is from.
	Country string
	// NotFrom are countries the wording rules out.
	NotFrom []string
	// Languages are the languages the title names or is written in, each as the codes it may be.
	Languages [][]string
}

// Read reads a listing.
func Read(t Text) Facts {
	f := Facts{Era: era(t), Languages: append(namedLanguages(t.Title), scriptLanguages(t.Title)...)}
	f.Role, f.Programme = role(t)
	// A listing that names two countries says neither.
	switch named := countries(t); {
	case len(named) == 1:
		f.Country = named[0]
	case len(named) == 0 && (advertWord.MatchString(t.Title) || anAdvert.MatchString(t.Description)):
		f.NotFrom = northAmerica
	}
	return f
}

// StatesRole reports whether the listing says what the item is.
func (f Facts) StatesRole() bool { return f.Role != "" && f.Role != clips.Unclassified }

// Suits reports whether an item may be for a place that airs these countries' clips in these
// languages. An empty list there airs any; a fact the listing doesn't state rules nothing out.
func (f Facts) Suits(countries, languages []string) bool {
	from := func(country string) bool {
		return (f.Country == "" || f.Country == country) && !slices.Contains(f.NotFrom, country)
	}
	return (len(countries) == 0 || slices.ContainsFunc(countries, from)) && spoken(f.Languages, languages)
}

// Words that say what an item is when nothing else in its title does. "Promo commercial" and "full
// episode with commercials" are what their other words say.
var (
	// stationWords are a station's own material between programmes, filed as an interstitial: its promos,
	// and the pieces that open, close and join its day. "Sign on" is one only before a date or at the
	// end of a phrase, since a neon sign may hang on a street.
	stationWords = regexp.MustCompile(`(?i)\b(?:(?:promos?|continuity|sign-?on|sign[- ]?offs?|sign[- ]?ons|(?:new|next) episodes?)\b|sign on\s*(?:$|[^\s\pL\d]|(?:19|20)\d\d\b|\d{1,2}[-/]))`)
	newsWords    = regexp.MustCompile(`(?i)\bnewscasts?\b`)
	newsPromo    = regexp.MustCompile(`(?i)\bnewscast promos?\b`)
	// programmeWords are a programme or an event, which no break airs. An episode is one by its number,
	// since a film may have "Episode" in its name.
	programmeWords = regexp.MustCompile(`(?i)\b(?:(?:full episodes?|episodes? #?\d+|full (?:movie|show|broadcast|game)|telethon|(?:santa claus|thanksgiving(?: day)?) parade|(?:pre|post)[- ]?game (?:show|coverage|interviews?|game))\b|(?:pre|post)[- ]?game\s*(?:$|[^\s\pL]))`)
)

// role is what the listing says the item is, and whether that is a programme. The words above come before
// a role only the description states, which is often that of the tape or broadcast an item came from,
// unless it is political.
func role(t Text) (r clips.Role, programme bool) {
	stated := statedRole(t.Title, t.Description)
	if stated == clips.Political || statedRole(t.Title, "") != clips.Unclassified {
		return stated, false
	}
	switch {
	case newsWords.MatchString(t.Title) && !newsPromo.MatchString(t.Title):
		return clips.News, false
	case stationWords.MatchString(t.Title):
		return clips.Interstitial, false
	case programmeWords.MatchString(t.Title):
		return clips.Unclassified, true
	}
	return stated, false
}

func statedRole(title, description string) clips.Role {
	signals := enrichment.Signals{Kind: string(clips.RoleFromName(title)), Title: title, Description: description}
	for _, state := range enrichment.AnalyzeDeterministic(signals) {
		if state.Axis == enrichment.AxisRole && state.Value.Text != "" {
			return clips.Role(state.Value.Text)
		}
	}
	return clips.Unclassified
}

var (
	yearWord   = regexp.MustCompile(`\b(19[3-9][0-9]|20[0-3][0-9])\b`)
	fullDecade = regexp.MustCompile(`(?i)\b(?:19[3-9]0|20[0-3]0)['’]?s\b`)
	// decadeList is a decade or several in a row: "1980s", "the 60s", "80s, 90s and 2000's".
	decadeList = regexp.MustCompile(`(?i)(?:\b(?:the|early|mid|late)[- ]|['‘’])?\b(?:19[3-9]0|20[0-3]0|[2-9]0)['’]?s\b(?:(?:[\s,&/+-]|\b(?:and|to|the|early|mid|late)\b|['‘’])*\b(?:19[3-9]0|20[0-3]0|[2-9]0)['’]?s\b)*`)
	decadeWord = regexp.MustCompile(`(?i)\b(19[3-9]0|20[0-3]0|[2-9]0)['’]?s\b`)
	// surelyDecades is a list that can't be an ad's lengths: one is written in full, or as "the 60s" or
	// "'60s", or is the 70s or 80s, which are not lengths in use.
	surelyDecades = regexp.MustCompile(`(?i)\b(?:19|20)[0-9]0|^(?:the|early|mid|late|['‘’])|\b[78]0['’]?s`)
	// maybeDecade is a list that ends in a length in use, and nextWord what follows it: "90s toys" is a
	// decade and "90s spot" a length. In the name of a reel it is a decade whatever follows, since a reel
	// isn't described by one ad's length.
	maybeDecade = regexp.MustCompile(`(?i)\b[4569]0['’]?s$`)
	nextWord    = regexp.MustCompile(`^\s+([\pL]+)`)
	// ageGroup is people of an age ("over 50s life cover", "in their 40s"), not a decade.
	ageGroup = regexp.MustCompile(`(?i)\b(?:(?:over|under)[- ]|in (?:his|her|their|your|my) (?:(?:early|mid|late)[- ])?)[2-9]0['’]?s\b`)
)

// afterLength are words that follow a length, or join it to the rest of the title.
var afterLength = []string{
	"spot", "spots", "version", "versions", "cut", "cuts", "edit", "edits", "hd", "commercial", "ad", "advert", "tv",
	"advertisement", "television", "tvc", "trailer", "teaser", "promo", "psa", "film", "cinema", "super",
	"and", "or", "in", "with", "for", "from", "by", "on", "at", "of", "to",
}

// datedSpan is how far apart the years a text gives may lie and still say when the item is from. A
// wider spread is a history, or an upload date beside a broadcast one.
const datedSpan = 10

// era is the years the listing's words give, its title before its description. The provider's year
// comes before a decade the description mentions, which may be in passing ("a favourite of the 80s").
// A title whose years lie far apart leaves the choice among them to the rest.
func era(t Text) pod.EraRange {
	title, description := ageGroup.ReplaceAllString(t.Title, " "), ageGroup.ReplaceAllString(t.Description, " ")
	spread := span(years(title))
	if dates(spread) {
		return spread
	}
	if stated := decades(title); spread.Any() && !stated.Any() {
		return stated
	}
	for _, stated := range []pod.EraRange{span(years(description)), {From: t.Year, To: t.Year}, decades(description)} {
		if dates(stated) && (spread.Any() || spread.Contains(stated.From) && spread.Contains(stated.To)) {
			return stated
		}
	}
	return pod.EraRange{}
}

func dates(stated pod.EraRange) bool { return !stated.Any() && stated.To-stated.From <= datedSpan }

// years are the years a text gives. "1980's" is a decade, not the year 1980.
func years(text string) []int {
	var years []int
	for _, match := range yearWord.FindAllString(fullDecade.ReplaceAllString(text, " "), -1) {
		year, _ := strconv.Atoi(match)
		years = append(years, year)
	}
	return years
}

// decades are the years of the decades a text names. "30s" and its like may be an ad's length, which is
// read as nothing.
func decades(text string) pod.EraRange {
	var years []int
	for _, at := range decadeList.FindAllStringIndex(text, -1) {
		list := text[at[0]:at[1]]
		if !surelyDecades.MatchString(list) {
			next := nextWord.FindStringSubmatch(text[at[1]:])
			length := next == nil || slices.Contains(afterLength, strings.ToLower(next[1]))
			if !maybeDecade.MatchString(list) || length && !NamesReel(text) {
				continue
			}
		}
		for _, match := range decadeWord.FindAllStringSubmatch(list, -1) {
			first, _ := strconv.Atoi(match[1])
			if first < 100 {
				first += 1900
			}
			years = append(years, first, first+9)
		}
	}
	return span(years)
}

func span(years []int) pod.EraRange {
	if len(years) == 0 {
		return pod.EraRange{}
	}
	return pod.EraRange{From: slices.Min(years), To: slices.Max(years)}
}

// reelName is a title that names several commercials.
var reelName = regexp.MustCompile(`(?i)\b(?:commercials|adverts|ads|(?:commercial|ad) (?:breaks?|blocks?|reels?)|compilation)\b`)

// NamesReel reports whether a title says the item holds more than one commercial.
func NamesReel(title string) bool { return reelName.MatchString(title) }
