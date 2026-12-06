package naming

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	mp "github.com/loomarr/loomarr/internal/library/metadataprovider"
)

var (
	// makeMKVTitle matches MakeMKV's mark for a title it ripped, at a name's end: "title_t00",
	// "GILDED_MOOR_t01", and its older versions' "title00".
	makeMKVTitle = regexp.MustCompile(`(?i)(?:^title_?t?|_t)\d{2}$`)
	// discLabel matches the disc's place, or its screen's shape, a disc's label ends in: "OSTREVIN
	// D1", "OSTREVIN DISC 2", "GLOAM RISE WS", "GLOAM RISE FS".
	discLabel = regexp.MustCompile(`(?i)[ ]+(?:d(?:isc)?[ ]?\d|ws|fs|widescreen|fullscreen)$`)
)

// genericStem matches a file's name that says what it is, never which: "movie", "film", "video",
// "main", "feature", "main feature", "1", "01", and a DVD's title set copied out of its disc,
// "VTS_01_1".
var genericStem = regexp.MustCompile(`(?i)^(?:movie|film|video|main|feature|main[ ._-]?feature|the[ ._-]movie|\d{1,2}|vts[ ._]\d{2}[ ._]\d)$`)

// runsOn says whether a title is another's with more words after it: "Brook 2" and "Heath Part 2"
// run on from "Brook" and "Heath".
// FilmFolder is the folder that names the film a file in dir is: dir, or the film's folder above a
// disc's or a version's own, which names no film ("Holm Fen (2004)/Disc 1/", "Ashlee Vane
// (2015)/4K/").
func FilmFolder(dir string) string {
	for dir != "." && path.Dir(dir) != "." {
		words := strings.Fields(FolderKey(path.Base(dir)))
		if !partFolder.MatchString(path.Base(dir)) && (len(words) == 0 || slices.ContainsFunc(words, func(w string) bool { return !releaseToken(w) })) {
			break
		}
		dir = path.Dir(dir)
	}
	return dir
}

// Abbreviates says whether code, one word of two to five letters, shortens a name of two words or
// more: its letters run through the name's in order, the first its first. "atc" shortens "Ashtree
// Combe", "cwf" "Corwen Fields"; "Up" is no shortening of one word, "Upside".
func Abbreviates(code, name string) bool {
	code = strings.ToLower(code)
	if n := utf8.RuneCountInString(code); n < 2 || n > 5 || strings.ContainsFunc(code, func(r rune) bool { return !unicode.IsLetter(r) }) {
		return false
	}
	words := strings.Fields(NormName(name))
	// A word of the name, or the start of its first, is a title of its own: "Brisk" in "Brisk
	// Trilogy/" is one of its films.
	if len(words) < 2 || slices.Contains(words, code) || strings.HasPrefix(words[0], code) {
		return false
	}
	letters := []rune(strings.Join(words, ""))
	want := []rune(code)
	if letters[0] != want[0] {
		return false
	}
	at := 0
	for _, r := range letters {
		if at < len(want) && r == want[at] {
			at++
		}
	}
	return at == len(want)
}

func runsOn(title, other string) bool {
	words, own := strings.Fields(NormName(title)), strings.Fields(NormName(other))
	return len(own) > 0 && len(words) > len(own) && slices.Equal(words[:len(own)], own)
}

// duplicateMark is the word a file manager adds to a duplicated file, after the film's year:
// "Kilo (2016) copy", "Kilo (2016) copy 2", "Kilo (2016) - Copy (2)". Only after a year, so a
// title that holds the word ("Certified Copy (2010)") keeps it. Every copy of one film is then
// named alike, whichever file the item takes its name from (#4010).
var duplicateMark = regexp.MustCompile(`(?i)(\(\d{4}\))\s*(?:-\s*)?copy(?:\s*\(?\d+\)?)?$`)

// MarkSpan is where an episode's mark is in its file's name (markIn), with the further episodes of
// a file holding several: "S01E04-E05", "1x04-1x05".
func MarkSpan(name string) (start, end int, ok bool) {
	m := markIn(name)
	if m == nil {
		return 0, 0, false
	}
	// From the "S" or "T" before the season to the episode's number, or a "1x02" whole.
	more, start, end := moreEpisodesS, m[2]-1, m[5]
	if m[2] < 0 {
		more, start, end = moreEpisodesX, m[6], m[9]
	}
	for {
		next := more.FindStringIndex(name[end:])
		if next == nil {
			next = moreBare.FindStringIndex(name[end:])
		}
		if next == nil || next[1] == 0 {
			return start, end, true
		}
		end += next[1]
	}
}

