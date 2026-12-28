package pod_test

import (
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/pod"
)

// turnover is what the channels want fetched, bookends aside, and which clips fresh ones have
// replaced.
func turnover(t *testing.T, cat []pod.Clip, channels []pod.PoolChannel, worn ...string) ([]pod.Need, []string) {
	t.Helper()
	adapter := seasonAdapter(cat, nil, schedule.Calendar{Country: "US"}, standingNow)
	isWorn := map[string]bool{}
	for _, hash := range worn {
		isWorn[hash] = true
	}
	needs, err := adapter.NeedsFor(t.Context(), channels, nil, isWorn, 4*time.Hour, standingNow)
	if err != nil {
		t.Fatal(err)
	}
	standing, err := adapter.StandingFor(t.Context(), channels, nil, isWorn, 4*time.Hour, standingNow)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(needs, func(n pod.Need) bool { return n.Line == pod.LineBookends }), standing.Worn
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
	channels := []pod.PoolChannel{nineties1}
	worn := []string{"plain03", "plain07", "psa02"}
	needs, gone := turnover(t, fullSet(), channels, worn...)
	wantNeeds(t, needs, need(pod.LineCommercials, 1990, 1999, 2), need(pod.LineOther, 1990, 1999, 1))
	if len(gone) != 0 {
		t.Fatalf("%v make way with nothing fresh to replace them", gone)
	}

	needs, gone = turnover(t, append(fullSet(), seasonAd("fresh1", 1994)), channels, worn...)
	wantNeeds(t, needs, need(pod.LineCommercials, 1990, 1999, 1), need(pod.LineOther, 1990, 1999, 1))
	if !slices.Equal(gone, []string{"plain07"}) {
		t.Fatalf("one fresh commercial lets %v go, want one worn commercial", gone)
	}

	// Fresh ads of another decade replace nothing.
	needs, gone = turnover(t, append(fullSet(), adsLike("later", 5, seasonAd("", 2004))...), channels, worn...)
	wantNeeds(t, needs, need(pod.LineCommercials, 1990, 1999, 2), need(pod.LineOther, 1990, 1999, 1))
	if len(gone) != 0 {
		t.Fatalf("ads of the next decade let %v go", gone)
	}
}

// A set that is short keeps its worn ads, whatever else arrives for it.
func TestAShortSetKeepsItsWornAds(t *testing.T) {
	needs, gone := turnover(t, plainAds(40), []pod.PoolChannel{nineties1}, "plain00", "plain01")
	wantNeeds(t, needs, need(pod.LineCommercials, 1990, 1999, 27), need(pod.LineOther, 1990, 1999, 15))
	if len(gone) != 0 {
		t.Fatalf("a set of 40 lets %v go, want it to keep them", gone)
	}
}

// A pinned ad never wears out: it keeps its place in the set and nothing is fetched to replace it.
func TestAPinnedAdNeverWearsOut(t *testing.T) {
	pinning := nineties1
	pinning.Selection.Pinned = []string{"plain03"}
	needs, gone := turnover(t, fullSet(), []pod.PoolChannel{pinning}, "plain03")
	wantNeeds(t, needs)
	if len(gone) != 0 {
		t.Fatalf("the pinned %v makes way", gone)
	}
	if _, gone = turnover(t, append(fullSet(), adsLike("fresh", 5, seasonAd("", 1994))...), []pod.PoolChannel{pinning}, "plain03"); len(gone) != 0 {
		t.Fatalf("the pinned %v makes way for a fresh ad", gone)
	}
}

// An ad two sets share stays until both have a fresh one.
func TestAWornAdStaysWhileAnotherSetNeedsIt(t *testing.T) {
	kids := channelOf("ch-kids", pod.EraRange{From: 1990, To: 1999}, pod.Kids)
	cat := fullSet()
	cat[3].Audience = pod.Kids
	cat = append(cat, seasonAd("fresh1", 1994))
	if _, gone := turnover(t, cat, []pod.PoolChannel{nineties1}, "plain03"); !slices.Equal(gone, []string{"plain03"}) {
		t.Fatalf("with one channel %v makes way, want the worn ad", gone)
	}
	if _, gone := turnover(t, cat, []pod.PoolChannel{nineties1, kids}, "plain03"); len(gone) != 0 {
		t.Fatalf("%v makes way, but it is the only ad the kids' channel has", gone)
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
