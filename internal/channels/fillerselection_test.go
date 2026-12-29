package channels_test

import (
	"testing"

	"github.com/loomarr/loomarr/internal/channels"
	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
)

// The three states of a filler era (§10, V51f), and the reason the middle one had to exist.
//
// ⚠ **"Unset" and "any" were the same value, so one of them was unreachable.** The scope default
// keyed off `sel.Era == 0`, which is what a cleared field and a deliberate "draw from everything"
// both look like — so clearing the field re-inherited the channel's programming era on the very
// next derivation, and a channel with a scope era had no way to say "any". Presence is now the
// opt-in: an absent range inherits, a PRESENT one is the operator's answer even when it is empty.
func TestSelectionFrom_EraHasThreeStates(t *testing.T) {
	scope := schedule.Range{From: 1990, To: 1999}

	for _, tc := range []struct {
		name string
		sel  *schedule.FillerSelection
		want pod.EraRange
	}{
		{
			name: "no filler selection at all inherits the channel's era",
			sel:  nil,
			want: pod.EraRange{From: 1990, To: 1999},
		},
		{
			name: "an unset era inherits the channel's era",
			sel:  &schedule.FillerSelection{Audience: "kids"},
			want: pod.EraRange{From: 1990, To: 1999},
		},
		{
			// The state that did not exist before V51f.
			name: "a present but empty range means ANY era, and does NOT re-inherit",
			sel:  &schedule.FillerSelection{Era: &schedule.Range{}},
			want: pod.EraRange{},
		},
		{
			name: "a set range wins over the channel's era",
			sel:  &schedule.FillerSelection{Era: &schedule.Range{From: 1975, To: 1985}},
			want: pod.EraRange{From: 1975, To: 1985},
		},
		{
			// ⚠ Both bounds, which is the whole defect: `To` was rendered, typed, canonicalised
			// and inverted-range-validated, then dropped on the floor by every consumer.
			name: "an open-ended range keeps its one bound",
			sel:  &schedule.FillerSelection{Era: &schedule.Range{From: 1980}},
			want: pod.EraRange{From: 1980},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := channels.SelectionFrom(tc.sel, schedule.ScopePolicy{Dates: schedule.EraDates(scope)}, schedule.DerivedFiller{}).Era
			if got != tc.want {
				t.Errorf("era = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A channel with no programming era of its own has nothing to inherit, so an unset filler era is
// simply "any" — the additive default an empty policy has always promised.
func TestSelectionFrom_NoScopeEraLeavesTheRangeOpen(t *testing.T) {
	if got := channels.SelectionFrom(nil, schedule.ScopePolicy{}, schedule.DerivedFiller{}).Era; !got.Any() {
		t.Errorf("era = %+v, want the open range", got)
	}
}

// A channel whose operator set no filler answer takes its audience and era from its programming
// (#1449): a kids-rated lineup must reach the ladder as `kids`, not as the open general pool.
func TestSelectionForChannel_DerivesAudienceAndEraFromLineup(t *testing.T) {
	kidsLineup := []schedule.LineupEntry{
		{OfficialRating: "TV-Y7", Year: 1994}, {OfficialRating: "TV-Y", Year: 1998},
	}
	for _, tc := range []struct {
		name         string
		filler       *schedule.FillerSelection
		wantAudience clips.Audience
		wantEra      pod.EraRange
	}{
		{"no filler policy derives", nil, clips.Kids, pod.EraRange{From: 1994, To: 1998}},
		{"an empty filler policy derives", &schedule.FillerSelection{}, clips.Kids, pod.EraRange{From: 1994, To: 1998}},
		{
			"an explicit audience wins over derivation",
			&schedule.FillerSelection{Audience: "general"}, clips.General, pod.EraRange{From: 1994, To: 1998},
		},
		{
			"an explicit any-era wins over derivation",
			&schedule.FillerSelection{Era: &schedule.Range{}}, clips.Kids, pod.EraRange{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := channelstore.Channel{Lineup: kidsLineup}
			ch.Policy.Filler = tc.filler
			got := channels.SelectionForChannel(ch)
			if got.Audience != tc.wantAudience || got.Era != tc.wantEra {
				t.Errorf("audience=%q era=%+v, want %q %+v", got.Audience, got.Era, tc.wantAudience, tc.wantEra)
			}
		})
	}
}

// A channel's network is what its lineup aired on, whatever filler answers its operator gave
// (#4432): there is no setting for it.
func TestSelectionForChannel_NetworkIsTheLineups(t *testing.T) {
	ch := channelstore.Channel{Lineup: []schedule.LineupEntry{{Networks: []string{"Kestrel"}}, {Networks: []string{"Kestrel"}}, {}}}
	ch.Policy.Filler = &schedule.FillerSelection{Audience: "general"}
	if got := channels.SelectionForChannel(ch); got.Network != "KESTREL" || got.NetworkUnsettled {
		t.Errorf("network = %q, unsettled %v; want KESTREL, settled", got.Network, got.NetworkUnsettled)
	}
	for _, key := range []provision.Key{"series:tvdb:90000001", "series:tvdb:90000002", "series:tvdb:90000003"} {
		ch.Lineup = append(ch.Lineup, schedule.LineupEntry{Key: key})
	}
	if got := channels.SelectionForChannel(ch); got.Network != "KESTREL" || !got.NetworkUnsettled {
		t.Errorf("network = %q, unsettled %v; want KESTREL, unsettled by three series with none on record", got.Network, got.NetworkUnsettled)
	}
}

func TestSelectionForChannel_ScopeEraBeatsLineupYears(t *testing.T) {
	ch := channelstore.Channel{Lineup: []schedule.LineupEntry{{Year: 2010}}}
	ch.Policy.Scope.Dates = schedule.EraDates(schedule.Range{From: 1989, To: 1999})
	if got := channels.SelectionForChannel(ch).Era; got != (pod.EraRange{From: 1989, To: 1999}) {
		t.Errorf("era = %+v, want the scope era", got)
	}
}

// #2030 decisions 12 and 16: a channel's commercial language and location are its own filler
// settings. Japanese audio does not make Japanese commercials, and nothing about the shows sets a
// location, so an unset channel inherits the household's at assembly.
func TestSelectionForChannel_LanguageAndLocationAreNeverInferred(t *testing.T) {
	ch := channelstore.Channel{Lineup: []schedule.LineupEntry{{OfficialRating: "TV-14", Year: 1999}}}
	ch.Policy.Playout = &schedule.PlayoutPolicy{AudioLanguage: "jpn"}
	if got := channels.SelectionForChannel(ch); got.Language != "" || got.Geography != (pod.Geography{}) {
		t.Errorf("inferred language=%q geography=%+v, want neither", got.Language, got.Geography)
	}

	ch.Policy.Filler = &schedule.FillerSelection{Language: "spa", Geography: &schedule.FillerGeography{Country: "gb"}}
	got := channels.SelectionForChannel(ch)
	if got.Language != "es" || got.Geography != (pod.Geography{Country: "GB"}) {
		t.Errorf("language=%q geography=%+v, want es and GB", got.Language, got.Geography)
	}
}
