package routine

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"testing"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/filler/station"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
)

// A curated source names stations by hand, so a typo would switch it on for nobody. Every id must be
// in the newest shipped directory and in the source's country.
func TestShippedCuratedStationsAreInTheShippedDirectory(t *testing.T) {
	revisions := station.SeedRevisions()
	stations, err := revisions[len(revisions)-1].Load()
	if err != nil {
		t.Fatal(err)
	}
	directory := station.NewDirectory(stations)
	list, err := filler.CuratedSources()
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range list.Sources {
		for _, id := range src.Stations {
			station, ok := directory.Station(id)
			if !ok {
				t.Errorf("%s: station %s is not in the shipped directory", src.Label, id)
			} else if station.Country != src.Country {
				t.Errorf("%s: station %s is in %s, the source in %q", src.Label, id, station.Country, src.Country)
			}
		}
	}
}

type switchFake struct {
	retirementFake
	near, suited map[string]bool
	calls        int
}

func (f *switchFake) SwitchCuratedSources(_ context.Context, near, suited map[string]bool) (on, off []string, err error) {
	f.near, f.suited, f.calls = near, suited, f.calls+1
	return nil, nil, nil
}

// A pass switches for the stations near every place and the sources that suit the channels. When it
// can't tell which suit, it switches nothing, rather than switching the ones that are on back off.
func TestCuratedSourcesSwitchOnlyOnACompleteAnswer(t *testing.T) {
	store := &switchFake{retirementFake: retirementFake{channels: []channelstore.Channel{channelAt("US", "lakeside")}}}
	suited, unreadable := map[string]bool{"archive:nineties_ads": true}, error(nil)
	curated := NewCuratedSources(store, retirementPolicy("US"),
		func(context.Context) (map[string]bool, error) { return suited, unreadable }, slog.New(slog.DiscardHandler))
	curated.Run(t.Context())
	if !maps.Equal(store.near, map[string]bool{"fcc:1": true, "fcc:3": true}) || !maps.Equal(store.suited, suited) {
		t.Fatalf("switched for %v and %v, want both places' stations and the suited source", store.near, store.suited)
	}
	unreadable = errors.New("channels unreadable")
	if curated.Run(t.Context()); store.calls != 1 {
		t.Fatalf("switched %d times, want no switch without knowing what suits", store.calls)
	}
}

type fixedDirectory struct{ *station.Directory }

func (d fixedDirectory) Get(context.Context) (*station.Directory, error) {
	return d.Directory, nil
}

// The open-search gate admits a title naming a station near some current place, held on the
// title's date (#2059 decision 11). Invented stations: fcc:1 near "harbor" was WAAA until
// 1987-04-29 and WBBB after; fcc:3 near a channel's "lakeside" is WCCC; fcc:9 is WZZZ, near nothing.
func TestOpenSearchGateAdmitsTheStationsNearEveryPlace(t *testing.T) {
	directory := station.NewDirectory([]station.Station{
		{ID: "fcc:1", Country: "US", CallSigns: []station.CallSign{
			{Sign: "WAAA", To: "1987-04-29"}, {Sign: "WBBB", From: "1987-04-29"}}},
		{ID: "fcc:3", Country: "US", CallSigns: []station.CallSign{{Sign: "WCCC"}}},
		{ID: "fcc:9", Country: "US", CallSigns: []station.CallSign{{Sign: "WZZZ"}}},
	})
	search := OpenArchiveSearch{
		channels: &retirementFake{channels: []channelstore.Channel{channelAt("US", "lakeside")}},
		policy:   retirementPolicy("US"), stations: fixedDirectory{directory},
		languages: func(context.Context) (string, error) { return "en", nil },
	}
	gate, err := search.Gate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	eras := []pod.EraRange{{From: 1980, To: 1999}}
	for title, want := range map[string]string{
		"WAAA-TV station ID 1984": "WAAA",
		"WBBB-TV station ID 1990": "WBBB",
		"WCCC-TV news open 1992":  "WCCC",
		"WBBB-TV station ID 1984": "",
		"WZZZ-TV station ID 1984": "",
		"Fizzwell Cola ad, 1984":  "",
	} {
		if got, _ := gate.Admit(source.Item{Title: title}, eras); got != want {
			t.Errorf("%q admitted by %q, want %q", title, got, want)
		}
	}
}

// Invented stations: fcc:1 was WAAA until 1987-04-29 and WBBB after; fcc:2 has always been WCCC;
// fcc:3 is out of reach.
func TestNearbyCallSignsAreThoseHeldDuringTheEraGaps(t *testing.T) {
	directory := station.NewDirectory([]station.Station{
		{ID: "fcc:1", Country: "US", CallSigns: []station.CallSign{
			{Sign: "WAAA", To: "1987-04-29"}, {Sign: "WBBB", From: "1987-04-29"}}},
		{ID: "fcc:2", Country: "US", CallSigns: []station.CallSign{{Sign: "WCCC"}}},
		{ID: "fcc:3", Country: "US", CallSigns: []station.CallSign{{Sign: "WDDD"}}},
	})
	near := map[string]bool{"fcc:1": true, "fcc:2": true, "fcc:404": true}
	for _, c := range []struct {
		name string
		eras []pod.EraRange
		want []string
	}{
		{"before the change", []pod.EraRange{{From: 1980, To: 1986}}, []string{"WAAA", "WCCC"}},
		{"after it", []pod.EraRange{{From: 1990, To: 1999}}, []string{"WBBB", "WCCC"}},
		{"across it", []pod.EraRange{{From: 1985, To: 1989}}, []string{"WAAA", "WBBB", "WCCC"}},
		{"no era gap", nil, []string{"WAAA", "WBBB", "WCCC"}},
	} {
		if got := NearbyCallSigns(near, c.eras, directory); !slices.Equal(got, c.want) {
			t.Errorf("%s: call signs %v, want %v", c.name, got, c.want)
		}
	}
}
