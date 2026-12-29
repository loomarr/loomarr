package pod_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
)

func needsOf(t *testing.T, cat []pod.Clip, channels []pod.PoolChannel, airings []pod.Airing) []pod.Need {
	t.Helper()
	got, err := seasonAdapter(cat, nil, schedule.Calendar{Country: "US"}, standingNow).
		NeedsFor(context.Background(), channels, airings, clips.Turnover{}, 4*time.Hour, standingNow)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// adNeeds is needsOf without the bookends, which every catalog of ads alone lacks.
func adNeeds(t *testing.T, cat []pod.Clip, channels []pod.PoolChannel, airings []pod.Airing) []pod.Need {
	t.Helper()
	return slices.DeleteFunc(needsOf(t, cat, channels, airings), func(n pod.Need) bool { return n.Line == pod.LineBookends })
}

// adsLike is n copies of a clip, named prefix00 up.
func adsLike(prefix string, n int, like pod.Clip) []pod.Clip {
	out := make([]pod.Clip, n)
	for i := range out {
		c := like
		c.Hash = fmt.Sprintf("%s%02d", prefix, i)
		c.Path = c.Hash + ".mp4"
		out[i] = c
	}
	return out
}

func channelOf(id string, era pod.EraRange, audience pod.Audience) pod.PoolChannel {
	return pod.PoolChannel{ChannelID: id, Name: id, Selection: pod.Selection{Era: era, Audience: audience}}
}

func need(line pod.Line, from, to, short int) pod.Need {
	return pod.Need{Line: line, Eras: []pod.EraRange{{From: from, To: to}}, Short: short}
}

func sameNeed(a, b pod.Need) bool { return reflect.DeepEqual(a, b) }

func wantNeeds(t *testing.T, got []pod.Need, want ...pod.Need) {
	t.Helper()
	if !slices.EqualFunc(got, want, sameNeed) {
		t.Fatalf("needs = %+v, want %+v", got, want)
	}
}

// Of the default evening's 80, 65 are commercials and 15 other break material; more commercials than
// that do not stand in for the 15.
func TestNeedsAreARecipeOfCommercialsAndOtherMaterial(t *testing.T) {
	channels := []pod.PoolChannel{nineties1}
	wantNeeds(t, needsOf(t, nil, channels, nil),
		need(pod.LineCommercials, 1990, 1999, 65), need(pod.LineOther, 1990, 1999, 15), pod.Need{Line: pod.LineBookends, Short: 6})
	wantNeeds(t, adNeeds(t, plainAds(80), channels, nil), need(pod.LineOther, 1990, 1999, 15))

	psa := seasonAd("", 1994)
	psa.Role = pod.PSA
	wantNeeds(t, adNeeds(t, append(plainAds(65), adsLike("psa", 15, psa)...), channels, nil))
}

// A category counts for a fifth of the set and a brand for two clips, so a set full of one kind of ad
// is still short of the rest. A clip whose category and brand are unknown is held to neither.
func TestNeedsCountACategoryForAFifthAndABrandForTwo(t *testing.T) {
	channels := []pod.PoolChannel{nineties1}
	cereal := seasonAd("", 1994)
	cereal.Category = "cereal"
	wantNeeds(t, adNeeds(t, adsLike("cereal", 60, cereal), channels, nil),
		need(pod.LineCommercials, 1990, 1999, 65-16), need(pod.LineOther, 1990, 1999, 15))

	cola := seasonAd("", 1994)
	cola.Brand = "Cola"
	wantNeeds(t, adNeeds(t, append(plainAds(60), adsLike("cola", 5, cola)...), channels, nil),
		need(pod.LineOther, 1990, 1999, 15), need(pod.LineCommercials, 1990, 1999, 3))

	// A channel narrowed to cereal asked for cereal.
	cereals := nineties1
	cereals.Selection.Categories = []string{"cereal"}
	cereal.Tags = []string{"cereal"}
	wantNeeds(t, adNeeds(t, adsLike("cereal", 65, cereal), []pod.PoolChannel{cereals}, nil),
		need(pod.LineOther, 1990, 1999, 15))
}

// Two versions of one ad rest together, so they count once.
func TestNeedsCountTheVersionsOfAnAdOnce(t *testing.T) {
	cat := plainAds(65)
	cat[0].Variants, cat[1].Variants = []string{cat[1].Hash}, []string{cat[0].Hash}
	wantNeeds(t, adNeeds(t, cat, []pod.PoolChannel{nineties1}, nil),
		need(pod.LineOther, 1990, 1999, 15), need(pod.LineCommercials, 1990, 1999, 1))
}

// A line the channel's roles do not admit gives its share to the other.
func TestNeedsFollowTheChannelsRoles(t *testing.T) {
	only := func(roles ...string) []pod.PoolChannel {
		ch := nineties1
		ch.Selection.Roles = roles
		return []pod.PoolChannel{ch}
	}
	wantNeeds(t, needsOf(t, nil, only("commercial"), nil), need(pod.LineCommercials, 1990, 1999, 80))
	// The need names the roles chosen, since a clip of the line's other roles would not air.
	spots := need(pod.LineOther, 1990, 1999, 80)
	spots.Roles = []pod.Role{pod.PSA, pod.Trailer}
	wantNeeds(t, needsOf(t, nil, only("trailer", "psa"), nil), spots)
	wantNeeds(t, needsOf(t, nil, only("bumper"), nil), pod.Need{Line: pod.LineBookends, Roles: []pod.Role{pod.Bumper}, Short: 6})
}

// A nearby station's news counts for a channel that airs station IDs and has a station near its place.
func TestNeedsCountLocalNewsWhereAStationIsNear(t *testing.T) {
	for name, tc := range map[string]struct {
		place string
		roles []string
		want  bool
	}{
		"idents, near a station": {"harbor", []string{"psa", "station_id"}, true},
		"the usual roles":        {"harbor", nil, true},
		"no idents":              {"harbor", []string{"psa"}, false},
		"near no station":        {"elsewhere", []string{"psa", "station_id"}, false},
		"no place":               {"", nil, false},
	} {
		channel := nineties1
		channel.Selection.Roles = tc.roles
		needs, err := pod.NewAdapter(stubCatalog{}, nil, func() pod.Policy {
			return pod.Policy{Geography: pod.Geography{Country: "US", Place: tc.place}, LocalStations: localStations}
		}, discardLogger()).NeedsFor(t.Context(), []pod.PoolChannel{channel}, nil, clips.Turnover{}, 4*time.Hour, standingNow)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range needs {
			if want := tc.want && n.Line == pod.LineOther; n.LocalNews != want {
				t.Errorf("%s: %s take local news = %v, want %v", name, n.Line, n.LocalNews, want)
			}
		}
		if !slices.ContainsFunc(needs, func(n pod.Need) bool { return n.Line == pod.LineOther }) {
			t.Errorf("%s: no need for other material in %+v", name, needs)
		}
	}
}

// A line's need takes the roles its channels air:the opt-in ones only where a channel chose them.
func TestNeedTakesTheRolesItsChannelsAir(t *testing.T) {
	usual := pod.Need{Line: pod.LineCommercials}
	campaign := pod.Need{Line: pod.LineCommercials, Roles: []pod.Role{pod.Political}}
	for _, tc := range []struct {
		role            pod.Role
		usual, campaign bool
	}{
		{pod.Commercial, true, false}, {pod.Political, false, true}, {pod.PSA, false, false}, {pod.Unclassified, false, false},
	} {
		if got := [2]bool{usual.TakesRole(tc.role), campaign.TakesRole(tc.role)}; got != [2]bool{tc.usual, tc.campaign} {
			t.Errorf("a %s is taken %v, want %v by the usual commercials and %v by a campaign channel", tc.role, got, tc.usual, tc.campaign)
		}
	}
}

// A need takes a clip that may be from its era, and holds one that is whichever of its years it is from.
func TestNeedTakesAnEraItSharesAndHoldsOneInsideIt(t *testing.T) {
	n := need(pod.LineCommercials, 1990, 1999, 1)
	for era, want := range map[pod.EraRange][2]bool{ // takes, holds
		{From: 1994, To: 1994}: {true, true}, {From: 1990, To: 1999}: {true, true}, {From: 1988, To: 1991}: {true, false},
		{From: 1980, To: 1989}: {false, false}, {From: 2000}: {false, false}, {To: 1990}: {true, false}, {To: 1989}: {false, false},
		{}: {true, false},
	} {
		if got := [2]bool{n.TakesEra(era), n.HoldsEra(era)}; got != want {
			t.Errorf("the nineties take and hold %+v = %v, want %v", era, got, want)
		}
	}
	for _, era := range []pod.EraRange{{From: 1950, To: 1950}, {}} {
		if !(pod.Need{}).TakesEra(era) || !(pod.Need{}).HoldsEra(era) {
			t.Errorf("a need of any year refused %+v", era)
		}
	}
}

// Channels of one era that air different countries' ads, or ads in different languages, are short of
// different things: an ad of one never fills the other.
func TestNeedsAreApartByCountryAndLanguage(t *testing.T) {
	channels := func(change func(*pod.Selection)) []pod.PoolChannel {
		home, other := nineties1, nineties1
		other.ChannelID = "other"
		home.Selection.Roles, other.Selection.Roles = []string{"commercial"}, []string{"commercial"}
		change(&other.Selection)
		return []pod.PoolChannel{home, other}
	}
	adapter := pod.NewAdapter(stubCatalog{}, nil, func() pod.Policy {
		return pod.Policy{Geography: pod.Geography{Country: "US", Fallback: "CA"}, Language: "en"}
	}, discardLogger())
	short := func(language string, countries ...string) pod.Need {
		n := need(pod.LineCommercials, 1990, 1999, 80)
		n.Countries, n.Language = countries, language
		return n
	}
	for name, tc := range map[string]struct {
		change func(*pod.Selection)
		want   []pod.Need
	}{
		"country":  {func(s *pod.Selection) { s.Geography.Country = "GB" }, []pod.Need{short("en", "GB", "CA"), short("en", "US", "CA")}},
		"language": {func(s *pod.Selection) { s.Language = "es" }, []pod.Need{short("en", "US", "CA"), short("es", "US", "CA")}},
		"audience": {func(s *pod.Selection) { s.Audience = pod.Kids }, []pod.Need{short("en", "US", "CA")}},
	} {
		got, err := adapter.NeedsFor(t.Context(), channels(tc.change), nil, clips.Turnover{}, 4*time.Hour, standingNow)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(got, tc.want, sameNeed) {
			t.Errorf("%s: needs = %+v, want %+v", name, got, tc.want)
		}
	}
}

// A source is worth looking through when one channel airs both its years and its country, the
// household's fallback countries among them; what the source doesn't say rules nothing out.
func TestAirsAnyMatchesOneChannelsYearsAndCountry(t *testing.T) {
	adapter := func(home pod.Geography) *pod.Adapter {
		return pod.NewAdapter(stubCatalog{}, nil, func() pod.Policy { return pod.Policy{Geography: home} }, discardLogger())
	}
	household := pod.Geography{Country: "US", Fallback: "CA"}
	nineties := channelOf("nineties", pod.EraRange{From: 1990, To: 1999}, pod.General)
	british := channelOf("british", pod.EraRange{From: 1970, To: 1979}, pod.General)
	british.Selection.Geography.Country = "GB"
	anyYear := channelOf("any", pod.EraRange{}, pod.General)
	both := []pod.PoolChannel{nineties, british}
	seventies := pod.EraRange{From: 1970, To: 1979}
	for name, tc := range map[string]struct {
		home     pod.Geography
		channels []pod.PoolChannel
		years    pod.EraRange
		country  string
		want     bool
	}{
		"years overlap":                {household, both, pod.EraRange{From: 1985, To: 1990}, "US", true},
		"years miss":                   {household, both, pod.EraRange{From: 1980, To: 1989}, "US", false},
		"a fallback country":           {household, both, pod.EraRange{From: 1990, To: 1999}, "CA", true},
		"another country":              {household, both, pod.EraRange{From: 1990, To: 1999}, "FR", false},
		"only a British channel's era": {household, both, seventies, "US", false},
		"British, fetched for neither": {household, both, seventies, "GB", false},
		"British, a fallback country":  {pod.Geography{Country: "US", Fallback: "GB"}, both, seventies, "GB", true},
		"unknown years":                {household, both, pod.EraRange{}, "US", true},
		"unknown country":              {household, both, seventies, "", true},
		"a channel of any year":        {household, []pod.PoolChannel{anyYear}, pod.EraRange{From: 1950, To: 1959}, "US", true},
		"a household with no country":  {pod.Geography{}, both, seventies, "", false},
		"no channels":                  {household, nil, pod.EraRange{}, "", false},
	} {
		if got := adapter(tc.home).AirsAny(tc.channels, tc.years, tc.country); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// Channels of one era, audience, place and language share one set of ads, however many they are. A
// kids channel beside them needs its own ads, and those count for the family channels too, so the
// decade is one need: the larger.
func TestNeedsAreSharedByTheChannelsOfASet(t *testing.T) {
	nineties := pod.EraRange{From: 1990, To: 1999}
	family := []pod.PoolChannel{channelOf("a", nineties, pod.Family), channelOf("b", nineties, pod.Family), channelOf("c", nineties, pod.Family)}
	cat := plainAds(50) // general ads: no kids channel airs them
	wantNeeds(t, adNeeds(t, cat, family, nil),
		need(pod.LineCommercials, 1990, 1999, 15), need(pod.LineOther, 1990, 1999, 15))
	wantNeeds(t, adNeeds(t, cat, append(family, channelOf("k", nineties, pod.Kids)), nil),
		need(pod.LineCommercials, 1990, 1999, 65), need(pod.LineOther, 1990, 1999, 15))
}

// Channels on different networks share a set, and a network's own pieces count toward none of it, or
// what the set lacks would depend on which channel is listed first (#4432).
func TestNeedsLeaveANetworksPiecesOut(t *testing.T) {
	nineties := pod.EraRange{From: 1990, To: 1999}
	lantern, kestrel := channelOf("a", nineties, pod.Family), channelOf("b", nineties, pod.Family)
	lantern.Selection.Network, kestrel.Selection.Network = "LANTERN", "KESTREL"
	branded := seasonAd("", 1994)
	branded.Network = "Lantern"
	cat := append(plainAds(50), adsLike("lantern", 15, branded)...)
	for _, channels := range [][]pod.PoolChannel{{lantern}, {lantern, kestrel}, {kestrel, lantern}} {
		wantNeeds(t, adNeeds(t, cat, channels, nil),
			need(pod.LineCommercials, 1990, 1999, 15), need(pod.LineOther, 1990, 1999, 15))
	}
}

// A channel spanning several decades draws on each decade's set in proportion to its lineup, and a
// decade it plays nothing from needs nothing. Without known years the decades share evenly.
func TestNeedsSplitAChannelsEveningOverItsLineupsDecades(t *testing.T) {
	channel := channelOf("a", pod.EraRange{From: 1975, To: 1999}, pod.General)
	channel.Selection.Roles = []string{"commercial"}
	channel.Years = []int{1994, 1995, 1999, 1976, 0}
	wantNeeds(t, needsOf(t, nil, []pod.PoolChannel{channel}, nil),
		need(pod.LineCommercials, 1990, 1999, 60), need(pod.LineCommercials, 1975, 1979, 20))

	channel.Years = nil
	wantNeeds(t, needsOf(t, nil, []pod.PoolChannel{channel}, nil),
		need(pod.LineCommercials, 1975, 1979, 27), need(pod.LineCommercials, 1980, 1989, 27), need(pod.LineCommercials, 1990, 1999, 27))
}

// Each set counts once, however many channels share it, and each channel that airs bookends adds six.
// What the catalog already holds does not change the count.
func TestClipsForCountsEachSetOnceAndEachChannelsBookends(t *testing.T) {
	nineties, eighties := pod.EraRange{From: 1990, To: 1999}, pod.EraRange{From: 1980, To: 1989}
	adsOnly := channelOf("d", nineties, pod.Family)
	adsOnly.Selection.Roles = []string{"commercial"}
	for _, tc := range []struct {
		name     string
		channels []pod.PoolChannel
		want     int
	}{
		{"no channel", nil, 0},
		{"one channel", []pod.PoolChannel{channelOf("a", nineties, pod.Family)}, 80 + 6},
		{"two that share a set", []pod.PoolChannel{channelOf("a", nineties, pod.Family), channelOf("b", nineties, pod.Family)}, 80 + 2*6},
		{"two decades", []pod.PoolChannel{channelOf("a", nineties, pod.Family), channelOf("c", eighties, pod.Family)}, 2*80 + 2*6},
		{"one that airs commercials alone", []pod.PoolChannel{adsOnly}, 80},
	} {
		if got := clipsFor(t, plainAds(50), tc.channels...); got != tc.want {
			t.Errorf("%s: %d clips, want %d", tc.name, got, tc.want)
		}
	}
}

func clipsFor(t *testing.T, cat []pod.Clip, channels ...pod.PoolChannel) int {
	t.Helper()
	got, err := seasonAdapter(cat, nil, schedule.Calendar{Country: "US"}, standingNow).
		ClipsFor(t.Context(), channels, nil, 4*time.Hour, standingNow)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The holiday ads the channels keep add to what the sets take in July, months before any of them airs: at
// most an evening of each holiday for a channel, an ad of two channels or two holidays once, and one no
// channel can air never.
func TestClipsForCountsTheHolidayAdsTheChannelsKeep(t *testing.T) {
	nineties, fifties := pod.EraRange{From: 1990, To: 1999}, pod.EraRange{From: 1950, To: 1959}
	a, b := channelOf("a", nineties, pod.General), channelOf("b", nineties, pod.General)
	old := channelOf("old", fifties, pod.General)
	paused := a
	paused.Paused = true
	christmas, halloween := holidayAds(82, 1994, "christmas"), holidayAds(3, 1994, "halloween")
	for _, tc := range []struct {
		name     string
		cat      []pod.Clip
		channels []pod.PoolChannel
		holiday  int
	}{
		{"three ads", halloween, []pod.PoolChannel{a}, 3},
		{"more than an evening of one holiday", slices.Concat(christmas, halloween), []pod.PoolChannel{a}, 80 + 3},
		{"two channels that keep the same", christmas, []pod.PoolChannel{a, b}, 80},
		{"two channels that keep their own", slices.Concat(christmas, adsLike("old", 5, seasonAd("", 1955, "christmas"))), []pod.PoolChannel{a, old}, 80 + 5},
		{"an ad of two holidays", []pod.Clip{seasonAd("both", 1994, "christmas", "halloween")}, []pod.PoolChannel{a}, 1},
		{"a paused channel", halloween, []pod.PoolChannel{paused}, 3},
		{"years no channel airs", halloween, []pod.PoolChannel{old}, 0},
	} {
		sets := clipsFor(t, plainAds(50), tc.channels...)
		if got := clipsFor(t, append(plainAds(50), tc.cat...), tc.channels...) - sets; got != tc.holiday {
			t.Errorf("%s: holiday ads add %d clips, want %d", tc.name, got, tc.holiday)
		}
	}
}

// Without the catalog there is no count, since one without its holiday ads would shrink the allowance.
func TestClipsForFailsWhenTheCatalogCannotBeRead(t *testing.T) {
	unread := errors.New("catalog unread")
	adapter := pod.NewAdapter(stubCatalog{err: unread}, nil, func() pod.Policy { return pod.Policy{} }, discardLogger())
	channels := []pod.PoolChannel{channelOf("a", pod.EraRange{From: 1990, To: 1999}, pod.General)}
	if _, err := adapter.ClipsFor(t.Context(), channels, nil, 4*time.Hour, standingNow); !errors.Is(err, unread) {
		t.Fatalf("ClipsFor = %v, want %v", err, unread)
	}
}

// Each channel needs six bumpers or station IDs its own audience ceiling admits, so a catalog full of
// late-night idents leaves a kids channel short.
func TestNeedsCountTheBookendsOfTheChannelWithTheFewest(t *testing.T) {
	bookend := func(prefix string, n int, role pod.Role, audience pod.Audience) []pod.Clip {
		return adsLike(prefix, n, pod.Clip{Role: role, Era: 1992, Audience: audience, DurationMs: 5_000})
	}
	cat := slices.Concat(bookend("kids", 2, pod.Bumper, pod.Kids), bookend("general", 3, pod.StationID, pod.General),
		bookend("late", 4, pod.StationID, pod.LateNight))
	undated := pod.Clip{Hash: "undated", Path: "undated.mp4", Role: pod.Bumper, Audience: pod.Kids, DurationMs: 5_000}
	cat = append(cat, undated)
	bookends := func(audiences ...pod.Audience) int {
		var channels []pod.PoolChannel
		for _, a := range audiences {
			channels = append(channels, channelOf("ch-"+string(a), pod.EraRange{From: 1990, To: 1999}, a))
		}
		for _, n := range needsOf(t, cat, channels, nil) {
			if n.Line == pod.LineBookends {
				return n.Short
			}
		}
		return 0
	}
	for _, tc := range []struct {
		audiences []pod.Audience
		want      int
	}{
		{[]pod.Audience{pod.LateNight}, 0}, {[]pod.Audience{pod.General}, 1}, {[]pod.Audience{pod.Kids}, 4},
		{[]pod.Audience{pod.LateNight, pod.Kids, pod.General}, 4},
	} {
		if got := bookends(tc.audiences...); got != tc.want {
			t.Errorf("%v channels lack %d bookends, want %d", tc.audiences, got, tc.want)
		}
	}
}

// A holiday clip never counts toward a set, in or out of its season: it would leave the set short
// again when the holiday is over.
func TestNeedsLeaveHolidayClipsOut(t *testing.T) {
	cat := append(plainAds(60), adsLike("xmas", 20, seasonAd("", 1994, "christmas"))...)
	for name, now := range map[string]time.Time{"July": seasonJul14, "December": seasonDec20} {
		got, err := seasonAdapter(cat, nil, schedule.Calendar{Country: "US"}, now).
			NeedsFor(context.Background(), []pod.PoolChannel{nineties1}, nil, clips.Turnover{}, 4*time.Hour, now)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(got, func(n pod.Need) bool { return sameNeed(n, need(pod.LineCommercials, 1990, 1999, 5)) }) {
			t.Errorf("%s: needs = %+v, want the 5 year-round ads the set lacks", name, got)
		}
	}
}

// A channel of separate stretches of one decade is short of ads from those years, not from the years
// between them, whose ads it does not count.
func TestNeedsNameEachStretchOfYearsASetAirs(t *testing.T) {
	stretches := []pod.EraRange{{From: 1990, To: 1992}, {From: 1997, To: 1999}}
	channel := channelOf("a", pod.EraRange{}, pod.General)
	channel.Selection.EraWindows, channel.Selection.Roles = stretches, []string{"commercial"}
	wantNeeds(t, needsOf(t, plainAds(90), []pod.PoolChannel{channel}, nil),
		pod.Need{Line: pod.LineCommercials, Eras: stretches, Short: 80})

	anyYear := channelOf("a", pod.EraRange{}, pod.General)
	anyYear.Selection.Roles = []string{"commercial"}
	wantNeeds(t, needsOf(t, plainAds(70), []pod.PoolChannel{anyYear}, nil), pod.Need{Line: pod.LineCommercials, Short: 10})
}

func TestNeedsOfNoChannelAreNone(t *testing.T) {
	wantNeeds(t, needsOf(t, plainAds(3), nil, nil))
}

// A paused channel keeps clips, but fetching fills the sets of the live ones. A clip every live channel
// excludes counts toward the set while the paused one shares it, so what is kept has to fill the live
// channels' set on its own too, or each pass would fetch what the last one let go.
func TestAPausedChannelNeverCostsALiveOneItsClips(t *testing.T) {
	excluded := adsLike("excluded", 10, seasonAd("", 1994))
	cereal := seasonAd("", 1994)
	cereal.Category = "cereal"
	plain := plainAds(100)
	cat := slices.Concat(excluded, adsLike("cereal", 60, cereal), plain)
	var airings []pod.Airing
	for _, c := range plain { // the plain ads have aired, so spare cereal ads are kept before them
		at := standingNow.Add(-90 * 24 * time.Hour)
		airings = append(airings, pod.Airing{ChannelID: "ch-a", ClipHash: c.Hash, AiredAt: at, RecordedAt: at})
	}
	live, paused := nineties1, nineties1
	for _, c := range excluded {
		live.Selection.Excluded = append(live.Selection.Excluded, c.Hash)
	}
	paused.ChannelID, paused.Paused = "ch-paused", true

	before := needsOf(t, cat, []pod.PoolChannel{live}, airings)
	standing := standingOf(t, cat, []pod.PoolChannel{live, paused}, airings)
	if len(standing.Surplus) == 0 {
		t.Fatal("nothing is surplus: the catalog proves nothing")
	}
	left := slices.DeleteFunc(slices.Clone(cat), func(c pod.Clip) bool { return slices.Contains(standing.Surplus, c.Hash) })
	wantNeeds(t, needsOf(t, left, []pod.PoolChannel{live}, airings), before...)
}

// What a full budget may take is never what fetching then asks for: letting every surplus clip go
// leaves the needs as they were, whatever the mix of brands, categories, roles and airings.
func TestLettingTheSurplusGoCreatesNoNeed(t *testing.T) {
	channels := []pod.PoolChannel{
		nineties1,
		channelOf("kids", pod.EraRange{From: 1985, To: 1999}, pod.Kids),
		channelOf("late", pod.EraRange{From: 1970, To: 1989}, pod.LateNight),
	}
	roles := []pod.Role{pod.Commercial, pod.Commercial, pod.Commercial, pod.PSA, pod.Trailer}
	audiences := []pod.Audience{pod.Kids, pod.Family, pod.General, pod.LateNight}
	var cat []pod.Clip
	var airings []pod.Airing
	for i := range 600 {
		c := seasonAd(fmt.Sprintf("clip%03d", i), 1970+(i*7)%30)
		c.Role, c.Audience = roles[i%len(roles)], audiences[(i/3)%len(audiences)]
		c.Category = []string{"", "cereal", "cars", "toys"}[(i/5)%4]
		if i%4 != 0 {
			c.Brand = fmt.Sprintf("brand%d", (i*13)%90)
		}
		cat = append(cat, c)
		for range (i * 31) % 6 {
			at := standingNow.Add(-90 * 24 * time.Hour)
			airings = append(airings, pod.Airing{ChannelID: "ch-a", ClipHash: c.Hash, AiredAt: at, RecordedAt: at})
		}
	}
	before := needsOf(t, cat, channels, airings)
	standing := standingOf(t, cat, channels, airings)
	if len(standing.Surplus) < 100 {
		t.Fatalf("only %d surplus clips: the catalog proves nothing", len(standing.Surplus))
	}
	left := slices.DeleteFunc(slices.Clone(cat), func(c pod.Clip) bool { return slices.Contains(standing.Surplus, c.Hash) })
	wantNeeds(t, needsOf(t, left, channels, airings), before...)
	if again := standingOf(t, left, channels, airings); len(again.Surplus) != 0 {
		t.Fatalf("letting the surplus go made %d more clips surplus", len(again.Surplus))
	}
}
