package fillerroom

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
)

// newTurnover is a household whose ads wear out, with room for budget clips. Its two sets need about
// 165, and the automatic allowance is half as much again.
func newTurnover(t *testing.T, freshness pod.Freshness, budget int64, supply int) *month {
	t.Helper()
	if testing.Short() || raceEnabled {
		t.Skip("simulates weeks of a household")
	}
	t.Parallel()
	m := newMonth(t, budget*monthClipBytes, supply, [2]int{1980, 1989}, [2]int{1990, 1999}, [2]int{1990, 1999})
	m.wearsAfter = freshness.WearsAfter()
	return m
}

// turnoverDay runs a day and checks what holds on every one: the disk stays inside the allowance, and
// no ad goes before it is worn.
func (m *month) turnoverDay(n int) monthDay {
	m.t.Helper()
	d := m.day(m.t.Context())
	m.t.Logf("day %2d: %+v", n, d)
	if budget := m.budget / monthClipBytes; d.used > budget {
		m.t.Errorf("day %d: %d clips' worth of disk in use, over the allowance of %d", n, d.used, budget)
	}
	if d.early > 0 {
		m.t.Errorf("day %d: %d ads were let go before they were worn by %+v", n, d.early, m.wearsAfter)
	}
	return d
}

// Nobody's viewing is seen on channels Tunarr plays, so the ads there wear out by their weeks on a list
// (#5154). Each makes way after its four, on the list and then on the disk, and never while Tunarr has
// it. The sets stay full throughout.
func TestAdsOnTunarrListsMakeWayAfterTheirWeeks(t *testing.T) {
	const days = 63
	m := newTurnover(t, pod.FreshnessNormal, 250, 600)
	m.playThroughTunarr()
	gone, first := 0, 0
	for n := 1; n <= days; n++ {
		d := m.turnoverDay(n)
		if gone += d.gone; first == 0 && gone > 0 {
			first = n
		}
		if n >= 7 && d.short > 0 {
			t.Errorf("day %d: the sets are short of %d clips, want them full", n, d.short)
		}
		if n >= 7 && len(m.onLists(t.Context())) < 6 {
			t.Errorf("day %d: Tunarr has %d clips on its lists, want a break's worth for each channel", n, len(m.onLists(t.Context())))
		}
	}
	// A list also changes whenever the library does, so most ads are on one for a few days at a time.
	worn, onAir := 0, m.onAir(t.Context())
	for hash, long := range m.listed {
		clip, err := m.st.GetClip(t.Context(), hash)
		if err != nil {
			t.Fatal(err)
		}
		if pod.LineOf(clip.Role) == pod.LineBookends {
			continue // an ident never wears out
		}
		if long > m.wearsAfter.Listed+24*time.Hour {
			t.Errorf("%s was on a list for %v, want it off within a day of %v", hash, long, m.wearsAfter.Listed)
		}
		if _, on := onAir[hash]; on && long > m.wearsAfter.Listed {
			worn++
		}
	}
	t.Logf("%d ads were on a list; %d were let go, the first on day %d, and %d are worn", len(m.listed), gone, first, worn)
	if gone < 8 || worn > 0 {
		t.Errorf("%d ads made way in nine weeks and %d that are worn have not, want at least 8 and none", gone, worn)
	}
}

