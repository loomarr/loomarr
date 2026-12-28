package fillerroom

import (
	"testing"

	"github.com/loomarr/loomarr/internal/filler/pod"
)

// Five weeks of ads that wear out (#5154): fresh ones take their place for as long as the sources have
// any, the sets stay full and the disk inside its allowance all the while, and an ad leaves only after
// it has aired enough, never to be fetched again. Once the sources run dry the ads that are left stay.
func TestAdsThatHaveAiredEnoughMakeWayForFreshOnes(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("simulates five weeks of two households")
	}
	const days = 35
	for _, tc := range []struct {
		name      string
		freshness pod.Freshness
		// supply is the items each of the three sources lists.
		supply int
		// dry is whether the sources run out before the end.
		dry bool
	}{
		{name: "the sources have more", freshness: pod.FreshnessNormal, supply: 600},
		{name: "the sources run dry", freshness: pod.FreshnessFast, supply: 200, dry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The sets need about 165 clips, and the automatic allowance is half as much again.
			const budget = 250
			m := newMonth(t, budget*monthClipBytes, tc.supply, [2]int{1980, 1989}, [2]int{1990, 1999}, [2]int{1990, 1999})
			m.wearsAfter = tc.freshness.WearsAfter()
			gone, lately := 0, 0
			for n := 1; n <= days; n++ {
				d := m.day(t.Context())
				t.Logf("day %2d: %+v", n, d)
				gone += d.gone
				if n > days-7 {
					lately += d.got + d.gone
				}
				if d.used > budget {
					t.Errorf("day %d: %d clips' worth of disk in use, over the allowance of %d", n, d.used, budget)
				}
				if d.early > 0 {
					t.Errorf("day %d: %d ads were let go before they had aired %d times", n, d.early, m.wearsAfter)
				}
				if n >= 7 && (d.short > 0 || d.repeats > 0) {
					t.Errorf("day %d: the sets are short of %d clips and %d of %d ads aired twice in the evening, want neither", n, d.short, d.repeats, d.ads)
				}
			}
			for id, n := range m.downloads {
				if n > 1 {
					t.Errorf("%s was downloaded %d times", id, n)
				}
			}
			if gone < 50 {
				t.Errorf("%d ads made way in five weeks, want them to turn over", gone)
			}
			if settled := lately == 0; settled != tc.dry {
				t.Errorf("%d clips came or went in the last week; the sources ran dry: %v", lately, tc.dry)
			}
		})
	}
}
