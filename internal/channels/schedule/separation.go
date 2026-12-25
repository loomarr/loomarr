package schedule

import "github.com/loomarr/loomarr/internal/library/provision"

// This file holds the separation-aware slot placement (programming-design §3, §5):
// the syndication "deck deal", the block/gap constraint engine, and the cycle-seam
// wrap check. All placement is seeded-deterministic.

// syndicationDeck deals the eligible programs like a shuffled deck (§5): each
// program airs once per deck before any repeat, then the deck reshuffles under
// `seed XOR deckIndex` so successive decks differ yet each is reproducible. This
// makes episodeNoRepeat nearly free (the deck IS a no-repeat structure) and gives
// the authentic weekday-rerun texture.
//
// Within a deck the order is separation-repaired (blockMax / seriesMinGap) so a
// single deck doesn't stack a series back-to-back-to-back. We emit ONE deck here —
// Tunarr loops the resulting cycle, and successive loops are effectively
// deck-then-deck; the seam heal covers the deck→deck boundary.
func syndicationDeck(programs []Slot, rp ResolvedPolicy, seed int64) []Slot {
	deck := seededShuffle(programs, seed)
	return separationRepair(deck, rp)
}

// separationRepair reorders a program sequence to satisfy the block/gap
// constraints across the CYCLE (§3, §8 "greedy with backtracking"). It never drops
// a slot; when a genuinely-unsatisfiable pool can't be arranged (too small ∩ too
// constrained — a §7 relaxation-ladder case), it returns the greedy least-bad order.
//
// It is GREEDY-ORDERED BACKTRACKING: at each position it tries candidates in the
// most-constrained-first / anti-clustering order (placement.first) so the FIRST path is
// usually the answer, but it BACKTRACKS when a placement dead-ends — a plain
// single-pass greedy strands a series' last copy with no gap-satisfying slot left
// (the defect the oracle-gated property test caught: blockMax>2 ∧ SeriesMinGap>0).
// The search is cycle-aware: it prunes on interior violations as it builds AND
// validates the last→first seam on completion, so a valid result needs no separate
// healSeam. Bounded by backtrackBudget so a pathological pool can't blow up — on
// exhaustion it falls back to the greedy order (the ladder handles the shortfall).
func separationRepair(programs []Slot, rp ResolvedPolicy) []Slot {
	n := len(programs)
	if n <= 1 {
		return programs
	}
	// No texture constraints (both relaxed to 0, e.g. single-series) → nothing to
	// repair; keep the deck order.
	if rp.Sep.BlockMax <= 0 && rp.Sep.SeriesMinGap <= 0 {
		return programs
	}

	// A pool the rules provably cannot satisfy skips the search: it would spend its whole budget
	// (backtrackBudget steps, each an O(n) candidate scan) only to land on the greedy order below.
	if !separationUnsatisfiable(programs, rp) {
		if solved, ok := searchArrange(programs, rp); ok {
			return solved
		}
	}
	// Unsatisfiable within the budget → greedy least-bad (ladder records the miss).
	return greedyArrange(programs, rp)
}

// separationUnsatisfiable reports whether NO ordering of programs can satisfy rp, by counting. It
// is a sufficient test for impossibility, never a necessary one: false means "unknown", and the
// search decides.
//
// Why it exists. backtrackArrange proves a pool unsolvable only by exhausting backtrackBudget, so
// each such deal cost 50,000 placement attempts. A 4-series syndication channel under a 2h
// seriesMinGap is such a pool (a series needs ~5 other episodes between its airings, and three
// other series cannot supply them without repeating themselves), and the ladder deals it once per
// pass: 603 deals, 30M attempts, ~4.5s, every one ending in the greedy order this returns to.
// Skipping the search when it cannot succeed returns the same arrangement, because the search's
// only other outcome on such a pool is its failure.
//
// The two conditions are necessary for any linear order, and the search accepts only linear
// orders whose every programme fits where it is placed (placement.fits):
//   - seriesMinGap g: the k airings of a series leave k-1 gaps, each of at least g of runtime
//     and made only of OTHER series' programmes, and the gaps do not overlap. So (k-1)*g can
//     not exceed the runtime of the other series.
//   - blockMax b: the k airings sit in runs of at most b, and runs are split by programmes of
//     other series, so k <= b*(others+1).
func separationUnsatisfiable(programs []Slot, rp ResolvedPolicy) bool {
	type tally struct {
		count   int64
		runtime int64
	}
	byKey := map[provision.Key]*tally{}
	var total int64
	for _, s := range programs {
		t := byKey[seriesKeyOf(s)]
		if t == nil {
			t = &tally{}
			byKey[seriesKeyOf(s)] = t
		}
		t.count++
		t.runtime += s.DurationMs
		total += s.DurationMs
	}
	gap := rp.Sep.SeriesMinGap.Milliseconds()
	block := int64(rp.Sep.BlockMax)
	for _, t := range byKey {
		if gap > 0 && (t.count-1)*gap > total-t.runtime {
			return true
		}
		if block > 0 && t.count > block*(int64(len(programs))-t.count+1) {
			return true
		}
	}
	return false
}

