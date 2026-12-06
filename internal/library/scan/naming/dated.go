package naming

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	mp "github.com/loomarr/loomarr/internal/library/metadataprovider"
	"github.com/loomarr/loomarr/internal/library/metadataprovider/precedence"
)

// Dated episodes: a daily or weekly show's episode named by the day it aired, "2013-02-15", and a
// TV recording's or a camera's video named by when it was made, which is no show's.

// airDateIn is the day a file's name says its episode aired, YYYY-MM-DD; "" for none. A day that
// never was, such as "2024-02-30" or a number that only looks like one, is none.
func airDateIn(name string) string { return airDateOrdered(name, false) }

// OtherReading is the day a file's name says read the other way round, month first rather than
// day first or the reverse, when its day reads both ways ("11-05-2019"); "" when it reads one way.
func OtherReading(file File, day string) string {
	other := airDateOrdered(path.Base(regrouped(file).Rel), !file.Notes.MonthFirst)
	if other == day {
		return ""
	}
	return other
}

// WithDay is in with the day its name says (the embedded record's) changed to day.
func WithDay(in precedence.Input, day string) precedence.Input {
	out := in
	out.Records = make([]mp.Record, 0, len(in.Records))
	for _, r := range in.Records {
		if r.Source.Basis == mp.BasisEmbeddedID && r.Descriptive != nil && r.Descriptive.PremiereDate != "" {
			d := *r.Descriptive
			d.PremiereDate = day
			r.Descriptive = &d
		}
		out.Records = append(out.Records, r)
	}
	return out
}

// airDateOrdered is airDateIn with a day written "05-06-2023" read month first when monthFirst: its
// folder's other days say America's order ("03-14-2023" beside it, folderNotes.MonthFirst).
func airDateOrdered(name string, monthFirst bool) string {
	pad := func(s string) string {
		if len(s) == 1 {
			return "0" + s
		}
		return s
	}
	for _, m := range airDateMark.FindAllStringSubmatch(name, -1) {
		day, same := m[1]+"-"+pad(m[3])+"-"+pad(m[5]), m[2] == m[4]
		if m[1] != "" && (len(m[3]) == 1 || len(m[5]) == 1) && (m[2] == "" || m[2] == " ") {
			continue
		}
		if m[1] == "" {
			day, same = m[10]+"-"+m[8]+"-"+m[6], m[7] == m[9]
			// Day first as Plex writes it; a month that can't be one is America's month first,
			// "03-14-2024".
			if Atoi(m[8]) > 12 || monthFirst && Atoi(m[6]) <= 12 {
				day = m[10] + "-" + m[6] + "-" + m[8]
			}
		}
		if _, err := time.Parse(time.DateOnly, day); err == nil && same {
			return day
		}
	}
	// A daily's release written with its year short, "Breakfast.Bellow.24.03.19", at the end of its
	// name after its show's words. Its year is this century's, never after next year.
	// Read without its container's extension and its release's notes: "… 24.03.19 [1080p].mkv".
	short := name
	if ext := path.Ext(short); VideoExtensions[strings.ToLower(ext)] {
		short = strings.TrimSuffix(short, ext)
	}
	if m := shortDay.FindStringSubmatch(TrimReleaseNotes(short)); m != nil && m[2] == m[4] {
		day := "20" + m[1] + "-" + m[3] + "-" + m[5]
		if t, err := time.Parse(time.DateOnly, day); err == nil && t.Year() <= time.Now().Year()+1 {
			return day
		}
	}
	if day, _ := spelledDayIn(name); day != "" {
		return day
	}
	return ""
}

// spelledDay matches a day written with its month's name, month first or day first, its year
// last: "March 14th 2023", "Mar 14, 2023", "14 March 2023", "14th Mar. 2023".
var spelledDay = regexp.MustCompile(`(?i)(?:^|[ ._(\[-])(?:` +
	`(jan|feb|mar|apr|may|jun|jul|aug|sep|sept|oct|nov|dec)[a-z]*\.?[ ._-]+(\d{1,2})(?:st|nd|rd|th)?,?|` +
	`(\d{1,2})(?:st|nd|rd|th)?[ ._-]+(?:of[ ._-]+)?(jan|feb|mar|apr|may|jun|jul|aug|sep|sept|oct|nov|dec)[a-z]*\.?,?)` +
	`[ ._-]+((?:19|20)\d{2})(?:$|[ ._)\]-])`)

