package pod

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/language"
)

// An ad set is the ads the channels of one decade, audience, place and language share (#3838
// decision 1). Targets are per set, so a hundred channels of ten kinds need ten sets of ads. A
// channel spanning several decades draws on each decade's set.

// adSet is one set: what may be in it, its target, and the clips that fill it.
type adSet struct {
	w       Window // matches the clips the set holds; it names no channel, network, pin or exclusion
	want    int
	recipe  recipe
	draws   []*channelDraw
	picks   map[string]bool // the clips that count toward the recipe
	short   map[Line]int    // what the recipe lacks, by line
	due     map[Line]int    // how many of picks are worn, and want a fresh one in their stead, by line
	members []Clip          // everything the set could air, worn clips last, then least aired first
}

// channelDraw is one channel and the sets it draws on.
type channelDraw struct {
	w     Window
	split decadeSplit
	need  int // the clips it needs from its sets together
	sets  []*adSet
	// networkUnsettled is Selection.NetworkUnsettled, for StandingFor.
	networkUnsettled bool
}

// adSets sorts the channels into the sets they draw on, sizes each set by the largest target any of
// its channels gives it, and fills each recipe from the catalog. What fetching is short of
// (NeedsFor) and what a full budget keeps (StandingFor) both come from here, so neither can undo the
// other.
//
// A set counts a worn clip (#5154) only where it has nothing fresher, so it is never short for having
// aired what it holds.
func (a *Adapter) adSets(catalog []Clip, channels []PoolChannel, airings []clips.Airing, turnover clips.Turnover, spacing time.Duration, now time.Time) ([]*channelDraw, []*adSet) {
	pol := a.pol()
	played := timesAired(airings)
	draws := make([]*channelDraw, len(channels))
	splits := make(map[string]decadeSplit, len(channels))
	for i, ch := range channels {
		w := a.fitWindow(ch.ChannelID, ch.Selection, now)
		draws[i] = &channelDraw{w: w, split: splitDecades(w.eraWindows(), ch.Years, now.Year()),
			networkUnsettled: ch.Selection.NetworkUnsettled}
		splits[ch.ChannelID] = draws[i].split
	}
	targets := sizePool(airings, splits, spacing, now)
	wears := func(c Clip) int {
		if turnover.Worn[c.ID()] {
			return 1
		}
		return 0
	}

	var sets []*adSet
	byKey := map[string]*adSet{}
	for _, d := range draws {
		wants := targets.perDecade(d.split)
		for _, decade := range d.split.decades() {
			want := wants[decade]
			if want == 0 {
				continue
			}
			w := setWindow(d.w, decade)
			key := setKey(w, pol)
			set := byKey[key]
			if set == nil {
				set = &adSet{w: w}
				byKey[key] = set
				sets = append(sets, set)
			}
			set.want = max(set.want, want)
			set.draws = append(set.draws, d)
			d.sets = append(d.sets, set)
			d.need += want
		}
	}
	for _, set := range sets {
		for _, c := range catalog {
			// A holiday clip stays out of the count: it airs a few weeks a year, and a set that
			// counted it would be short again when the holiday is over.
			if seasonal, _ := seasonOf(c, set.w.Season); seasonal || set.excludes(c.ID()) {
				continue
			}
			if FitFor(c, set.w, pol).Level == MatchExact {
				set.members = append(set.members, c)
			}
		}
		slices.SortFunc(set.members, func(x, y Clip) int {
			return cmp.Or(cmp.Compare(wears(x), wears(y)), cmp.Compare(played[x.ID()], played[y.ID()]), cmp.Compare(x.ID(), y.ID()))
		})
		set.recipe = recipeFor(set.want, set.w.Roles, set.w.Categories)
		set.picks, set.short = set.recipe.fill(set.members)
		set.due = set.wornPicks(turnover)
	}
	return draws, sets
}

// setWindow is a channel's window narrowed to one decade, with everything that is the channel's own
// left out: its pins and exclusions are about its breaks, not about what the set holds. Its network is
// its own too, so a set counts no network's pieces: the channels sharing it can be on several
// networks, and the set holds what all of them can air.
func setWindow(w Window, decade int) Window {
	w.ChannelID, w.Pinned, w.Excluded, w.Network = "", nil, nil, ""
	if decade == anyEra {
		return w
	}
	w.EraWindows = withinDecade(w.eraWindows(), decade)
	w.Era = EraRange{}
	return w
}

// setKey is what makes two channels share a set.
func setKey(w Window, pol Policy) string {
	roles := make([]string, 0, len(w.Roles))
	for _, r := range admittedRoles(w.Roles) {
		roles = append(roles, string(r))
	}
	slices.Sort(roles)
	categories := slices.Sorted(slices.Values(w.Categories))
	area := effectiveGeography(w.Geography, pol.Geography)
	return strings.Join([]string{
		fmt.Sprint(w.eraWindows()), string(w.Audience), area.Country, area.Place, language.Normalize(commercialLanguage(w, pol)),
		strings.Join(slices.Compact(roles), ","), strings.Join(slices.Compact(categories), ","),
	}, "|")
}

// excludes reports a clip every channel of the set has excluded, which the set cannot air.
func (s *adSet) excludes(hash string) bool {
	return !slices.ContainsFunc(s.draws, func(d *channelDraw) bool { return !slices.Contains(d.w.Excluded, hash) })
}