// searchArrange is the search separationRepair runs; always backtrackArrange in production. It is
// a variable so a test can observe whether the search ran at all.
var searchArrange = backtrackArrange

// backtrackBudget bounds the number of placement attempts so a pathological pool
// can't make the search exponential. Envelope-scale cycles (tens of slots) resolve
// in far fewer; beyond the budget we fall back to greedy + let the ladder relax.
const backtrackBudget = 50_000

// backtrackArrange searches for a full cyclic arrangement with zero interior/seam
// separation violations, trying candidates in greedy-heuristic order at each step.
// Returns (arrangement, true) on success, (nil, false) if the budget is exhausted
// or no valid arrangement exists.
func backtrackArrange(programs []Slot, rp ResolvedPolicy) ([]Slot, bool) {
	p := newPlacement(programs, rp)
	budget := backtrackBudget
	if rp.searchBudget > 0 {
		budget = min(budget, rp.searchBudget)
	}

	var rec func() bool
	// try airs programme i next and arranges the rest after it, or takes it back off.
	try := func(i int) bool {
		budget--
		p.place(i)
		if rec() {
			return true
		}
		p.unplace()
		return false
	}
	rec = func() bool {
		if p.total == 0 {
			return p.loops()
		}
		if budget <= 0 {
			return false // out of budget — abandon (caller falls back to greedy)
		}
		c := p.first(true)
		for fits := c.tier < misfit; fits; c, fits = p.after(c) {
			if budget <= 0 {
				return false
			}
			if try(c.programme) {
				return true
			}
		}
		// ⚠ A programme that breaks a rule here still costs an attempt. That is what makes a hard
		// pool run out of budget and fall back to greedyArrange promptly: without it GET /v1/guide
		// takes ~4.3s in place of ~250ms, with every order unchanged on the pools the search solves.
		budget -= min(budget, p.misfits())
		return false
	}
	if rec() {
		return p.slots(), true
	}
	return nil, false
}

// greedyArrange is the single-pass most-constrained-first placement used as the
// fallback when backtracking can't satisfy the pool (a genuine ladder case). It
// never drops a slot — the least-bad candidate is placed when none fully fits.
func greedyArrange(programs []Slot, rp ResolvedPolicy) []Slot {
	p := newPlacement(programs, rp)
	for p.total > 0 {
		p.place(p.first(false).programme)
	}
	return p.slots()
}

// healSeam fixes the cycle-seam (§3): because Tunarr loops the list, the last
// slot is adjacent to the first, so the seam must honor blockMax/seriesMinGap too.
// If the seam violates (same series wraps around), rotate the sequence to a start
// point that breaks the run — a bounded, order-preserving fix. If no rotation heals
// it (a single-series channel, or a pool that can't avoid it), the sequence is left
// as-is (the relaxation ladder handles a genuinely unsatisfiable window).
func healSeam(programs []Slot, rp ResolvedPolicy) []Slot {
	n := len(programs)
	if n <= 1 || !seamViolates(programs, rp) {
		return programs
	}
	// Try each rotation; take the first that makes the seam clean while keeping the
	// interior order. Deterministic (smallest rotation offset wins).
	for off := 1; off < n; off++ {
		rot := rotate(programs, off)
		if !seamViolates(rot, rp) {
			return rot
		}
	}
	return programs // unhealable within the pool → leave it (ladder's problem)
}

