package acquisition

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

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
	// hits and misses are the last ArrivalRest's downloads that might by their listings have been what the
	// sets are short of: those that took a place in one, and those that took none (CountArrivals).
	hits, misses int
}

// CountArrivals takes the downloads of the last ArrivalRest that the catalog took in, by gap key, those
// that took a place in an ad set and those to spare, and counts the ones that might have been what the
// sets are short of. Those a person asked for count as well: they show what the sources have.
func (g *CoverageGaps) CountArrivals(placed, spare map[string]int) {
	count := func(arrivals map[string]int) int {
		sum := 0
		for key, n := range arrivals {
			if slices.ContainsFunc(g.Needs, mayFill(parseGapKey(key))) {
				sum += n
			}
		}
		return sum
	}
	g.hits, g.misses = count(placed), count(spare)
}

// missing is whether what is downloaded for the sets mostly takes no place in them, once there are as
// many such downloads as a check takes. More of the same would come.
func (g CoverageGaps) missing(batch int) bool { return g.misses >= batch && g.misses > g.hits }

// mayFill is whether a clip whose listing gave this role and these years might fill a need.
func mayFill(role clips.Role, era pod.EraRange) func(pod.Need) bool {
	return func(need pod.Need) bool { return (role == "" || takesRole(need, role)) && need.TakesEra(era) }
}

// NewCoverageGaps are the gaps left once the clips on their way arrive. onTheWay counts them by the
// gap key their download was recorded with.
func NewCoverageGaps(needs []pod.Need, onTheWay map[string]int) CoverageGaps {
	gaps := CoverageGaps{Needs: slices.Clone(needs)}
	gaps.countAll(onTheWay)
	gaps.dropFilled()
	return gaps
}

// ArrivalRest is how long a download that took no place in an ad set holds off the next one for a worn
// clip (HoldOff).
const ArrivalRest = 7 * 24 * time.Hour

// HoldOff is the needs less one replacement for a worn clip (Need.Due) for each of the arrivals, the
// downloads of the last ArrivalRest that took no place in an ad set, counted by gap key. A listing says
// little of a clip: an undated ad can turn out to be of any decade, one can be refused, and one can be
// of a category its set has its fifth of. The set holds as many worn clips after such an arrival as
// before, so without the wait another would be fetched at every check. What a set lacks is never held
// off.
func HoldOff(needs []pod.Need, arrivals map[string]int) []pod.Need {
	due := CoverageGaps{Needs: slices.Clone(needs)}
	for i, need := range needs {
		due.Needs[i].Short = need.Due
	}
	due.countAll(arrivals)
	out := slices.Clone(needs)
	for i := range out {
		left := max(due.Needs[i].Short, 0)
		out[i].Short -= out[i].Due - left
		out[i].Due = left
	}
	return slices.DeleteFunc(out, func(n pod.Need) bool { return n.Short <= 0 })
}

// countAll counts clips known only by their gap keys toward the needs. It drops none of them.
func (g *CoverageGaps) countAll(byKey map[string]int) {
	// The dated clips first, then those of a known role, then the rest: the less is known of a clip,
	// the more it counts toward what the others leave.
	unknowns := func(key string) int {
		role, era := parseGapKey(key)
		switch {
		case role == "":
			return 2
		case era.Any():
			return 1
		default:
			return 0
		}
	}
	keys := slices.SortedFunc(maps.Keys(byKey), func(a, b string) int {
		return cmp.Or(cmp.Compare(unknowns(a), unknowns(b)), cmp.Compare(a, b))
	})
	for _, key := range keys {
		role, era := parseGapKey(key)
		for range byKey[key] {
			g.count(role, era, mayFill(role, era))
		}
	}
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
// role, its years, and the country and language it is for. A fact it doesn't state rules nothing out,
// except that an item of no stated role is taken for a commercial, or for any line when a station
// search found it, since that search is what vouches for it. A programme fills nothing.
func (g CoverageGaps) mayFill(c Candidate, need pod.Need) bool {
	if c.Facts.Programme {
		return false
	}
	if role := g.roleOf(c); role != "" && !takesRole(need, role) {
		return false
	}
	var languages []string
	if need.Language != "" {
		languages = []string{need.Language}
	}
	return need.TakesEra(c.Facts.Era) && c.Facts.Suits(need.Countries, languages)
}

// localNews is the role an item of news is taken for when a nearby station's search found it: it counts
// where other news doesn't. Only gap keys and needs know it; the clip is filed as news.
const localNews clips.Role = "local_news"

// programme is the role a programme's gap key names, which no need takes. Only a manual check takes one.
const programme clips.Role = "programme"

// takesRole reports whether a need takes an item of this role.
func takesRole(need pod.Need, role clips.Role) bool {
	if role == localNews {
		return need.LocalNews || need.TakesRole(clips.News)
	}
	return need.TakesRole(role)
}

// wants reports whether an item could count toward any need.
func (g CoverageGaps) wants(c Candidate) bool {
	return slices.ContainsFunc(g.Needs, func(need pod.Need) bool { return g.mayFill(c, need) })
}

func (g CoverageGaps) stationHit(c Candidate) bool {
	return c.StationSearch != "" && slices.Contains(g.Stations, c.StationSearch)
}

// knownToFill reports whether an item's listing vouches that it fills a need: a station search found
// it, or what it states puts it in the need's era. Missing metadata never satisfies a target (see
// AcquisitionIntent), so an undated commercial is wanted but not known to fill, and so is one of a
// decade that is partly outside the era.
func (g CoverageGaps) knownToFill(c Candidate) bool {
	states := !c.Facts.Era.Any() || statedRole(c) != ""
	return slices.ContainsFunc(g.Needs, func(need pod.Need) bool {
		return g.mayFill(c, need) && (g.stationHit(c) || states && need.HoldsEra(c.Facts.Era))
	})
}

// take counts a selected item toward the needs it may fill.
func (g *CoverageGaps) take(c Candidate) {
	g.count(g.roleOf(c), c.Facts.Era, func(need pod.Need) bool { return g.mayFill(c, need) })
	g.dropFilled()
}

// keyOf is the gap key to record on an item's download: the role and years its listing states, whether
// or not a need takes them, since that is what the clip will be. The station search that found it is
// recorded only for an item that states no role.
func (g CoverageGaps) keyOf(c Candidate) string {
	if c.Facts.Programme {
		return RoleGapKey(programme, c.Facts.Era)
	}
	switch role := g.roleOf(c); role {
	case "":
		return StationGapKey(c.StationSearch)
	case clips.Commercial:
		return EraGapKey(c.Facts.Era)
	default:
		return RoleGapKey(role, c.Facts.Era)
	}
}

// count counts one clip toward the needs it may fill: every one it fills whichever of its years it is
// from, else the largest it may turn out to fill. A need that is filled takes no more.
func (g *CoverageGaps) count(role clips.Role, era pod.EraRange, mayFill func(pod.Need) bool) {
	open := func(need pod.Need) bool { return need.Short > 0 && mayFill(need) }
	fills := func(need pod.Need) bool { return role != "" && open(need) && need.HoldsEra(era) }
	if slices.ContainsFunc(g.Needs, fills) {
		g.fill(fills)
	} else {
		g.fillLargest(open)
	}
}

// fill counts one clip toward the needs that take it. A clip is for one place and its listing seldom
// says which, so of needs for different countries or languages it counts only toward those of the
// largest one's.
func (g *CoverageGaps) fill(takes func(pod.Need) bool) {
	var largest pod.Need
	for _, need := range g.Needs {
		if takes(need) && need.Short > largest.Short {
			largest = need
		}
	}
	for i, need := range g.Needs {
		if takes(need) && need.Language == largest.Language && slices.Equal(need.Countries, largest.Countries) {
			g.Needs[i].Short--
		}
	}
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
	}
}

func (g *CoverageGaps) dropFilled() {
	g.Needs = slices.DeleteFunc(g.Needs, func(n pod.Need) bool { return n.Short <= 0 })
	for i, need := range g.Needs {
		g.Needs[i].Due = min(need.Due, need.Short) // what the set lacks is filled first
	}
}

