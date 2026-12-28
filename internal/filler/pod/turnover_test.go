package pod_test

import (
	"fmt"
	"slices"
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
		turnover: clips.Turnover{Worn: map[string]bool{}, Fresh: map[string]time.Time{}}}
	for _, hash := range worn {
		h.turnover.Worn[hash] = true
	}
	return h
}

// arrive adds fresh clips that came some time ago.
func (h *household) arrive(ago time.Duration, arrivals ...pod.Clip) {
	h.catalog = append(h.catalog, arrivals...)
	for _, c := range arrivals {
		h.turnover.Fresh[c.ID()] = standingNow.Add(-ago)
	}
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
	wantNeeds(t, h.needs(t), need(pod.LineCommercials, 1990, 1999, 2), need(pod.LineOther, 1990, 1999, 1))
	h.want(t, 0)

	// Fresh ads of another decade replace nothing.
	h.arrive(0, adsLike("later", 5, seasonAd("", 2004))...)
	wantNeeds(t, h.needs(t), need(pod.LineCommercials, 1990, 1999, 2), need(pod.LineOther, 1990, 1999, 1))
	h.want(t, 0)

	h.arrive(0, seasonAd("fresh1", 1994))
	wantNeeds(t, h.needs(t), need(pod.LineCommercials, 1990, 1999, 1), need(pod.LineOther, 1990, 1999, 1))
	h.want(t, 0, pod.Replacement{Worn: "plain07", Fresh: "fresh1"})
	h.want(t, 0)
	wantNeeds(t, h.needs(t), need(pod.LineCommercials, 1990, 1999, 1), need(pod.LineOther, 1990, 1999, 1))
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
	h.arrive(0, fullSet()...)
	h.want(t, 80)
	h.turnover.Worn["plain03"], h.turnover.Worn["plain07"] = true, true
	h.catalog = append(h.catalog, adsLike("spare", 5, seasonAd("", 1994))...)
	h.want(t, 0)

	// Of three that arrive for a set short of two, one is left to replace a worn ad.
	h = wornHousehold("plain03", "plain07")
	h.catalog = h.catalog[2:]
	h.arrive(0, adsLike("fresh", 3, seasonAd("", 1994))...)
	h.want(t, 2, pod.Replacement{Worn: "plain07", Fresh: "fresh02"})
	h.want(t, 0)
}

// A set that is short keeps its worn ads, whatever else arrives for it.
func TestAShortSetKeepsItsWornAds(t *testing.T) {
	h := wornHousehold("plain00", "plain01")
	h.catalog = plainAds(40)
	h.arrive(0, seasonAd("fresh1", 1994))
	wantNeeds(t, h.needs(t), need(pod.LineCommercials, 1990, 1999, 26), need(pod.LineOther, 1990, 1999, 15))
	h.want(t, 1)
}

// An ad two sets share stays until both have a fresh one.
func TestAWornAdStaysWhileAnotherSetNeedsIt(t *testing.T) {
	kids := channelOf("ch-kids", pod.EraRange{From: 1990, To: 1999}, pod.Kids)
	h := wornHousehold("plain03")
	h.catalog[3].Audience = pod.Kids
	h.channels = append(h.channels, kids)
	h.arrive(0, seasonAd("fresh1", 1994))
	h.want(t, 0)
	h.channels = h.channels[:1]
	h.want(t, 0, pod.Replacement{Worn: "plain03", Fresh: "fresh1"})
}

// Ads that arrive but do not count toward the set, here of a category it has its fifth of, hold off
// the next for a week. Without that they would be fetched at every check for as long as an ad is worn.
// What a set is short of is asked for all the same.
func TestArrivalsASetCannotCountHoldOffTheNext(t *testing.T) {
	soda := func(prefix string, n int) []pod.Clip {
		out := adsLike(prefix, n, seasonAd("", 1994))
		for i := range out {
			out[i].Category, out[i].Brand = "soda", fmt.Sprintf("%s %d", prefix, i)
		}
		return out
	}
	// The ids decide which of the sodas the set counts: those that sort first.
	for name, prefix := range map[string]string{"in place of others of its category": "a soda", "not at all": "z soda"} {
		t.Run(name, func(t *testing.T) {
			arrived := func(ago time.Duration) household {
				h := wornHousehold("plain20", "plain21", "plain22")
				copy(h.catalog, soda("soda", 16))
				wantNeeds(t, h.needs(t), need(pod.LineCommercials, 1990, 1999, 3))
				h.arrive(ago, soda(prefix, 2)...)
				return h
			}
			h := arrived(24 * time.Hour)
			wantNeeds(t, h.needs(t), need(pod.LineCommercials, 1990, 1999, 1))
			h.want(t, 0)

			short := h
			short.catalog = slices.DeleteFunc(slices.Clone(h.catalog), func(c pod.Clip) bool { return h.turnover.Worn[c.ID()] })
			wantNeeds(t, short.needs(t), need(pod.LineCommercials, 1990, 1999, 3))

			// One that does take a worn ad's place holds nothing off: there are two worn ads left, and the
			// two sodas are still waited on.
			h.arrive(24*time.Hour, seasonAd("fresh1", 1994))
			wantNeeds(t, h.needs(t))

			h = arrived(8 * 24 * time.Hour)
			wantNeeds(t, h.needs(t), need(pod.LineCommercials, 1990, 1999, 3))
		})
	}
}

// Slow keeps an ad longer than normal, and fast not as long. A value nobody knows is normal.
func TestFreshnessSetsHowOftenAnAdAirsFirst(t *testing.T) {
	for freshness, want := range map[pod.Freshness]int{
		pod.FreshnessSlow: 10, pod.FreshnessNormal: 5, pod.FreshnessFast: 3, "": 5,
	} {
		if got := freshness.WearsAfter(); got != want {
			t.Errorf("%q wears an ad out after %d airings, want %d", freshness, got, want)
		}
	}
}
