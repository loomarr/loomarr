package schedule

import (
	"context"
	"maps"
	"time"

	"github.com/loomarr/loomarr/internal/library/provision"
)

// ComputeDesiredAt turns an approved lineup + current availability into a
// DesiredLineup under a strategy, a pending policy and the channel's
// ChannelPolicy (§9; programming-design §3–§7). It is PURE: same inputs
// (including the channel's shuffle seed, policy and clock) always yield the same
// slots, so the reconcile engine's output is reproducible and tests need no mock
// Tunarr. `now` drives seasonality (§6); a zero `now` disables it (seasonal mode
// treated as off).
//
// Ordering:
//   - Sequential: entries stay in approved order.
//   - Shuffle: entries are permuted by a seed derived from the channel (§9/§10
//     determinism) — the same channel reshuffles identically every reconcile,
//     so a live channel's guide is stable, not re-randomized on every sweep.
//   - TimeSlot: block assignment is applied by the caller's block plan; here we
//     keep approved order and let the reconcile layer map onto Tunarr time
//     slots. (v1: treated as Sequential for slot derivation; block math is
//     applied at push time.)
//
// Availability mapping (per entry):
//   - available            → SlotProgram (LibraryItemID set)
//   - not available, PodFill → SlotFiller (pod-fill placeholder; §10 fills it)
//   - not available, ComingSoon → SlotPending (explicit gap)
//
// Pipeline: filter entries (scope + audience §4, never-relaxed) → seasonal bench
// (§6) → resolve each entry to slot(s) → policy-aware slotting (ordering §5 +
// separation-with-wrap §3) → relaxation ladder on shortfall (§7) → interleave
// breaks (§10, unchanged). The channel's Strategy supplies the ordering when the
// policy omits it (a policy-less channel keeps its existing behavior).
func ComputeDesiredAt(ch Channel, entries []LineupEntry, avail Availability, pending PendingPolicy, policy ChannelPolicy, now time.Time) DesiredLineup {
	return computeDesiredAt(context.Background(), ch, entries, avail, pending, policy, now)
}

// ComputeDesiredAtCtx is ComputeDesiredAt that gives up when ctx is done, returning ctx's error
// and no lineup. The cost of a cycle is in dealing decks and simulating the season, which are
// loops of their own: they stop at the next deal or window, not at the end of the computation, so a
// request that has timed out stops spending CPU. What was dealt before the stop stays memoised, so
// a retry resumes rather than starts over.
func ComputeDesiredAtCtx(ctx context.Context, ch Channel, entries []LineupEntry, avail Availability, pending PendingPolicy, policy ChannelPolicy, now time.Time) (desired DesiredLineup, err error) {
	if err := ctx.Err(); err != nil {
		return DesiredLineup{}, err
	}
	defer func() {
		if r := recover(); r != nil {
			c, ok := r.(computeCancelled)
			if !ok {
				panic(r)
			}
			desired, err = DesiredLineup{}, c.err
		}
	}()
	return computeDesiredAt(ctx, ch, entries, avail, pending, policy, now), nil
}

// computeCancelled is the panic value that unwinds a cancelled computation to ComputeDesiredAtCtx.
// The loops that poll ctx sit many frames below it and return no error, so threading one through
// each would change every signature between; unwinding is confined to this package, as
// encoding/json does, and nothing it passes through holds state that a panic would leave half
// written (the memos store a deck only once it is complete, and release their locks by defer).
type computeCancelled struct{ err error }