// Five weeks of ads that wear out (#5154): fresh ones take their place for as long as the sources have
// any, the sets stay full all the while, and an ad that has gone is never fetched again. Once the
// sources run dry the ads that are left stay.
func TestAdsThatHaveAiredEnoughMakeWayForFreshOnes(t *testing.T) {
	const days = 35
	for _, tc := range []struct {
		name      string
		freshness pod.Freshness
		// supply is the items each of the three sources lists.
		supply int
		// limit is the catalog limit, which the household has downloaded more than by the end.
		limit int
		// dry is whether the sources run out before the end.
		dry bool
	}{
		{name: "the sources have more", freshness: pod.FreshnessNormal, supply: 600, limit: 260},
		{name: "the sources run dry", freshness: pod.FreshnessFast, supply: 200, dry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTurnover(t, tc.freshness, 250, tc.supply)
			m.catalogLimit = tc.limit
			if !tc.dry {
				m.rest = 7 * 24 * time.Hour // rested ads there are, and none returns while there are new ones
			}
			gone, lately := 0, 0
			for n := 1; n <= days; n++ {
				d := m.turnoverDay(n)
				gone += d.gone
				if n > days-7 {
					lately += d.got + d.gone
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
			if gone < 50 || len(m.downloads) <= tc.limit {
				t.Errorf("%d ads made way and %d were downloaded in five weeks, want them to turn over past the limit of %d", gone, len(m.downloads), tc.limit)
			}
			if settled := lately == 0; settled != tc.dry {
				t.Errorf("%d clips came or went in the last week; the sources ran dry: %v", lately, tc.dry)
			}
		})
	}
}

// The sources run dry, and then the ads that have been gone long enough come back (#5154), so the
// commercials go on changing. Each comes back rested and airs its full number of times once more. The
// rest is ten days here, for six months. Items nobody has seen are listed until the sources are dry, and
// no ad returns while a set could have one of those.
func TestRestedAdsReturnOnceTheSourcesRunDry(t *testing.T) {
	const days = 56
	m := newTurnover(t, pod.FreshnessFast, 250, 200)
	m.rest = 10 * 24 * time.Hour
	lately, total := 0, 0
	for n := 1; n <= days; n++ {
		before := len(m.returned)
		seen := m.unseen()
		d := m.turnoverDay(n)
		total += d.gone
		if n >= 7 && (d.short > 0 || d.repeats > 0) {
			t.Errorf("day %d: the sets are short of %d clips and %d of %d ads aired twice in the evening, want neither", n, d.short, d.repeats, d.ads)
		}
		if back := len(m.returned) - before; back > 0 && seen > 20 {
			t.Errorf("day %d: %d ads returned with %d listed that no set had yet", n, back, seen)
		}
		if n > days-14 {
			lately += d.gone
		}
	}
	twice := 0
	for _, times := range m.downloads {
		if times > 2 {
			twice++
		}
	}
	t.Logf("%d ads were let go, %d of them in the last two weeks; %d came back, %d of them more than once", total, lately, len(m.returned), twice)
	if len(m.returned) < 50 || lately < 20 {
		t.Errorf("%d ads returned and %d made way in the last two weeks, want the commercials to go on changing", len(m.returned), lately)
	}
}

// unseen is how many ads of the channels' decades the sources list that were never downloaded.
func (m *month) unseen() int {
	n := 0
	for id, item := range m.items {
		if m.downloads[id] == 0 && item.role == clips.Commercial && item.era >= 1980 && item.era <= 1999 {
			n++
		}
	}
	return n
}

// The sources list ads with no year, and all but the first few hundred turn out to be of a decade no
// channel airs, so they replace nothing. Each holds off the next for a week. Without that the sources
// would be downloaded whole, a full batch at every check, for as long as an ad is worn.
func TestAdsOfTheWrongDecadeAreNotFetchedWithoutEnd(t *testing.T) {
	const days, supply = 28, 1000
	m := newTurnover(t, pod.FreshnessNormal, 1200, supply)
	for i := range 3 {
		for n := range supply {
			item := m.items[fmt.Sprintf("reel-%d-item-%04d", i+1, n)]
			item.Title = strings.TrimSuffix(item.Title, fmt.Sprintf(" (%d)", item.era))
			if n >= 220 { // enough before these to fill the sets, which are never held off
				item.era = 1970
			}
		}
	}
	lately := 0
	for n := 1; n <= days; n++ {
		d := m.day(t.Context())
		t.Logf("day %2d: %+v", n, d)
		if n > days-14 {
			lately += d.got
		}
		if n >= 7 && d.short > 0 {
			t.Errorf("day %d: the sets are short of %d clips, want the worn ads to stay", n, d.short)
		}
	}
	// The two sets hold about 165, so no more than that many are worn. Without the wait it is some 900.
	if lately == 0 || lately > 2*165 {
		t.Errorf("%d ads were downloaded in the last two weeks, want some, and at most one a week for each worn ad", lately)
	}
}

// The sources come to list nothing but copies of ads the library holds. Each is on air for a while before
// it is found to be one and merged away, and lets no worn ad go meanwhile. Each holds off the next.
func TestCopiesReplaceNoWornAds(t *testing.T) {
	const days, supply = 28, 1000
	m := newTurnover(t, pod.FreshnessNormal, 1200, supply)
	for i := range 3 {
		for n := 220; n < supply; n++ { // enough before these to fill the sets
			m.items[fmt.Sprintf("reel-%d-item-%04d", i+1, n)].copied = true
		}
	}
	lately, had := 0, 0
	for n := 1; n <= days; n++ {
		d := m.turnoverDay(n)
		if n >= 7 && d.short > 0 {
			t.Errorf("day %d: the sets are short of %d clips, want the worn ads to stay", n, d.short)
		}
		if n > days-14 {
			lately += d.got
		}
		if n == days-7 {
			had = len(m.onAir(t.Context()))
		}
	}
	if has := len(m.onAir(t.Context())); has < had {
		t.Errorf("%d ads are left of %d a week before, and copies were all that came", has, had)
	}
	if m.copies == 0 || lately > 2*165 {
		t.Errorf("%d copies were merged and %d ads downloaded in the last two weeks, want some, and at most one a week for each worn ad", m.copies, lately)
	}
}

// With nothing to replace them no worn ad goes, even while a channel takes in another decade for two
// days, so that it needs half as many ads of its own.
func TestWornAdsStayWhenNothingIsFetched(t *testing.T) {
	m := newTurnover(t, pod.FreshnessFast, 400, 300)
	for n := 1; n <= 24; n++ {
		m.fetchingOff = n > 8
		switch n {
		case 14:
			m.setChannel(0, [2]int{1980, 1999})
		case 16:
			m.setChannel(0, [2]int{1980, 1989})
		}
		d := m.turnoverDay(n)
		// A day for the last downloads to be prepared and take their places.
		if n > 9 && d.gone > 0 {
			t.Errorf("day %d: %d ads were let go with nothing to replace them", n, d.gone)
		}
		if n == 24 && d.due == 0 {
			t.Error("no ad has worn out, so the test proves nothing")
		}
	}
}

// On a disk too small for the sets every ad counts toward one, worn or not, and there is no room for
// a replacement beside it. So the ads stay, and the sets hold what there is room for.
func TestWornAdsStayWhereTheDiskIsTooSmallForTheSets(t *testing.T) {
	m := newTurnover(t, pod.FreshnessFast, 120, 300)
	for n := 1; n <= 28; n++ {
		d := m.turnoverDay(n)
		if n >= 8 && d.short > 55 {
			t.Errorf("day %d: the sets are short of %d clips, want at most the 55 there is no room for", n, d.short)
		}
		if n > 21 && d.got+d.gone > 0 {
			t.Errorf("day %d: %d clips downloaded and %d let go, want the library settled", n, d.got, d.gone)
		}
	}
}
