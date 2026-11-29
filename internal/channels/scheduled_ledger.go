package channels

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/platform/store/channeldatastore"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/playout/timeline"
)

// lastAiredFor loads the channel's airing history for recency-aware placement (§3.1), as of the
// start of the rolling window being arranged: ch.WindowOpened when set, else the window `at`
// falls in. `ch` must already carry DefaultWindow and WindowZone, so the window resolves exactly
// as ComputeDesiredAt will resolve it.
//
// AS OF THE WINDOW START (#1674): the history is the one input to a window's arrangement that
// changes while the window airs, since every tune-in records an airing. Read live, each reconcile
// re-sorted the deck and the same wall-clock instant mapped to a different programme. Read as of
// the boundary, it is constant for the whole window, like the slice offset, and what aired during
// the window shapes the next one.
//
// An UNBOUNDED window never opens a new window, so there is no boundary at which a re-sort could
// land without rewriting what is on air: the deck loops from the channel's anchor forever. Such a
// channel keeps its seeded order and reads no history.
//
// BEST-EFFORT: a store that cannot answer yields an empty map, and placement falls back to
// positional rotation. A history read must never be able to
// fail a reconcile — the channel still has to air something.
//
// Called from BOTH reconcile and CyclePreview, through this one helper, so the preview cannot
// disagree with what actually ships (§8.1's one-code-path rule).
//
// "Aired" means both (#1677, #1678 decision 1): what was watched (the airings playout records) and
// what the schedule put on air (the scheduled ledger reconcile records, plus the accepted cycle's
// own programmes that started before the window opened). Each unit takes its latest of the two, so
// a channel nobody watches still knows what the window before it aired. The accepted cycle is read
// in memory as well as from the ledger, so a window arranged before reconcile has recorded the old
// cycle's last programmes (the playout resolver's turn) is arranged exactly as reconcile will.
func (e *Engine) lastAiredFor(ctx context.Context, ch schedule.Channel, policy schedule.ChannelPolicy, at time.Time, accepted []schedule.Slot, acceptedAnchor time.Time) map[string]time.Time {
	if e.store == nil {
		return nil
	}
	window := schedule.ResolveWindow(ch, policy, at)
	if window <= 0 {
		return nil
	}
	opened := ch.WindowOpened
	if opened.IsZero() {
		opened = schedule.WindowStart(at, window, ch.WindowZone)
	}
	if opened.IsZero() {
		return nil
	}
	hist, err := e.store.LastAiredByChannel(ctx, ch.ID, opened)
	if err != nil {
		e.log.Warn("recency: airing history unavailable; placement falls back to positional rotation",
			"channel", ch.ID, "err", err)
		return nil
	}
	scheduled, err := e.store.LastScheduledByChannel(ctx, ch.ID, opened)
	if err != nil {
		e.log.Warn("recency: scheduled ledger unavailable; using watched airings only", "channel", ch.ID, "err", err)
	}
	for _, b := range scheduledPrograms(accepted, acceptedAnchor, opened) {
		if scheduled == nil {
			scheduled = map[string]time.Time{}
		}
		scheduled[b.LibraryItemID] = latest(scheduled[b.LibraryItemID], b.Start)
	}
	for unit, at := range scheduled {
		if hist == nil {
			hist = map[string]time.Time{}
		}
		hist[unit] = latest(hist[unit], at)
	}
	return hist
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// scheduledPrograms is every programme the accepted cycle, walked from its anchor, started before
// `until` (#1677). An empty cycle or no anchor aired nothing.
func scheduledPrograms(slots []schedule.Slot, anchor, until time.Time) []timeline.Broadcast {
	if len(slots) == 0 || anchor.IsZero() || !anchor.Before(until) {
		return nil
	}
	var out []timeline.Broadcast
	for _, b := range timeline.BroadcastsBetween(slots, anchor, anchor, until) {
		if b.Kind == schedule.SlotProgram && b.LibraryItemID != "" && b.Start.Before(until) {
			out = append(out, b)
		}
	}
	return out
}

// scheduledToRecord is the scheduled ledger's rows for the accepted cycle (#1677): every programme
// it has started by now, up to the instant it hands over at the rolling-window boundary. Pure: the
// reconcile writes them only once its commit proves this cycle was still the accepted one.
func scheduledToRecord(ch channelstore.Channel, now time.Time, window time.Duration, zone *time.Location) []channeldatastore.ScheduledAiring {
	if len(ch.Desired) == 0 || ch.PlayoutAnchor.IsZero() {
		return nil
	}
	until := now.Add(time.Nanosecond) // a programme starting at now has started
	if window > 0 {
		if end := timeline.CarryOverEnd(ch.Desired, ch.PlayoutAnchor, schedule.NextWindowStart(ch.PlayoutAnchor, window, zone)); end.Before(until) {
			until = end // past the hand-over the next window airs, not this cycle
		}
	}
	programs := scheduledPrograms(ch.Desired, ch.PlayoutAnchor, until)
	rows := make([]channeldatastore.ScheduledAiring, 0, len(programs))
	for _, b := range programs {
		rows = append(rows, channeldatastore.ScheduledAiring{Key: b.Key, LibraryItemID: b.LibraryItemID, AiredAt: b.Start})
	}
	return rows
}

// recordScheduled writes the scheduled ledger's rows. Each row is stamped as known from the
// programme's start, so a window arranged later reads every programme that started before it
// opened, however late the reconcile that records it runs. Idempotent, and best-effort: a ledger
// write never fails a reconcile.
func (e *Engine) recordScheduled(ctx context.Context, channelID string, rows []channeldatastore.ScheduledAiring) {
	if e.store == nil {
		return
	}
	for _, airing := range rows {
		if err := e.store.RecordScheduledAirings(ctx, channelID, []channeldatastore.ScheduledAiring{airing}, airing.AiredAt); err != nil {
			e.log.Warn("recency: scheduled airing not recorded", "channel", channelID, "item", airing.LibraryItemID, "err", err)
			return
		}
	}
}
