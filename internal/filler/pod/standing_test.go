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

// Each holiday keeps the half of an evening its season airs, forty ads of the default eighty, whatever
// the date. The rest are spare, the most aired of them, and a fresh one beyond the forty makes the most
// aired spare. Fewer than that all stay, however often they have aired.
func TestStandingKeepsAHolidaysShareOfAnEvening(t *testing.T) {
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
			christmas := holidayAds(42, 1994, "christmas")
			halloween := holidayAds(3, 1994, "halloween")
			wantIdle(t, standing(slices.Concat(christmas, halloween)), pod.FitHoliday, christmas[40].Hash, christmas[41].Hash)

			full := slices.Concat(christmas[1:41], halloween)
			wantIdle(t, standing(full), "")
			fresh := seasonAd("fresh", 1994, "christmas")
			wantIdle(t, standing(append(full, fresh)), pod.FitHoliday, christmas[40].Hash)
		})
	}
}

// What the share leaves alone: a pinned ad and a bumper, an ad another holiday still needs, and the ads
// of a household that has watched little of late.
func TestStandingHolidayShareSparesWhatIsNeededOtherwise(t *testing.T) {
	cat := holidayAds(44, 1994, "christmas")
	cat[43].AssertedTags = []string{"christmas", "halloween"}
	cat = append(cat, pod.Clip{Hash: "ident", Path: "ident.mp4", Role: pod.StationID, Era: 1994, Audience: pod.General,
		DurationMs: 5_000, AssertedTags: []string{"christmas"}, PlayCount: 99})
	channel := nineties1
	channel.Selection.Pinned = []string{cat[42].Hash}
	// One ad an evening for the past eight weeks, so the household's own evenings size the sets.
	var airings []pod.Airing
	for day := range 56 {
		at := standingNow.Add(-time.Duration(day) * 24 * time.Hour)
		airings = append(airings, pod.Airing{ChannelID: "ch-a", ClipHash: "gone", AiredAt: at, RecordedAt: at})
	}
	for name, history := range map[string][]pod.Airing{"no history": nil, "short evenings": airings} {
		t.Run(name, func(t *testing.T) {
			wantIdle(t, standingOf(t, cat, []pod.PoolChannel{channel}, history), pod.FitHoliday, cat[40].Hash, cat[41].Hash)
		})
	}
}

// Each channel keeps the share for its own years, and the ads of those before the ones of a decade
// either side.
func TestStandingHolidayShareIsEachChannels(t *testing.T) {
	fifties := channelOf("ch-b", pod.EraRange{From: 1950, To: 1959}, pod.General)
	cat := slices.Concat(holidayAds(41, 1994, "christmas"), adsLike("old", 41, seasonAd("", 1955, "christmas")),
		[]pod.Clip{seasonAd("neighbour", 1984, "christmas")})
	got := standingOf(t, cat, []pod.PoolChannel{nineties1, fifties}, nil)
	wantIdle(t, got, pod.FitHoliday, cat[40].Hash, cat[81].Hash, "neighbour")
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
