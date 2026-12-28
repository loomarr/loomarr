package pod

import (
	"slices"
)

// The recipe is what a set of ads is made of (#3838 decision 16): of the default evening's 80 clips,
// 65 are commercials and 15 are other break material. Fetching seeks each line on its own, so more
// of what a set already has never stands in for what it is short of.
const (
	recipeOther = 15
	recipeTotal = 80
	// categoryShare is the part of a set one product category may fill: a fifth.
	categoryShare = 5
	// brandCap is the most clips of one brand that count.
	brandCap = 2
	// BookendsPerChannel is the fewest bumpers and station IDs a channel needs. They are counted for
	// each channel rather than for its set, because an ident belongs to one channel.
	BookendsPerChannel = 6
)

// Line is one line of the recipe.
type Line string

const (
	LineCommercials Line = "commercials" // commercials, and political ads where a channel opts in
	LineOther       Line = "other"       // public-service spots, promos, interstitials, opted-in news
	LineBookends    Line = "bookends"    // bumpers and station IDs
)

// LineOf is the line a role counts toward, "" for one that has no role yet.
func LineOf(role Role) Line {
	switch role {
	case Commercial, Political:
		return LineCommercials
	case PSA, Trailer, Interstitial, News:
		return LineOther
	case Bumper, StationID:
		return LineBookends
	default:
		return ""
	}
}

// Need is one line some set is short of, and what a clip must be to count toward it.
type Need struct {
	Line Line
	// Roles are the line's roles the set's channels chose, empty for those a channel airs by default.
	Roles []Role
	// LocalNews is whether a nearby station's own news counts too, as it does for a channel that airs
	// station IDs and has stations near its place (filterRoles).
	LocalNews bool
	// Eras are the years the set airs, empty when it takes any, as bookends do.
	Eras []EraRange
	// Countries are those whose clips the set airs, empty for any.
	Countries []string
	// Language is the one the set's clips speak, "" for any.
	Language string
	// Short is how many clips are wanted: those the recipe lacks, and a replacement for each worn one
	// it still counts.
	Short int
	// Due is how many of Short are replacements for worn clips. They can wait, since the set is whole
	// meanwhile.
	Due int
}

// TakesRole reports whether a clip of this role is on the need's line and one its channels air.
func (n Need) TakesRole(role Role) bool {
	roles := n.Roles
	if len(roles) == 0 {
		roles = defaultRoles
	}
	return LineOf(role) == n.Line && slices.Contains(roles, role)
}

// TakesEra reports whether a clip that may be from any of these years may be in the need's era.
func (n Need) TakesEra(era EraRange) bool {
	return len(n.Eras) == 0 || slices.ContainsFunc(n.Eras, era.Overlaps)
}

// HoldsEra reports whether a clip that may be from any of these years is in the need's era whichever it
// is from.
func (n Need) HoldsEra(era EraRange) bool {
	return len(n.Eras) == 0 || !era.Any() && slices.ContainsFunc(n.Eras, func(r EraRange) bool {
		return r.Contains(era.From) && r.Contains(era.To)
	})
}

// sameClips reports whether two needs take the same clips.
func (n Need) sameClips(o Need) bool {
	return n.Line == o.Line && n.LocalNews == o.LocalNews && n.Language == o.Language && slices.Equal(n.Roles, o.Roles) &&
		slices.Equal(n.Eras, o.Eras) && slices.Equal(n.Countries, o.Countries)
}

// lineRoles are the roles a channel chose on one line, nil when they are the line's default ones.
func lineRoles(line Line, chosen []string) []Role {
	onLine := func(roles []Role) []Role {
		out := slices.DeleteFunc(slices.Clone(roles), func(r Role) bool { return LineOf(r) != line })
		slices.Sort(out)
		return slices.Compact(out)
	}
	roles := onLine(admittedRoles(chosen))
	if slices.Equal(roles, onLine(defaultRoles)) {
		return nil
	}
	return roles
}

// recipe is one set's target: how many clips each line takes, and how many of them one product
// category may be.
type recipe struct {
	lines       map[Line]int
	categoryCap int
}

// recipeFor splits a set of `want` clips over the lines its channels' roles admit; a line they do not
// admit gives its share to the other. A channel narrowed to chosen categories asked for more of the
// same, so its set has no category cap.
func recipeFor(want int, roles, categories []string) recipe {
	other := (want*recipeOther + recipeTotal/2) / recipeTotal
	admits := func(line Line) bool {
		return slices.ContainsFunc(admittedRoles(roles), func(r Role) bool { return LineOf(r) == line })
	}
	switch commercials, others := admits(LineCommercials), admits(LineOther); {
	case !commercials && !others:
		want, other = 0, 0
	case !commercials:
		other = want
	case !others:
		other = 0
	}
	r := recipe{lines: map[Line]int{LineCommercials: want - other, LineOther: other}, categoryCap: want}
	if len(categories) == 0 {
		r.categoryCap = (want + categoryShare - 1) / categoryShare
	}
	return r
}

// fill picks the clips that count toward the recipe, in the order given, and returns their ids. A
// clip past its line, its category's fifth or its brand's two does not count, and neither does
// another version of an ad already picked, since versions rest together. A clip with no category or
// no brand is held to neither cap: an unknown fact is not a repeat.
//
// ⚠ A clip it passes over never changes what it picks next, so letting such a clip go leaves the
// picks as they were. That is what keeps a full budget from deleting what the next pass fetches. It
// holds for one order: once more airings reorder the clips, the caps can leave a set a clip or two
// shorter than it was.
func (r recipe) fill(ordered []Clip) (picked map[string]bool, short map[Line]int) {
	picked = map[string]bool{}
	short = map[Line]int{LineCommercials: r.lines[LineCommercials], LineOther: r.lines[LineOther]}
	categories, brands := map[string]int{}, map[string]int{}
	for _, c := range ordered {
		line := LineOf(c.Role)
		if short[line] <= 0 ||
			(c.Category != "" && categories[c.Category] >= r.categoryCap) ||
			(c.Brand != "" && brands[c.Brand] >= brandCap) ||
			slices.ContainsFunc(c.Variants, func(v string) bool { return picked[v] }) {
			continue
		}
		picked[c.ID()] = true
		short[line]--
		categories[c.Category]++
		brands[c.Brand]++
	}
	return picked, short
}