// monthNamed is the month a word names, whole or by its first three letters ("Sept" too).
func monthNamed(word string) (time.Month, bool) {
	w := strings.ToLower(word)
	for m := time.January; m <= time.December; m++ {
		full := strings.ToLower(m.String())
		if w == full || w == full[:3] || m == time.September && w == "sept" {
			return m, true
		}
	}
	return 0, false
}

// spelledDayIn is the day a name spells with its month's name (spelledDay), YYYY-MM-DD, and where
// the day starts in the name; "" for none. A month's name must be one: "Marching 4 2023" is none.
func spelledDayIn(name string) (string, int) {
	for _, m := range spelledDay.FindAllStringSubmatchIndex(name, -1) {
		part := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return name[m[2*i]:m[2*i+1]]
		}
		day, at := part(2), m[2]
		if at < 0 {
			day, at = part(3), m[8]
		}
		// The month's word whole: "Mar", "Mar.", "March", never "Marching".
		word := strings.FieldsFunc(name[at:], func(r rune) bool { return strings.ContainsRune(" ._-,", r) })[0]
		t, ok := monthNamed(word)
		if !ok {
			continue
		}
		// A day the month never had, "February 30th", is none: time.Date would roll it on.
		if d := time.Date(Atoi(part(5)), t, Atoi(day), 0, 0, 0, 0, time.UTC); d.Day() == Atoi(day) && d.Month() == t {
			return d.Format(time.DateOnly), m[0]
		}
	}
	return "", -1
}

// shortDay matches a day written with its year in two digits, its parts apart by one separator, at
// a name's end after a word, its container's extension or none after it: "Bellow.24.03.19",
// "Bellow 24-03-19.mkv".
var shortDay = regexp.MustCompile(`\pL[ ._-]+(\d{2})([ ._-])(\d{2})([ ._-])(\d{2})(?:\.\pL[\pL\d]{1,3})?$`)

// monthFirstDays reads folderNotes.MonthFirst from a folder's videos' names.
func monthFirstDays(names []string) bool {
	american, european := false, false
	for _, name := range names {
		for _, m := range airDateMark.FindAllStringSubmatch(Stem(name), -1) {
			if m[1] != "" {
				continue
			}
			american = american || Atoi(m[8]) > 12
			european = european || Atoi(m[6]) > 12
		}
	}
	return american && !european
}

// datedEpisode says whether a file its name dates is a show's episode: one in a season folder, or
// one whose name before its day is its show's ("Kettle Bay/Kettle Bay 2024-03-14.mkv"). A day alone
// does not make a show: "Home Videos/2019-06-01 Beach Day.mp4" is a day's video, and
// "Concerts/Ferrow Band - Live 2019.10.05.mkv" a film of one.
func datedEpisode(file File) bool {
	if seasonDirOf(path.Dir(file.Rel)) != "" {
		return true
	}
	name, dir := PlainStem(path.Base(file.Rel)), path.Dir(file.Rel)
	// A video site's archive, as yt-dlp names it, its day first and its video's id last, "Woodturner
	// Pete/20230105 - Bowl From A Log [abcDEF12345]", is its channel's folder's episode of that day.
	if dir != "." && !ShelfAt(dir) && dateFirst(name) && videoID.MatchString(Stem(path.Base(file.Rel))) {
		return true
	}
	before, _, _ := SearchQuery(datedShow(name), 0)
	// A name that is its day alone, "Nightly Ledger/2024-03-14.mkv", is the episode of the show
	// whose folder it is in; a catch-all's, "Home Videos/2019-06-01.mp4", is a day's video.
	if before == "" && dir != "." && airDateMark.ReplaceAllString(name, "") == "" &&
		(underShows(Shelved(file, dir)) || file.Notes.Episodes) && !ShelfAt(dir) {
		return true
	}
	if dateFirst(name) && !underShows(Shelved(file, file.Rel)) {
		return false
	}
	if before == "" || cameraPrefixes[strings.ToLower(before)] {
		return false
	}
	if recording.MatchString(name) || recordedAt.MatchString(name) {
		// A recorded film is named as a guide lists one, with its year in brackets: "Iron Spire
		// (2011)_Film4_2022_05_01_21_00_00".
		return !BracketYear.MatchString(datedShow(name))
	}
	// So is one recorded loose, "Recorded TV/Grey Harbour (1958) 2022-01-01.ts": in a show's own
	// folder, "Ledger (2019) - 2024-03-18" is Sonarr's daily episode of the 2019 show.
	if recordedFilm(name, dir) {
		return false
	}
	// Loose at the top or in a catch-all ("Downloads/"), a release's name is its own show's:
	// "Evening.Ledger.2024.03.18.720p.WEB"; in a shows' catch-all ("Recordings/", "TV/") any dated
	// name is: "Harbour Watch 2022-01-05 21-00".
	if dir == "." || ShelfAt(dir) {
		return ShowsFolderNames[FolderKey(path.Base(dir))] || datedRelease(name)
	}
	show, _, _ := SearchQuery(ShowFolderName(path.Base(SeriesFolderOf(file))), 0)
	return RelatedName(before, show)
}