func computeDesiredAt(ctx context.Context, ch Channel, entries []LineupEntry, avail Availability, pending PendingPolicy, policy ChannelPolicy, now time.Time) DesiredLineup {
	// Curation rules (§6.5): pick the active rule for this wall-clock, if any. Its WHAT
	// narrows the pool and its HOW/Window override ordering + the horizon. No matching
	// rule ⇒ the channel's base whole-policy behavior (rule == zero value).
	rule, _ := pickRule(policy.Rules, now, ch.calendar())

	rp := policy.Resolved(ch.Strategy, singleSeriesEntries(entries))
	rp = applyRuleHow(rp, rule.How) // overlay the active rule's ordering/separation
	// Recency (§3.1): observed state, not policy — it rides the channel because that is what
	// the caller already has, and it reaches placement through the resolved policy because
	// that is what placement receives. Empty ⇒ ordering is unchanged from pre-§3.1.
	rp.LastAired = ch.LastAired
	rp.Calendar = ch.calendar()
	window := resolveWindow(rule.Window, policy.Window, ch.DefaultWindow)
	seed := channelSeed(ch)
	// The window being arranged is the one `now` falls in, unless the caller names it: while the
	// programme that crossed a boundary is still airing (#1675 carry-over), reconcile keeps
	// arranging the window that programme belongs to.
	arranged := now
	if !ch.WindowOpened.IsZero() {
		arranged = ch.WindowOpened
	}
	windowIdx := windowIndex(arranged, window, ch.WindowZone)
	// A movie typically emits hard-filter + availability + placement. Use that exact common
	// shape as the initial capacity; series can grow it, but ordinary channels avoid repeatedly
	// reallocating the bounded trace on the guide's hot path.
	trace := newScheduleTrace(rp.Ordering, seed, window.Milliseconds(), windowIdx, len(entries)*3)

	// Hard filters first (§4 audience fail-closed + scope) — the never-relaxed gate.
	// The rule's WHAT can only NARROW this set (applied next), never widen it. This
	// channel-eligible set (post-audience/scope, PRE-rule-narrowing) is what "the
	// library can supply for this channel" means for drift detection (§6.5): a program
	// rotated out by a rule or the window is still eligible; only a library loss makes a
	// key drop out of it.
	channelEligible, report := filterEntriesWithTrace(entries, rp, trace)

	// Rule WHAT: intersect the channel scope with the active rule's scope (§6.5). This
	// is what makes "weekend = only TNG" or "mornings = kids genre" work — it can only
	// subtract from the already-audience-safe channel-eligible set.
	eligible := applyRuleScopeWithTrace(channelEligible, rule.What, trace)
	// Seasonal bench/boost (§6): out-of-window seasonal items are benched (removed);
	// in-window ones are marked for a scheduling boost. A zero clock ⇒ no-op.
	season := activeSeason(eligible, rp, now, ch.calendar(), avail)
	eligible, seasonalReport := applySeasonalWithTrace(eligible, rp, now, ch.calendar(), season, trace)
	report.merge(seasonalReport)

	// Franchise grouping (§5): tag movie entries sharing a TMDB collection so a franchise
	// (Raiders → Temple of Doom → Last Crusade) plays together, in release-year order, as an
	// atomic block — the movie analogue of the multi-part episode floor. Assigned on the
	// entries here (they carry CollectionID + Year); resolveEntry copies the tags onto each
	// movie slot, and the same collapse/expand keeps the block whole under shuffle/window.
	franchiseGroups := assignFranchiseGroups(eligible)

	// Resolve each eligible entry to its program slot(s) — movie → one, series → one
	// per in-range episode (§9 expansion).
	slots := make([]Slot, 0, len(eligible))
	seasonalHolidays := exclusiveEpisodeHolidays(rp, season)
	// Auto mode features the holiday EPISODES of ordinary series (§6 "Holiday episodes"), so
	// resolution records which holidays each episode is about.
	var holidayMatches map[string][]string
	if rp.Seasonal.Mode == SeasonalAuto && !now.IsZero() {
		holidayMatches = map[string][]string{}
	}
	resolved := make(map[provision.Key][]Slot, len(eligible))
	for _, e := range eligible {
		got := resolveEntryWithTrace(e, avail, pending, franchiseGroups, rp, rule.What, seasonalHolidays, holidayMatches, &report, trace)
		resolved[e.Key] = got
		slots = append(slots, got...)
	}
	// What the rule or the seasonal bench rests for now is not unairable: it airs at its time.
	rested := make(map[provision.Key]bool, len(channelEligible))
	for _, e := range channelEligible {
		rested[e.Key] = true
	}
	for _, e := range eligible {
		delete(rested, e.Key)
	}
	unairable := unairableTitles(entries, channelEligible, rested, resolved, report, avail)

	// EligibleKeys: the distinct program keys the library can currently supply, captured
	// from the CHANNEL-eligible set (post-audience/scope, but PRE-rule-narrowing, PRE-
	// seasonal-bench, and PRE-window-truncation). The reconcile drift check compares against
	// THIS, so a key rotated out by the active rule, a seasonal bench, or the rolling window
	// reads as "rotated" (normal), not "vanished" (drift). We resolve `channelEligible`
	// directly rather than reusing the aired `slots` precisely because `slots` is already
	// post-rule/post-seasonal — reusing it would mis-flag a benched-but-in-library program
	// as drift. A pending/filler placeholder is not "supplied", so only program slots count.
	eligibleKeys := make(map[provision.Key]bool, len(channelEligible))
	for _, e := range channelEligible {
		// Franchise grouping is irrelevant to key eligibility (we only collect keys here), so
		// pass nil — grouping only shapes the aired ORDER, not which titles are supplied.
		//
		// ⚠ The audience gate still RUNS (rp), but records nothing (nil report): this pass
		// re-resolves the same entries, so a shared report would double-count every episode
		// drop. It must not be skipped either — a series whose every episode is over-ceiling
		// supplies nothing, and calling it eligible would read as drift the moment it stops
		// appearing in Slots.
		for _, s := range resolveEntry(e, avail, pending, nil, rp, nil) {
			if s.IsProgram() {
				eligibleKeys[s.Key] = true
			}
		}
	}

	// Rolling window (§6.5): resolve the horizon (rule > channel > global default). The
	// DECK ORDER is seed-stable per channel (no window index folded in) so a channel's
	// guide isn't re-randomized every window; ROTATION comes from advancing the window
	// SLICE OFFSET across the ordered deck (windowSliceDealt), which is what walks the
	// whole catalog over a full cycle instead of looping a fixed prefix.
	// Multi-part atomicity (§5): collapse each two-parter into one super-slot so ordering
	// can't split or reorder its parts and the window counts the group as one unit. Ordering
	// + truncation run on the collapsed deck; expandGroups restores the real parts (adjacent,
	// in PartIndex order) afterward.
	collapsed, expand := collapseGroups(slots)

	// A windowed shuffle or syndication deck is NOT put in recency order (#1694). The window slice
	// tiles the seeded deck, so consecutive windows air consecutive tiles. Sorting by recency first
	// moved the just-aired units to the tail, where some windows' slice offsets landed, and moved
	// every other unit off its tile, so a slice overran into the next window's tile and re-aired
	// films nobody watched (the history never records those); syndication shuffled the sorted
	// deck, so each new record dealt a different deck. Recency instead guards the slice: see
	// tradeRecent.
	//
	// A deck that fits one window has no tiles and nothing to guard: it airs every unit every window,
	// so recency could only choose the order, and oldest-aired-first IS yesterday's order, a replay
	// that survives every window once anyone watches (#1676). It is dealt afresh per window instead
	// (passes.go), and the history must not feed that deal: the window's order is fixed when it
	// opens and must not move as viewing is recorded (#1674). With no window or no history, ordering
	// is as before.
	history := rp.LastAired
	shuffled := rp.Ordering == OrderShuffle || rp.Ordering == OrderSyndication
	dealtAfresh := shuffled && len(history) > 0 && window > 0 && programRuntime(collapsed) > 0
	guardSlice := dealtAfresh && programRuntime(collapsed) > window.Milliseconds()
	if dealtAfresh {
		rp.LastAired = nil
	}

	// Policy-aware ordering + separation (§3/§5), then the relaxation ladder (§7)
	// records any windows it had to loosen to fill the cycle.
	//
	// The catalog is dealt afresh each time the window wraps it (#1676): a shuffled or
	// syndicated channel's next pass is a different permutation, not a replay of this one.
	// The ring is walked from the channel's DealOrigin, so a pass number is the channel's age in
	// passes rather than a count from 1970: that is what lets each pass be repaired against the
	// deck that really aired before it (passes.go).
	dealer := newDeckDealer(collapsed, rp, seed, window)
	dealer.ctx = ctx
	age := windowIdx - windowIndex(dealOriginOf(ch), window, ch.WindowZone)
	dealtTile, pass := windowSliceDealt(dealer, window, age)
	ordered := dealer.deck(pass)
	applied := dealer.applied(pass)

	// Breaks: the active rule may suppress them (a marathon runs uninterrupted, §6.5).
	brk := ch
	if rule.How.NoBreaks {
		brk.BreaksPerHour = 0
	}

	// Rolling window (§6.5): keep a ROTATING slice of ~window of runtime whose start
	// advances with the window index and WRAPS the catalog — window 0 airs the first
	// ~window, window 1 continues where it left off, and over a full cycle every program
	// airs (no starved tail). window <= 0 (WindowFull / unbounded) keeps the whole deck
	// (backward compat + the "full binge" sentinel). Runs on the collapsed deck, so a
	// super-slot (two-parter/franchise) is kept whole and never split by the window seam.
	// Holiday episodes (§6): in season, the window's tile leaves the holiday pool out and continues
	// the deck where the window before stopped; the pass then times each day's featured holiday
	// episodes into it. Runs on the collapsed deck so a two-part holiday story moves whole, and
	// never reorders the deck, so every other window's tile is untouched.
	ring := newDealtRing(dealer, window, windowIndex(dealOriginOf(ch), window, ch.WindowZone))
	holidays := newHolidayPlanner(ring, holidayFeature{seasonal: rp.Seasonal, matches: holidayMatches, expand: expand},
		window, ch.calendar(), breakFactor(brk))
	orderedAll := append([]Slot(nil), ordered...)
	// In season, and for the first windows after a season, the planner's simulation of the season
	// decides the tile against what actually aired (#1939); every other window airs its deal.
	tile := holidays.tile(windowIdx, dealtTile)
	if guardSlice {
		since := windowOpening(windowIdx-1, window, ch.WindowZone)
		aired := maps.Clone(history)
		// The window before aired its tile from its opening, watched or not, less what its own guard
		// traded out: the units on record as aired in the window before it. Stamping those too made
		// every unit look unrested, and the hold ran out of rested units and let one open the window
		// a day after it last did (#1939). A unit on record since `since` aired in the window before;
		// its record is exact.
		if age > 0 {
			prevDealt, _ := windowSliceDealt(dealer, window, age-1)
			at := since
			tradable := windowOpening(windowIdx-2, window, ch.WindowZone)
			for _, s := range holidays.tile(windowIdx-1, prevDealt) {
				if !s.IsProgram() {
					continue
				}
				if seen, ok := aired[s.LibraryItemID]; !ok || seen.Before(tradable) {
					aired[s.LibraryItemID] = at
				}
				at = at.Add(time.Duration(s.DurationMs) * time.Millisecond)
			}
		}
		tile = tradeRecent(ordered, tile, history, aired, since, windowOpening(windowIdx, window, ch.WindowZone), dealer.spacing, window)
	}
	ordered = holidays.arrange(tile, windowIdx)
	holidayEpisodes := holidays.summary(now)

	// Expand super-slots back into their real parts now that ordering + windowing are done.
	orderedAll = expandGroups(orderedAll, expand)
	ordered = expandGroups(ordered, expand)

	finalSlots := interleaveBreaks(brk, ordered)
	tracePlacement(trace, orderedAll, ordered, finalSlots, rp.Ordering)

	return DesiredLineup{
		ChannelID:       ch.ID,
		Slots:           finalSlots,
		Trace:           trace.finish(applied),
		Excluded:        report,
		Unairable:       unairable,
		Resting:         len(rested),
		Applied:         applied,
		EligibleKeys:    eligibleKeys,
		HolidayEpisodes: holidayEpisodes,
		// orderedAll was copied before the holiday planner arranged the tile, so a holiday
		// feature (an extra airing of a unit already in the deck) is never counted twice.
		Cycle: summarizeCycle(orderedAll),
	}
}
