package naming

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
	"golang.org/x/text/width"
)

var (
	// leadingYearTag matches a year in brackets before a title: "(2015) Ashgrove", "[2015] Ashgrove".
	leadingYearTag = regexp.MustCompile(`^\s*[(\[]((?:19|20)\d{2})[)\]][ ._-]*`)
	// leadingYearSet matches a year that starts a name, set apart by a dash, a dot or an
	// underscore: "2010 - ", "2010.", "2010_".
	leadingYearSet = regexp.MustCompile(`^\s*((?:19|20)\d{2})(?:\s*-\s*|[._])`)
	// yearSpan matches a word that is a span of years, "1939-1945".
	yearSpan = regexp.MustCompile(`^(?:19|20)\d{2}[-–](?:19|20)\d{2}$`)
	// dashedYear matches a word ending in a letter with a year dashed onto it, "Pass-2005".
	dashedYear = regexp.MustCompile(`^(.*\pL)-((?:19|20)\d{2})$`)
	// yearAnywhere matches a year as a word of its own anywhere in a name.
	yearAnywhere = regexp.MustCompile(`(?:^|[^0-9])(?:19|20)\d{2}(?:[^0-9]|$)`)
	// trackerPrefix matches the site a download names itself after, before the title:
	// "www.TrackerNet.org - Ashgrove", "[www.TrackerNet.org] Ashgrove", "[ www.Torrent.Example ] -
	// Ashgrove", and, with no "www.", a site's name with its domain and a dash: "Tracker.io -
	// Ashgrove". The site ends at a bracket, a space, an underscore or a dash, never inside a dotted
	// title.
	trackerPrefix = regexp.MustCompile(`(?i)^\s*\[?\s*(?:www\.(?:[a-z0-9-]+\.)+[a-z]{2,10}(?:\s*\][ ._]*(?:-[ ._]*)?|[ ._]*-[ ._]*|\s+|_+)|(?:[a-z0-9-]+\.)+(?:com|org|net|io|to|cc|me|tv|info|xyz|ru|se|nu|ws|club|lol|biz|co|example)\s*\]?[ ._]*-[ ._]*)`)
	// indexPrefix matches a collection's place for a film, before its title: "01 - Ashgrove",
	// "1. Ashgrove", "(1) Ashgrove", "03 Ashgrove" padded as a place is. A number that starts a
	// title, "10 Kettles" or "7 Lanterns", has none of these.
	indexPrefix = regexp.MustCompile(`^\s*(?:\(\d{1,2}\)|\d{1,2}\.|\d{1,2}[ ._]+-|0\d)[ ._]+`)
	// bracketNote matches a bracketed group after a title, which noteWords may say is a note on the
	// release rather than part of its name: "(Dual Audio)", "[HD]", "(2016 Remaster)".
	bracketNote = regexp.MustCompile(`[(\[]([^()\[\]]*)[)\]]`)
	// noteWord is a word a bracketed note on a release is made of.
	noteWord = regexp.MustCompile(`(?i)^(directors?|director's|cut|uncut|extended|unrated|theatrical|special|edition|version|remaster|remastered|restored|dual|audio|multi|subs?|subbed|dubbed|eng|english|hd|sd|fhd|imax|criterion|anniversary|complete|\d+(?:st|nd|rd|th))$`)
	// releaseMark is a word only a release name carries after its title: a resolution, source, codec
	// or rip. The title ends before the first.
	releaseMark = regexp.MustCompile(`(?i)^(\d{3,4}x\d{3,4}|\d{3,4}p|4k|uhd|hdr\d*|blu-?ray|bdrip|brrip|web-?dl|webrip|hdtv|dvdrip|x26[45]|h\.?26[45]|hevc|xvid|aac\d*|ac3|dts|ddp?\d*|atmos|truehd|10bit|8bit|repack|camrip|hdcam|hdrip|hdts|telesync|dvdscr|vostfr|vost|fhd|dl|widescreen|fullscreen)$`)
	// releaseWord is a word a release name carries after its title that a title may carry too:
	// "Tangled Web", "The Cam", "Mister Proper", "The German". It ends the title only where a
	// release's words are plainly under way: after the year, before another release word, or last
	// in a name written with dots.
	releaseWord = regexp.MustCompile(`(?i)^(dv|sdr|bd|web|dvd|remux|avc|proper|extended|unrated|uncut|remastered|imax|internal|limited|cam|screener|multi|subbed|dubbed|hd|german|french|ita|spanish|dutch|hindi|tamil|telugu|malayalam|kannada|bengali|punjabi|marathi|eng|dual|amzn|nf|dsnp|hmax|atvp|pcok|hulu|3d|hsbs|hou|sbs|mkv|mp4|avi|criterion)$`)
)