// EpisodeName is what an episode's file calls it until a catalog does: what follows its own mark,
// its release's notes set aside. "Kettle Bay (2005) - S01E03 - The Long Tide [WEBDL-1080p]" is "The
// Long Tide". A name whose mark has no title after it, "Golf Show (2005) S01E02 [HDTV-720p]", is
// the show and its mark, "Golf Show S01E02". A name with no mark, "Kettle Bay - Holiday Special
// [1080p]" in its Specials, is what follows its show's name: "Holiday Special".
func EpisodeName(rel, name string) string {
	if start, end, ok := MarkSpan(name); ok {
		mark := strings.Trim(name[start:end], " ._-[]()")
		if title, ok := TitleIn(name[end:]); ok {
			return title
		}
		if title, _, _ := SearchQuery(name[:start], 0); title != "" {
			return title + " " + mark
		}
		return mark
	}
	for d := path.Dir(rel); d != "."; d = path.Dir(d) {
		if folder := ShowFolderName(path.Base(d)); folder != "" {
			if m := showPrefix(folder).FindStringIndex(name); m != nil {
				// A dated episode's title follows its day, "Kettle Bay - 2014-04-04 - Low Tide";
				// the day is its premiere date, listed apart. The show's name may read the day's
				// year as its own ("Kettle.Bay.2014.04.04.Low.Tide"), so the day may start before
				// the name ends.
				if d := nameDay.FindStringSubmatchIndex(name); d != nil && d[2] >= m[0] && d[2] <= m[1] && d[3] > m[1] {
					if title, ok := TitleIn(name[d[1]:]); ok {
						return title
					}
				}
				if title, ok := TitleIn(name[m[1]:]); ok {
					return title
				}
				break
			}
		}
	}
	if title, _, _ := SearchQuery(name, 0); title != "" {
		return title
	}
	return name
}

// TitleIn is the title in what follows an episode's mark or its show's name, read as a search reads
// it, when there is one and not only the release's notes. A year last in it, not bracketed, is the
// title's: "Airport 2010", "March 8 1983". An episode's release year comes before its mark.
func TitleIn(rest string) (string, bool) {
	rest = strings.Trim(rest, " ._-")
	// A duplicate's mark is no part of the title, so the copy is named, and joins, as its original.
	if duplicateAlone.MatchString(rest) {
		return "", false
	}
	rest = TrimReleaseNotes(duplicateAfter.ReplaceAllString(rest, ""))
	if onlyReleaseNotes(rest) {
		return "", false
	}
	title, _, whole := SearchQuery(rest, 0)
	return cmp.Or(whole, title), title != ""
}

// duplicateAfter is the mark a file manager adds to a duplicated episode after its title: Windows'
// " - Copy", " - Copy (2)". macOS's bare " copy" is not, after a title, since a title may end in the
// word ("Carbon Copy"); nor is a browser's " (1)", which a part's title ends in too ("Equinox (1)").
var duplicateAfter = regexp.MustCompile(`(?i)\s+-\s*copy(?:\s*\(\d+\))?$`)

// duplicateAlone is a duplicate's mark that is all that follows an episode's mark: "copy", "copy 2",
// "Copy (2)".
var duplicateAlone = regexp.MustCompile(`(?i)^copy(?:\s*\(?\d+\)?)?$`)

// bracketedYear is a year written as a show's folder writes it: "(2005)", "[2005]".
var bracketedYear = regexp.MustCompile(`^[(\[](?:19|20)\d{2}[)\]]$`)

// nameDay is a day a dated episode's name gives (its first group), with the separators after it:
// "2014-04-04 - ", "2014.04.04.".
var nameDay = regexp.MustCompile(`(?:^|[ ._-])((?:19|20)\d{2}[-. ]\d{2}[-. ]\d{2})(?:[ ._]*-[ ._]*|[ ._]+|$)`)

// onlyReleaseNotes says whether what follows an episode's mark starts with a word only a release
// carries (releaseMark), so it holds the release's notes and no title: "[HDTV-720p]",
// "720p.HDTV.x264-GRP". A word a title may carry too (releaseWord) doesn't say so.
func onlyReleaseNotes(s string) bool {
	words := strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(" ._[](){}", r) })
	if len(words) == 0 {
		return true
	}
	first, _, _ := strings.Cut(words[0], "-")
	return releaseMark.MatchString(words[0]) || releaseMark.MatchString(first)
}

// showPrefix matches a show's name at the start of one of its files' names, written with any of
// the separators names use between its words, with the show's year after it if the name has one,
// and the separators after that: "Kettle Bay (2005) - ", "Kettle.Bay.".
func showPrefix(show string) *regexp.Regexp {
	words := strings.FieldsFunc(show, func(r rune) bool { return strings.ContainsRune(" ._-", r) })
	// The folder's year, "Kettle Bay (2005)", is the optional one after the name: a file may leave
	// it out.
	if n := len(words); n > 1 && bracketedYear.MatchString(words[n-1]) {
		words = words[:n-1]
	}
	for i, w := range words {
		words[i] = regexp.QuoteMeta(w)
	}
	return regexp.MustCompile(`(?i)^` + strings.Join(words, `[ ._-]+`) +
		`(?:[ ._]*[(\[]?(?:19|20)\d{2}[)\]]?)?(?:[ ._]*-[ ._]*|[ ._]+)`)
}

