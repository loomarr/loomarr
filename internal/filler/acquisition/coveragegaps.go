package acquisition

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
)

// CoverageGaps are what the live channels' ad sets are short of (#749, #3838 decision 16): the
// recipe lines the catalog and the clips on their way do not fill.
type CoverageGaps struct {
	// Needs are the short lines, each over the years its set airs. None is a met target: an
	// unattended pass has nothing to fetch.
	Needs []pod.Need
	// Stations are the call signs a pass searches each archive source for (#2059 decision 9): those
	// in-radius stations held during the short eras, sorted. They steer where a short pass looks and
	// never make a target unmet: local material is a flavour, not a quota.
	Stations []string
	// Only holds a pass to the needs: an item none of them has room for is passed over instead of
	// ranked last. An unattended pass sets it. The operator's click is a deliberate ask for more, so
	// there the needs only rank.
	Only bool
}

// NewCoverageGaps are the gaps left once the clips on their way arrive. onTheWay counts them by the
// gap key their download was recorded with.
func NewCoverageGaps(needs []pod.Need, onTheWay map[string]int) CoverageGaps {
	gaps := CoverageGaps{Needs: slices.Clone(needs)}
	// The dated clips first, then those of a known line, then the rest: the less is known of a clip,
	// the more it counts toward what the others leave.
	undated, unknown := map[pod.Line]int{}, 0
	for key, n := range onTheWay {
		line, year := parseGapKey(key)
		switch {
		case line == "":
			unknown += n
		case year == 0:
			undated[line] += n
		default:
			for range n {
				gaps.fill(func(need pod.Need) bool { return need.Line == line && need.Takes(year) })
			}
		}
	}
	for line, n := range undated {
		for range n {
			gaps.fillLargest(func(need pod.Need) bool { return need.Line == line })
		}
	}
	for range unknown {
		gaps.fillLargest(func(pod.Need) bool { return true })
	}
	return gaps
}

// Met reports whether no set is short of anything.
func (g CoverageGaps) Met() bool { return len(g.Needs) == 0 }

// Short is the most items that could still count toward the needs.
func (g CoverageGaps) Short() int {
	n := 0
	for _, need := range g.Needs {
		n += need.Short
	}
	return n
}

// Eras are the short years, merged. A need that takes any year adds none.
func (g CoverageGaps) Eras() []pod.EraRange {
	var eras []pod.EraRange
	for _, need := range g.Needs {
		eras = append(eras, need.Eras...)
	}
	return pod.NormalizeEraWindows(eras)
}

// mayFill reports whether an item could count toward a need, going by what its listing states: its
// role's line and its year. An item that states no year may be of any. One that states no role is
// taken for a commercial, or for any line when a station search found it, since that search is what
// vouches for it.
func (g CoverageGaps) mayFill(c Candidate, need pod.Need) bool {
	lines := statedLines(c)
	if len(lines) == 0 {
		if !g.stationHit(c) && need.Line != pod.LineCommercials {
			return false
		}
	} else if !slices.Contains(lines, need.Line) {
		return false
	}
	return c.ObservedYear == 0 || need.Takes(c.ObservedYear)
}

// wants reports whether an item could count toward any need.
func (g CoverageGaps) wants(c Candidate) bool {
	return slices.ContainsFunc(g.Needs, func(need pod.Need) bool { return g.mayFill(c, need) })
}

func (g CoverageGaps) stationHit(c Candidate) bool {
	return c.StationSearch != "" && slices.Contains(g.Stations, c.StationSearch)
}

// knownToFill reports whether an item's listing vouches that it fills a need: a station search found
// it, it states a year some need takes, or it states a bookend role. Missing metadata never satisfies
// a target (see AcquisitionIntent), so an undated commercial is wanted but not known to fill.
func (g CoverageGaps) knownToFill(c Candidate) bool {
	return slices.ContainsFunc(g.Needs, func(need pod.Need) bool {
		return g.mayFill(c, need) && (c.ObservedYear > 0 || g.stationHit(c) || need.Line == pod.LineBookends)
	})
}

// take counts a selected item toward the needs it may fill. One whose line and year are both known
// counts for every need that takes them; any other counts once, for the largest.
func (g *CoverageGaps) take(c Candidate) {
	mayFill := func(need pod.Need) bool { return g.mayFill(c, need) }
	if lines := statedLines(c); c.ObservedYear > 0 && (len(lines) == 1 || (len(lines) == 0 && !g.stationHit(c))) {
		g.fill(mayFill)
	} else {
		g.fillLargest(mayFill)
	}
}

// keyOf is the gap key to record on an item's download: the line and year its listing states, whether
// or not a need takes them, since that is what the clip will be. The station search that found it is
// recorded only for an item that states no role.
func (g CoverageGaps) keyOf(c Candidate) string {
	for _, role := range observedRoles(c) {
		switch line := pod.LineOf(role); line {
		case pod.LineBookends:
			return RoleGapKey(role)
		case pod.LineCommercials, pod.LineOther:
			return EraGapKey(line, c.ObservedYear)
		}
	}
	if g.stationHit(c) {
		return StationGapKey(c.StationSearch)
	}
	return EraGapKey(pod.LineCommercials, c.ObservedYear)
}