// titleLikeRelease are the release's words (releaseWord) a title is named with too: "The Web",
// "Proper Cam", "The German", "Limited". In a name written in one case nothing tells the two
// apart, so before a mark, "THE WEB 1080p", it is the title's.
var titleLikeRelease = map[string]bool{
	"web": true, "dvd": true, "proper": true, "extended": true, "unrated": true, "uncut": true,
	"remastered": true, "imax": true, "internal": true, "limited": true, "cam": true, "screener": true,
	"hd": true, "german": true, "french": true, "spanish": true, "dutch": true, "hindi": true,
	"tamil": true, "telugu": true, "bengali": true, "punjabi": true, "criterion": true, "3d": true,
}

// releaseToken says whether a word is a release's: a releaseMark, or a releaseWord.
func releaseToken(w string) bool { return releaseMark.MatchString(w) || releaseWord.MatchString(w) }

// releaseCut is where a name's title ends among its words: at its first releaseMark, or at a
// releaseWord after the year, before another release word, or last in a name written with dots
// ("Ashgrove.CAM"). In a name whose title is written in mixed case, a release writes its word in
// capitals ("Ashgrove WEB 1080p") and a title does not ("Tangled Web 1080p", "The.Cam", "The
// German 1080p"): there, only a word in capitals ends the title before the year.
func releaseCut(words []string, dotted bool) int {
	first := func(w string) string { return strings.SplitN(w, "-", 2)[0] }
	mixed := mixedCase(words)
	for i, w := range words {
		if i == 0 {
			continue
		}
		if releaseMark.MatchString(w) {
			return i // "Web-DL" whole
		}
		w = first(w)
		switch {
		case releaseMark.MatchString(w):
			return i
		case mixed && releaseWord.MatchString(w) && titleCased(w) && !releaseYear(first(words[i-1])) &&
			(i+1 == len(words) || !strings.EqualFold(words[i+1], "dl") &&
				(titleCased(first(words[i+1])) || !releaseWord.MatchString(first(words[i+1])))):
			// A language's "German DL", and a release's word in capitals after it, are a release's.
			continue
		// Radarr's "{Movie.CleanTitle}.{Release.Year}.{Edition.Tags}": an edition's word right
		// after the year ends the title however it is written, "Gloam.Moss.2011.Theatrical". A year
		// that starts the name is its title's: "2020 Vision Street".
		case i >= 2 && releaseYear(first(words[i-1])) && versionWords[strings.ToLower(w)] && w != "and":
			return i
		case !releaseWord.MatchString(w):
			continue
		// In a name written in one case, "THE WEB 1080p" or "the web 1080p", a release's word reads
		// as a title's: it ends the title before another release's word ("GERMAN DL"), and a mark
		// after it ("1080p") ends the title there itself.
		// A word only a release carries, "MULTi", "AMZN", ends it before a mark as ever.
		case releaseYear(first(words[i-1])),
			i+1 < len(words) && (mixed || !titleLikeRelease[strings.ToLower(w)]) && releaseToken(first(words[i+1])),
			i+1 < len(words) && (releaseWord.MatchString(first(words[i+1])) || strings.EqualFold(first(words[i+1]), "dl")),
			i+1 == len(words) && dotted:
			return i
		}
	}
	return len(words)
}

