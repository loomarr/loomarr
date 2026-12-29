package schedule

import (
	"fmt"
	"time"
)

// programRuntime is the summed runtime of the program slots, in milliseconds.
func programRuntime(slots []Slot) int64 {
	var total int64
	for _, s := range slots {
		if s.IsProgram() {
			total += s.DurationMs
		}
	}
	return total
}

// programsPerWindow counts how many programs from the deck head fit within one window's
// runtime budget — the per-window rotation stride (§6.5). Counts whole programs whose summed
// runtime first meets the budget (the same "first meets, then stop" rule windowSliceDealt fills
// with), so a window and its stride stay consistent. Non-program slots don't count.
func programsPerWindow(slots []Slot, budgetMs int64) int {
	var acc int64
	n := 0
	for _, s := range slots {
		if !s.IsProgram() {
			continue
		}
		n++
		acc += s.DurationMs
		if acc >= budgetMs {
			break
		}
	}
	return n
}

const defaultBreakDurationMs = 120_000 // 2m; mirrors filler.break_duration

// breakFactor is how much interleaveBreaks stretches programme runtime into airtime (one break
// per 60/BreaksPerHour minutes of programme), for placement that estimates wall-clock starts.
func breakFactor(ch Channel) float64 {
	if ch.BreaksPerHour <= 0 {
		return 1
	}
	breakMs := ch.BreakDurationMs
	if breakMs < defaultBreakDurationMs {
		breakMs = defaultBreakDurationMs
	}
	return 1 + float64(int64(ch.BreaksPerHour)*breakMs)/float64(time.Hour.Milliseconds())
}

// interleaveBreaks inserts SlotFiller break gaps between program slots at the
// channel's BreaksPerHour density (§10). Runtime-aware and snapped to program
// boundaries (Tunarr only breaks between programs): walk the slots accumulating
// program runtime, and after a program that pushes the running total past the
// next 60/BreaksPerHour-minute threshold, emit one break and reset. Never a
// trailing break (nothing after it to return from) and never two in a row.
//
// With ch.NaturalBreaks set (internal playout, mid-roll on), a long programme is also split at
// measured scene fades (PlaceMidRollCuts) into Segment slots with MidRoll breaks between them;
// a due break with no fade near it is skipped, and the boundary rule above still applies after the
// programme's last part.
func interleaveBreaks(ch Channel, slots []Slot) []Slot {
	if ch.BreaksPerHour <= 0 || len(slots) == 0 {
		return slots
	}
	thresholdMs := int64(60*60*1000) / int64(ch.BreaksPerHour) // ms of runtime per break
	breakDurationMs := ch.BreakDurationMs
	if breakDurationMs < 30_000 {
		breakDurationMs = defaultBreakDurationMs
	}
	midRoll := DefaultMidRollPolicy(ch.BreaksPerHour)
	out := make([]Slot, 0, len(slots)+len(slots)/2)
	var acc int64
	for i, s := range slots {
		if !s.IsProgram() {
			out = append(out, s)
			continue // only program runtime counts toward the break cadence
		}
		// Mid-roll (§10): a long programme with measured scene fades airs as parts with a break at
		// each chosen fade. The runtime after the last cut is what the between-programme rule
		// below sees, so the one cadence runs through both kinds of break.
		// An airing already on air or about to be keeps its accepted split (ch.PinnedCuts), so a
		// fade measured mid-programme, or the switch flipping, never re-cuts what is playing.
		cuts, pinned := ch.PinnedCuts[s.LibraryItemID]
		if pinned {
			cuts = validCuts(cuts, s.DurationMs)
		} else if ch.NaturalBreaks != nil && s.LibraryItemID != "" && midRoll.IntervalMs > 0 && s.DurationMs >= midRoll.MinProgrammeMs {
			cuts = PlaceMidRollCuts(s.DurationMs, acc, ch.NaturalBreaks.NaturalBreaks(s.LibraryItemID), midRoll)
		}
		if len(cuts) == 0 {
			out = append(out, s)
			acc += s.DurationMs
		} else {
			from := int64(0)
			for n, cut := range append(cuts, s.DurationMs) {
				part := s
				part.Segment, part.SourceOffsetMs, part.DurationMs = n+1, from, cut-from
				if n > 0 {
					out = append(out, Slot{Kind: SlotFiller, DurationMs: breakDurationMs, MidRoll: true})
				}
				out = append(out, part)
				from = cut
			}
			acc = s.DurationMs - cuts[len(cuts)-1]
		}
		// A break only makes sense between two programs — not after the last slot.
		hasLater := false
		for _, n := range slots[i+1:] {
			if n.IsProgram() {
				hasLater = true
				break
			}
		}
		if acc >= thresholdMs && hasLater {
			out = append(out, Slot{Kind: SlotFiller, DurationMs: breakDurationMs})
			acc = 0
		}
	}
	return out
}

// episodeLabel names one excluded episode for the exclusion report. The report is keyed by the
// SERIES key (an episode has none of its own), so without the season/episode the operator would
// see N identical rows saying only that something in the show was dropped.
func episodeLabel(e LineupEntry, ep ResolvedProgram) string {
	label := e.Title
	if label == "" {
		label = string(e.Key)
	}
	if ep.Season > 0 || ep.Episode > 0 {
		label = fmt.Sprintf("%s S%02dE%02d", label, ep.Season, ep.Episode)
	}
	if title := ep.shownTitle(); title != "" {
		label += " — " + title
	}
	return label
}
