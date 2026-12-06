package naming

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Show titles: a show named before a dash in its episodes' names, "Kettle Bay - Low Water", and a
// show folder's name read as words to match a file's against.

// dashedShows reads folderNotes.Dashed for a folder, rel to the root as the shelf predicates read
// it, from its videos' names. Only a catch-all's or a root's top is read: in a show's own folder
// its name is the folder's (namedSeries), and among films a franchise's films are named so. Two
// videos must name a show, but on a shows' shelf ("TV/Tansy Mill - Pilot.mkv") one does.
func dashedShows(rel string, names []string) map[string]string {
	if rel != "." && !ShelfAt(rel) || AmongFilms(rel) {
		return nil
	}
	least := 2
	if rel != "." && (ShowsFolderNames[FolderKey(path.Base(rel))] || underShows(rel)) {
		least = 1
	}
	count, spelled := map[string]int{}, map[string]string{}
	for _, name := range names {
		show, ok := dashedShow(name)
		if !ok {
			continue
		}
		key := NormName(show)
		count[key]++
		spelled[key] = show
	}
	var out map[string]string
	for key, n := range count {
		if n >= least {
			if out == nil {
				out = map[string]string{}
			}
			out[key] = spelled[key]
		}
	}
	return out
}

// dashedShow is the show a name gives before a spaced dash, with a title after it and no year,
// episode's mark or number: "Hob Duck - Big Pond" is "Hob Duck". So is one with its episode's
// number between two dashes, "Gorse Hill - 12 - The End".
func dashedShow(name string) (string, bool) {
	s := PlainStem(name)
	if m := dashedNumberTitle.FindStringSubmatch(s); m != nil && !LeadingTags.MatchString(s) && !yearAnywhere.MatchString(s) {
		return strings.TrimSpace(m[1]), true
	}
	at := showTitleDash.FindStringIndex(s)
	if at == nil || EpisodeMark.MatchString(s) || strings.ContainsFunc(s, unicode.IsDigit) || LeadingTags.MatchString(s) {
		return "", false
	}
	show, title := strings.TrimSpace(s[:at[0]]), strings.TrimSpace(s[at[1]:])
	if show == "" || strings.IndexFunc(title, unicode.IsLetter) < 0 {
		return "", false
	}
	return show, true
}

// dashedNumberTitle matches a show's name, its episode's number and its title apart by spaced
// dashes: "Gorse Hill - 12 - The End".
var dashedNumberTitle = regexp.MustCompile(`^(\D+?)[ ._]+-[ ._]+\d{1,3}[ ._]+-[ ._]+\pL`)

// dashedOf is the show a file loose among a catch-all's videos is one of by folderNotes.Dashed,
// "" for none.
func dashedOf(file File) string {
	show, ok := dashedShow(path.Base(file.Rel))
	if !ok || file.Notes.Dashed == nil {
		return ""
	}
	return file.Notes.Dashed[NormName(show)]
}

// showTitled says whether a file's name is its folder's show, a dash and a title: "Busy Bees -
// Christmas Buzz (2015)" in "Busy Bees/".
func showTitled(name, folder string) bool {
	own, s := showWordsOf(folder), PlainStem(name)
	at := showTitleDash.FindStringIndex(s)
	return len(own) > 0 && at != nil && slices.Equal(strings.Fields(NormName(s[:at[0]])), own)
}

// showTitleDash matches the dash between a show's name and its episode's title: "Pebble Pals -
// Rainy Day", "Pebble_Pals_-_Rainy_Day".
var showTitleDash = regexp.MustCompile(`[ ._]-[ ._]`)

// showWordsOf is the words of the show a folder's name gives: "Pebble Pals Season 1" and "Sunny
// Hollow Volume 1" are "pebble pals" and "sunny hollow".
func showWordsOf(folder string) []string {
	name := ShowFolderName(folder)
	if m := namedSeason.FindStringSubmatch(name); m != nil {
		name = m[1]
	}
	words := strings.Fields(NormName(name))
	for i := 1; i < len(words); i++ {
		if holdingOnly(words[i:]) {
			return words[:i]
		}
	}
	return words
}

// leadingPlace matches a name that starts with its place and a separator, then words: "01 - The
// Deep", "2. Low Water", "03_Tidewater".
var leadingPlace = regexp.MustCompile(`^(\d{1,3})(?:[ ._]*[-.][ ._]*|[ _]+)\pL`)