// mixedCase says whether a name's words are written in mixed case, some capitalised and some not
// all in capitals: "Tangled Web 1080p" is, "tangled.web.1080p" and "TANGLED WEB" are not.
func mixedCase(words []string) bool {
	titled := false
	for _, w := range words {
		if !strings.ContainsFunc(w, unicode.IsLetter) || releaseMark.MatchString(w) {
			continue
		}
		if w == strings.ToLower(w) {
			continue
		}
		if w != strings.ToUpper(w) {
			titled = true
		}
	}
	return titled
}

// titleCased says whether a word is written as a title's: its first letter alone in capitals,
// "Web", not "WEB" or a release's "MULTi".
func titleCased(w string) bool {
	r, size := utf8.DecodeRuneInString(w)
	return unicode.IsUpper(r) && w[size:] == strings.ToLower(w[size:])
}

// releaseNote says whether a bracketed group's words are a note on the release ("Dual Audio",
// "2016 Remaster", "HD"), not part of the title. A year alone is the title's year, kept.
func releaseNote(inner string) bool {
	words := strings.Fields(inner)
	if len(words) == 0 || len(words) == 1 && yearToken.MatchString(words[0]) {
		return false
	}
	for _, w := range words {
		if !noteWord.MatchString(w) && !releaseToken(w) && !yearToken.MatchString(w) {
			return false
		}
	}
	return true
}

// dottedWords splits a word joined with dots into its words, "Lane.2019" and "Ferrow.Lane", where
// the name is otherwise spaced. Letters written apart ("S.W.A.T.") and a number ("3.14") stay whole.
func dottedWords(w string) []string {
	parts := strings.Split(w, ".")
	if len(parts) < 2 || slices.Contains(parts, "") {
		return []string{w}
	}
	for _, p := range parts {
		if letters := strings.IndexFunc(p, unicode.IsLetter) >= 0; letters && utf8.RuneCountInString(p) > 1 {
			return parts
		}
	}
	return []string{w}
}

var yearToken = regexp.MustCompile(`^(19|20)\d{2}$`)

// videoSiteID matches a video site's id in brackets at a name's end, as yt-dlp writes it: eleven
// letters, digits, dashes or underscores, "[abcDEF12345]" (withoutVideoID).
var videoSiteID = regexp.MustCompile(`\s*\[([A-Za-z0-9_-]{11})\]$`)

// withoutVideoID is a name without a video site's id at its end: one of eleven characters in both
// cases or with a digit ("[abcDEF12345]", "[abcdef12345]"), never a word or a release's notes
// ("[Remastered]").
func withoutVideoID(name string) string {
	m := videoSiteID.FindStringSubmatchIndex(name)
	if m == nil {
		return name
	}
	// An id carries a digit or both cases, as a word or a release's note doesn't.
	id := name[m[2]:m[3]]
	if strings.IndexFunc(id, unicode.IsDigit) < 0 && (strings.ToLower(id) == id || strings.ToUpper(id) == id) ||
		strings.IndexFunc(id, unicode.IsLetter) < 0 {
		return name
	}
	return name[:m[0]]
}

// releaseYear is whether a year-like word could be a release's year: none is dated after next year,
// so "Harbor Lights 2049" is a title.
func releaseYear(word string) bool {
	year, _ := strconv.Atoi(word)
	return yearToken.MatchString(word) && year <= time.Now().Year()+1
}

// SearchQuery is what a title nothing grounds is searched for: its name up to the release words,
// and its year. known is a year already known (from a sidecar); otherwise the last year-like word
// after the first one is the year ("Harbor Lights 2049 (2017)").
//
// whole is the name with that word kept, when it was not bracketed: "Lantern Keeper 1984" is a film
// of 1984 or a film called that, and only the catalog can say which, so a hit may match either.
func SearchQuery(name string, known int) (title string, year int, whole string) {
	// Full-width letters and digits ("ＦＥＲＲＯＷ（２０１９）") are searched as the plain ones; "³",
	// "½" and "…" stay as written.
	name = width.Fold.String(name)
	name = editionTag.ReplaceAllString(EmbeddedID.ReplaceAllString(name, " "), " ")
	// A release's notes at its end say nothing of its title: "Ashgrove.CAM [1080p]" is
	// "Ashgrove.CAM".
	name = TrimReleaseNotes(strings.TrimSpace(name))
	// A video site's id after the title, "How to throw a bowl [abcDEF12345]", is no part of it.
	name = withoutVideoID(name)
	// A leading year is the year: "(2015) Ashgrove". Any other leading tag is a release group's.
	leadingYear := 0
	if m := leadingYearTag.FindStringSubmatch(name); m != nil {
		leadingYear, name = Atoi(m[1]), name[len(m[0]):]
	} else if m := leadingYearSet.FindStringSubmatch(name); m != nil && releaseYear(m[1]) &&
		!yearAnywhere.MatchString(name[len(m[0]):]) && strings.IndexFunc(name[len(m[0]):], unicode.IsLetter) == 0 {
		// So is one set apart by a dash, a dot or an underscore, as a collection sorted by year
		// names its films: "2010 - Hob Crag", "2010.Hob.Cove", "2010_Hob_Corrie". A year with only
		// a space after it may start a title ("1984 Revisited"), and one with a year of its own
		// after it is its title's ("2001.Gloam.Odyssey.1968").
		leadingYear, name = Atoi(m[1]), name[len(m[0]):]
	}
	name = trackerPrefix.ReplaceAllString(name, "")
	// A leading tag is a group's only when a title follows it: "[Carrow Fell] (2017)" is the title
	// in brackets.
	if bare := LeadingTags.ReplaceAllString(name, ""); strings.IndexFunc(bare, unicode.IsLetter) >= 0 {
		name = bare
	} else {
		name = strings.NewReplacer("[", "", "]", "", "{", "", "}", "").Replace(name)
	}
	name = strings.NewReplacer("【", "[", "】", "]", "「", "[", "」", "]").Replace(name)
	// A copy a household made by hand: "Copy of Ashgrove (2015)".
	if strings.HasPrefix(strings.ToLower(name), "copy of ") {
		name = name[len("copy of "):]
	}
	if loc := indexPrefix.FindStringIndex(name); loc != nil && strings.IndexFunc(name[loc[1]:], unicode.IsLetter) >= 0 {
		name = name[loc[1]:]
	}
	// A name written with dots is one still when a bracketed note sits among them:
	// "Ashgrove.2015.[1080p]".
	dotted := !strings.Contains(name, " ")
	name = bracketNote.ReplaceAllStringFunc(name, func(group string) string {
		if releaseNote(group[1 : len(group)-1]) {
			return " "
		}
		return group
	})
	if dotted {
		name = strings.NewReplacer(".", " ", "_", " ", "+", " ").Replace(name)
	}
	// A name joined only with dashes, "ferrow-lane-2019" or "ferrow-lane-1080p", is spaced where a
	// year or a release's mark shows it is words; "Spider-Lane" stays one.
	if !strings.Contains(strings.TrimSpace(name), " ") && slices.ContainsFunc(strings.Split(name, "-")[1:], func(w string) bool {
		w = strings.Trim(w, "()[]")
		return releaseYear(w) || releaseMark.MatchString(w)
	}) {
		name = strings.ReplaceAll(name, "-", " ")
	}
	var words []string
	for _, w := range strings.FieldsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("()[]{}_", r)
	}) {
		// A year dashed onto a title's last word, "Quicksilver_Pass-2005", is a word of its own.
		if m := dashedYear.FindStringSubmatch(w); m != nil && releaseYear(m[2]) {
			words = append(words, dottedWords(m[1])...)
			words = append(words, m[2])
			continue
		}
		words = append(words, dottedWords(w)...)
	}
	// A release's mark first, "720p.Copse.Ridge.2014", says nothing of the title after it. One with
	// no digit, "HDR.Kids.2018", "HDTV Heroes (2012)", may be the title's first word.
	for len(words) > 1 && releaseMark.MatchString(words[0]) && strings.ContainsAny(words[0], "0123456789") {
		words = words[1:]
	}
	cut := releaseCut(words, dotted)
	// A year among the release words, "Ashgrove 1080p 2015", is the year when the title gives none.
	after := 0
	for _, w := range words[cut:] {
		if w = strings.SplitN(w, "-", 2)[0]; releaseYear(w) {
			after = Atoi(w)
			break
		}
	}
	words = words[:cut]
	clean := func(words []string) string { return strings.Trim(strings.Join(words, " "), " -.") }
	year = known
	for j := len(words) - 1; j > 0; j-- {
		// A year glued to a release group, "2015-GRP", or set between dashes, "-2015-", is the year.
		if w := strings.SplitN(strings.TrimLeft(words[j], "-"), "-", 2)[0]; releaseYear(w) {
			// A year with a title's words after it, "Back to 1985 Again" or "Class of 1999 Kettle", is
			// the title's. A release's year has only its notes after it ("Ashgrove.2015.3D.HSBS",
			// "Kettle Bay 2021 AMZN") or an edition, or is in brackets.
			bracketed := strings.Contains(name, "("+w+")") || strings.Contains(name, "["+w+"]")
			if !bracketed && titleWords(words[j+1:], name) {
				continue
			}
			// A span of years, "Gannet Wars 1939-1945", is what the title is about, not its year.
			if yearSpan.MatchString(words[j]) {
				continue
			}
			if year == 0 {
				year, _ = strconv.Atoi(w)
			}
			if !strings.Contains(name, "("+w+")") && !strings.Contains(name, "["+w+"]") {
				whole = articleFirst(clean(words))
			}
			// An edition between the title and its year is the file's, not the title's:
			// "Mirefield.Extended.Edition.1985", "Kilner Special Edition (2006)".
			words = withoutEdition(words[:j])
			// A year bracketed twice, "Copper Moon (1999) (1999)", is one year written again, as a
			// rename that adds the year to a name that had it leaves it; "Class of 1999 (1999)"
			// brackets it once and keeps its title's.
			for n := strings.Count(name, "("+w+")") + strings.Count(name, "["+w+"]"); n > 1 && len(words) > 1 && words[len(words)-1] == w; n-- {
				words = words[:len(words)-1]
			}
			break
		}
	}
	// With no year in its words, an edition last is still the file's: "Brackenfold Special Edition".
	if j := slices.IndexFunc(words, func(w string) bool { return releaseYear(strings.SplitN(strings.TrimLeft(w, "-"), "-", 2)[0]) }); j < 1 {
		words = withoutEdition(words)
	}
	if year == 0 {
		year = leadingYear
	}
	if year == 0 {
		year = after
	}
	return articleFirst(clean(words)), year, whole
}

