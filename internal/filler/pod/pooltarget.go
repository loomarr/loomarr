package pod

import (
	"maps"
	"math"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
)

// The pool target is how many ads each decade needs (#2035): enough for the household's longest
// viewing evening without a repeat. Fetching runs while a set is short of it and stops when it is
// met.
const (
	// defaultEvening is the evening sized for before the household has a history: about 80 ads.
	defaultEvening = 6 * time.Hour
	// adsPerViewingHour turns an evening into ads: about 80 in six hours of breaks.
	adsPerViewingHour = 80.0 / 6
	// eveningGap ends an evening: a silence longer than this is the household away.
	eveningGap = 2 * time.Hour
	// minEveningHistory is how long the household must have watched before its own evenings size
	// the pool. Until then a quiet first week would shrink it below what a real evening needs.
	minEveningHistory = 4 * 7 * 24 * time.Hour
)

// anyEra is the decade key of a channel that takes any era.
const anyEra = 0

// decadeSplit is the part of a channel's evening each decade supplies, keyed by the decade's first
// year (anyEra for a channel with no era). The parts sum to one.
type decadeSplit map[int]float64

func (s decadeSplit) decades() []int { return slices.Sorted(maps.Keys(s)) }

// splitDecades splits a channel's evening over the decades of its lineup, by how many of its titles
// each decade has (#3838 decision 16). A lineup with no known year inside the windows splits it
// evenly over the decades the windows cover. thisYear closes an open-ended window.
func splitDecades(windows []EraRange, years []int, thisYear int) decadeSplit {
	covered := decadesOf(windows, thisYear)
	split := decadeSplit{}
	if covered[0] == anyEra {
		split[anyEra] = 1
		return split
	}
	var known float64
	for _, year := range years {
		if year > 0 && slices.ContainsFunc(windows, func(r EraRange) bool { return r.Contains(year) }) {
			split[year/10*10]++
			known++
		}
	}
	if known == 0 {
		for _, d := range covered {
			split[d]++
			known++
		}
	}
	for d := range split {
		split[d] /= known
	}
	return split
}

// poolTargets is the pool each decade needs.
type poolTargets struct {
	// PerDecade is the most airings one evening drew from each decade, keyed by its first year
	// (anyEra for channels with no era).
	PerDecade map[int]float64
	// Evening is the evening every channel is sized for before there is a history, zero after, when
	// a decade nobody watched needs nothing beyond Floor.
	Evening int
	// Floor is the least a channel takes: the rotation-spacing minimum, the ads it airs before one
	// may repeat.
	Floor int
	// FromHistory reports whether the household's evenings sized it.
	FromHistory bool
}

// perDecade returns the ads a channel with this split needs from each of its decades: the longest
// evening drawn from that decade, or the channel's part of the default evening, and together never
// below the spacing floor.
func (t poolTargets) perDecade(split decadeSplit) map[int]int {
	needs := make(map[int]float64, len(split))
	var total float64
	for d, part := range split {
		needs[d] = max(t.PerDecade[d], float64(t.Evening)*part)
		total += needs[d]
	}
	missing := max(float64(t.Floor)-total, 0)
	out := make(map[int]int, len(split))
	for d, part := range split {
		// Shared airings sum in thirds and sevenths; the tolerance keeps N from reading as N+1.
		out[d] = int(math.Ceil(needs[d] + missing*part - 1e-9))
	}
	return out
}

// sizePool sizes the pool from the household's watched airings (#2017) over the last
// AiringHistoryAge. An evening is a run of airings with no silence longer than eveningGap, across
// every channel, since rotation rests an ad household-wide; each decade takes the most airings any
// one evening drew from it. An airing on a channel spanning several decades is shared between them by
// the channel's split, so one evening is not counted once per decade. splits maps a channel to its
// split; an airing on a channel not in it counts toward nothing. spacing is the commercial spacing,
// below which no channel's target falls.
func sizePool(airings []clips.Airing, splits map[string]decadeSplit, spacing time.Duration, now time.Time) poolTargets {
	floor := adsFor(spacing)
	since := now.Add(-clips.AiringHistoryAge)
	var recent []clips.Airing
	for _, a := range airings {
		if !a.AiredAt.Before(since) && !a.AiredAt.After(now) {
			recent = append(recent, a)
		}
	}
	slices.SortFunc(recent, func(a, b clips.Airing) int { return a.AiredAt.Compare(b.AiredAt) })
	if len(recent) == 0 || now.Sub(recent[0].AiredAt) < minEveningHistory {
		return poolTargets{Evening: adsFor(defaultEvening), Floor: floor}
	}

	longest := map[int]float64{}
	evening := map[int]float64{}
	closeEvening := func() {
		for d, n := range evening {
			longest[d] = max(longest[d], n)
		}
		clear(evening)
	}
	for i, a := range recent {
		if i > 0 && a.AiredAt.Sub(recent[i-1].AiredAt) > eveningGap {
			closeEvening()
		}
		for d, part := range splits[a.ChannelID] {
			evening[d] += part
		}
	}
	closeEvening()
	return poolTargets{PerDecade: longest, Floor: floor, FromHistory: true}
}

func adsFor(d time.Duration) int {
	return int(math.Ceil(d.Hours() * adsPerViewingHour))
}

// decadesOf lists the decades the windows cover, by first year, once each. An open start reaches
// back to the decade of its end only, since a window "up to 1999" asks for that era, not every year
// before it; any era is the single anyEra key.
func decadesOf(windows []EraRange, thisYear int) []int {
	var out []int
	for _, r := range NormalizeEraWindows(windows) {
		if r.Any() {
			out = append(out, anyEra)
			continue
		}
		from, to := r.From, r.To
		if to <= 0 {
			to = max(thisYear, from)
		}
		if from <= 0 {
			from = to
		}
		for d := from / 10 * 10; d <= to; d += 10 {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		out = append(out, anyEra)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// withinDecade is the part of the windows inside one decade.
func withinDecade(windows []EraRange, decade int) []EraRange {
	var out []EraRange
	for _, r := range NormalizeEraWindows(windows) {
		part := EraRange{From: max(r.From, decade), To: decade + 9}
		if r.To > 0 {
			part.To = min(part.To, r.To)
		}
		if part.From <= part.To {
			out = append(out, part)
		}
	}
	return out
}
