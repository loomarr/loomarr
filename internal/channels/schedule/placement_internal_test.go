package schedule

import (
	"math/rand"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/library/provision"
)

// The order a channel plays in is contract (pickorder_golden_test.go), and so is where the search
// gives up, because that decides which pools air the greedy order. The arranger keeps running
// totals; these rules are the same ones written out the long way, from the slots alone. Both must
// arrange every pool alike, at every budget.

// specFits is the separation rules read off the placed slots: walk back over the run, then over
// the runtime since the series was last on.
func specFits(out []Slot, next Slot, rp ResolvedPolicy) bool {
	key := seriesKeyOf(next)
	run := 0
	for i := len(out) - 1; i >= 0 && seriesKeyOf(out[i]) == key; i-- {
		run++
	}
	if rp.Sep.BlockMax > 0 && run >= rp.Sep.BlockMax {
		return false
	}
	var since int64
	for i := len(out) - 1; i >= 0 && rp.Sep.SeriesMinGap > 0; i-- {
		if seriesKeyOf(out[i]) == key {
			return since >= rp.Sep.SeriesMinGap.Milliseconds()
		}
		since += out[i].DurationMs
	}
	return true
}

// specOrder ranks every programme still to place, those that do not fit included: change series,
// then carry on, then break a rule; most left first; then the incoming order.
func specOrder(out, programs []Slot, used []bool, rp ResolvedPolicy, crowding bool) []int {
	left, total := map[provision.Key]int{}, 0
	for i, s := range programs {
		if !used[i] {
			left[seriesKeyOf(s)]++
			total++
		}
	}
	var prev provision.Key
	if len(out) > 0 {
		prev = seriesKeyOf(out[len(out)-1])
	}
	rank := func(i int) int {
		key := seriesKeyOf(programs[i])
		mustRun := crowding && rp.Sep.BlockMax > 0 && left[key] >= rp.Sep.BlockMax*(total-left[key])
		switch {
		case !specFits(out, programs[i], rp):
			return 2
		case key != prev || mustRun:
			return 0
		default:
			return 1
		}
	}
	var order []int
	for i := range programs {
		if !used[i] {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool {
		if ra, rb := rank(order[a]), rank(order[b]); ra != rb {
			return ra < rb
		}
		return left[seriesKeyOf(programs[order[a]])] > left[seriesKeyOf(programs[order[b]])]
	})
	return order
}

// specSearch is backtrackArrange over specOrder. Every candidate costs an attempt, fitting or not.
func specSearch(programs []Slot, rp ResolvedPolicy) ([]Slot, bool) {
	budget := backtrackBudget
	if rp.searchBudget > 0 {
		budget = min(budget, rp.searchBudget)
	}
	used := make([]bool, len(programs))
	var out []Slot
	var rec func() bool
	rec = func() bool {
		if len(out) == len(programs) {
			return len(checkWrapSeparation(out, rp)) == 0
		}
		for _, i := range specOrder(out, programs, used, rp, true) {
			if budget <= 0 {
				return false
			}
			budget--
			if !specFits(out, programs[i], rp) {
				continue
			}
			used[i], out = true, append(out, programs[i])
			if rec() {
				return true
			}
			used[i], out = false, out[:len(out)-1]
		}
		return false
	}
	if rec() {
		return out, true
	}
	return nil, false
}

func specGreedy(programs []Slot, rp ResolvedPolicy) []Slot {
	used := make([]bool, len(programs))
	var out []Slot
	for range programs {
		i := specOrder(out, programs, used, rp, false)[0]
		used[i], out = true, append(out, programs[i])
	}
	return out
}

func TestPlacementArrangesExactlyAsTheRulesWrittenOut(t *testing.T) {
	skipSerialUnderRace(t)
	rng := rand.New(rand.NewSource(4428))
	var solved, exhausted, backtracked int
	for trial := range 6000 {
		n, shows := 2+rng.Intn(24), 1+rng.Intn(6)
		pool := make([]Slot, n)
		for i := range pool {
			key := provision.Key("series:tvdb:" + string(rune('a'+rng.Intn(shows))))
			if rng.Intn(40) == 0 {
				key = "" // a slot with no key ranks as carrying on when nothing has aired yet
			}
			pool[i] = Slot{
				Kind: SlotProgram, Key: key, LibraryItemID: string(rune('A' + i)),
				DurationMs: int64(rng.Intn(60)) * 60_000, // zero runtimes included
			}
		}
		rp := sepPolicy(rng.Intn(5), time.Duration(rng.Intn(7))*20*time.Minute)
		rp.searchBudget = 1 + rng.Intn(400)

		want, wantOK := specSearch(pool, rp)
		got, ok := backtrackArrange(pool, rp)
		if ok != wantOK || !slices.Equal(got, want) {
			t.Fatalf("trial %d: search under %+v, budget %d\n got  %s %v\n want %s %v",
				trial, rp.Sep, rp.searchBudget, signature(got), ok, signature(want), wantOK)
		}
		greedy, wantGreedy := greedyArrange(pool, rp), specGreedy(pool, rp)
		if !slices.Equal(greedy, wantGreedy) {
			t.Fatalf("trial %d: greedy under %+v\n got  %s\n want %s", trial, rp.Sep, signature(greedy), signature(wantGreedy))
		}
		switch {
		case !ok:
			exhausted++
		case !slices.Equal(got, greedy):
			backtracked++
		default:
			solved++
		}
	}
	// A generator that only made easy pools, or only impossible ones, would prove little.
	t.Logf("solved at once %d, solved another way %d, given up %d", solved, backtracked, exhausted)
	if solved < 300 || backtracked < 100 || exhausted < 300 {
		t.Fatalf("the pools do not cover the search: solved at once %d, solved another way %d, given up %d", solved, backtracked, exhausted)
	}
}
