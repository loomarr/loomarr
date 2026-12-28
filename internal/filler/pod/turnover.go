package pod

import (
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
)

// arrivalRest is how long a set waits after a clip arrives for it that leaves its worn ones where they
// are, such as one more ad of a category it has its fifth of, before it asks for another in its stead.
// Without a wait such clips would be fetched at every check for as long as the set holds a worn one.
const arrivalRest = 7 * 24 * time.Hour

// Replacement is a worn clip and the fresh one that has taken its place (#5154).
type Replacement struct{ Worn, Fresh string }

// settle says what the fresh clips the sets count have done. Some fill places that stood empty: as
// many on each line of a set as it would be short of without its fresh clips. Each of the others has
// taken the place of a clip the set held, and lets one worn clip of that set and line go.
//
// ⚠ Being surplus is not enough for a worn clip to go. A channel that turns to another decade for a
// day, or a set that shrinks with the household's evenings, leaves clips surplus that nothing has
// replaced and the set will want again. Counting arrivals is what keeps a set from losing more than
// it gains, whatever the channels do.
func settle(sets []*adSet, surplus []string, turnover clips.Turnover) (replaced []Replacement, placed []string) {
	settled := map[string]bool{}
	arrived := make([]map[Line][]string, len(sets)) // the fresh clips each set counts, by line
	for i, set := range sets {
		arrived[i] = map[Line][]string{}
		var held []Clip
		for _, c := range set.members {
			if _, fresh := turnover.Fresh[c.ID()]; !fresh {
				held = append(held, c)
			} else if set.picks[c.ID()] {
				arrived[i][LineOf(c.Role)] = append(arrived[i][LineOf(c.Role)], c.ID())
			}
		}
		_, without := set.recipe.fill(held)
		for line, hashes := range arrived[i] {
			empty := without[line] - set.short[line]
			for _, hash := range hashes {
				if settled[hash] {
					empty-- // it fills a place in an earlier set, and this one's too
				}
			}
			for _, hash := range hashes {
				if empty > 0 && !settled[hash] {
					settled[hash] = true
					placed = append(placed, hash)
					empty--
				}
			}
		}
	}
	slices.Sort(placed)

	for _, worn := range surplus {
		if !turnover.Worn[worn] {
			continue
		}
		for i, set := range sets {
			at := slices.IndexFunc(set.members, func(c Clip) bool { return c.ID() == worn })
			if at < 0 {
				continue
			}
			candidates := arrived[i][LineOf(set.members[at].Role)]
			if by := slices.IndexFunc(candidates, func(hash string) bool { return !settled[hash] }); by >= 0 {
				settled[candidates[by]] = true
				replaced = append(replaced, Replacement{Worn: worn, Fresh: candidates[by]})
				break
			}
		}
	}
	return replaced, placed
}

// wornPicks is how many of the picks are worn, by line.
func (s *adSet) wornPicks(picks map[string]bool, turnover clips.Turnover) map[Line]int {
	n := map[Line]int{}
	for _, c := range s.members {
		if picks[c.ID()] && turnover.Worn[c.ID()] {
			n[LineOf(c.Role)]++
		}
	}
	return n
}

// wants is how many fresh clips the set wants for the worn ones it counts, by line: one for each, less
// the clips that arrived for it within arrivalRest and neither filled an empty place nor displaced a
// worn clip. A listing says nothing of a clip's audience or category, so those are held to neither.
func (s *adSet) wants(catalog []Clip, turnover clips.Turnover, pol Policy, now time.Time) map[Line]int {
	due := s.wornPicks(s.picks, turnover)
	if len(due) == 0 {
		return due
	}
	lately := func(c Clip) bool {
		at, fresh := turnover.Fresh[c.ID()]
		return fresh && now.Sub(at) < arrivalRest
	}
	w := s.w
	w.Audience, w.Categories = "", nil
	arrived := map[Line]int{}
	for _, c := range catalog {
		if lately(c) && FitFor(c, w, pol).Level == MatchExact {
			arrived[LineOf(c.Role)]++
		}
	}
	picks, short := s.recipe.fill(slices.DeleteFunc(slices.Clone(s.members), lately))
	before := s.wornPicks(picks, turnover)
	for line, n := range due {
		useful := (short[line] - s.short[line]) + (before[line] - n)
		due[line] = max(n-max(arrived[line]-useful, 0), 0)
	}
	return due
}
