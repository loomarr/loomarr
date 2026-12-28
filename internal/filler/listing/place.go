package listing

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/loomarr/loomarr/internal/filler/enrichment"
)

// advertWord is a word for a commercial that North America doesn't use, and most other
// English-speaking countries do.
var (
	advertWord = regexp.MustCompile(`(?i)\badverts?\b`)
	// anAdvert is the word used of the item: a description may also say "no adverts".
	anAdvert     = regexp.MustCompile(`(?i)\badvert\b`)
	northAmerica = []string{"US", "CA"}
)

// itemNoun is what a listing calls an item, after the adjective that places it.
const itemNoun = `(?:tv|television|commercials?|adverts?|advertisements?|ads?|promos?|psas?|trailers?)`

type placeWords struct {
	country string
	words   *regexp.Regexp
}

var (
	// broadcasters are names in a title that only one country's items carry. A description names
	// others in passing.
	broadcasters = []placeWords{
		{"GB", regexp.MustCompile(`\b(?:UK|BBC(?:[ -]?[1-4])?|ITV[1-4]?|Sky One)\b`)},
		{"US", regexp.MustCompile(`\bUSA\b`)},
	}
	// adjectives place an item only before what it is: "American Express" and "Canadian Club" are
	// brands. One that is also a language ("French commercial") says that and not the country, and
	// "Indian" is as often an American one.
	adjectives = []placeWords{
		{"GB", adjective("british")}, {"US", adjective("american")}, {"CA", adjective("canadian")},
		{"AU", adjective("australian|aussie")}, {"NZ", adjective("new zealand|nz")}, {"IE", adjective("irish")},
		{"PH", adjective("filipino|philippine|pinoy")}, {"MX", adjective("mexican")},
		{"BR", adjective("brazilian")},
	}
)

func adjective(place string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b(?:` + place + `) ` + itemNoun + `\b`)
}

// countries are those the listing names: a network enrichment knows, else its broadcasters and
// adjectives.
func countries(t Text) []string {
	for _, state := range enrichment.AnalyzeDeterministic(enrichment.Signals{Title: t.Title, Description: t.Description}) {
		if state.Axis == enrichment.AxisGeography && state.Value.Geography.Country != "" {
			return []string{state.Value.Geography.Country}
		}
	}
	var named []string
	add := func(text string, places []placeWords) {
		for _, place := range places {
			if place.words.MatchString(text) && !slices.Contains(named, place.country) {
				named = append(named, place.country)
			}
		}
	}
	// BBC America is an American channel.
	add(strings.ReplaceAll(t.Title, "BBC America", "USA"), broadcasters)
	add(t.Title+"\n"+t.Description, adjectives)
	return named
}

// languageWords are languages a title names in words ("Spanish commercial", "en español"). English is
// not one: most listings are English whatever the item speaks, so the word says nothing.
var languageWords = map[string]string{
	"spanish": "es", "espanol": "es", "español": "es", "french": "fr",
	"francais": "fr", "français": "fr", "german": "de", "deutsch": "de", "italian": "it",
	"italiano": "it", "portuguese": "pt", "português": "pt", "chinese": "zh", "mandarin": "zh",
	"cantonese": "zh", "japanese": "ja", "korean": "ko", "russian": "ru", "arabic": "ar",
	"hindi": "hi", "greek": "el", "hebrew": "he", "polish": "pl", "dutch": "nl",
}

// spokenIn is a language word used as one: before what the item is, after "in", or in brackets. Alone
// it may be a product: French fries, Italian dressing.
var spokenIn = regexp.MustCompile(`(?i)\b([\pL]+)[- ](?:language|speaking|version|dub|dubbed|` + itemNoun + `)\b|\b(?:in|en) ([\pL]+)|[(\[]([\pL]+)[)\]]`)

// productEndings are languages that need the "in" or the brackets, since a product's name ends in the
// same word: a nail polish commercial, an Old Dutch commercial.
var productEndings = []string{"polish", "dutch"}

func namedLanguages(title string) [][]string {
	var found [][]string
	for _, match := range spokenIn.FindAllStringSubmatch(title, -1) {
		before, word := strings.ToLower(match[1]), strings.ToLower(match[1]+match[2]+match[3])
		if lang, ok := languageWords[word]; ok && !slices.Contains(productEndings, before) {
			found = append(found, []string{lang})
		}
	}
	return found
}

// scripts are the scripts that each write few languages.
var scripts = []struct {
	table *unicode.RangeTable
	langs []string
}{
	{unicode.Han, []string{"zh", "ja"}}, {unicode.Hiragana, []string{"ja"}},
	{unicode.Katakana, []string{"ja"}}, {unicode.Hangul, []string{"ko"}},
	{unicode.Cyrillic, []string{"ru", "uk", "bg", "sr"}}, {unicode.Arabic, []string{"ar", "fa", "ur"}},
	{unicode.Devanagari, []string{"hi"}}, {unicode.Greek, []string{"el"}},
	{unicode.Hebrew, []string{"he", "yi"}}, {unicode.Thai, []string{"th"}},
}

func scriptLanguages(title string) [][]string {
	var found [][]string
	for _, script := range scripts {
		if strings.ContainsFunc(title, func(r rune) bool { return unicode.Is(script.table, r) }) {
			found = append(found, script.langs)
		}
	}
	return found
}

// MayBeForeign reports a title that has a language's name anywhere in it, or a script, that is none of
// these languages. It refuses "Italian dressing" too, so it is for a search of nowhere vetted, where a
// wrong refusal costs one hit; Facts.Suits is for a source's own items.
func MayBeForeign(title string, languages []string) bool {
	named := scriptLanguages(title)
	for _, word := range strings.FieldsFunc(strings.ToLower(title), notWord) {
		if lang, ok := languageWords[word]; ok {
			named = append(named, []string{lang})
		}
	}
	return !spoken(named, languages)
}

// spoken reports whether each of these languages, given as the codes it may be, is among those aired.
// None aired stands for any.
func spoken(named [][]string, aired []string) bool {
	return len(aired) == 0 || !slices.ContainsFunc(named, func(may []string) bool {
		return !slices.ContainsFunc(may, func(lang string) bool { return slices.Contains(aired, lang) })
	})
}

func notWord(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }
