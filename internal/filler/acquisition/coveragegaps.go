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
// gap key their download was recorded with, "" for a download no gap steered.
func NewCoverageGaps(needs []pod.Need, onTheWay map[string]int) CoverageGaps {
	gaps := CoverageGaps{Needs: slices.Clone(needs)}
	// The steered ones first: an unsteered clip then counts toward what they leave.
	unsteered := 0
	for key, n := range onTheWay {
		line, era, ok := parseGapKey(key)
		if !ok {
			unsteered += n
			continue
		}
		for range n {
			gaps.fill(line, func(r pod.EraRange) bool { return covers(r, era) })
		}
	}
	for range unsteered {
		gaps.fillLargest()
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

// Eras are the short years, merged. A need that takes any era adds none.
func (g CoverageGaps) Eras() []pod.EraRange {
	var eras []pod.EraRange
	for _, need := range g.Needs {
		if !need.Era.Any() {
			eras = append(eras, need.Era)
		}
	}
	return pod.NormalizeEraWindows(eras)
}

// wants reports whether an item could count toward a need, going by what its listing states: the
// line of its stated role, a commercial when it states none, and a year inside the need's era or no
// year. A hit of a station search is wanted for any line, since the search is what vouches for it.
func (g CoverageGaps) wants(c Candidate) bool {
	lines := statedLines(c)
	if len(lines) == 0 {
		lines = []pod.Line{pod.LineCommercials}
	}
	station := g.stationHit(c)
	return slices.ContainsFunc(g.Needs, func(need pod.Need) bool {
		return (station || slices.Contains(lines, need.Line)) && (c.ObservedYear == 0 || need.Era.Contains(c.ObservedYear))
	})
}

func (g CoverageGaps) stationHit(c Candidate) bool {
	return c.StationSearch != "" && slices.Contains(g.Stations, c.StationSearch)
}

// gapFilled returns the key of the gap an item is known to fill: a station search's hit first, then
// a year inside a short era on that line, then a bookend role. Only OBSERVED facts count: an item
// with no observed year fills no era gap, and one with no role token fills only the commercial line,
// because missing metadata never satisfies a target (see AcquisitionIntent).
func (g CoverageGaps) gapFilled(c Candidate) (string, bool) {
	if g.stationHit(c) {
		return StationGapKey(c.StationSearch), true
	}
	lines := statedLines(c)
	if slices.Contains(lines, pod.LineBookends) && slices.ContainsFunc(g.Needs, func(n pod.Need) bool { return n.Line == pod.LineBookends }) {
		for _, role := range observedRoles(c) {
			if pod.LineOf(role) == pod.LineBookends {
				return RoleGapKey(role), true
			}
		}
	}
	if len(lines) == 0 {
		lines = []pod.Line{pod.LineCommercials}
	}
	if c.ObservedYear == 0 {
		return "", false
	}
	// The narrowest era, so a clip on its way counts for every wider need too (NewCoverageGaps).
	var best *pod.Need
	for i, need := range g.Needs {
		if need.Line == pod.LineBookends || need.Era.Any() || !need.Era.Contains(c.ObservedYear) || !slices.Contains(lines, need.Line) {
			continue
		}
		if best == nil || covers(best.Era, need.Era) {
			best = &g.Needs[i]
		}
	}
	if best == nil {
		return "", false
	}
	return EraGapKey(best.Line, best.Era), true
}

// take counts a selected item toward the needs and returns the key of the gap it fills, "" when its
// listing does not say. An item that does not say counts toward the largest need it could be for.
func (g *CoverageGaps) take(c Candidate) string {
	key, ok := g.gapFilled(c)
	if !ok {
		g.fillLargest()
		return ""
	}
	if line, era, parsed := parseGapKey(key); parsed {
		g.fill(line, func(r pod.EraRange) bool {
			return covers(r, era) || (c.ObservedYear > 0 && r.Contains(c.ObservedYear))
		})
	} else {
		g.fillLargest()
	}
	return key
}

// fill counts one clip toward every need of a line whose era it is in, and drops the filled needs.
func (g *CoverageGaps) fill(line pod.Line, in func(pod.EraRange) bool) {
	for i := range g.Needs {
		if g.Needs[i].Line == line && in(g.Needs[i].Era) {
			g.Needs[i].Short--
		}
	}
	g.dropFilled()
}

// fillLargest counts one clip nobody has placed: toward the largest commercial need, since most of
// what a source offers is commercials, else toward the largest of the rest.
func (g *CoverageGaps) fillLargest() {
	best := -1
	for i, need := range g.Needs {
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

// covers reports whether every year of inner is in outer.
func covers(outer, inner pod.EraRange) bool {
	return outer.Any() || (!inner.Any() && (outer.From <= inner.From) && (outer.To == 0 || (inner.To > 0 && inner.To <= outer.To)))
}

// statedLines are the recipe lines an item's stated roles are on, none when it states no role.
func statedLines(c Candidate) []pod.Line {
	var lines []pod.Line
	for _, role := range observedRoles(c) {
		if line := pod.LineOf(role); line != "" {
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

// The gap keys record what an acquisition was for, on its artifact. They are read back to count the
// clips on their way, so a key's form is stored data.
const (
	eraKeyPrefix   = "era:"
	otherKeyPrefix = "other:"
	roleKeyPrefix  = "role:"
)

// RoleGapKey is the stable record of a role gap an acquisition was for: "role:station_id".
func RoleGapKey(role clips.Role) string { return roleKeyPrefix + string(role) }

// StationGapKey is the stable record of a station search an acquisition came from: "station:WPIX".
func StationGapKey(callSign string) string { return "station:" + callSign }

// EraGapKey is the stable record of the recipe line and era an acquisition was for:
// "era:1990-1999" for commercials (#749) and "other:1990-1999" for other break material. An open end
// is left empty ("era:2005-"), and any era is "", which is never a gap of its own.
func EraGapKey(line pod.Line, r pod.EraRange) string {
	if r.Any() {
		return ""
	}
	key := eraKeyPrefix
	if line == pod.LineOther {
		key = otherKeyPrefix
	}
	if r.From > 0 {
		key += strconv.Itoa(r.From)
	}
	key += "-"
	if r.To > 0 {
		key += strconv.Itoa(r.To)
	}
	return key
}

// parseGapKey reads a key back into the line and era it was for. A station key and "" name neither.
func parseGapKey(key string) (pod.Line, pod.EraRange, bool) {
	if role, ok := strings.CutPrefix(key, roleKeyPrefix); ok {
		line := pod.LineOf(clips.Role(role))
		return line, pod.EraRange{}, line == pod.LineBookends
	}
	line, span := pod.LineCommercials, ""
	if rest, ok := strings.CutPrefix(key, eraKeyPrefix); ok {
		span = rest
	} else if rest, ok := strings.CutPrefix(key, otherKeyPrefix); ok {
		line, span = pod.LineOther, rest
	}
	from, to, ok := strings.Cut(span, "-")
	if !ok {
		return "", pod.EraRange{}, false
	}
	var r pod.EraRange
	r.From, _ = strconv.Atoi(from)
	r.To, _ = strconv.Atoi(to)
	return line, r, !r.Any()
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
		switch r := need.Era; {
		case r.Any():
		case r.To == 0:
			part += fmt.Sprintf(" from %d onwards", r.From)
		case r.From == 0:
			part += fmt.Sprintf(" from up to %d", r.To)
		case r.From == r.To:
			part += fmt.Sprintf(" from %d", r.From)
		default:
			part += fmt.Sprintf(" from %d-%d", r.From, r.To)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}
