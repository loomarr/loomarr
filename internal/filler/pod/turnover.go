package pod

import (
	"slices"

	"github.com/loomarr/loomarr/internal/filler/clips"
)

// Replacement is a worn clip and the fresh one that has taken its place (#5154).
type Replacement struct{ Worn, Fresh string }

// settle says what the fresh clips the sets count have done. It takes them out of each set one by one
// and fills the set again each time. One that leaves the set shorter has filled a place that stood
// empty. One that brings a worn clip back has that clip's place, and lets it go if it is surplus. To
// the sets after, it is a clip they hold like any other.
//
// ⚠ Being surplus is not enough for a worn clip to go. A channel that turns to another decade for a
// day, or a set that shrinks with the household's evenings, leaves clips surplus that no arrival has
// replaced and the set will want again. Nor is it enough that something fresh has arrived for the set:
// it may have the place of a clip that isn't worn.
//
// It goes by the sets as they are. While only an any-era channel wants the nineties ads, fresh ads of
// any decade replace them, and a nineties channel added after that finds them gone.
func settle(sets []*adSet, surplus []string, turnover clips.Turnover) (replaced []Replacement, placed []string) {
	canGo := map[string]bool{}
	for _, hash := range surplus {
		canGo[hash] = turnover.Worn[hash]
	}
	settled := map[string]bool{}
	for _, set := range sets {
		members, picks, short := slices.Clone(set.members), set.picks, set.short
		for _, fresh := range set.members {
			hash, line := fresh.ID(), LineOf(fresh.Role)
			if !turnover.Fresh[hash] || settled[hash] || !set.picks[hash] {
				continue
			}
			members = slices.DeleteFunc(members, func(c Clip) bool { return c.ID() == hash })
			without, lacks := set.recipe.fill(members)
			back := slices.IndexFunc(members, func(c Clip) bool {
				return without[c.ID()] && !picks[c.ID()] && canGo[c.ID()] && LineOf(c.Role) == line
			})
			switch {
			case lacks[line] > short[line]:
				settled[hash] = true
				placed = append(placed, hash)
			case back >= 0:
				settled[hash] = true
				canGo[members[back].ID()] = false
				replaced = append(replaced, Replacement{Worn: members[back].ID(), Fresh: hash})
			}
			picks, short = without, lacks
		}
	}
	slices.Sort(placed)
	return replaced, placed
}

// wornPicks is how many of the clips the set counts are worn, by line. It wants a fresh one for each.
func (s *adSet) wornPicks(turnover clips.Turnover) map[Line]int {
	n := map[Line]int{}
	for _, c := range s.members {
		if s.picks[c.ID()] && turnover.Worn[c.ID()] {
			n[LineOf(c.Role)]++
		}
	}
	return n
}