// FallbackName is a title from a file name when no source names the item. A movie whose file name
// has no year, in a folder whose name has one ("Ashgrove (2015)/asg-1080p.mkv"), is named by the
// folder: a release or rip names its folder and leaves the file a code. A part of a movie in parts
// (part > 0) is named without its part mark; one whose part has a folder of its own ("CD1/") is
// named by the movie's folder, the one name all its parts share. An episode is named by its file's
// title (episodeName).
//
// sole says the file is its folder's only video. Beside others, a name that is no film's own
// (bonusBeside), "Gale Spit (2004)/Cast Q and A.mkv" or "…/Return to Gale Spit.mkv", keeps its own:
// a bonus feature named by the folder would be a second copy of the film, and a film kept there
// is its own title. Either is listed, never skipped.
func FallbackName(rel string, kind mp.Kind, part int, sole bool) string {
	clean := func(name string) string {
		name = strings.Join(strings.Fields(editionTag.ReplaceAllString(EmbeddedID.ReplaceAllString(name, ""), "")), " ")
		return duplicateMark.ReplaceAllString(name, "$1")
	}
	// The name keeps its release's notes, which the catalog's search sets aside; what the name is
	// is read without them ("bc [1080p]" is the folder's initials).
	name, plain := Stem(path.Base(rel)), PlainStem(path.Base(rel))
	if part > 0 {
		name, plain = withoutPart(name), withoutPart(plain)
		if dir := path.Dir(rel); partFolder.MatchString(path.Base(dir)) && path.Dir(dir) != "." {
			return clean(path.Base(path.Dir(dir)))
		}
	}
	if kind == mp.KindEpisode {
		return clean(EpisodeName(rel, name))
	}
	// A recorder names a film it recorded by the film, then its channel and when it began: "Iron
	// Spire (2011)_Film4_2022_05_01_21_00_00" and "Grey Harbour (1958) 2022-01-01" are "Iron Spire
	// (2011)" and "Grey Harbour (1958)".
	if kind == mp.KindMovie && recordedFilm(plain, path.Dir(rel)) {
		return clean(recordedTitle(plain))
	}
	if kind == mp.KindMovie && (recording.MatchString(plain) || recordedAt.MatchString(plain)) {
		return clean(datedShow(plain))
	}
	// MakeMKV names a title it rips "title_t00", or its disc's label and "_t00": the label, or
	// the folder it was ripped into, names the film ("GILDED_MOOR/title_t00.mkv").
	if m := makeMKVTitle.FindStringSubmatchIndex(plain); m != nil && kind == mp.KindMovie {
		label := strings.Trim(strings.ReplaceAll(plain[:m[0]], "_", " "), " ")
		dir := FilmFolder(path.Dir(rel))
		// A label that is the film's own folder's title, "Ferrisdale (1996)/Ferrisdale_t00", takes
		// the folder's name, year and all.
		title, year, _ := SearchQuery(path.Base(dir), 0)
		if dir != "." && !ShelfAt(dir) &&
			(len(label) <= 3 || strings.EqualFold(label, "title") || year != 0 && SameWords(discLabel.ReplaceAllString(label, ""), title)) {
			label = strings.ReplaceAll(path.Base(dir), "_", " ")
		}
		return clean(discLabel.ReplaceAllString(label, ""))
	}
	// A camera's clip is its own video, never the film its folder ("Holiday 2018/") seems to name.
	if dir := FilmFolder(path.Dir(rel)); kind == mp.KindMovie && dir != "." && !cameraClip.MatchString(plain) {
		folder := clean(path.Base(dir))
		// A file named by its folder's initials, "Brindle Cove/bc.mkv", is named by the folder.
		// So is one named by what it is rather than what it is called: "Pikestaff/movie.mkv",
		// "Pikefen/1.mkv", "main.mkv", "feature.mkv".
		// So is one a release shortened past knowing, "Corwick Dene/CD.1080p.mkv", "Ashtree
		// Combe/atc.mkv": a code whose letters run through the folder's name from its first.
		code, _, _ := SearchQuery(name, 0)
		if !CatchAllFolder(folder) && (len(plain) > 1 && strings.EqualFold(plain, initials(folder)) || genericStem.MatchString(plain) ||
			Abbreviates(code, folder)) {
			return folder
		}
		// A sequel kept in the first film's folder, "Brook (2010)/Brook 2.mkv", says more than the
		// folder's title: it is its own.
		if fileTitle, fileYear, _ := SearchQuery(name, 0); fileYear == 0 {
			if title, year, _ := SearchQuery(folder, 0); year != 0 && title != "" && !runsOn(fileTitle, title) &&
				(sole || !bonusBeside(path.Base(dir), path.Base(rel))) {
				return folder
			}
		} else if title, year, _ := SearchQuery(folder, 0); year == fileYear &&
			(runsOn(title, fileTitle) || SameWords(title, fileTitle) && !SameWords(name, path.Base(dir))) {
			// A release's file named short, "Wren.Harbor.2003…-GRP/wren.2003.1080p.mkv", is the film
			// its folder names in full, of the same year; so is one named as its folder, then its
			// release's notes, "Gorse Hollow (1990) - X265 EAC3 5.1". One named just as its folder
			// is, "ashgrove (2015)", keeps its own.
			return folder
		}
	}
	return clean(name)
}