// roleOf is what an item is taken for: the role it states, else a commercial. "" is any role, for an
// item of no stated role that a station search found.
func (g CoverageGaps) roleOf(c Candidate) clips.Role {
	if role := statedRole(c); role == clips.News && g.stationHit(c) {
		return localNews
	} else if role != "" {
		return role
	}
	if g.stationHit(c) {
		return ""
	}
	return clips.Commercial
}

// statedRole is the role the provider observed or, failing that, the one the item's listing states
// (listing.Read), so an item steered here as an ident is filed as one on arrival. "" is none. Evidence
// for a choice only.
func statedRole(c Candidate) clips.Role {
	if len(c.ObservedRoles) > 0 {
		return c.ObservedRoles[0]
	}
	if c.Facts.StatesRole() {
		return c.Facts.Role
	}
	return ""
}

// The gap keys record which coverage gap an acquisition is for, on its artifact. They are read back to
// count the clips on their way, so a key's form is stored data.
const (
	eraKeyPrefix     = "era:"
	roleKeyPrefix    = "role:"
	stationKeyPrefix = "station:"
)

// RoleGapKey is the stable record of an acquisition whose listing states a role other than commercial,
// and its years when it states those: "role:station_id", "role:psa:1994".
func RoleGapKey(role clips.Role, era pod.EraRange) string {
	if era.Any() {
		return roleKeyPrefix + string(role)
	}
	return roleKeyPrefix + string(role) + ":" + formatYears(era)
}

// StationGapKey is the stable record of a station search an acquisition came from: "station:WPIX".
func StationGapKey(callSign string) string { return stationKeyPrefix + callSign }

// EraGapKey is the stable record of a commercial's acquisition by the years its listing states:
// "era:1994" or "era:1990-1999" (#749). An undated one is "", since it says nothing a gap could be known
// by. The listing's years rather than the need's, since the needs a clip fills are looked up afresh
// while it is on its way.
func EraGapKey(era pod.EraRange) string {
	if era.Any() {
		return ""
	}
	return eraKeyPrefix + formatYears(era)
}

func formatYears(era pod.EraRange) string {
	if era.From == era.To {
		return strconv.Itoa(era.From)
	}
	return fmt.Sprintf("%d-%d", era.From, era.To)
}

// parseGapKey reads a key back into the role and years its listing stated, any years when those are not
// known. A station key names no role, "", since its search vouches for any.
func parseGapKey(key string) (clips.Role, pod.EraRange) {
	if strings.HasPrefix(key, stationKeyPrefix) {
		return "", pod.EraRange{}
	}
	role, years := string(clips.Commercial), strings.TrimPrefix(key, eraKeyPrefix)
	if stated, ok := strings.CutPrefix(key, roleKeyPrefix); ok {
		role, years, _ = strings.Cut(stated, ":")
	}
	first, last, ranged := strings.Cut(years, "-")
	if !ranged {
		last = first
	}
	from, fromErr := strconv.Atoi(first)
	to, toErr := strconv.Atoi(last)
	if fromErr != nil || toErr != nil || from <= 0 || to < from {
		return clips.Role(role), pod.EraRange{}
	}
	return clips.Role(role), pod.EraRange{From: from, To: to}
}

// formatNeeds renders the short lines for a reason: "12 commercials from 1990-1999, 6 bookends".
func formatNeeds(needs []pod.Need) string {
	parts := make([]string, 0, len(needs))
	for _, need := range needs {
		what := string(need.Line)
		if len(need.Roles) > 0 {
			names := make([]string, len(need.Roles))
			for i, role := range need.Roles {
				names[i] = strings.ReplaceAll(string(role), "_", " ")
			}
			what = strings.Join(names, " or ") + " clips"
		} else if need.Line == pod.LineOther {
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
		if len(need.Countries) > 0 {
			part += " (" + strings.Join(need.Countries, ", ") + ")"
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