// NeedsFor reads what the channels' sets lack over one catalog load, largest shortage first: each
// line of each set's recipe over the years the set airs, then the bookends of the channel with the
// fewest. A worn clip a set still counts is one it needs a replacement for, so it is lacking too.
// Bookends never wear: a channel airs its few at every break, and an ident is part of its look.
//
// Sets that differ only in audience, category or place within a country become one need, the largest
// of theirs: a listing says nothing of audience, and the kids' ads a kids set takes count for the
// family set too.
func (a *Adapter) NeedsFor(ctx context.Context, channels []PoolChannel, airings []clips.Airing, turnover clips.Turnover, spacing time.Duration, now time.Time) ([]Need, error) {
	if len(channels) == 0 {
		return nil, nil
	}
	catalog, err := a.catalog.AllClips(ctx)
	if err != nil {
		return nil, err
	}
	draws, sets := a.adSets(catalog, channels, airings, turnover, spacing, now)
	pol := a.pol()
	var needs []Need
	add := func(line Line, eras []EraRange, w Window, lacking, due int) {
		if lacking+due <= 0 {
			return
		}
		need := Need{Line: line, Roles: lineRoles(line, w.Roles), Eras: eras, Language: commercialLanguage(w, pol), Short: lacking + due, Due: due,
			LocalNews: line == LineOther && slices.Contains(admittedRoles(w.Roles), StationID) && len(pol.area(w.Geography).Stations) > 0}
		need.Countries = airedCountries(w, pol)
		same := slices.IndexFunc(needs, need.sameClips)
		if same < 0 {
			needs = append(needs, need)
			return
		}
		lacking = max(lacking, needs[same].Short-needs[same].Due)
		needs[same].Short = max(needs[same].Short, need.Short)
		needs[same].Due = needs[same].Short - lacking
	}
	for _, set := range sets {
		eras := set.w.eraWindows()
		if slices.ContainsFunc(eras, EraRange.Any) {
			eras = nil
		}
		for line, short := range set.short {
			add(line, eras, set.w, short, set.due[line])
		}
	}
	for _, d := range draws {
		add(LineBookends, nil, d.w, a.bookendsShort(catalog, d.w), 0)
	}
	slices.SortFunc(needs, func(x, y Need) int {
		return cmp.Or(cmp.Compare(y.Short, x.Short), slices.CompareFunc(x.Eras, y.Eras, func(a, b EraRange) int {
			return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
		}), cmp.Compare(x.Line, y.Line), slices.Compare(x.Roles, y.Roles), slices.Compare(x.Countries, y.Countries),
			cmp.Compare(x.Language, y.Language))
	})
	return needs, nil
}

// ClipsFor is the most clips the channels' sets and bookends take when nothing is missing, and the
// holiday ads the channels keep. Channels that share a set count it once. A library can meet every
// target with fewer, since one clip can count for several sets, as a kids' ad does for the family set
// of its decade.
//
// Of the holiday ads only those the catalog holds count: nothing seeks them, so room for the ones it
// lacks would stay empty.
func (a *Adapter) ClipsFor(ctx context.Context, channels []PoolChannel, airings []clips.Airing, spacing time.Duration, now time.Time) (int, error) {
	if len(channels) == 0 {
		return 0, nil
	}
	catalog, err := a.catalog.AllClips(ctx)
	if err != nil {
		return 0, err
	}
	// An empty catalog is short of all the sets take.
	draws, sets := a.adSets(nil, channels, airings, clips.Turnover{}, spacing, now)
	total := len(holidayAdsKept(catalog, draws, a.pol()))
	for _, set := range sets {
		for _, short := range set.short {
			total += short
		}
	}
	for _, d := range draws {
		total += a.bookendsShort(nil, d.w)
	}
	return total, nil
}

// airedCountries is the countries whose ads a channel airs, its own first. Nil is any: neither it nor
// the household has a country.
func airedCountries(w Window, pol Policy) []string {
	area := effectiveGeography(w.Geography, pol.Geography)
	if area.Country == "" {
		return nil
	}
	return append([]string{area.Country}, fallbackCountries(area.Fallback, area.Country)...)
}

// AirsAny reports whether some channel airs ads of these years and this country, so a source of
// them is worth switching on (#5142). A zero year is unbounded and an empty country is unknown,
// which suits any channel. It reads the channels' selections alone, not what their sets are short
// of: the answer changes when a channel does, not each time an ad arrives.
//
// ⚠ The household's own countries bound it too. Nothing is fetched before the household has a
// country, or from a source of any but its own and its fallbacks, whatever one channel airs.
func (a *Adapter) AirsAny(channels []PoolChannel, years EraRange, country string) bool {
	pol := a.pol()
	airs := func(w Window) bool {
		countries := airedCountries(w, pol)
		return len(countries) > 0 && (country == "" || slices.Contains(countries, country))
	}
	return airs(Window{}) && slices.ContainsFunc(channels, func(ch PoolChannel) bool {
		w := a.fitWindow(ch.ChannelID, ch.Selection, time.Time{})
		return slices.ContainsFunc(w.eraWindows(), years.Overlaps) && airs(w)
	})
}

// bookendsShort is how many bumpers and station IDs a channel lacks. One that airs neither role
// lacks none.
func (a *Adapter) bookendsShort(catalog []Clip, w Window) int {
	if !slices.ContainsFunc(admittedRoles(w.Roles), func(r Role) bool { return LineOf(r) == LineBookends }) {
		return 0
	}
	pol, have := a.pol(), 0
	for _, c := range catalog {
		if seasonal, _ := seasonOf(c, w.Season); !seasonal && c.IsBumper() && FitFor(c, w, pol).Reason == "" {
			have++
		}
	}
	return max(BookendsPerChannel-have, 0)
}

// timesAired counts each clip's airings across the household.
func timesAired(airings []clips.Airing) map[string]int {
	played := map[string]int{}
	for _, airing := range airings {
		played[airing.ClipHash]++
	}
	return played
}
