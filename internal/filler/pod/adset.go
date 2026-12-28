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
	w       Window // matches the clips the set holds; it names no channel, pin or exclusion
	want    int
	draws   []*channelDraw
	picks   map[string]bool // the clips that count toward the recipe
	short   map[Line]int    // what the recipe lacks, by line
	members []Clip          // everything the set could air, least aired first
}

// channelDraw is one channel and the sets it draws on.
type channelDraw struct {
	w     Window
	split decadeSplit
	need  int // the clips it needs from its sets together
	sets  []*adSet
}

// adSets sorts the channels into the sets they draw on, sizes each set by the largest target any of
// its channels gives it, and fills each recipe from the catalog. What fetching is short of
// (NeedsFor) and what a full budget keeps (StandingFor) both come from here, so neither can undo the
// other.
func (a *Adapter) adSets(catalog []Clip, channels []PoolChannel, airings []clips.Airing, spacing time.Duration, now time.Time) ([]*channelDraw, []*adSet) {
	pol := a.pol()
	played := timesAired(airings)
	draws := make([]*channelDraw, len(channels))
	splits := make(map[string]decadeSplit, len(channels))
	for i, ch := range channels {
		w := a.fitWindow(ch.ChannelID, ch.Selection, now)
		draws[i] = &channelDraw{w: w, split: splitDecades(w.eraWindows(), ch.Years, now.Year())}
		splits[ch.ChannelID] = draws[i].split
	}
	targets := sizePool(airings, splits, spacing, now)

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
			return cmp.Or(cmp.Compare(played[x.ID()], played[y.ID()]), cmp.Compare(x.ID(), y.ID()))
		})
		set.picks, set.short = recipeFor(set.want, set.w.Roles, set.w.Categories).fill(set.members)
	}
	return draws, sets
}

// setWindow is a channel's window narrowed to one decade, with everything that is the channel's own
// left out: its pins and exclusions are about its breaks, not about what the set holds.
func setWindow(w Window, decade int) Window {
	w.ChannelID, w.Pinned, w.Excluded = "", nil, nil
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
// fewest. Sets that share their years and differ in audience, place or language become one need, the
// largest of theirs: a listing says nothing of audience, and the kids' ads a kids set takes count for
// the family set too.
func (a *Adapter) NeedsFor(ctx context.Context, channels []PoolChannel, airings []clips.Airing, spacing time.Duration, now time.Time) ([]Need, error) {
	if len(channels) == 0 {
		return nil, nil
	}
	catalog, err := a.catalog.AllClips(ctx)
	if err != nil {
		return nil, err
	}
	draws, sets := a.adSets(catalog, channels, airings, spacing, now)
	most := map[Need]int{}
	add := func(line Line, era EraRange, short int) {
		if short > 0 {
			key := Need{Line: line, Era: era}
			most[key] = max(most[key], short)
		}
	}
	for _, set := range sets {
		for line, short := range set.short {
			add(line, spanOf(set.w.eraWindows()), short)
		}
	}
	for _, d := range draws {
		add(LineBookends, EraRange{}, a.bookendsShort(catalog, d.w))
	}
	needs := make([]Need, 0, len(most))
	for need, short := range most {
		need.Short = short
		needs = append(needs, need)
	}
	slices.SortFunc(needs, func(x, y Need) int {
		return cmp.Or(cmp.Compare(y.Short, x.Short), cmp.Compare(x.Era.From, y.Era.From),
			cmp.Compare(x.Era.To, y.Era.To), cmp.Compare(x.Line, y.Line))
	})
	return needs, nil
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

// spanOf is the one range that covers the windows.
func spanOf(windows []EraRange) EraRange {
	span := windows[0]
	for _, r := range windows[1:] {
		span.From, span.To = min(span.From, r.From), max(span.To, r.To)
	}
	return span
}

// timesAired counts each clip's airings across the household.
func timesAired(airings []clips.Airing) map[string]int {
	played := map[string]int{}
	for _, airing := range airings {
		played[airing.ClipHash]++
	}
	return played
}