// fill counts one clip toward every need that takes it, and drops the filled needs.
func (g *CoverageGaps) fill(takes func(pod.Need) bool) {
	for i, need := range g.Needs {
		if takes(need) {
			g.Needs[i].Short--
		}
	}
	g.dropFilled()
}

// fillLargest counts one clip toward a single need among those that may take it: the largest of the
// commercial ones, since most of what a source offers is commercials, else the largest of the rest.
func (g *CoverageGaps) fillLargest(mayTake func(pod.Need) bool) {
	best := -1
	for i, need := range g.Needs {
		if !mayTake(need) {
			continue
		}
		if best < 0 {
			best = i
			continue
		}
		was := g.Needs[best]
		if ads, wasAds := need.Line == pod.LineCommercials, was.Line == pod.LineCommercials; ads != wasAds {
			if ads {
				best = i
			}
		} else if need.Short > was.Short {
			best = i
		}
	}
	if best >= 0 {
		g.Needs[best].Short--
		g.dropFilled()
	}
}

func (g *CoverageGaps) dropFilled() {
	g.Needs = slices.DeleteFunc(g.Needs, func(n pod.Need) bool { return n.Short <= 0 })
}

// statedLines are the recipe lines an item's stated roles are on, none when it states no role.
func statedLines(c Candidate) []pod.Line {
	var lines []pod.Line
	for _, role := range observedRoles(c) {
		if line := pod.LineOf(role); line != "" && !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	return lines
}

// observedRoles are the provider's observed roles or, failing those, the explicit role token in
// the item's title: the same clips.RoleFromName rule intake applies to the downloaded file's name, so an
// item steered here as an ident is classified as one on arrival. Ranking evidence only.
func observedRoles(c Candidate) []clips.Role {
	if len(c.ObservedRoles) > 0 {
		return c.ObservedRoles
	}
	if kind := clips.RoleFromName(c.Title); kind != clips.Unclassified {
		return []clips.Role{kind}
	}
	return nil
}

// The gap keys record which coverage gap an acquisition is for, on its artifact. They are read back to
// count the clips on their way, so a key's form is stored data.
const (
	eraKeyPrefix     = "era:"
	otherKeyPrefix   = "other:"
	roleKeyPrefix    = "role:"
	stationKeyPrefix = "station:"
	undatedKey       = "undated"
)

// RoleGapKey is the stable record of a role gap an acquisition was for: "role:station_id".
func RoleGapKey(role clips.Role) string { return roleKeyPrefix + string(role) }

// StationGapKey is the stable record of a station search an acquisition came from: "station:WPIX".
func StationGapKey(callSign string) string { return stationKeyPrefix + callSign }

// EraGapKey is the stable record of the recipe line an acquisition was for and the year its listing
// states: "era:1994" for a commercial (#749), "other:1994" for other break material and
// "other:undated" when that states no year. An undated commercial is "", since it says nothing a gap
// could be known by. The year rather than the need's era, since the needs a clip fills are looked up afresh
// while it is on its way.
func EraGapKey(line pod.Line, year int) string {
	switch {
	case line == pod.LineOther && year == 0:
		return otherKeyPrefix + undatedKey
	case line == pod.LineOther:
		return otherKeyPrefix + strconv.Itoa(year)
	case year == 0:
		return ""
	default:
		return eraKeyPrefix + strconv.Itoa(year)
	}
}

// parseGapKey reads a key back into the line it was for and the listing's year, 0 when that is not
// known. A station key names no line, "", since its search vouches for any.
func parseGapKey(key string) (pod.Line, int) {
	if strings.HasPrefix(key, stationKeyPrefix) {
		return "", 0
	}
	if role, ok := strings.CutPrefix(key, roleKeyPrefix); ok {
		return pod.LineOf(clips.Role(role)), 0
	}
	line, stated := pod.LineCommercials, strings.TrimPrefix(key, eraKeyPrefix)
	if other, ok := strings.CutPrefix(key, otherKeyPrefix); ok {
		line, stated = pod.LineOther, other
	}
	year, _ := strconv.Atoi(stated)
	return line, max(year, 0)
}

// formatNeeds renders the short lines for a reason: "12 commercials from 1990-1999, 6 bookends".
func formatNeeds(needs []pod.Need) string {
	parts := make([]string, 0, len(needs))
	for _, need := range needs {
		what := string(need.Line)
		if need.Line == pod.LineOther {
			what = "public-service spots, promos or interstitials"
		}
		part := fmt.Sprintf("%d %s", need.Short, what)
		if len(need.Eras) > 0 {
			eras := make([]string, len(need.Eras))
			for i, r := range need.Eras {
				eras[i] = formatEra(r)
			}
			part += " from " + strings.Join(eras, " and ")
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}

func formatEra(r pod.EraRange) string {
	switch {
	case r.To == 0:
		return fmt.Sprintf("%d onwards", r.From)
	case r.From == 0:
		return fmt.Sprintf("up to %d", r.To)
	case r.From == r.To:
		return strconv.Itoa(r.From)
	default:
		return fmt.Sprintf("%d-%d", r.From, r.To)
	}
}
