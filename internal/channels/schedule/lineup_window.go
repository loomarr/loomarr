package schedule

import (
	"time"
)

// ResolveWindow reports the effective rolling-window horizon a channel resolves at `now`
// (§8.1 cycle preview): it picks the active rule for `now` and applies the same rule >
// channel > global-default precedence ComputeDesiredAt uses internally. 0 = the whole run
// (no truncation). Exported so the preview can explain "why ~24h and not 800 episodes"
// without re-deriving the precedence — it calls the identical resolveWindow the builder does.
func ResolveWindow(ch Channel, policy ChannelPolicy, now time.Time) time.Duration {
	rule, _ := pickRule(policy.Rules, now, ch.calendar())
	return resolveWindow(rule.Window, policy.Window, ch.DefaultWindow)
}

// resolveWindow picks the effective rolling-window horizon: a rule's Window wins, then
// the channel policy's Window, then the global default. WindowFull (< 0) at any level
// means "no truncation" (the whole run). 0 means "inherit the next level"; a 0 at the
// global default too ⇒ unbounded (the policy-free path preserves today's behavior).
func resolveWindow(ruleW, channelW Duration, defaultW time.Duration) time.Duration {
	pick := func(d Duration) (time.Duration, bool) {
		switch {
		case d == WindowFull:
			return 0, true // explicit "whole run" → no truncation
		case d > 0:
			return d.Std(), true
		default:
			return 0, false // 0 → inherit
		}
	}
	if w, ok := pick(ruleW); ok {
		return w
	}
	if w, ok := pick(channelW); ok {
		return w
	}
	if defaultW > 0 {
		return defaultW
	}
	return 0 // unbounded
}

// windowIndex is the coarse, deterministic index of the window `now` falls in — a
// floor of the wall-clock by the window duration. Constant within a window (so two
// reconciles in the same window fold the SAME value into the seed → identical order →
// no Tunarr re-push) and +1 across a boundary (advancing the deck to the next slice).
// A zero window or zero clock ⇒ 0 (no advance), preserving the un-windowed behavior.
//
// The grid is laid on the WALL CLOCK of `zone` (nil = UTC), so a 24 h window turns at local
// midnight rather than at 00:00 UTC, which is primetime in the Americas (#1675). A DST day makes
// that window 23 h or 25 h long; the index still advances by exactly one per local day.
func windowIndex(now time.Time, window time.Duration, zone *time.Location) int64 {
	sec := int64(window / time.Second)
	if sec <= 0 || now.IsZero() {
		return 0
	}
	wall := wallSeconds(now, zone)
	idx := wall / sec
	if wall%sec < 0 {
		idx-- // floor, so an instant before the Unix epoch still maps to the window it is in
	}
	return idx
}

// wallSeconds is `t` read on zone's wall clock, counted in seconds as though that clock were UTC.
func wallSeconds(t time.Time, zone *time.Location) int64 {
	if zone == nil {
		return t.Unix()
	}
	_, offset := t.In(zone).Zone()
	return t.Unix() + int64(offset)
}

// windowOpening is the instant window `idx` opens on zone's wall clock.
func windowOpening(idx int64, window time.Duration, zone *time.Location) time.Time {
	civil := time.Unix(idx*int64(window/time.Second), 0).UTC()
	if zone == nil {
		return civil
	}
	return time.Date(civil.Year(), civil.Month(), civil.Day(), civil.Hour(), civil.Minute(), civil.Second(), 0, zone).UTC()
}

// WindowStart is the instant the rolling window containing `at` opened: the boundary at which
// windowIndex last advanced, on the wall clock of `zone` (nil = UTC). Zero for an unbounded
// window or a zero clock, which never advance.
//
// It is the cutoff for everything a window's arrangement reads that changes while the window airs
// (airing history, #1674): read as of this instant, the input is the same on every reconcile in
// the window, exactly like the slice offset windowIndex drives.
func WindowStart(at time.Time, window time.Duration, zone *time.Location) time.Time {
	if window <= 0 || at.IsZero() {
		return time.Time{}
	}
	return windowOpening(windowIndex(at, window, zone), window, zone)
}

// NextWindowStart is the boundary that closes the rolling window containing `at`. Zero for an
// unbounded window or a zero clock.
func NextWindowStart(at time.Time, window time.Duration, zone *time.Location) time.Time {
	if window <= 0 || at.IsZero() {
		return time.Time{}
	}
	return windowOpening(windowIndex(at, window, zone)+1, window, zone)
}