// editionWords are the editions a release names after its title, in lower case.
var editionWords = [][]string{
	{"extended", "edition"}, {"extended", "cut"}, {"directors", "cut"}, {"director's", "cut"}, {"special", "edition"},
	{"ultimate", "edition"}, {"collectors", "edition"}, {"collector's", "edition"}, {"anniversary", "edition"},
	{"theatrical", "cut"}, {"remastered"}, {"unrated"}, {"extended"}, {"uncut"}, {"uncensored"}, {"redux"},
	{"final", "cut"}, {"3d"},
}

// titleWords says whether words, the last of name's, run on a title: each a word written as name
// writes its title's, "Again" ("again" in a name all in lower case), or a small one between them,
// "of", "the", and not an edition or a release's word. A release's notes are in capitals or carry
// digits: "AMZN", "3D".
func titleWords(words []string, name string) bool {
	if len(words) == 0 || editionOnly(words) {
		return false
	}
	asTitle := func(w string) bool {
		if strings.ContainsFunc(w, func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' }) {
			return false
		}
		switch {
		case name == strings.ToLower(name), name == strings.ToUpper(name):
			return true
		}
		r, size := utf8.DecodeRuneInString(w)
		return unicode.IsUpper(r) && w[size:] != "" && strings.ToLower(w[size:]) == w[size:]
	}
	titled := false
	for i, w := range words {
		switch {
		case releaseToken(w):
			return false
		case smallWords[strings.ToLower(w)]:
		// A count after its word runs on a title too: "Holiday 2019 Part 2", "League 2023 Week 1".
		case i > 0 && countWords[strings.ToLower(words[i-1])] && Digits(w) && len(w) <= 2:
		case asTitle(w):
			titled = true
		default:
			return false
		}
	}
	return titled
}

