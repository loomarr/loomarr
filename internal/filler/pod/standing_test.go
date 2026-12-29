package pod_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
)

var standingNow = seasonJul14

// plainAds is n year-round 1994 ads, plain00 up.
func plainAds(n int) []pod.Clip {
	var out []pod.Clip
	for i := range n {
		out = append(out, seasonAd(fmt.Sprintf("plain%02d", i), 1994))
	}
	return out
}

// airedTimes is an airing history in which plain<i> aired i times, long enough ago that no evening
// of it sizes the pool: the target is the default evening of 80.
func airedTimes(n int) []pod.Airing {
	var out []pod.Airing
	for i := range n {
		for range i {
			at := standingNow.Add(-90 * 24 * time.Hour)
			out = append(out, pod.Airing{ChannelID: "ch-a", ClipHash: fmt.Sprintf("plain%02d", i), AiredAt: at, RecordedAt: at})
		}
	}
	return out
}

func standingOf(t *testing.T, cat []pod.Clip, channels []pod.PoolChannel, airings []pod.Airing) pod.Standing {
	t.Helper()
	adapter := seasonAdapter(cat, nil, schedule.Calendar{Country: "US"}, standingNow)
	got, err := adapter.StandingFor(context.Background(), channels, airings, clips.Turnover{}, 4*time.Hour, standingNow)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

var nineties1 = pod.PoolChannel{ChannelID: "ch-a", Name: "Channel A", Number: 1, Selection: seasonSel}

// A channel keeps the evening target of clips (80 until the household has watched four weeks), its
// own era first and the least aired first; what no channel keeps is surplus, most aired first.
func TestStandingSurplusIsWhatNoChannelNeedsMostAiredFirst(t *testing.T) {
	got := standingOf(t, plainAds(85), []pod.PoolChannel{nineties1}, airedTimes(85))
	want := []string{"plain84", "plain83", "plain82", "plain81", "plain80"}
	if !slices.Equal(got.Surplus, want) || len(got.Idle) != 0 {
		t.Fatalf("standing = %+v, want only %v surplus", got, want)
	}

	if got := standingOf(t, plainAds(80), []pod.PoolChannel{nineties1}, airedTimes(80)); len(got.Surplus) != 0 {
		t.Fatalf("a channel with exactly its target has surplus %v, want none", got.Surplus)
	}
}

// A clip from the decade beside the channel's is kept after the clips in its own era, however
// little each has aired: the neighbouring one is the surplus.
func TestStandingKeepsTheNearerEraFirst(t *testing.T) {
	cat := append(plainAds(80), seasonAd("neighbour", 2004))
	got := standingOf(t, cat, []pod.PoolChannel{nineties1}, airedTimes(80))
	if !slices.Equal(got.Surplus, []string{"neighbour"}) {
		t.Fatalf("surplus = %v, want the 2004 ad on the widened rung, not one of the 80 in era", got.Surplus)
	}
}

// A clip further than a decade either side of every channel's era is idle: it fits no channel.
func TestStandingCallsAClipBeyondTheNeighbouringDecadeIdle(t *testing.T) {
	cat := append(plainAds(80), seasonAd("far", 1962))
	got := standingOf(t, cat, []pod.PoolChannel{nineties1}, airedTimes(80))
	if !slices.Equal(got.Idle, []string{"far"}) || len(got.Surplus) != 0 {
		t.Fatalf("standing = %+v, want only the 1962 ad idle", got)
	}
}

// A clip no channel can air is idle, even if it never aired; a pinned clip is the operator's word
// and a bookend a channel can air is not drawn from the commercial ladder, so neither is let go.
func TestStandingIdleIsWhatFitsNoChannel(t *testing.T) {
	late := seasonAd("late-night", 1994)
	late.Audience = pod.LateNight
	pinnedLate := seasonAd("pinned-late-night", 1994)
	pinnedLate.Audience = pod.LateNight
	cat := append(plainAds(3), late, pinnedLate)
	cat = append(cat, pod.Clip{Hash: "ident", Path: "ident.mp4", Role: pod.StationID, Era: 1994, Audience: pod.General, DurationMs: 5_000})
	channel := nineties1
	channel.Selection.Pinned = []string{"pinned-late-night"}

	got := standingOf(t, cat, []pod.PoolChannel{channel}, nil)
	if !slices.Equal(got.Idle, []string{"late-night"}) || len(got.Surplus) != 0 {
		t.Fatalf("standing = %+v, want only the late-night ad idle", got)
	}
}

// A network's piece no channel can air is idle, but not while a channel's own network is unsettled: a
// paused channel, or one whose series' details have not arrived, may be the one that airs it. A piece
// that channel could not air even then is still idle, for that reason (#4432).
func TestStandingKeepsANetworksPieceWhileAChannelsNetworkIsUnsettled(t *testing.T) {
	ident := pod.Clip{Hash: "ident", Path: "ident.mp4", Role: pod.StationID, Network: "Nine Lanterns", Era: 1994, Audience: pod.General, DurationMs: 5_000}
	promo := seasonAd("promo", 1994)
	promo.Network = "Nine Lanterns"
	old := seasonAd("old-promo", 1955)
	old.Network = "Nine Lanterns"
	cat := append(plainAds(3), ident, promo, old)
	other, unsettled := nineties1, nineties1
	other.Selection.Network = "HARBOUREIGHT"
	unsettled.ChannelID, unsettled.Paused = "ch-b", true
	unsettled.Selection.Network, unsettled.Selection.NetworkUnsettled = "HARBOUREIGHT", true

	got := standingOf(t, cat, []pod.PoolChannel{other}, nil)
	if !slices.Equal(got.Idle, []string{"ident", "old-promo", "promo"}) || got.Why["ident"] != pod.FitNetwork {
		t.Fatalf("standing = %+v, want every piece idle for its network", got)
	}
	got = standingOf(t, cat, []pod.PoolChannel{unsettled}, nil)
	if !slices.Equal(got.Idle, []string{"old-promo"}) || got.Why["old-promo"] != pod.FitEra || len(got.Surplus) != 0 {
		t.Fatalf("standing = %+v, want only the promo from the wrong years let go", got)
	}
	if got = standingOf(t, cat, []pod.PoolChannel{other, unsettled}, nil); !slices.Equal(got.Idle, []string{"old-promo"}) {
		t.Fatalf("idle = %v, want the unsettled channel to keep what it may air", got.Idle)
	}
}

// An idle clip carries the reason most channels give, and on a tie the first channel's: a person is
// told one thing to change, so it is the one that keeps the clip off the most channels. A clip some
// channel can air has none, whatever another says about it.
func TestStandingSaysWhyAClipIsIdle(t *testing.T) {
	late := seasonAd("late-night-1962", 1962)
	late.Audience = pod.LateNight
	untold := seasonAd("untold", 1994)
	untold.Era = 0
	far := seasonAd("far", 1962)
	cat := []pod.Clip{seasonAd("plain", 1994), late, untold, far}
	channel := func(id string, era pod.EraRange, audience pod.Audience) pod.PoolChannel {
		sel := seasonSel
		sel.Era, sel.Audience = era, audience
		return pod.PoolChannel{ChannelID: id, Selection: sel}
	}
	nineties, sixties := pod.EraRange{From: 1990, To: 1999}, pod.EraRange{From: 1960, To: 1969}

	// The 1960s channel turns the late-night ad down on audience, as the 1990s one does first.
	got := standingOf(t, cat, []pod.PoolChannel{
		channel("ch-a", nineties, pod.General), channel("ch-b", sixties, pod.General),
	}, nil)
	want := map[string]pod.FitReason{"late-night-1962": pod.FitAudience, "untold": pod.FitFacts}
	if !maps.Equal(got.Why, want) {
		t.Fatalf("why = %v, want %v", got.Why, want)
	}

	// Two of three channels turn it down on era.
	got = standingOf(t, cat, []pod.PoolChannel{
		channel("ch-a", sixties, pod.General), channel("ch-b", nineties, pod.LateNight), channel("ch-c", nineties, pod.LateNight),
	}, nil)
	if got.Why["late-night-1962"] != pod.FitEra {
		t.Fatalf("why = %v, want the late-night ad idle for its era, which two channels of three give", got.Why)
	}

	// One each: the first channel's.
	got = standingOf(t, cat, []pod.PoolChannel{
		channel("ch-a", sixties, pod.General), channel("ch-b", nineties, pod.LateNight),
	}, nil)
	if got.Why["late-night-1962"] != pod.FitAudience {
		t.Fatalf("why = %v, want the first channel's reason on a tie", got.Why)
	}
}

// A holiday clip is kept through the off-season (decision 9 of #3838): it fits no channel in July,
// and is still neither idle nor surplus.
func TestStandingKeepsHolidayClipsThroughTheOffSeason(t *testing.T) {
	cat := append(plainAds(85), seasonAd("xmas00", 1994, "christmas"))
	got := standingOf(t, cat, []pod.PoolChannel{nineties1}, airedTimes(85))
	for _, hash := range slices.Concat(got.Idle, got.Surplus) {
		if hash == "xmas00" {
			t.Fatalf("an out-of-season Christmas ad is %+v, want it kept", got)
		}
	}
}

// holidayAds is n ads of a holiday, <tag>00 up, each aired once more than the one before.
func holidayAds(n, era int, tag string) []pod.Clip {
	out := adsLike(tag, n, seasonAd("", era, tag))
	for i := range out {
		out[i].PlayCount = int64(i)
	}
	return out
}

func wantIdle(t *testing.T, got pod.Standing, why pod.FitReason, want ...string) {
	t.Helper()
	slices.Sort(got.Idle)
	slices.Sort(want)
	if !slices.Equal(got.Idle, want) || len(got.Surplus) != 0 {
		t.Fatalf("idle = %v, surplus = %v; want only %v idle", got.Idle, got.Surplus, want)
	}
	for _, hash := range want {
		if got.Why[hash] != why {
			t.Errorf("%s is idle for %q, want %q", hash, got.Why[hash], why)
		}
	}
}

// Each holiday keeps an evening of ads, the default eighty, whatever the date. The rest are spare, the
// most aired of them, and a fresh one beyond the eighty makes the most aired spare. Fewer than that all
// stay, however often they have aired.
func TestStandingKeepsAnEveningOfAdsForEachHoliday(t *testing.T) {
	for name, now := range map[string]time.Time{"July": seasonJul14, "December": seasonDec20} {
		t.Run(name, func(t *testing.T) {
			standing := func(cat []pod.Clip) pod.Standing {
				got, err := seasonAdapter(cat, nil, schedule.Calendar{Country: "US"}, now).
					StandingFor(t.Context(), []pod.PoolChannel{nineties1}, nil, clips.Turnover{}, 4*time.Hour, now)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			christmas := holidayAds(82, 1994, "christmas")
			halloween := holidayAds(3, 1994, "halloween")
			wantIdle(t, standing(slices.Concat(christmas, halloween)), pod.FitHoliday, christmas[80].Hash, christmas[81].Hash)

			full := slices.Concat(christmas[1:81], halloween)
			wantIdle(t, standing(full), "")
			fresh := seasonAd("fresh", 1994, "christmas")
			wantIdle(t, standing(append(full, fresh)), pod.FitHoliday, christmas[80].Hash)
		})
	}
}

// How much the household has watched of late changes nothing: a quiet summer lets no Christmas ad go,
// and a busy one keeps no more.
func TestStandingHolidayAdsDoNotFollowRecentEvenings(t *testing.T) {
	cat := holidayAds(82, 1994, "christmas")
	for name, perEvening := range map[string]int{"quiet": 1, "busy": 200} {
		t.Run(name, func(t *testing.T) {
			var airings []pod.Airing
			for day := range 56 {
				for i := range perEvening {
					at := standingNow.Add(-time.Duration(day)*24*time.Hour - time.Duration(i)*time.Minute)
					airings = append(airings, pod.Airing{ChannelID: "ch-a", ClipHash: "gone", AiredAt: at, RecordedAt: at})
				}
			}
			wantIdle(t, standingOf(t, cat, []pod.PoolChannel{nineties1}, airings), pod.FitHoliday, cat[80].Hash, cat[81].Hash)
		})
	}
}

// What the count leaves alone: a pinned ad, a bumper, and an ad another holiday still needs.
func TestStandingHolidayCountSparesWhatIsNeededOtherwise(t *testing.T) {
	cat := holidayAds(84, 1994, "christmas")
	cat[83].AssertedTags = []string{"christmas", "halloween"}
	cat = append(cat, pod.Clip{Hash: "ident", Path: "ident.mp4", Role: pod.StationID, Era: 1994, Audience: pod.General,
		DurationMs: 5_000, AssertedTags: []string{"christmas"}, PlayCount: 99})
	channel := nineties1
	channel.Selection.Pinned = []string{cat[82].Hash}
	wantIdle(t, standingOf(t, cat, []pod.PoolChannel{channel}, nil), pod.FitHoliday, cat[80].Hash, cat[81].Hash)
}

// Each channel keeps the ads of its own years, before the ones either side of them, be those of
// another decade or of the same one.
func TestStandingHolidayAdsAreEachChannels(t *testing.T) {
	lateNineties := channelOf("ch-a", pod.EraRange{From: 1995, To: 1999}, pod.General)
	fifties := channelOf("ch-b", pod.EraRange{From: 1950, To: 1959}, pod.General)
	cat := slices.Concat(holidayAds(81, 1997, "christmas"), adsLike("old", 81, seasonAd("", 1955, "christmas")),
		[]pod.Clip{seasonAd("eighties", 1987, "christmas"), seasonAd("early-nineties", 1992, "christmas")})
	got := standingOf(t, cat, []pod.PoolChannel{lateNineties, fifties}, nil)
	wantIdle(t, got, pod.FitHoliday, cat[80].Hash, cat[161].Hash, "eighties", "early-nineties")
}

// A channel of several decades keeps each decade's part of the evening, so fresh ads of one never push
// out the most aired of another. What a decade cannot fill goes to the others.
func TestStandingHolidayAdsKeepEachDecadesPart(t *testing.T) {
	channel := channelOf("ch-a", pod.EraRange{From: 1960, To: 1999}, pod.General)
	sixties := adsLike("sixties", 25, seasonAd("", 1965, "christmas"))
	for i := range sixties {
		sixties[i].PlayCount = int64(100 + i)
	}
	nineties := holidayAds(70, 1994, "christmas")
	// Twenty each of the four decades' eighty, and the forty nobody else fills go to the least aired.
	got := standingOf(t, slices.Concat(sixties, nineties), []pod.PoolChannel{channel}, nil)
	wantIdle(t, got, pod.FitHoliday, slices.Concat(hashesOf(sixties[20:]), hashesOf(nineties[60:]))...)

	// A lineup mostly of the nineties leaves the sixties a tenth of it.
	channel.Years = []int{1965, 1991, 1992, 1993, 1994, 1995, 1996, 1997, 1998, 1999}
	nineties = append(nineties, adsLike("more", 10, seasonAd("", 1996, "christmas"))...)
	got = standingOf(t, slices.Concat(sixties, nineties), []pod.PoolChannel{channel}, nil)
	wantIdle(t, got, pod.FitHoliday, slices.Concat(hashesOf(sixties[8:]), hashesOf(nineties[62:70]))...)

	// One of any year has the whole evening to fill from every decade.
	got = standingOf(t, slices.Concat(sixties, nineties), []pod.PoolChannel{channelOf("ch-a", pod.EraRange{}, pod.General)}, nil)
	wantIdle(t, got, pod.FitHoliday, hashesOf(sixties)...)
}

// A decade's part is for the channel's own years, so ads from just before a channel starts never take
// it from the channel's own, even where it plays only a year of that decade.
func TestStandingHolidayPartOfADecadeIsTheChannelsOwnYears(t *testing.T) {
	own := adsLike("own", 80, seasonAd("", 1994, "christmas"))
	for i := range own {
		own[i].PlayCount = 5
	}
	before := adsLike("before", 80, seasonAd("", 1983, "christmas"))
	got := standingOf(t, slices.Concat(before, own),
		[]pod.PoolChannel{channelOf("ch-a", pod.EraRange{From: 1989, To: 1999}, pod.General)}, nil)
	wantIdle(t, got, pod.FitHoliday, hashesOf(before)...)
}

// A part that is not a whole number is rounded up: a third of eighty is twenty-seven. Which of the ads
// aired as often stay does not hang on the order the catalog lists them in, and a paused channel keeps
// its ads.
func TestStandingHolidayPartsRoundUpInAnyOrderForAPausedChannel(t *testing.T) {
	channel := channelOf("ch-a", pod.EraRange{From: 1970, To: 1999}, pod.General)
	channel.Paused = true
	var cat []pod.Clip
	var spare []string
	for _, decade := range []int{1970, 1980, 1990} {
		ads := adsLike(fmt.Sprint(decade, "s"), 30, seasonAd("", decade+4, "christmas"))
		cat = append(cat, ads...)
		spare = append(spare, hashesOf(ads[27:])...)
	}
	wantIdle(t, standingOf(t, cat, []pod.PoolChannel{channel}, nil), pod.FitHoliday, spare...)
	slices.Reverse(cat)
	wantIdle(t, standingOf(t, cat, []pod.PoolChannel{channel}, nil), pod.FitHoliday, spare...)
}

func hashesOf(cat []pod.Clip) []string {
	var out []string
	for _, c := range cat {
		out = append(out, c.Hash)
	}
	return out
}

// What no channel can air goes before a holiday ad one still could, and of those the most aired goes
// first by the clip's own count, not by the few airings kept from last season.
func TestStandingListsHolidayAdsLastMostAiredFirst(t *testing.T) {
	cat := append(holidayAds(83, 1994, "christmas"), seasonAd("wrong-years", 1955))
	at := standingNow.Add(-24 * time.Hour)
	got := standingOf(t, cat, []pod.PoolChannel{nineties1}, []pod.Airing{{ChannelID: "ch-a", ClipHash: cat[80].Hash, AiredAt: at, RecordedAt: at}})
	if want := []string{"wrong-years", cat[82].Hash, cat[81].Hash, cat[80].Hash}; !slices.Equal(got.Idle, want) {
		t.Fatalf("idle = %v, want %v", got.Idle, want)
	}
}

// A holiday clip no channel could air even in its season is as idle in July as any other, and so is one
// for a holiday the household's country does not keep.
func TestStandingCallsAHolidayClipThatNeverFitsIdle(t *testing.T) {
	late := seasonAd("late-night", 1994, "christmas")
	late.Audience = pod.LateNight
	wantIdle(t, standingOf(t, []pod.Clip{late, seasonAd("kept", 1994, "christmas")}, []pod.PoolChannel{nineties1}, nil),
		pod.FitAudience, "late-night")
	wantIdle(t, standingOf(t, []pod.Clip{seasonAd("bonfire", 1994, "bonfire-night")}, []pod.PoolChannel{nineties1}, nil),
		pod.FitSeason, "bonfire")
}

// A clip any channel needs is kept: the channels' needs are taken together, so one that is surplus
// to the 1990s channel is not surplus if a 1960s channel needs it.
func TestStandingAClipAnyChannelNeedsIsKept(t *testing.T) {
	sixties := pod.PoolChannel{ChannelID: "ch-b", Name: "Channel B", Number: 2,
		Selection: pod.Selection{Era: pod.EraRange{From: 1960, To: 1969}, Audience: pod.General}}
	cat := plainAds(85)
	for i := range 3 {
		cat = append(cat, seasonAd(fmt.Sprintf("sixties%d", i), 1965))
	}
	airings := airedTimes(85)
	for range 500 {
		at := standingNow.Add(-90 * 24 * time.Hour)
		airings = append(airings, pod.Airing{ChannelID: "ch-b", ClipHash: "sixties0", AiredAt: at, RecordedAt: at})
	}
	got := standingOf(t, cat, []pod.PoolChannel{nineties1, sixties}, airings)
	if !slices.Equal(got.Surplus, []string{"plain84", "plain83", "plain82", "plain81", "plain80"}) || len(got.Idle) != 0 {
		t.Fatalf("standing = %+v; want only the 1990s channel's five extra ads surplus, the most aired 1960s ad kept for its channel", got)
	}
}

// With no live channel nothing is said: an install whose channels are all paused has not decided its
// whole library is idle.
func TestStandingWithNoLiveChannelSaysNothing(t *testing.T) {
	if got := standingOf(t, plainAds(5), nil, nil); len(got.Idle)+len(got.Surplus) != 0 {
		t.Fatalf("standing = %+v, want none", got)
	}
}
