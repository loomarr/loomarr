package pod_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
)

// household is a library whose ads wear out, and the channels that draw on it.
type household struct {
	catalog  []pod.Clip
	channels []pod.PoolChannel
	turnover clips.Turnover
}

// wornHousehold is a household of one channel with a full set, some of whose ads have aired enough.
func wornHousehold(worn ...string) household {
	h := household{catalog: fullSet(), channels: []pod.PoolChannel{nineties1},
		turnover: clips.Turnover{Worn: map[string]bool{}, Fresh: map[string]bool{}}}
	for _, hash := range worn {
		h.turnover.Worn[hash] = true
	}
	return h
}

// arrive adds fresh clips.
func (h *household) arrive(arrivals ...pod.Clip) {
	h.catalog = append(h.catalog, arrivals...)
	for _, c := range arrivals {
		h.turnover.Fresh[c.ID()] = true
	}
}

// due is a need for n clips of the nineties, all of them for worn ones.
func due(line pod.Line, n int) pod.Need {
	want := need(line, 1990, 1999, n)
	want.Due = n
	return want
}

func (h household) adapter() *pod.Adapter {
	return seasonAdapter(h.catalog, nil, schedule.Calendar{Country: "US"}, standingNow)
}

// needs is what the channels want fetched, bookends aside.
func (h household) needs(t *testing.T) []pod.Need {
	t.Helper()
	needs, err := h.adapter().NeedsFor(t.Context(), h.channels, nil, h.turnover, 4*time.Hour, standingNow)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(needs, func(n pod.Need) bool { return n.Line == pod.LineBookends })
}

// want checks which worn clips go, each with the fresh one it goes for, and how many fresh clips filled
// empty places. It settles them all, as a pass of upkeep does.
func (h *household) want(t *testing.T, placed int, replaced ...pod.Replacement) {
	t.Helper()
	standing, err := h.adapter().StandingFor(t.Context(), h.channels, nil, h.turnover, 4*time.Hour, standingNow)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(standing.Replaced, replaced) || len(standing.Placed) != placed {
		t.Fatalf("%v make way and %v fill empty places, want %v and %d", standing.Replaced, standing.Placed, replaced, placed)
	}
	for _, hash := range standing.Placed {
		delete(h.turnover.Fresh, hash)
	}
	for _, r := range standing.Replaced {
		delete(h.turnover.Fresh, r.Fresh)
		delete(h.turnover.Worn, r.Worn)
		h.catalog = slices.DeleteFunc(h.catalog, func(c pod.Clip) bool { return c.ID() == r.Worn })
	}
}

// fullSet is the default evening's recipe, plain00 to plain64 and psa00 to psa14.
func fullSet() []pod.Clip {
	psa := seasonAd("", 1994)
	psa.Role = pod.PSA
	return append(plainAds(65), adsLike("psa", 15, psa)...)
}

// An ad that has aired enough goes on counting toward its set while a fresh one is looked for, and is
// replaced by one of its own line: a fresh commercial lets a worn commercial go, never a worn PSA.
func TestAWornAdMakesWayOnlyForAFreshOneOfItsKind(t *testing.T) {
	h := wornHousehold("plain03", "plain07", "psa02")
	wantNeeds(t, h.needs(t), due(pod.LineCommercials, 2), due(pod.LineOther, 1))
	h.want(t, 0)

	// Fresh ads of another decade replace nothing.
	h.arrive(adsLike("later", 5, seasonAd("", 2004))...)
	wantNeeds(t, h.needs(t), due(pod.LineCommercials, 2), due(pod.LineOther, 1))
	h.want(t, 0)

	h.arrive(seasonAd("fresh1", 1994))
	wantNeeds(t, h.needs(t), due(pod.LineCommercials, 1), due(pod.LineOther, 1))
	h.want(t, 0, pod.Replacement{Worn: "plain07", Fresh: "fresh1"})
	h.want(t, 0)
	wantNeeds(t, h.needs(t), due(pod.LineCommercials, 1), due(pod.LineOther, 1))
}

// Only a fresh clip lets a worn one go. A library with more than its sets need, or whose sets shrink or
// move to another decade for a while, keeps its worn clips, since nothing has replaced them.
func TestAWornAdNothingHasReplacedStays(t *testing.T) {
	h := wornHousehold("plain03", "plain07")
	h.catalog = append(h.catalog, adsLike("spare", 5, seasonAd("", 1994))...)
	wantNeeds(t, h.needs(t)) // the spare ads have the worn ones' places
	h.want(t, 0)
}