// recordedFilm says whether a dated name loose at the top or in a catch-all is a film's recording:
// its year in brackets ends what it names before its day, "Grey Harbour (1958) 2022-01-01".
// One titled after its day, "Puzzle Lark (2019) - 2024-02-01 - The Long Clue", is Sonarr's daily
// episode of the 2019 show: a guide titles no film's recording so.
func recordedFilm(name, dir string) bool {
	return (dir == "." || ShelfAt(dir)) && recordedTitle(name) != "" && !titledDaily.MatchString(name)
}

// channelName matches a name that is a channel's alone: "Channel 9", "Ch 5", "Channel5". A number
// alone, "24", may be a show's name.
var channelName = regexp.MustCompile(`(?i)^(?:channel|ch)[ .]?\d{1,3}$`)

// videoID matches a video site's id in brackets, as yt-dlp writes it, last or before a release's
// bracketed notes: " [abcDEF12345]", " [abcDEF12345] [1080p]".
var videoID = regexp.MustCompile(`\[[A-Za-z0-9_-]{11}\](?:[ ._]*\[[^\]]*\])*$`)

// titledDaily matches Sonarr's name for a daily show's episode, its year in brackets, its day and
// its title, each after a dash: "(2019) - 2024-02-01 - The Long Clue".
var titledDaily = regexp.MustCompile(`\((?:19|20)\d{2}\) - (?:19|20)\d{2}-\d{2}-\d{2} - \S`)

// recordedTitle is a recorded film's name and year from its recording's, "" for none: the name
// before its day ends with its year in brackets, or with its year and the channel it was on,
// "Hallow Point (2009) - Channel 9 - 2023-12-24".
func recordedTitle(name string) string {
	before := strings.TrimSpace(datedShow(name))
	if m := yearThenChannel.FindStringIndex(before); m != nil {
		return strings.TrimSpace(before[:m[0]+len("(2009)")])
	}
	return ""
}

// yearThenChannel matches a film's year in brackets last, or before a channel's name after a dash:
// "(2009)", "(2009) - Channel 9".
var yearThenChannel = regexp.MustCompile(`\((?:19|20)\d{2}\)(?:\s*-\s*[^()]+)?$`)

// recording matches a TV recorder's name for what it recorded, Windows Media Center's: its show,
// its channel, and the day and time it began, "Larchmont Road_ITV_2022_11_02_20_00_00". Each is
// that show's episode of that day.
var recording = regexp.MustCompile(`^(.+?)_[A-Za-z0-9 +]+_((?:19|20)\d{2})_\d{2}_\d{2}_\d{2}_\d{2}_\d{2}$`)

// recordedAt matches a DVR's name for what it recorded, with the day and the time it began after
// the show and the episode's title: "Wexcombe - Hedge (2023-01-02 21-00)". A film's name never
// carries the minute it began.
var recordedAt = regexp.MustCompile(`^(.+?)(?: - .+?)? \((?:19|20)\d{2}-\d{2}-\d{2}[ _T]\d{2}[-.:]\d{2}(?:[-.:]\d{2})?\)$`)

// cameraPrefixes are what a phone or camera names its videos by before their day: "VID_20190601_
// 123456", "PXL_20230704_…". A home video, never a show's episode.
var cameraPrefixes = map[string]bool{
	"vid": true, "img": true, "pxl": true, "mvi": true, "dsc": true, "mov": true, "dji": true,
	"gopr": true, "video": true, "screen recording": true, "signal": true, "whatsapp video": true,
}