// smallWords are the words a title keeps in lower case between its others.
var smallWords = map[string]bool{
	"of": true, "the": true, "and": true, "a": true, "an": true, "in": true, "to": true, "on": true, "at": true,
	"vs": true, "v": true,
}

// countWords are the words a title counts its parts by, before the count: "Part 2", "Week 1".
var countWords = map[string]bool{
	"part": true, "week": true, "day": true, "round": true, "game": true, "match": true, "leg": true,
	"stage": true, "race": true, "chapter": true,
}

// editionOnly says whether words are an edition and nothing else: "Directors Cut", "Extended".
func editionOnly(words []string) bool {
	return slices.ContainsFunc(editionWords, func(edition []string) bool {
		return slices.EqualFunc(words, edition, strings.EqualFold)
	})
}

// withoutEdition is a title's words with an edition at their end taken off; a title that is
// nothing but one, or but an article and one, keeps it: "Extended (2010)", "The Uncut (2004)".
func withoutEdition(words []string) []string {
	for _, edition := range editionWords {
		n := len(words) - len(edition)
		if n > 0 && slices.EqualFunc(words[n:], edition, strings.EqualFold) {
			if n == 1 && slices.Contains([]string{"the", "a", "an"}, strings.ToLower(words[0])) {
				return words
			}
			// The edition's article and the dash setting it off are its own: "Ashwood - The
			// Directors Cut" is "Ashwood".
			if n > 2 && strings.EqualFold(words[n-1], "the") && words[n-2] == "-" {
				n -= 2
			} else if n > 1 && words[n-1] == "-" {
				n--
			}
			return words[:n]
		}
	}
	return words
}

// trailingArticle matches a title Radarr and Plex sort by writing its article last: "Quiet Signal,
// The".
var trailingArticle = regexp.MustCompile(`(?i)^(.+), (the|a|an)$`)

// articleFirst is a title with its article back in front: "Quiet Signal, The" is "The Quiet Signal".
func articleFirst(title string) string {
	if m := trailingArticle.FindStringSubmatch(title); m != nil {
		return m[2] + " " + m[1]
	}
	return title
}

// SameName is whether two names say the same title, ignoring case, punctuation and "&" for "and".
func SameName(a, b string) bool {
	return a != "" && NormName(a) == NormName(b)
}

// Its letters are read as librarystore.SortKey reads them, accents off and composed or not ("Amélie" is
// "amelie"), and letters written apart are one word ("S.W.A.T." and "M*A*S*H" are "swat" and
// "mash").
func NormName(s string) string {
	s = strings.ReplaceAll(librarystore.SortKey(s), "&", " and ")
	var words []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			words = append(words, b.String())
			b.Reset()
		}
	}
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case r == '\'' || r == '’':
			// "Harbor's" is "Harbors".
		default:
			flush()
		}
	}
	flush()
	// Single letters in a row are one word written apart.
	var out []string
	for i := 0; i < len(words); i++ {
		j := i
		for j < len(words) && utf8.RuneCountInString(words[j]) == 1 && unicode.IsLetter([]rune(words[j])[0]) {
			j++
		}
		if j-i >= 2 {
			out = append(out, strings.Join(words[i:j], ""))
			i = j - 1
			continue
		}
		out = append(out, words[i])
	}
	return strings.Join(out, " ")
}