// A fresh clip that fills an empty place lets nothing go, then or later. So a library that has just
// been filled, every clip of it fresh, keeps its worn clips when its sets turn out to need fewer.
func TestAFreshAdThatFillsAnEmptyPlaceLetsNoneGo(t *testing.T) {
	h := wornHousehold()
	h.catalog = nil
	h.arrive(fullSet()...)
	h.want(t, 80)
	h.turnover.Worn["plain03"], h.turnover.Worn["plain07"] = true, true
	h.catalog = append(h.catalog, adsLike("spare", 5, seasonAd("", 1994))...)
	h.want(t, 0)

	// Of three that arrive for a set short of two, one is left to replace a worn ad.
	h = wornHousehold("plain03", "plain07")
	h.catalog = h.catalog[2:]
	h.arrive(adsLike("fresh", 3, seasonAd("", 1994))...)
	h.want(t, 2, pod.Replacement{Worn: "plain07", Fresh: "fresh00"})
	h.want(t, 0)
}

// A set that is short keeps its worn ads, whatever else arrives for it.
func TestAShortSetKeepsItsWornAds(t *testing.T) {
	h := wornHousehold("plain00", "plain01")
	h.catalog = plainAds(40)
	h.arrive(seasonAd("fresh1", 1994))
	commercials := need(pod.LineCommercials, 1990, 1999, 26)
	commercials.Due = 2
	wantNeeds(t, h.needs(t), commercials, need(pod.LineOther, 1990, 1999, 15))
	h.want(t, 1)
}

// Two sets that take the same clips are one need: as many clips as the set that wants the most, of which
// only those neither set lacks can wait. Here the kids set lacks an ad and holds two worn ones, and the
// other holds three.
func TestSetsOfOneNeedShareWhatIsDue(t *testing.T) {
	h := wornHousehold("plain00", "plain03", "plain07")
	h.channels = append(h.channels, channelOf("ch-kids", pod.EraRange{From: 1990, To: 1999}, pod.Kids))
	for i := range h.catalog {
		if h.catalog[i].ID() != "plain00" {
			h.catalog[i].Audience = pod.Kids
		}
	}
	commercials := need(pod.LineCommercials, 1990, 1999, 3)
	commercials.Due = 2
	wantNeeds(t, h.needs(t), commercials)
	slices.Reverse(h.channels)
	wantNeeds(t, h.needs(t), commercials)
}

// A fresh ad that fills an empty place in one set lets none go from another it is in as well.
func TestAFreshAdCountsOnceAcrossSets(t *testing.T) {
	h := wornHousehold("plain00")
	h.channels = []pod.PoolChannel{channelOf("ch-kids", pod.EraRange{From: 1990, To: 1999}, pod.Kids), nineties1}
	for i := range h.catalog[1:] {
		h.catalog[i+1].Audience = pod.Kids
	}
	fresh := seasonAd("fresh1", 1994)
	fresh.Audience = pod.Kids
	h.arrive(fresh)
	h.want(t, 1)
	h.want(t, 0)
}

// An ad two sets share stays until both have a fresh one.
func TestAWornAdStaysWhileAnotherSetNeedsIt(t *testing.T) {
	kids := channelOf("ch-kids", pod.EraRange{From: 1990, To: 1999}, pod.Kids)
	h := wornHousehold("plain03")
	h.catalog[3].Audience = pod.Kids
	h.channels = append(h.channels, kids)
	h.arrive(seasonAd("fresh1", 1994))
	h.want(t, 0)
	h.channels = h.channels[:1]
	h.want(t, 0, pod.Replacement{Worn: "plain03", Fresh: "fresh1"})
}

