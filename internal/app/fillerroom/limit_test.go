package fillerroom

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// catalogSize is how many clips count toward the catalog limit.
func (m *month) catalogSize() int {
	m.t.Helper()
	n, err := m.st.CountClips(m.t.Context(), clipstore.ClipFilter{IncludeHeld: true})
	if err != nil {
		m.t.Fatal(err)
	}
	return n
}

// stoppedBy is the limit the overview says has paused fetching.
func (m *month) stoppedBy() string {
	m.t.Helper()
	status, err := m.fetcher.Status(m.t.Context())
	if err != nil {
		m.t.Fatal(err)
	}
	return status.StoppedBy
}

// fillByHand has a person check the sources until the catalog holds this many clips.
func (m *month) fillByHand(clips int) {
	m.t.Helper()
	for i := 0; m.catalogSize() < clips; i++ {
		if i == 90 {
			m.t.Fatalf("setup: %d clips after 90 checks by hand, want %d", m.catalogSize(), clips)
		}
		if _, err := m.fetcher.RunSource(m.t.Context(), fmt.Sprintf("archive:reel-%d", i%3+1)); err != nil {
			m.t.Fatal(err)
		}
		if err := m.prepare(m.t.Context()); err != nil {
			m.t.Fatal(err)
		}
	}
}

// A household's own checks fill its catalog to the limit with ads of the decades it airs, more than its
// sets need. Then a channel turns to a decade the catalog has none of. The surplus makes way, only as
// much of it as the new ads take, and the set is filled (#5152, decision 13 of #3838). So it is when most
// of the new ads are refused: those leave the catalog as they came, and cost no clip its place.
func TestAFullCatalogMakesWayForWhatASetLacks(t *testing.T) {
	t.Run("some are refused", func(t *testing.T) { testAFullCatalogMakesWay(t, 0) })
	t.Run("most are refused", func(t *testing.T) { testAFullCatalogMakesWay(t, 3) })
}

// testAFullCatalogMakesWay has the pipeline refuse this many more of every five of the new ads.
func testAFullCatalogMakesWay(t *testing.T, refused int) {
	// The three sets, with the bumpers the channels can air, need about 290 once the third has moved.
	const limit, moves, days = 320, 8, 22
	m := newTurnover(t, pod.FreshnessNormal, 1200, 600)
	m.catalogLimit = limit
	for i := range 3 {
		for n := range 600 {
			item := m.items[fmt.Sprintf("reel-%d-item-%04d", i+1, n)]
			if n >= 150 {
				item.unusable = item.unusable || n%5 < refused
				continue
			}
			// What the sources list first is of the two decades aired at first.
			era := 1980 + item.era%20
			item.Title = strings.Replace(item.Title, fmt.Sprintf("(%d)", item.era), fmt.Sprintf("(%d)", era), 1)
			item.era = era
		}
	}
	gone := 0
	for n := 1; n <= days; n++ {
		if n == moves {
			m.fillByHand(limit)
			m.setChannel(2, [2]int{2000, 2009})
		}
		d := m.day(t.Context())
		size := m.catalogSize()
		t.Logf("day %2d: %+v, %d clips, stopped by %q", n, d, size, m.stoppedBy())
		// A pass that finds a place asks every source that is due for a batch of ten.
		if size >= limit+30 {
			t.Errorf("day %d: %d clips, want no more than a pass over the limit of %d", n, size, limit)
		}
		if n >= moves {
			gone += d.gone
		}
		if n >= moves+7 && d.short > 0 {
			t.Errorf("day %d: the sets are short of %d clips, want surplus to have made way for them", n, d.short)
		}
		if by := m.stoppedBy(); by != "" {
			t.Errorf("day %d: the overview says fetching is stopped by %q, want nothing while clips make way", n, by)
		}
	}
	if gone == 0 {
		t.Error("nothing was let go, so the test proves nothing")
	}
	for id, n := range m.downloads {
		if n > 1 {
			t.Errorf("%s was downloaded %d times", id, n)
		}
	}
}

// undatedAfter makes every ad of the sources one of the two decades aired at first. Each source lists this
// many with their year, for the catalog to fill with, and after them only ads that give none.
func (m *month) undatedAfter(dated int) {
	for id, item := range m.items {
		var n int
		if _, err := fmt.Sscanf(id[strings.LastIndex(id, "-")+1:], "%d", &n); err != nil {
			m.t.Fatal(err)
		}
		year := fmt.Sprintf(" (%d)", item.era)
		item.era = 1980 + item.era%20
		if n < dated {
			item.Title = strings.Replace(item.Title, year, fmt.Sprintf(" (%d)", item.era), 1)
		} else {
			item.Title = strings.TrimSuffix(item.Title, year)
		}
	}
}

