package pod

import (
	"cmp"
	"math"
	"slices"

	"github.com/loomarr/loomarr/internal/channels/schedule"
)

// Holidays in a break (§10, #2030 decision 5). A clip is seasonal when a tag names a holiday with
// dates (Window.Season). Out of season it never airs, bookends included; in season at most half of
// a break's commercials are in-season clips, and at least one is when one is rested. The half
// yields only to a break the other clips cannot fill: a last pass in fillCommercials adds in-season
// clips past it in rotation order (decision 34). Pins skip both rules, as they skip every matching rule, but an in-season pin counts
// toward the half.

// seasonOf reports whether c names a holiday with a season, and whether one it names is in season.
//
// ⚠ The ASSERTED tags, not Tags: Tags adds every rollup ancestor, so a `christmas` an operator
// parents under the `holiday` group would put every Christmas ad in season at Thanksgiving.
func seasonOf(c Clip, s schedule.HolidaySeason) (seasonal, inSeason bool) {
	for _, tag := range c.AssertedTags {
		if s.Dated[tag] {
			seasonal = true
			if s.InSeason[tag] {
				return true, true
			}
		}
	}
	return seasonal, false
}

// holidaysOf is the holidays c names that have a season in s.
func holidaysOf(c Clip, s schedule.HolidaySeason) []string {
	var out []string
	for _, tag := range c.AssertedTags {
		if s.InSeason[tag] && !slices.Contains(out, tag) {
			out = append(out, tag)
		}
	}
	return out
}

// holidayAd is one ad of a holiday, as one channel sees it.
type holidayAd struct {
	hash  string
	era   int
	rung  int // 0 of the channel's own years, 1 of a decade either side
	plays int64
}

// keptForHoliday is the ads of one holiday a channel keeps through the year (decision 9 of #3838): as
// many as a default evening airs, nearest its era first, then least aired. Each decade the channel
// plays has its share before the rest go to whichever comes next, or many new ads of one decade would
// push out all of another's.
//
// ⚠ The number is not the household's own evening. That is measured over the past eight weeks, and
// nothing seeks holiday ads, so one let go because July was quiet would not be back by December.
func keptForHoliday(ads []holidayAd, split decadeSplit) []string {
	slices.SortFunc(ads, func(x, y holidayAd) int {
		return cmp.Or(cmp.Compare(x.rung, y.rung), cmp.Compare(x.plays, y.plays), cmp.Compare(x.hash, y.hash))
	})
	need := adsFor(defaultEvening)
	share := make(map[int]int, len(split))
	for decade, part := range split {
		share[decade] = int(math.Ceil(float64(need)*part - 1e-9))
	}
	// A share is for the channel's own years: ads of 1983 would otherwise fill the eighties' share of a
	// channel that starts in 1989. A channel of any year has no decade to give a share, so its ads are
	// all taken in order.
	var kept, rest []string
	for _, ad := range ads {
		decade := ad.era / 10 * 10
		if ad.rung > 0 || share[decade] == 0 {
			rest = append(rest, ad.hash)
			continue
		}
		share[decade]--
		kept = append(kept, ad.hash)
	}
	return append(kept, rest[:min(max(need-len(kept), 0), len(rest))]...)
}

// holidayAdsKept is the holiday ads the channels keep through the year, by hash: each channel's part of
// each holiday (keptForHoliday), every ad judged as in its season. What a channel keeps whatever the
// count is not here: an ad it has pinned, a holiday's bumpers, and a network's pieces while the channel
// may turn out to be that network's.
func holidayAdsKept(catalog []Clip, draws []*channelDraw, pol Policy) map[string]bool {
	everySeason := pol.Calendar.EverySeason()
	kept := map[string]bool{}
	for _, d := range draws {
		w := d.w
		w.Season = everySeason
		byHoliday := map[string][]holidayAd{}
		for _, c := range catalog {
			tags := holidaysOf(c, everySeason)
			if len(tags) == 0 || c.EffectivePlacement() != PlacementBreakBody {
				continue
			}
			fit := FitFor(c, w, pol)
			if fit.Reason != "" || fit.Pinned {
				continue
			}
			// Its own count of plays: of airings older than eight weeks a clip keeps only the newest four, so
			// by summer the household's airings no longer tell the Christmas ads apart.
			ad := holidayAd{hash: c.ID(), era: c.Era, rung: 1, plays: c.PlayCount}
			if fit.Level == MatchExact {
				ad.rung = 0
			}
			for _, tag := range tags {
				byHoliday[tag] = append(byHoliday[tag], ad)
			}
		}
		for _, ads := range byHoliday {
			for _, hash := range keptForHoliday(ads, d.split) {
				kept[hash] = true
			}
		}
	}
	return kept
}

// outOfSeason reports a clip that never airs at the window's instant.
func outOfSeason(c Clip, w Window) bool {
	seasonal, in := seasonOf(c, w.Season)
	return seasonal && !in
}

func inSeason(c Clip, w Window) bool {
	_, in := seasonOf(c, w.Season)
	return in
}

func filterSeason(clips []Clip, w Window) []Clip {
	out := make([]Clip, 0, len(clips))
	for _, c := range clips {
		if !outOfSeason(c, w) {
			out = append(out, c)
		}
	}
	return out
}

// seasonShare counts one break's commercials, and its in-season ones, against the half.
type seasonShare struct{ in, total int }

// admits reports whether c may join the break: a bookend or a year-round clip always may; an
// in-season commercial may while the in-season ones, it included, stay at most half of the
// commercials, it included (one always fits).
func (s seasonShare) admits(c Clip, w Window) bool {
	if c.EffectivePlacement() != PlacementBreakBody || !inSeason(c, w) {
		return true
	}
	return s.in < max(1, (s.total+1)/2)
}

func (s *seasonShare) add(c Clip, w Window) {
	if c.EffectivePlacement() != PlacementBreakBody {
		return
	}
	s.total++
	if inSeason(c, w) {
		s.in++
	}
}