// A fresh ad lets go only of a worn one whose place it has. Ads of a category the set has its fifth of
// take the places of others of their category or none, so the worn ads stay, and stay due. They stay
// too when the channel takes in another decade for a while, which leaves them surplus.
func TestAFreshAdInAnotherAdsPlaceLetsNoWornOneGo(t *testing.T) {
	soda := func(prefix string, n int) []pod.Clip {
		out := adsLike(prefix, n, seasonAd("", 1994))
		for i := range out {
			out[i].Category, out[i].Brand = "soda", fmt.Sprintf("%s %d", prefix, i)
		}
		return out
	}
	eighties := adsLike("eighties", 40, seasonAd("", 1984))
	for i := range 8 {
		eighties[i].Role = pod.PSA
	}
	// The ids decide which of the sodas the set counts: those that sort first.
	for name, prefix := range map[string]string{"in place of others of its category": "a soda", "not at all": "z soda"} {
		t.Run(name, func(t *testing.T) {
			h := wornHousehold("plain20", "plain21", "plain22")
			copy(h.catalog, soda("soda", 16))
			h.catalog = append(h.catalog, eighties...)
			h.arrive(soda(prefix, 2)...)
			wantNeeds(t, h.needs(t), due(pod.LineCommercials, 3))
			h.want(t, 0)

			h.channels = []pod.PoolChannel{channelOf("ch-a", pod.EraRange{From: 1980, To: 1999}, pod.General)}
			wantNeeds(t, h.needs(t)) // each decade wants half as many, and holds that many not worn
			h.want(t, 0)

			h.channels = []pod.PoolChannel{nineties1}
			wantNeeds(t, h.needs(t), due(pod.LineCommercials, 3))
			h.arrive(seasonAd("fresh1", 1994))
			h.want(t, 0, pod.Replacement{Worn: "plain22", Fresh: "fresh1"})
		})
	}
}

// A fresh ad whose worn one has gone some other way, as when a full disk needs room, fills the place
// that one leaves. It lets no other go when the set shrinks for a while.
func TestAFreshAdWhoseWornOneHasGoneLetsNoOtherGo(t *testing.T) {
	h := wornHousehold("plain20", "plain21", "plain22")
	h.arrive(seasonAd("fresh1", 1994))
	h.catalog = slices.DeleteFunc(h.catalog, func(c pod.Clip) bool { return c.ID() == "plain22" })
	h.channels = []pod.PoolChannel{channelOf("ch-a", pod.EraRange{From: 1980, To: 1999}, pod.General)}
	h.want(t, 0)
	h.channels = []pod.PoolChannel{nineties1}
	h.want(t, 1)
}

// wornClips says which clips are worn, by a limit it checks it is asked about.
type wornClips struct {
	t     *testing.T
	limit clips.Wear
	worn  map[string]bool
	err   error
	reads int
}

func (w *wornClips) ClipTurnover(_ context.Context, limit clips.Wear) (clips.Turnover, error) {
	w.reads++
	if limit != w.limit {
		w.t.Errorf("asked which clips are worn by %+v, want %+v", limit, w.limit)
	}
	return clips.Turnover{Worn: w.worn}, w.err
}