// The same household with a full disk and no limit on clips. Making room for one download after another
// that fits no set would take the surplus as surely (#5172).
func TestAFullDiskKeepsItsClipsWhenNothingFitsTheSet(t *testing.T) {
	const budget, moves, days = 340, 6, 20
	m := newTurnover(t, pod.FreshnessNormal, budget, 600)
	m.undatedAfter(150)
	early, short := 0, 0
	for n := 1; n <= days; n++ {
		if n == moves {
			m.fillByHand(260)
			m.setChannel(2, [2]int{2000, 2009})
		}
		d := m.day(t.Context())
		t.Logf("day %2d: %+v, %d clips, waiting for %+v", n, d, m.catalogSize(), m.fetcher.WaitingForRoom())
		if n >= moves {
			early, short = early+d.early, d.short
		}
	}
	if batches := (days - moves) / 7; early > batches*40 {
		t.Errorf("%d clips were let go before they had worn, want at most a batch and an overshoot a week", early)
	}
	if early == 0 || short == 0 {
		t.Errorf("%d clips let go and the sets short of %d, so the test proves nothing", early, short)
	}
}

// A channel turns to a decade the sources have none of, and their undated ads all turn out to be of the
// decades the others air. What makes way for one check's worth is not followed by more while that
// check's ads are the week's, or the surplus would all go for ads no set takes.
func TestAFullCatalogKeepsItsClipsWhenNothingFitsTheSet(t *testing.T) {
	const limit, moves, days = 320, 6, 20
	m := newTurnover(t, pod.FreshnessNormal, 1200, 600)
	m.catalogLimit = limit
	m.undatedAfter(150)
	early, short := 0, 0
	for n := 1; n <= days; n++ {
		if n == moves {
			m.fillByHand(limit)
			m.setChannel(2, [2]int{2000, 2009})
		}
		d := m.day(t.Context())
		t.Logf("day %2d: %+v, %d clips, stopped by %q", n, d, m.catalogSize(), m.stoppedBy())
		if n >= moves {
			early, short = early+d.early, d.short
		}
	}
	// A batch is ten, and the limit was passed by at most a pass of three sources.
	if batches := (days - moves) / 7; early > batches*40 {
		t.Errorf("%d clips were let go before they had worn, want at most a batch and an overshoot a week", early)
	}
	if early == 0 || short == 0 {
		t.Errorf("%d clips let go and the sets short of %d, so the test proves nothing", early, short)
	}
}

// A limit lowered so far that all the surplus there is would not bring the catalog under it. Nothing
// would be fetched for what went, so nothing goes, and the overview names the limit.
func TestACatalogFarOverItsLimitKeepsItsSurplus(t *testing.T) {
	const moves, days = 6, 9
	m := newTurnover(t, pod.FreshnessNormal, 1200, 600)
	for n := 1; n <= days; n++ {
		if n == moves {
			m.fillByHand(420)
			m.catalogLimit = 100
			m.setChannel(2, [2]int{1950, 1959}) // no source has any
		}
		d := m.day(t.Context())
		t.Logf("day %2d: %+v, %d clips, stopped by %q", n, d, m.catalogSize(), m.stoppedBy())
		if n >= moves && (d.gone > 0 || d.got > 0 || d.short == 0 || m.stoppedBy() != "catalog") {
			t.Errorf("day %d: %d clips let go, %d fetched, %d short, stopped by %q; want none, none, some, and the catalog limit named",
				n, d.gone, d.got, d.short, m.stoppedBy())
		}
	}
}

// A limit below what the sets need. Every clip is needed, so none makes way and the overview says the
// limit is what stops fetching. With the limit raised the sets fill and it says so no longer.
func TestALimitTooSmallForTheSetsIsNamed(t *testing.T) {
	const small, raised, days = 100, 12, 20
	m := newTurnover(t, pod.FreshnessNormal, 1200, 300)
	m.catalogLimit = small
	for n := 1; n <= days; n++ {
		if n == raised {
			m.catalogLimit = 400
		}
		d := m.day(t.Context())
		t.Logf("day %2d: %+v, %d clips, stopped by %q", n, d, m.catalogSize(), m.stoppedBy())
		switch {
		case n >= 7 && n < raised:
			if d.gone > 0 || d.short == 0 || m.stoppedBy() != "catalog" {
				t.Errorf("day %d: %d clips let go, %d short, stopped by %q; want none, some, and the catalog limit named", n, d.gone, d.short, m.stoppedBy())
			}
		case n >= raised:
			if by := m.stoppedBy(); by != "" {
				t.Errorf("day %d: stopped by %q, want nothing with the limit raised", n, by)
			}
			if n >= raised+6 && d.short > 0 {
				t.Errorf("day %d: the sets are still short of %d clips", n, d.short)
			}
		}
	}
}
