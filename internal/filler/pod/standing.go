package pod

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
)

// Standing is how the channels stand toward the clips on air, read to let go of clips no channel has
// been able to air for a week (#5135) and when a full budget needs room (#3855, decision 13 of
// #3838). Each list is ordered most-aired first, ties by hash, so the clip a household has seen most
// goes first and the order is the same on every read.
type Standing struct {
	// Idle is the clips that fit no channel. A holiday clip is judged as in its season, whatever the
	// date, so one is kept through the off-season (decision 9). It is idle when no channel could air
	// it even then, or when it is one more than its holiday needs (FitHoliday).
	Idle []string
	// Why is the reason most channels give for each idle clip, by hash; the first channel's wins a tie.
	Why map[string]FitReason
	// Surplus is the clips some channel could air but none needs. Every clip that counts toward an ad
	// set's recipe is needed. While a channel's recipes are short, it also keeps the clips nearest its
	// era, least aired first, that make up its number, so its evening stays covered by more of the
	// same until the right ones arrive. A holiday clip, a pinned clip, and a bumper or station ID a
	// channel can air are never surplus.
	Surplus []string
	// Replaced is the surplus clips that have aired enough, each with the fresh clip that lets it go
	// (#5154). No set counts a holiday clip, so none is here: a fresh one turns another over by pushing
	// it past what its holiday needs.
	Replaced []Replacement
	// Placed is the fresh clips that have filled places in their ad sets that stood empty, so none of
	// them lets a worn clip go.
	Placed []string
}

// StandingFor reads Standing over one catalog load. The sets, their targets and the clips that fill
// them are the ones fetching seeks (adSets). With no channel it reports nothing, since no channel is
// no reason to call every clip idle.
func (a *Adapter) StandingFor(ctx context.Context, channels []PoolChannel, airings []clips.Airing, turnover clips.Turnover, spacing time.Duration, now time.Time) (Standing, error) {
	if len(channels) == 0 {
		return Standing{}, nil
	}
	catalog, err := a.catalog.AllClips(ctx)
	if err != nil {
		return Standing{}, err
	}
	pol := a.pol()
	played := timesAired(airings)
	draws, sets := a.adSets(catalog, channels, airings, turnover, spacing, now)

	everySeason := pol.Calendar.EverySeason()
	fits := map[string]bool{}            // some channel can air it, a holiday clip in its season
	kept := map[string]bool{}            // some channel needs it
	holidays := map[string]bool{}        // the holiday clips among the commercials
	refusals := map[string][]FitReason{} // why each channel that cannot air it cannot, in channel order
	keepPicks := func(sets []*adSet) {
		for _, set := range sets {
			for hash := range set.picks {
				kept[hash] = true
			}
		}
	}
	keepPicks(sets)
	// Fetching fills the sets of the live channels alone, and a paused channel in a set can change
	// which clips count toward it: a clip every live channel excludes counts for the paused one. Both
	// readings are kept, so what goes is never what fetching would ask for.
	if live := slices.DeleteFunc(slices.Clone(channels), func(ch PoolChannel) bool { return ch.Paused }); len(live) < len(channels) {
		_, liveSets := a.adSets(catalog, live, airings, turnover, spacing, now)
		keepPicks(liveSets)
	}
	for _, d := range draws {
		type candidate struct {
			hash  string
			rung  int
			plays int
		}
		have := 0
		var spare []candidate
		byHoliday := map[string][]candidate{}
		w := d.w
		w.Season = everySeason
		for _, c := range catalog {
			fit := FitFor(c, w, pol)
			if fit.Reason != "" {
				refusals[c.ID()] = append(refusals[c.ID()], fit.Reason)
				continue
			}
			fits[c.ID()] = true
			if slices.ContainsFunc(d.sets, func(s *adSet) bool { return s.picks[c.ID()] }) {
				have++ // a pinned one too, or each pin would keep a surplus clip in its stead
				continue
			}
			if fit.Pinned || c.EffectivePlacement() != PlacementBreakBody {
				kept[c.ID()] = true // a pin is the operator's word; a bookend is not drawn from the commercial ladder
				continue
			}
			rung := 1
			if fit.Level == MatchExact {
				rung = 0
			}
			if tags := holidaysOf(c, everySeason); len(tags) > 0 {
				holidays[c.ID()] = true
				for _, tag := range tags {
					// Its own count: of airings older than eight weeks a clip keeps only the newest four, so by
					// summer the household's airings no longer tell the Christmas ads apart.
					byHoliday[tag] = append(byHoliday[tag], candidate{hash: c.ID(), rung: rung, plays: int(c.PlayCount)})
				}
				continue
			}
			spare = append(spare, candidate{hash: c.ID(), rung: rung, plays: played[c.ID()]})
		}
		keep := func(from []candidate, n int) {
			slices.SortFunc(from, func(x, y candidate) int {
				return cmp.Or(cmp.Compare(x.rung, y.rung), cmp.Compare(x.plays, y.plays), cmp.Compare(x.hash, y.hash))
			})
			for _, c := range from[:min(max(n, 0), len(from))] {
				kept[c.hash] = true
			}
		}
		keep(spare, d.need-have)
		for _, from := range byHoliday {
			keep(from, holidayNeed(d.need))
		}
	}

	out := Standing{Why: map[string]FitReason{}}
	for _, c := range catalog {
		hash := c.ID()
		switch {
		case !fits[hash]:
			out.Idle = append(out.Idle, hash)
			out.Why[hash] = mostGiven(refusals[hash])
		case kept[hash]:
		case holidays[hash]:
			out.Idle = append(out.Idle, hash)
			out.Why[hash] = FitHoliday
		default:
			out.Surplus = append(out.Surplus, hash)
		}
	}
	mostAired := func(x, y string) int { return cmp.Or(cmp.Compare(played[y], played[x]), cmp.Compare(x, y)) }
	slices.SortFunc(out.Idle, mostAired)
	slices.SortFunc(out.Surplus, mostAired)
	out.Replaced, out.Placed = settle(sets, out.Surplus, turnover)
	return out, nil
}

// mostGiven is the reason that appears most often, the earliest of those that tie.
func mostGiven(reasons []FitReason) FitReason {
	var most FitReason
	counts := map[FitReason]int{}
	for _, r := range reasons {
		counts[r]++
	}
	for _, r := range reasons {
		if counts[r] > counts[most] {
			most = r
		}
	}
	return most
}