// A Tunarr channel's list takes a worn ad only for want of another of its rung (#5154), so the ads on it
// change as they wear out. One from the channel's own years still comes before one from a decade away. A
// break Loomarr plays goes by its airings alone, and so does the length every break gets.
func TestATunarrListTakesWornAdsLast(t *testing.T) {
	ctx := t.Context()
	ad := func(hash string, era int) pod.Clip {
		return pod.Clip{Hash: hash, Path: hash + ".mp4", TunarrProgramID: "tun-" + hash, Role: pod.Commercial,
			Era: era, Audience: pod.General, DurationMs: 30_000}
	}
	catalog := []pod.Clip{ad("a", 1992), ad("b", 1993), ad("c", 1994), ad("d", 1995), ad("e", 1996), ad("f", 1997), ad("near", 1985)}
	policy := pod.Policy{PodMax: 2, BreakDurationMs: 60_000, WearsAfter: clips.Wear{Airings: 5, Listed: time.Hour}}
	worn := &wornClips{t: t, limit: policy.WearsAfter}
	adapter := pod.NewAdapter(stubCatalog{clips: catalog}, nil, func() pod.Policy { return policy }, discardLogger()).WithTurnover(worn)
	sel := pod.Selection{Era: pod.EraRange{From: 1990, To: 1999}}
	list := func() []string {
		t.Helper()
		ids, ok := adapter.BuildFillerList(ctx, "ch-1", 7, sel)
		if !ok || len(ids) != 2 {
			t.Fatalf("list = %v, want two ads", ids)
		}
		for i := range ids {
			ids[i] = strings.TrimPrefix(ids[i], "tun-")
		}
		return ids
	}
	markWorn := func(hashes ...string) {
		worn.worn = map[string]bool{}
		for _, hash := range hashes {
			worn.worn[hash] = true
		}
	}

	first := list()
	markWorn(first...)
	second := list()
	if slices.Contains(second, first[0]) || slices.Contains(second, first[1]) || slices.Contains(second, "near") {
		t.Fatalf("list = %v once %v wore out, want two others of the nineties", second, first)
	}
	// One is left that is not worn: it leads, and a worn one of the nineties comes before the eighties.
	var left string
	markWorn("a", "b", "c", "d", "e", "f")
	for _, hash := range []string{"a", "b", "c", "d", "e", "f"} {
		if !slices.Contains(first, hash) && !slices.Contains(second, hash) {
			left = hash
		}
	}
	delete(worn.worn, left)
	if got := list(); got[0] != left || got[1] == "near" {
		t.Fatalf("list = %v, want %s and then a worn ad of the nineties", got, left)
	}

	reads := worn.reads
	markWorn()
	start := time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC)
	at := func() pod.Pod {
		t.Helper()
		p, err := adapter.PreviewAt(ctx, "ch-1", 7, sel, start)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	before, length := at(), adapter.PlayableDurationMs(ctx, "ch-1", 7, sel)
	for _, e := range before.Entries {
		worn.worn[e.Hash] = true
	}
	if after := at(); !reflect.DeepEqual(after, before) {
		t.Errorf("break = %+v once its ads wore out, want %+v as before", after.Entries, before.Entries)
	}
	if got := adapter.PlayableDurationMs(ctx, "ch-1", 7, sel); got != length || worn.reads != reads {
		t.Errorf("length = %d and %d reads of what is worn, want %d and none", got, worn.reads-reads, length)
	}

	// Asked for together, each is still ranked its own way.
	both, err := adapter.PreviewAtMany(ctx, "ch-1", sel, []pod.Break{{Seed: 7}, {Seed: 7, Start: start}})
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(both[0].Entries, before.Entries) || !reflect.DeepEqual(both[1], before) {
		t.Errorf("list = %+v and break = %+v, want only the list without the worn %+v", both[0].Entries, both[1].Entries, before.Entries)
	}

	worn.err = errors.New("store down")
	if ids, ok := adapter.BuildFillerList(ctx, "ch-1", 7, sel); ok {
		t.Errorf("list = %v with what is worn unread, want none built", ids)
	}
	policy.WearsAfter = clips.Wear{}
	if _, ok := adapter.BuildFillerList(ctx, "ch-1", 7, sel); !ok {
		t.Error("no list was built where nothing wears out")
	}
}

// A holiday ad never wears out: in its season a Tunarr channel's list has the same ones, worn or not.
func TestAHolidayAdKeepsItsPlaceOnATunarrList(t *testing.T) {
	cat := seasonCatalog(12, 6)
	for i := range cat {
		cat[i].TunarrProgramID = cat[i].Hash
	}
	worn := &wornClips{t: t, limit: clips.Wear{Airings: 5}, worn: map[string]bool{}}
	adapter := pod.NewAdapter(stubCatalog{clips: cat}, nil, func() pod.Policy {
		return pod.Policy{PodMax: 4, BreakDurationMs: 120_000, Calendar: schedule.Calendar{Country: "US"}, WearsAfter: worn.limit}
	}, discardLogger()).WithClock(func() time.Time { return seasonDec20 }).WithTurnover(worn)
	xmas := christmasHashes(cat)
	list := func() (holiday []string) {
		t.Helper()
		ids, ok := adapter.BuildFillerList(t.Context(), "ch-1", 7, seasonSel)
		if !ok {
			t.Fatal("no list was built")
		}
		for _, id := range ids {
			if xmas[id] {
				holiday = append(holiday, id)
			}
		}
		slices.Sort(holiday)
		return holiday
	}
	before := list()
	if len(before) == 0 {
		t.Fatal("setup: no holiday ad on the list")
	}
	for _, hash := range before {
		worn.worn[hash] = true
	}
	if after := list(); !slices.Equal(after, before) {
		t.Errorf("holiday ads on the list = %v once they had been on it for long, want %v as before", after, before)
	}
}

// Slow keeps an ad longer than normal, and fast not as long. A value nobody knows is normal.
func TestFreshnessSetsHowOftenAnAdAirsFirst(t *testing.T) {
	const day = 24 * time.Hour
	for freshness, want := range map[pod.Freshness]clips.Wear{
		pod.FreshnessSlow:   {Airings: 10, Listed: 56 * day},
		pod.FreshnessNormal: {Airings: 5, Listed: 28 * day},
		pod.FreshnessFast:   {Airings: 3, Listed: 17 * day},
		"":                  {Airings: 5, Listed: 28 * day},
	} {
		if got := freshness.WearsAfter(); got != want {
			t.Errorf("%q wears an ad out after %+v, want %+v", freshness, got, want)
		}
	}
}
