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
	// Idle is the clips that fit no channel. A holiday clip out of season is not idle: it is
	// kept through the off-season (decision 9), so it is in neither list.
	Idle []string
	// Why is the reason most channels give for each idle clip, by hash; the first channel's wins a tie.
	Why map[string]FitReason
	// Surplus is the clips some channel could air but none needs. Every clip that counts toward an ad
	// set's recipe is needed. While a channel's recipes are short, it also keeps the clips nearest its
	// era, least aired first, that make up its number, so its evening stays covered by more of the
	// same until the right ones arrive. A holiday clip, a pinned clip, and a bumper or station ID a
	// channel can air are never surplus.
	Surplus []string
	// Worn is the surplus clips that have aired enough (#5154). Being surplus is what says fresh clips
	// of the same kind are Ready: the sets count those, and are as full without the worn one.
	Worn []string
}

// StandingFor reads Standing over one catalog load. The sets, their targets and the clips that fill
// them are the ones fetching seeks (adSets). With no channel it reports nothing, since no channel is
// no reason to call every clip idle.
func (a *Adapter) StandingFor(ctx context.Context, channels []PoolChannel, airings []clips.Airing, worn map[string]bool, spacing time.Duration, now time.Time) (Standing, error) {
	if len(channels) == 0 {
		return Standing{}, nil
	}
	catalog, err := a.catalog.AllClips(ctx)
	if err != nil {
		return Standing{}, err
	}
	pol := a.pol()
	played := timesAired(airings)
	draws, sets := a.adSets(catalog, channels, airings, worn, spacing, now)

	fits := map[string]bool{}            // some channel can air it
	kept := map[string]bool{}            // some channel needs it
	offSeason := map[string]bool{}       // a holiday clip out of season on a channel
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
		_, liveSets := a.adSets(catalog, live, airings, worn, spacing, now)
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
		for _, c := range catalog {
			fit := FitFor(c, d.w, pol)
			switch {
			case fit.Reason == FitSeason:
				offSeason[c.ID()] = true
				continue
			case fit.Reason != "":
				refusals[c.ID()] = append(refusals[c.ID()], fit.Reason)
				continue
			}
			fits[c.ID()] = true
			seasonal, _ := seasonOf(c, d.w.Season)
			if fit.Pinned || seasonal || c.EffectivePlacement() != PlacementBreakBody {
				kept[c.ID()] = true // a pin is the operator's word; a bookend is not drawn from the commercial ladder
				continue
			}
			if slices.ContainsFunc(d.sets, func(s *adSet) bool { return s.picks[c.ID()] }) {
				have++
				continue
			}
			rung := 1
			if fit.Level == MatchExact {
				rung = 0
			}
			spare = append(spare, candidate{hash: c.ID(), rung: rung, plays: played[c.ID()]})
		}
		slices.SortFunc(spare, func(x, y candidate) int {
			return cmp.Or(cmp.Compare(x.rung, y.rung), cmp.Compare(x.plays, y.plays), cmp.Compare(x.hash, y.hash))
		})
		for _, c := range spare[:min(max(d.need-have, 0), len(spare))] {
			kept[c.hash] = true
		}
	}

	out := Standing{Why: map[string]FitReason{}}
	for _, c := range catalog {
		hash := c.ID()
		switch {
		case offSeason[hash] && !fits[hash]:
		case !fits[hash]:
			out.Idle = append(out.Idle, hash)
			out.Why[hash] = mostGiven(refusals[hash])
		case !kept[hash]:
			out.Surplus = append(out.Surplus, hash)
		}
	}
	mostAired := func(x, y string) int { return cmp.Or(cmp.Compare(played[y], played[x]), cmp.Compare(x, y)) }
	slices.SortFunc(out.Idle, mostAired)
	slices.SortFunc(out.Surplus, mostAired)
	for _, hash := range out.Surplus {
		if worn[hash] {
			out.Worn = append(out.Worn, hash)
		}
	}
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