// seamViolates reports whether the last→first wrap breaks separation (§3): the same
// series straddling the seam beyond blockMax, or within seriesMinGap.
func seamViolates(programs []Slot, rp ResolvedPolicy) bool {
	n := len(programs)
	if n <= 1 {
		return false
	}
	firstKey := seriesKeyOf(programs[0])

	// blockMax across the seam: trailing run at the end + leading run at the start,
	// if they're the same series, must not exceed blockMax.
	if rp.Sep.BlockMax > 0 {
		tail := 0
		for i := n - 1; i >= 0 && seriesKeyOf(programs[i]) == firstKey; i-- {
			tail++
		}
		lead := 0
		for i := 0; i < n && seriesKeyOf(programs[i]) == firstKey; i++ {
			lead++
		}
		// tail includes slots that are the same series as the FIRST; if the last slot
		// isn't the first's series, tail is 0 and there's no seam block.
		if seriesKeyOf(programs[n-1]) == firstKey && tail+lead > rp.Sep.BlockMax {
			return true
		}
	}

	// seriesMinGap across the seam: runtime from the last occurrence of firstKey at
	// the tail, wrapping to programs[0], must meet the gap. Simplest sufficient
	// check: if the last slot is the same series as the first, the gap is 0 → violate.
	if rp.Sep.SeriesMinGap > 0 && seriesKeyOf(programs[n-1]) == firstKey {
		return true
	}
	return false
}

// rotate returns programs rotated left by off (order-preserving on the cycle).
func rotate(programs []Slot, off int) []Slot {
	n := len(programs)
	out := make([]Slot, 0, n)
	out = append(out, programs[off:]...)
	out = append(out, programs[:off]...)
	return out
}

// --- wrap-aware separation validation (used by the property test, §10) ----------

// Violation is one separation breach found by checkWrapSeparation.
type Violation struct {
	Kind  string        // "block" | "gap" | "episode_repeat"
	Key   provision.Key // the series/title involved
	Index int           // slot index where the breach begins
}

// checkWrapSeparation validates a placed program sequence against the resolved
// separation rules ACROSS THE CYCLE SEAM (§3): it treats the sequence as a loop
// (index n-1 adjacent to 0) and reports every blockMax / seriesMinGap breach. The
// property test asserts this returns empty for a well-placed cycle. It only checks
// the texture rules (block/gap); the no-repeat window is a deck property tested
// separately.
func checkWrapSeparation(programs []Slot, rp ResolvedPolicy) []Violation {
	n := len(programs)
	if n <= 1 {
		return nil
	}
	var v []Violation

	// blockMax: scan consecutive runs on the wrapped sequence (2n walk covers the seam).
	if rp.Sep.BlockMax > 0 {
		run := 1
		for i := 1; i < 2*n; i++ {
			cur := seriesKeyOf(programs[i%n])
			prev := seriesKeyOf(programs[(i-1)%n])
			if cur == prev {
				run++
				if run > rp.Sep.BlockMax {
					v = append(v, Violation{Kind: "block", Key: cur, Index: i % n})
				}
			} else {
				run = 1
			}
			if i >= n && run == 1 {
				break // wrapped past the seam and the run reset → done
			}
		}
	}

	// seriesMinGap: for each slot, walk backward on the cycle accumulating runtime
	// until the same series recurs; a gap under the minimum is a violation.
	if rp.Sep.SeriesMinGap > 0 {
		gapMs := rp.Sep.SeriesMinGap.Milliseconds()
		for i := 0; i < n; i++ {
			key := seriesKeyOf(programs[i])
			var accMs int64
			for step := 1; step < n; step++ {
				j := ((i-step)%n + n) % n
				if seriesKeyOf(programs[j]) == key {
					if accMs < gapMs {
						v = append(v, Violation{Kind: "gap", Key: key, Index: i})
					}
					break
				}
				accMs += programs[j].DurationMs
			}
		}
	}
	return v
}

// deckCovers reports whether a single deck plays every distinct program exactly
// once before any repeat — the syndication-deck invariant (§5). Used by tests.
func deckCovers(programs []Slot) bool {
	seen := map[string]int{}
	for _, s := range programs {
		seen[deckID(s)]++
	}
	for _, c := range seen {
		if c != 1 {
			return false
		}
	}
	return true
}

// deckID identifies a program within a deck: its library item (an episode is its
// own item; a movie its item). Falls back to the Key for a program without an item.
func deckID(s Slot) string {
	if s.LibraryItemID != "" {
		return s.LibraryItemID
	}
	return string(s.Key)
}