// datedRelease says whether a dated name is a release's, written as a downloader leaves it: with
// dots for spaces, or with a release's words after its day. So is one that ends with its whole day,
// "News Hour 2024 03 14": no film's title ends with a month and a day.
func datedRelease(name string) bool {
	if !strings.Contains(name, " ") || endingDay.MatchString(name) {
		return true
	}
	return slices.ContainsFunc(strings.FieldsFunc(name, func(r rune) bool { return strings.ContainsRune(" ._[]()-", r) }), releaseMark.MatchString)
}

// endingDay matches a name's whole day at its end, its month and day each two digits apart by
// one separator: "2024 03 14", "2024-03-14", "2024.03.14".
var endingDay = regexp.MustCompile(`\D(?:19|20)\d{2}(?: \d{2} |\.\d{2}\.|_\d{2}_|-\d{2}-)\d{2}$`)

// datedShow is the show a dated name names before its day: "Evening.Ledger.2024.03.18.720p" is
// "Evening Ledger"; "" for none.
func datedShow(name string) string {
	if m := recording.FindStringSubmatch(name); m != nil {
		return strings.TrimSpace(m[1])
	}
	if m := recordedAt.FindStringSubmatch(name); m != nil {
		return strings.TrimSpace(m[1])
	}
	m := airDateMark.FindStringSubmatchIndex(name)
	if m == nil {
		// "Breakfast.Bellow.24.03.19", its year short (shortDay).
		if s := shortDay.FindStringSubmatchIndex(name); s != nil && airDateIn(name) != "" {
			return strings.Join(strings.Fields(strings.NewReplacer(".", " ", "_", " ").Replace(name[:s[2]])), " ")
		}
		// "Late Lamp - March 14th 2023", its day spelled (spelledDay).
		if day, at := spelledDayIn(name); day != "" {
			show := strings.Join(strings.Fields(strings.NewReplacer(".", " ", "_", " ").Replace(LeadingTags.ReplaceAllString(name[:at], ""))), " ")
			return strings.Trim(show, " -([")
		}
		return ""
	}
	start := m[2] // the year first, else the day first
	if start < 0 {
		start = m[12]
	}
	show := strings.NewReplacer(".", " ", "_", " ").Replace(LeadingTags.ReplaceAllString(name[:start], ""))
	// A day in brackets, "Kite Hill (2023-01-30)", leaves its bracket behind.
	if show = strings.Trim(strings.Join(strings.Fields(show), " "), " -(["); show != "" {
		// A recorder names the guest or the episode's title between the show and the day: "The Late
		// Lark - Guest Name - 2023-11-02" is The Late Lark's.
		// One that names its channel first, "Channel 9 - Yattendon Show - 2024-01-01", is the show's
		// after it: every recording on the channel is no one show.
		if before, rest, ok := strings.Cut(show, " - "); ok && channelName.MatchString(strings.TrimSpace(before)) {
			show = strings.TrimSpace(rest)
		}
		if before, _, ok := strings.Cut(show, " - "); ok && strings.TrimSpace(before) != "" {
			return strings.TrimSpace(before)
		}
		return show
	}
	// A recorder that names its recordings by their day first names the show after it, and the
	// time and channel it began: "2023-03-08 Ironfield", "20230308_2100_Channel5_Ironmoor Lane",
	// "20230309 Ironfield - The Well" (dateFirst).
	after := strings.NewReplacer(".", " ", "_", " ").Replace(name[m[1]:])
	after = afterDayNotes.ReplaceAllString(strings.TrimLeft(after, " -"), "")
	if title, _, found := strings.Cut(after, " - "); found {
		after = title
	}
	return strings.Trim(strings.Join(strings.Fields(after), " "), " -")
}

// afterDayNotes matches the time and channel a recorder names after a recording's day: "2100 ",
// "21-00 Channel5 ".
var afterDayNotes = regexp.MustCompile(`(?i)^(?:\d{2}[-:.]?\d{2}(?:[-:.]?\d{2})?[ -]+)?(?:channel[ ]?\d+[ -]+)?`)

// dateFirst says whether a name starts with its day: "2023-03-08 Ironfield". Only a shows' shelf's
// is a show's episode; elsewhere it is a day's video ("Home Videos/2019-06-01 Beach Day.mp4").
func dateFirst(name string) bool {
	at := airDateMark.FindStringIndex(name)
	return at != nil && strings.Trim(LeadingTags.ReplaceAllString(name[:at[0]], ""), " ._-") == ""
}
