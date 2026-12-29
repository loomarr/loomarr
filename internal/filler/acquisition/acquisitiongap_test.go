package acquisition_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/source"
)

// #749: acquisition steers toward what the channels' ad sets are short of. For the operator's own
// request that is a ranking which never rejects an item; an unattended pass takes nothing else.

var (
	eighties   = pod.EraRange{From: 1980, To: 1989}
	nineties   = pod.EraRange{From: 1990, To: 1999}
	noughties  = pod.EraRange{From: 2000, To: 2009}
	lateDecade = pod.EraRange{From: 1995, To: 1999}
)

func ads(era pod.EraRange, short int) pod.Need {
	return pod.Need{Line: pod.LineCommercials, Eras: []pod.EraRange{era}, Short: short}
}

func others(era pod.EraRange, short int) pod.Need {
	return pod.Need{Line: pod.LineOther, Eras: []pod.EraRange{era}, Short: short}
}

func bookends(short int) pod.Need { return pod.Need{Line: pod.LineBookends, Short: short} }

func anyEraAds(short int) pod.Need { return pod.Need{Line: pod.LineCommercials, Short: short} }

func sameNeeds(a, b []pod.Need) bool {
	return slices.EqualFunc(a, b, func(x, y pod.Need) bool { return reflect.DeepEqual(x, y) })
}

func gapsOf(needs ...pod.Need) acquisition.CoverageGaps {
	return acquisition.CoverageGaps{Needs: needs}
}

// always answers a pass's coverage read with the same gaps.
func always(gaps acquisition.CoverageGaps) func(context.Context) (acquisition.CoverageGaps, error) {
	return func(context.Context) (acquisition.CoverageGaps, error) { return gaps, nil }
}

func titled(c acquisition.Candidate, title string) acquisition.Candidate {
	c.Title = title
	return c
}

func selectedIDs(plan acquisition.Plan) []string {
	ids := make([]string, 0, len(plan.Selected))
	for _, d := range plan.Selected {
		ids = append(ids, d.Candidate.Identity.RemoteID)
	}
	return ids
}

func TestPlanAcquisitionFor_GapEraOutranksRepresentationQuality(t *testing.T) {
	input := []acquisition.Candidate{
		candidate("a", "modern-hd", 2015, 1080, ""),
		candidate("a", "nineties-sd", 1994, 480, ""),
	}
	plan, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 1}, input, nil, gapsOf(ads(nineties, 5)))
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Selected[0].Candidate.Identity.RemoteID; got != "nineties-sd" {
		t.Fatalf("selected %q, want the gap-era item ahead of the sharper one", got)
	}
	if !strings.Contains(plan.Selected[0].Detail, "coverage gap") {
		t.Fatalf("detail = %q, want the gap named as the reason", plan.Selected[0].Detail)
	}
	if got := plan.Selected[0].Gap; got != "era:1994" {
		t.Fatalf("decision gap = %q, want the gap it was selected for recorded", got)
	}
	// No gaps: the historical quality ranking is unchanged.
	plain, err := acquisition.PlanAcquisition(acquisition.AcquisitionIntent{Count: 1}, input, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.Selected[0].Candidate.Identity.RemoteID; got != "modern-hd" {
		t.Fatalf("unsteered selection = %q, want the HD item", got)
	}
}

func TestPlanAcquisitionFor_AGapAloneNeverRejectsACandidate(t *testing.T) {
	input := []acquisition.Candidate{
		candidate("a", "modern", 2015, 720, ""),
		candidate("a", "undated", 0, 720, ""),
	}
	plan, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 2}, input, nil,
		gapsOf(ads(nineties, 5), bookends(2)))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Selected) != 2 || len(plan.Rejected) != 0 {
		t.Fatalf("selected %d rejected %+v, want both kept: a gap ranks, it does not filter", len(plan.Selected), plan.Rejected)
	}
	// What each will be is recorded all the same, so on its way it is not mistaken for a clip of the
	// nineties.
	onTheWay := map[string]int{}
	for _, d := range plan.Selected {
		onTheWay[d.Gap]++
	}
	if want := map[string]int{"era:2015": 1, "": 1}; !reflect.DeepEqual(onTheWay, want) {
		t.Fatalf("recorded gaps = %v, want %v", onTheWay, want)
	}
	if got := acquisition.NewCoverageGaps([]pod.Need{ads(nineties, 5)}, map[string]int{"era:2015": 1}); got.Short() != 5 {
		t.Fatalf("a 2015 commercial on its way left the nineties %d short, want 5", got.Short())
	}
}

// An unattended plan takes an item while some set has room for what its listing states, and passes
// over the rest however many it may take. An item that states neither a year nor a role may be a
// commercial of any era.
func TestPlanAcquisitionFor_AnUnattendedPlanTakesOnlyWhatASetLacks(t *testing.T) {
	input := []acquisition.Candidate{
		candidate("a", "ad-1994", 1994, 480, ""),
		candidate("a", "ad-1995", 1995, 480, ""),
		candidate("a", "ad-1996", 1996, 480, ""),
		candidate("a", "ad-2015", 2015, 1080, ""),
		candidate("a", "undated", 0, 480, ""),
		titled(candidate("a", "psa-1994", 1994, 480, ""), "Seat belt PSA 1994"),
		titled(candidate("a", "ident", 0, 480, ""), "Local station ID loop"),
	}
	for name, tc := range map[string]struct {
		needs []pod.Need
		want  []string
	}{
		"two commercials of the nineties":   {[]pod.Need{ads(nineties, 2)}, []string{"ad-1994", "ad-1995"}},
		"more than are listed":              {[]pod.Need{ads(nineties, 9)}, []string{"ad-1994", "ad-1995", "ad-1996", "undated"}},
		"an era nothing states":             {[]pod.Need{ads(eighties, 9)}, []string{"undated"}},
		"other break material":              {[]pod.Need{others(nineties, 9)}, []string{"psa-1994"}},
		"bookends":                          {[]pod.Need{bookends(6)}, []string{"ident"}},
		"commercials of any era":            {[]pod.Need{anyEraAds(9)}, []string{"ad-1994", "ad-1995", "ad-1996", "ad-2015", "undated"}},
		"nothing":                           {nil, []string{}},
		"one commercial and one other spot": {[]pod.Need{ads(nineties, 1), others(nineties, 1)}, []string{"ad-1994", "psa-1994"}},
	} {
		gaps := gapsOf(tc.needs...)
		gaps.Only = true
		plan, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 10}, input, nil, gaps)
		if err != nil {
			t.Fatal(err)
		}
		got := selectedIDs(plan)
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: selected %v, want %v", name, got, tc.want)
		}
		if len(plan.Rejected) != len(input)-len(tc.want) {
			t.Errorf("%s: rejected %d items, want the other %d", name, len(plan.Rejected), len(input)-len(tc.want))
		}
		for _, d := range plan.Rejected {
			if d.Disposition != acquisition.CandidateNotNeeded {
				t.Errorf("%s: %s is %q, want not needed", name, d.Candidate.Identity.RemoteID, d.Disposition)
			}
		}
	}
	// The caller's needs are its own: a plan counts on a copy.
	needs := []pod.Need{ads(nineties, 2)}
	if _, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 1}, input, nil, gapsOf(needs...)); err != nil || needs[0].Short != 2 {
		t.Fatalf("planning left the caller's need at %d (err %v), want 2", needs[0].Short, err)
	}
}

// An item counts only toward a need its listing allows: undated public-service spots never use up the
// commercials a set lacks, and commercials of one era never use up another's.
func TestPlanAcquisitionFor_AnItemNeverUsesUpANeedItCannotFill(t *testing.T) {
	many := func(title string, year int) []acquisition.Candidate {
		var out []acquisition.Candidate
		for i := range 40 {
			out = append(out, titled(candidate("a", fmt.Sprintf("item%02d", i), year, 480, ""), title))
		}
		return out
	}
	for name, tc := range map[string]struct {
		input    []acquisition.Candidate
		stations []string
		needs    []pod.Need
		want     int
		gap      string
	}{
		"undated public-service spots":  {many("Seat belt PSA", 0), nil, []pod.Need{ads(nineties, 30), others(nineties, 1)}, 1, "role:psa"},
		"commercials of an unasked era": {many("Soda commercial", 1975), nil, []pod.Need{ads(nineties, 30), anyEraAds(5)}, 5, "era:1975"},
		"a station's commercials when only bookends are short": {
			many("WAAA commercial 2015", 2015), []string{"WAAA"}, []pod.Need{bookends(6)}, 0, "",
		},
		"a station's unnamed clips": {many("WAAA 1994", 1994), []string{"WAAA"}, []pod.Need{others(nineties, 2), ads(eighties, 9)}, 2, "station:WAAA"},
		"a station's idents":        {many("WAAA station ID", 0), []string{"WAAA"}, []pod.Need{ads(nineties, 65), bookends(6)}, 6, "role:station_id"},
		"a station's commercials of a short era": {
			many("WAAA commercial 1985", 1985), []string{"WAAA"}, []pod.Need{ads(nineties, 65), ads(eighties, 6)}, 6, "era:1985",
		},
	} {
		for i := range tc.input {
			if len(tc.stations) > 0 {
				tc.input[i].StationSearch = tc.stations[0]
			}
		}
		plan, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 40}, tc.input, nil,
			acquisition.CoverageGaps{Needs: tc.needs, Stations: tc.stations, Only: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Selected) != tc.want {
			t.Errorf("%s: selected %d, want %d", name, len(plan.Selected), tc.want)
		}
		for _, d := range plan.Selected {
			if d.Gap != tc.gap {
				t.Errorf("%s: recorded gap %q, want %q", name, d.Gap, tc.gap)
			}
		}
	}
}

func TestGapKey(t *testing.T) {
	for want, got := range map[string]string{
		"era:1994":           acquisition.EraGapKey(pod.EraRange{From: 1994, To: 1994}),
		"era:1990-1999":      acquisition.EraGapKey(nineties),
		"":                   acquisition.EraGapKey(pod.EraRange{}),
		"role:psa:1994":      acquisition.RoleGapKey(clips.PSA, pod.EraRange{From: 1994, To: 1994}),
		"role:psa:1990-1999": acquisition.RoleGapKey(clips.PSA, nineties),
		"role:station_id":    acquisition.RoleGapKey(clips.StationID, pod.EraRange{}),
	} {
		if got != want {
			t.Errorf("gap key = %q, want %q", got, want)
		}
	}
}

// A nearby station's own news airs wherever its idents do, so it counts toward the other break
// material of a channel that airs those. Other news doesn't.
func TestPlanAcquisitionFor_ANearbyStationsNewsFillsOtherMaterial(t *testing.T) {
	news := titled(candidate("a", "news", 0, 480, ""), "WAAA news update 1991")
	found := news
	found.StationSearch = "WAAA"
	local := others(nineties, 2)
	local.LocalNews = true
	for name, tc := range map[string]struct {
		item acquisition.Candidate
		need pod.Need
		want bool
	}{
		"found by the station's search": {found, local, true},
		"found any other way":           {news, local, false},
		"where no station's idents air": {found, others(nineties, 2), false},
		"for commercials":               {found, ads(nineties, 2), false},
	} {
		plan, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 1}, []acquisition.Candidate{tc.item}, nil,
			acquisition.CoverageGaps{Needs: []pod.Need{tc.need}, Stations: []string{"WAAA"}, Only: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := len(plan.Selected) == 1; got != tc.want {
			t.Errorf("%s: taken = %v, want %v", name, got, tc.want)
		}
		if tc.want {
			if left := acquisition.NewCoverageGaps([]pod.Need{tc.need}, map[string]int{plan.Selected[0].Gap: 1}); left.Short() != 1 {
				t.Errorf("%s: on its way it leaves %d short, want 1", name, left.Short())
			}
		}
	}
	// The operator's click takes any news, which on its way fills nothing here.
	plan, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 1}, []acquisition.Candidate{news}, nil, gapsOf(local))
	if err != nil || len(plan.Selected) != 1 {
		t.Fatalf("a click took %+v (err %v), want the news", plan.Selected, err)
	}
	if left := acquisition.NewCoverageGaps([]pod.Need{local}, map[string]int{plan.Selected[0].Gap: 1}); left.Short() != 2 {
		t.Errorf("other news on its way left %d short, want 2", left.Short())
	}
}

// Needs apart by role, country or language are different clips, so a clip on its way counts toward the
// roles it is for and toward one country and one language.
func TestNewCoverageGaps_AClipIsForOneRoleAndOnePlace(t *testing.T) {
	in := func(country, language string, n pod.Need) pod.Need {
		n.Countries, n.Language = []string{country}, language
		return n
	}
	of := func(n pod.Need, roles ...clips.Role) pod.Need {
		n.Roles = roles
		return n
	}
	for name, tc := range map[string]struct {
		needs    []pod.Need
		onTheWay map[string]int
		want     []pod.Need
	}{
		"two countries": {
			[]pod.Need{in("US", "en", ads(nineties, 5)), in("GB", "en", ads(nineties, 4))}, map[string]int{"era:1994": 5},
			[]pod.Need{in("US", "en", ads(nineties, 2)), in("GB", "en", ads(nineties, 2))},
		},
		"two countries of different eras": {
			[]pod.Need{in("US", "en", ads(nineties, 5)), in("GB", "en", ads(lateDecade, 5))}, map[string]int{"era:1996": 6},
			[]pod.Need{in("US", "en", ads(nineties, 2)), in("GB", "en", ads(lateDecade, 2))},
		},
		"two languages": {
			[]pod.Need{in("US", "en", ads(nineties, 3)), in("US", "es", ads(nineties, 3))}, map[string]int{"era:1994": 2},
			[]pod.Need{in("US", "en", ads(nineties, 2)), in("US", "es", ads(nineties, 2))},
		},
		"ordinary commercials and a campaign channel": {
			[]pod.Need{of(ads(nineties, 5), clips.Political)}, map[string]int{"era:1994": 5, "role:political:1994": 1},
			[]pod.Need{of(ads(nineties, 4), clips.Political)},
		},
		"bumpers and a channel of idents": {
			[]pod.Need{of(bookends(6), clips.StationID)}, map[string]int{"role:bumper": 6, "role:station_id": 2},
			[]pod.Need{of(bookends(4), clips.StationID)},
		},
	} {
		if got := acquisition.NewCoverageGaps(tc.needs, tc.onTheWay).Needs; !sameNeeds(got, tc.want) {
			t.Errorf("%s: needs = %+v, want %+v", name, got, tc.want)
		}
	}
}

// A clip of a decade counts toward every era it is in whichever of its years it is from, and once
// toward the largest it only may be in.
func TestPlanAcquisitionFor_ADecadeAcrossAnErasEdgeCountsOnce(t *testing.T) {
	spanning := titled(candidate("a", "ad", 0, 480, ""), "1980s and 1990s soda commercial")
	gaps := gapsOf(ads(eighties, 1), ads(nineties, 2))
	gaps.Only = true
	input := []acquisition.Candidate{spanning, titled(candidate("a", "ad-1995", 0, 480, ""), "Soda commercial 1995"),
		titled(candidate("a", "ad-1985", 0, 480, ""), "Soda commercial 1985")}
	plan, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 10}, input, nil, gaps)
	if err != nil {
		t.Fatal(err)
	}
	// The two sure of their era come first; the third fills what they leave.
	if got := selectedIDs(plan); len(got) != 3 || got[2] != "ad" {
		t.Fatalf("selected %v, want all three, the one of two decades last", got)
	}
	left := acquisition.NewCoverageGaps([]pod.Need{ads(eighties, 3), ads(nineties, 4)}, map[string]int{"era:1980-1999": 1})
	if want := []pod.Need{ads(eighties, 3), ads(nineties, 3)}; !sameNeeds(left.Needs, want) {
		t.Fatalf("needs with it on its way = %+v, want %+v", left.Needs, want)
	}
}

// An unattended plan passes over an item whose listing states a role, a country, a language or a decade
// no short set airs. A fact the listing leaves out refuses nothing.
func TestPlanAcquisitionFor_AnUnattendedPlanReadsWhatTheListingStates(t *testing.T) {
	american := ads(nineties, 9)
	american.Countries, american.Language = []string{"US", "CA"}, "en"
	campaign := ads(nineties, 9)
	campaign.Roles = []clips.Role{clips.Political}
	eightiesAds := ads(eighties, 9)
	for title, want := range map[string][3]bool{ // american, campaign, eighties
		"Soda commercial 1994":                  {true, false, false},
		"Soda advert 1994":                      {false, false, false},
		"Soda commercial 1994 (Canada)":         {true, false, false},
		"Soda commercial 1994 in Spanish":       {false, false, false},
		"Soda commercial from the 1980s":        {false, false, true},
		"Soda commercial":                       {true, false, true},
		"Fizzo 1994":                            {true, false, false},
		"Fizzo promo 1994":                      {false, false, false},
		"Fizzo Show episode 3 1994":             {false, false, false},
		"Smith for Governor political ad, 1994": {false, true, false},
	} {
		for i, need := range []pod.Need{american, campaign, eightiesAds} {
			gaps := gapsOf(need)
			gaps.Only = true
			plan, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 1},
				[]acquisition.Candidate{titled(candidate("a", "item", 0, 480, ""), title)}, nil, gaps)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(plan.Selected) == 1; got != want[i] {
				t.Errorf("%q taken for %+v = %v, want %v", title, need, got, want[i])
			}
		}
	}
}

// A clip on its way counts as arrived: toward every need of its line that takes its year, toward the
// bookends for a bumper or station ID, and, when its year or line is not known, toward the largest
// need it may be for, a commercial one first.
func TestNewCoverageGaps_CountsTheClipsOnTheirWay(t *testing.T) {
	needs := []pod.Need{ads(nineties, 10), ads(lateDecade, 4), others(nineties, 3), ads(noughties, 2), bookends(2)}
	for name, tc := range map[string]struct {
		onTheWay map[string]int
		want     []pod.Need
	}{
		"nothing": {nil, needs},
		"commercials outside the narrower era": {
			map[string]int{"era:1991": 3}, []pod.Need{ads(nineties, 7), ads(lateDecade, 4), others(nineties, 3), ads(noughties, 2), bookends(2)},
		},
		"commercials inside both eras": {
			map[string]int{"era:1996": 4}, []pod.Need{ads(nineties, 6), others(nineties, 3), ads(noughties, 2), bookends(2)},
		},
		"other material and bookends": {
			map[string]int{"role:psa:1994": 1, "role:trailer": 1, "role:bumper": 1, "role:station_id:1984": 1},
			[]pod.Need{ads(nineties, 10), ads(lateDecade, 4), others(nineties, 1), ads(noughties, 2)},
		},
		"unsteered and station finds": {
			map[string]int{"": 1, "station:WAAA": 2}, []pod.Need{ads(nineties, 7), ads(lateDecade, 4), others(nineties, 3), ads(noughties, 2), bookends(2)},
		},
		"an era nothing is short of":           {map[string]int{"era:1955": 40}, needs},
		"more undated commercials than lacked": {map[string]int{"": 500}, []pod.Need{others(nineties, 3), bookends(2)}},
		"commercials of a stated decade": {
			map[string]int{"era:1990-1999": 1}, []pod.Need{ads(nineties, 9), ads(lateDecade, 4), others(nineties, 3), ads(noughties, 2), bookends(2)},
		},
		"commercials keyed by a range with no start": {
			map[string]int{"era:-1979": 1}, []pod.Need{ads(nineties, 9), ads(lateDecade, 4), others(nineties, 3), ads(noughties, 2), bookends(2)},
		},
		"a station find after the undated commercials": {
			map[string]int{"": 16, "station:WAAA": 1}, []pod.Need{others(nineties, 2), bookends(2)},
		},
		"more station finds than anything lack": {map[string]int{"station:WAAA": 500}, []pod.Need{}},
	} {
		got := acquisition.NewCoverageGaps(needs, tc.onTheWay)
		if !sameNeeds(got.Needs, tc.want) {
			t.Errorf("%s: needs = %+v, want %+v", name, got.Needs, tc.want)
		}
		if got.Met() != (len(tc.want) == 0) {
			t.Errorf("%s: met = %v with %d needs left", name, got.Met(), len(tc.want))
		}
	}
	gaps := acquisition.NewCoverageGaps(needs, nil)
	if want := []pod.EraRange{{From: 1990, To: 2009}}; gaps.Short() != 21 || !reflect.DeepEqual(gaps.Eras(), want) {
		t.Fatalf("short %d over %+v, want 21 over %+v", gaps.Short(), gaps.Eras(), want)
	}
}

// A download that took no place in an ad set holds off one replacement for a worn clip that its listing
// says it might have been. It never holds off a clip a set lacks.
func TestHoldOff_ArrivalsWithoutAPlaceDelayReplacementsAlone(t *testing.T) {
	due := func(need pod.Need, n int) pod.Need {
		need.Due = n
		return need
	}
	needs := []pod.Need{due(ads(nineties, 6), 4), due(others(nineties, 2), 2), ads(noughties, 3)}
	for name, tc := range map[string]struct {
		arrivals map[string]int
		want     []pod.Need
	}{
		"nothing":                    {nil, needs},
		"one of its years":           {map[string]int{"era:1994": 1}, []pod.Need{due(ads(nineties, 5), 3), due(others(nineties, 2), 2), ads(noughties, 3)}},
		"undated":                    {map[string]int{"": 2}, []pod.Need{due(ads(nineties, 4), 2), due(others(nineties, 2), 2), ads(noughties, 3)}},
		"more than are due":          {map[string]int{"": 20, "role:psa:1994": 20}, []pod.Need{ads(nineties, 2), ads(noughties, 3)}},
		"for a set that holds fresh": {map[string]int{"era:2004": 3}, needs},
	} {
		if got := acquisition.HoldOff(needs, tc.arrivals); !sameNeeds(got, tc.want) {
			t.Errorf("%s: needs = %+v, want %+v", name, got, tc.want)
		}
	}
	// The clips on their way fill what the sets lack first.
	left := acquisition.NewCoverageGaps(acquisition.HoldOff(needs, map[string]int{"era:1994": 1}), map[string]int{"era:1996": 4}).Needs
	if want := []pod.Need{due(ads(nineties, 1), 1), due(others(nineties, 2), 2), ads(noughties, 3)}; !sameNeeds(left, want) {
		t.Errorf("with four on their way: needs = %+v, want %+v", left, want)
	}
}

// What a download records is what a later pass reads back, so a queued item counts once toward the
// need it was chosen for.
func TestPlanAcquisitionFor_TheRecordedGapCountsTheClipOnItsWay(t *testing.T) {
	needs := []pod.Need{ads(nineties, 3), ads(lateDecade, 2), others(nineties, 2), bookends(1)}
	input := []acquisition.Candidate{
		candidate("a", "ad-1996", 1996, 480, ""),
		candidate("a", "ad-1991", 1991, 480, ""),
		titled(candidate("a", "psa", 1994, 480, ""), "Seat belt PSA 1994"),
		titled(candidate("a", "ident", 0, 480, ""), "Local station ID loop"),
	}
	gaps := gapsOf(needs...)
	gaps.Only = true
	plan, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 10}, input, nil, gaps)
	if err != nil {
		t.Fatal(err)
	}
	onTheWay := map[string]int{}
	for _, d := range plan.Selected {
		onTheWay[d.Gap]++
	}
	want := map[string]int{"era:1996": 1, "era:1991": 1, "role:psa:1994": 1, "role:station_id": 1}
	if !reflect.DeepEqual(onTheWay, want) {
		t.Fatalf("recorded gaps = %v, want %v", onTheWay, want)
	}
	left := []pod.Need{ads(nineties, 1), ads(lateDecade, 1), others(nineties, 1)}
	if got := acquisition.NewCoverageGaps(needs, onTheWay).Needs; !sameNeeds(got, left) {
		t.Fatalf("needs with those on their way = %+v, want %+v", got, left)
	}
}

// A bookend role is observed the way intake will classify the file: the explicit role token in
// its title (KindFromName). A sharper commercial does not fill the gap; the titled ident does.
func TestPlanAcquisitionFor_RoleGapTakesTitledBookendsFirst(t *testing.T) {
	ident := titled(candidate("a", "ident", 0, 480, ""), "Local station ID loop")
	spot := titled(candidate("a", "spot", 0, 1080, ""), "Soda commercial")
	plan, err := acquisition.PlanAcquisitionFor(acquisition.AcquisitionIntent{Count: 1}, []acquisition.Candidate{spot, ident}, nil,
		gapsOf(bookends(6)))
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Selected[0]; got.Candidate.Identity.RemoteID != "ident" || got.Gap != "role:station_id" {
		t.Fatalf("selected %q gap %q, want the ident for role:station_id", got.Candidate.Identity.RemoteID, got.Gap)
	}
}

func TestFetch_ScheduledPassTakesGapEraItemsAndPassesOverTheRest(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers: []source.Item{
			{ID: "modern-hd", URL: "https://archive.org/details/modern-hd", Height: 1080, ObservedYear: 2015},
			{ID: "nineties", URL: "https://archive.org/details/nineties", Height: 480, ObservedYear: 1996},
		},
	}
	fetcher := newFetcher(t, stub, limits(5, 2000)).WithCoverageGaps(always(gapsOf(ads(nineties, 5))))
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stub.queuedIDs, []string{"nineties"}) {
		t.Fatalf("queued %v, want only the item of the short era", stub.queuedIDs)
	}
	if !slices.Equal(stub.queuedGaps, []string{"era:1996"}) {
		t.Fatalf("queued gaps %q, want the download tagged with the gap it was for", stub.queuedGaps)
	}

	// The operator's click asks this source for more, so there the shortage only ranks.
	stub.queuedIDs = nil
	if _, err := fetcher.RunSource(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stub.queuedIDs, []string{"nineties", "modern-hd"}) {
		t.Fatalf("a manual check queued %v, want both, the short era's first", stub.queuedIDs)
	}
}

// An item a check left is offered again once a set is short of it, though the source's listing has moved
// past it, and once it is taken it waits no longer.
func TestFetch_AnItemLeftIsTakenWhenAChannelNeedsIt(t *testing.T) {
	spot := func(id, title string) source.Item {
		item := youtubeRef(id, 30*time.Second)
		item.Title, item.Description = title, "Aired in 1984."
		return item
	}
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "youtube", URI: "u", Enabled: true}},
		offers:  []source.Item{spot("nineties", "Fizzo commercial 1994"), spot("eighties", "Zapp commercial"), spot("modern", "Blinko commercial 2015")},
	}
	gaps := gapsOf(ads(nineties, 5))
	fetcher := newFetcher(t, stub, limits(5, 2000)).
		WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) { return gaps, nil })
	check := func(queued, waiting []string) {
		t.Helper()
		stub.queuedIDs = nil
		if _, err := fetcher.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(stub.queuedIDs, queued) || !slices.Equal(stub.waitingIDs("s1"), waiting) {
			t.Fatalf("queued %v and left %v waiting, want %v and %v", stub.queuedIDs, stub.waitingIDs("s1"), queued, waiting)
		}
		stub.sources[0].ScanCheckpoint = stub.completions["s1"].Checkpoint
	}

	check([]string{"nineties"}, []string{"eighties", "modern"})
	stub.offers = nil
	check(nil, []string{"eighties", "modern"})
	gaps = gapsOf(ads(eighties, 5))
	check([]string{"eighties"}, []string{"modern"})
	check(nil, []string{"modern"})

	// The operator's click takes what waits whether or not a set is short of it.
	stub.queuedIDs = nil
	if _, err := fetcher.RunSource(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stub.queuedIDs, []string{"modern"}) {
		t.Fatalf("a manual check queued %v, want the last one waiting", stub.queuedIDs)
	}
}

// A person looking for new clips gets what a set is short of, then the new ones, however good what waits
// looks, then the rest of what waits up to the cap. A programme that waits is never what they get.
func TestFetch_AManualCheckTakesWhatIsNewFirst(t *testing.T) {
	waits := func(id, title string) source.Item {
		return source.Item{ID: id, URL: "https://archive.org/details/" + id, Title: title, Height: 1080}
	}
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers:  refs("new1", "new2"),
		waiting: map[string]map[string]source.Item{"s1": {
			"a1": waits("a1", "Fizzo full movie 1994"), "a2": waits("a2", "Fizzo commercial 2015"), "a3": waits("a3", "Zapp commercial 2016"),
		}},
	}
	fetcher := newFetcher(t, stub, limits(3, 2000)).WithCoverageGaps(always(gapsOf(anyEraAds(1))))
	if _, err := fetcher.RunSource(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	// One fills the shortage, and what is new comes before the other.
	if slices.Sort(stub.queuedIDs); !slices.Equal(stub.queuedIDs, []string{"a2", "new1", "new2"}) {
		t.Fatalf("queued %v, want both new clips and one commercial that waited", stub.queuedIDs)
	}
}

// A programme taken by a person counts toward nothing while it is on its way.
func TestFetch_AProgrammeOnItsWayFillsNoNeed(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers:  []source.Item{{ID: "p", URL: "https://archive.org/details/p", Title: "Fizzo Show Episode 3 1994"}},
	}
	if _, err := newFetcher(t, stub, limits(3, 2000)).RunSource(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	if len(stub.queuedGaps) != 1 {
		t.Fatalf("queued %v, want the programme", stub.queuedIDs)
	}
	needs := []pod.Need{ads(nineties, 5), others(nineties, 5), bookends(5)}
	if got := acquisition.NewCoverageGaps(needs, map[string]int{stub.queuedGaps[0]: 1}); got.Short() != 15 {
		t.Fatalf("a programme on its way as %q left %d short, want 15", stub.queuedGaps[0], got.Short())
	}
}

// A station's search vouches for an item the walk left, so it is offered as that station's.
func TestFetch_AStationSearchFindsWhatTheWalkLeft(t *testing.T) {
	news := source.Item{ID: "news", URL: "https://archive.org/details/news", Title: "WAAA Eyewitness News 1994"}
	stub := &searchingStub{
		fetchStub: &fetchStub{
			sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
			waiting: map[string]map[string]source.Item{"s1": {"news": news}},
		},
		hits: map[string][]source.Item{"WAAA": {news}},
	}
	local := others(nineties, 5)
	local.LocalNews = true
	gaps := gapsOf(local)
	fetcher := acquisition.NewFetcher(fetchStoreWithRemoteStates{fetchStub: stub.fetchStub},
		providersOver(t, stub.list, stub.search), stub.fetchStub, limits(5, 2000), discardLog()).
		WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) { return gaps, nil })
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(stub.queuedIDs) != 0 {
		t.Fatalf("queued %v, want news no station search found left alone", stub.queuedIDs)
	}
	gaps.Stations = []string{"WAAA"}
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stub.queuedIDs, []string{"news"}) || len(stub.waitingIDs("s1")) != 0 {
		t.Fatalf("queued %v with %v waiting, want the station's news taken", stub.queuedIDs, stub.waitingIDs("s1"))
	}
}

// What a check can't take for its cap waits too, and the next one takes it.
func TestFetch_AnItemPastTheCapIsTakenByTheNextCheck(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers:  refs("a", "b", "c"),
	}
	fetcher := newFetcher(t, stub, limits(2, 2000)).WithCoverageGaps(always(gapsOf(ads(nineties, 5))))
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	stub.offers = nil
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stub.queuedIDs, []string{"a", "b", "c"}) {
		t.Fatalf("queued %v, want the third by the second check", stub.queuedIDs)
	}
}

// A waiting item is held to what holds on the day it is taken: one acquired since by another route is
// not taken again and waits no longer, and a reel waits while compilations do.
func TestFetch_AWaitingItemIsStillHeldToTheRules(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		waiting: map[string]map[string]source.Item{"s1": {
			"owned": {ID: "owned", URL: "https://archive.org/details/owned", Title: "Fizzo commercial 1994"},
			"reel":  {ID: "reel", URL: "https://archive.org/details/reel", Title: "Commercial 1994", DurationMS: 30 * 60 * 1000},
			"free":  {ID: "free", URL: "https://archive.org/details/free", Title: "Zapp commercial 1994"},
		}},
	}
	l := limits(5, 2000)
	l.Compilations = acquisition.CompilationGate{Take: func() bool { return false }, Over: func() time.Duration { return 5 * time.Minute }}
	owned := acquisition.RemoteIdentity{Provider: "archive", SourceID: "s1", RemoteID: "owned"}
	fetcher := newFetcherWithRemoteStates(t, stub, l, map[string]acquisition.ExistingRemoteState{owned.Key(): acquisition.RemoteCatalogued}).
		WithCoverageGaps(always(gapsOf(ads(nineties, 5))))
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stub.queuedIDs, []string{"free"}) || !slices.Equal(stub.waitingIDs("s1"), []string{"reel"}) {
		t.Fatalf("queued %v with %v waiting, want the one that is neither owned nor a reel, and the reel left", stub.queuedIDs, stub.waitingIDs("s1"))
	}
}

// A check that can't read what waits fails rather than moving the source past items it can't compare.
func TestFetch_FailsWhenWhatWaitsCannotBeRead(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers:  refs("a"), waitingErr: errors.New("database is locked"),
	}
	if _, err := newFetcher(t, stub, limits(5, 2000)).Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(stub.queued) != 0 || stub.failedChecks["s1"].IsZero() {
		t.Fatalf("queued %v, failed checks %v, want nothing queued and the check to retry", stub.queued, stub.failedChecks)
	}
}

// What an item is can be said by its description rather than its title, for an open-search hit too.
func TestFetch_ReadsTheDescription(t *testing.T) {
	const spot = "A public service announcement."
	for name, tc := range map[string]struct{ offers, hits []source.Item }{
		"a source": {offers: []source.Item{
			{ID: "psa", URL: "https://archive.org/details/psa", Title: "Buckle up 1994", Description: spot},
			{ID: "plain", URL: "https://archive.org/details/plain", Title: "Fizzo 1994"},
		}},
		"open search": {hits: []source.Item{
			{ID: "psa", URL: "https://archive.org/details/psa", Title: "WAAA buckle up 1994", Description: spot},
		}},
	} {
		gaps := gapsOf(others(nineties, 5))
		if tc.hits != nil {
			gaps.Stations = []string{"WAAA"}
		}
		stub := &fetchStub{sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}}, offers: tc.offers}
		fetcher := newFetcher(t, stub, limits(5, 2000)).WithCoverageGaps(always(gaps)).
			WithOpenSearch(&openSearchStub{hits: map[string][]source.Item{"WAAA": tc.hits}})
		if _, err := fetcher.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(stub.queuedIDs, []string{"psa"}) || !slices.Equal(stub.queuedGaps, []string{"role:psa:1994"}) {
			t.Errorf("%s: queued %v for %v, want the item described as a public-service spot", name, stub.queuedIDs, stub.queuedGaps)
		}
	}
}

// searchingStub also searches inside a source, as the archive enumerator does.
type searchingStub struct {
	*fetchStub
	hits     map[string][]source.Item
	searched []string
}

func (s *searchingStub) search(source acquisition.FetchSource, query string, _ int) ([]source.Item, error) {
	s.searched = append(s.searched, source.URI+"?"+query)
	return s.hits[query], nil
}

// #2059 decision 9: a short pass searches each archive source for the in-radius call signs and takes
// a station hit ahead of a better-looking listed item; a pass at target searches nothing.
func TestFetch_AShortPassSearchesSourcesForNearbyStations(t *testing.T) {
	stub := &searchingStub{
		fetchStub: &fetchStub{
			sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
			offers:  []source.Item{{ID: "listed-hd", URL: "https://archive.org/details/listed-hd", Height: 1080}},
		},
		hits: map[string][]source.Item{
			"WAAA": {{ID: "waaa-news", URL: "https://archive.org/details/waaa-news", Title: "WAAA channel 5 1991", Height: 360}},
		},
	}
	gaps := gapsOf(ads(nineties, 5))
	gaps.Stations = []string{"WAAA", "WBBB"}
	fetcher := acquisition.NewFetcher(fetchStoreWithRemoteStates{
		fetchStub:        stub.fetchStub,
		listRemoteStates: func(context.Context) (map[string]acquisition.ExistingRemoteState, error) { return nil, nil },
	}, providersOver(t, stub.list, stub.search), stub.fetchStub, limits(1, 2000), discardLog()).
		WithCoverageGaps(always(gaps))
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(stub.searched, []string{"coll?WAAA", "coll?WBBB"}) &&
		!reflect.DeepEqual(stub.searched, []string{"coll?WBBB", "coll?WAAA"}) {
		t.Fatalf("searched %v, want each nearby call sign inside the source", stub.searched)
	}
	if len(stub.queuedIDs) != 1 || stub.queuedIDs[0] != "waaa-news" {
		t.Fatalf("queued %v, want the station hit ahead of the listed item", stub.queuedIDs)
	}
	if !reflect.DeepEqual(stub.queuedGaps, []string{"station:WAAA"}) {
		t.Fatalf("queued gaps %q, want the download tagged with the station search that found it", stub.queuedGaps)
	}
	// Local material is a flavour, not a quota: nearby stations alone never make a target unmet.
	if !(acquisition.CoverageGaps{Stations: []string{"WAAA"}}).Met() {
		t.Fatal("station searches made a met target unmet")
	}
}

type openSearchStub struct {
	hits     map[string][]source.Item
	searched []string
}

func (o *openSearchStub) Provider() source.ID { return "archive" }

func (o *openSearchStub) OpenSearch(_ context.Context, query string, _ int) ([]source.Item, error) {
	o.searched = append(o.searched, query)
	return o.hits[query], nil
}

func (o *openSearchStub) Gate(context.Context) (acquisition.ListingGate, error) {
	return acquisition.ListingGate{Languages: "en", Station: func(title string) (string, bool) {
		if strings.Contains(title, "WAAA") {
			return "WAAA", true
		}
		return "", false
	}}, nil
}

// Open search (#2059 decisions 10 and 11) asks the whole provider only once the sources have left
// the pass short, and downloads only the hits its listing gate admits, under no registered source.
func TestFetch_OpenSearchRunsOnlyWhenTheSourcesLeaveThePassShort(t *testing.T) {
	open := &openSearchStub{hits: map[string][]source.Item{"WAAA": {
		{ID: "waaa-1984", URL: "https://archive.org/details/waaa-1984", Title: "WAAA-TV station ID 1984"},
		{ID: "waaa-undated", URL: "https://archive.org/details/waaa-undated", Title: "WAAA-TV station ID"},
		{ID: "wzzz-1984", URL: "https://archive.org/details/wzzz-1984", Title: "WZZZ-TV station ID 1984"},
	}}}
	near := func(needs ...pod.Need) acquisition.CoverageGaps {
		return acquisition.CoverageGaps{Needs: needs, Stations: []string{"WAAA"}}
	}
	stub := &fetchStub{sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}}}
	fetcher := newFetcher(t, stub, limits(10, 2000)).
		WithCoverageGaps(always(near(ads(eighties, 5), bookends(2)))).
		WithOpenSearch(open)
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(open.searched, []string{"WAAA"}) {
		t.Fatalf("searched %v, want the nearby call sign across the provider", open.searched)
	}
	if !reflect.DeepEqual(stub.queuedIDs, []string{"waaa-1984"}) || stub.sourceID != acquisition.OpenSearchSourceID ||
		!reflect.DeepEqual(stub.queuedGaps, []string{"role:station_id:1984"}) {
		t.Fatalf("queued %v from %q for %q, want only the dated nearby hit, under open search", stub.queuedIDs,
			stub.sourceID, stub.queuedGaps)
	}

	for name, c := range map[string]struct {
		offers []source.Item
		gaps   acquisition.CoverageGaps
	}{
		"the sources fill the shortfall": {refs("a", "b"), near(ads(eighties, 2))},
		"no era is short":                {nil, near(bookends(5))},
		"no station is near":             {nil, gapsOf(ads(eighties, 5))},
	} {
		open.searched = nil
		stub := &fetchStub{sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}}, offers: c.offers}
		fetcher := newFetcher(t, stub, limits(10, 2000)).WithCoverageGaps(always(c.gaps)).WithOpenSearch(open)
		if _, err := fetcher.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(open.searched) != 0 {
			t.Errorf("%s: open search asked for %v", name, open.searched)
		}
	}
}

// Open search takes the hits there is room for and waits for the room of the others, until a pass has no
// nearby station left to search for.
func TestFetch_OpenSearchWaitsForRoomOnlyWhileItSearches(t *testing.T) {
	open := &openSearchStub{hits: map[string][]source.Item{"WAAA": {
		{ID: "waaa-1", URL: "https://archive.org/details/waaa-1", Title: "WAAA-TV station ID 1984"},
		{ID: "waaa-2", URL: "https://archive.org/details/waaa-2", Title: "WAAA-TV commercial break 1986"},
	}}}
	gaps := acquisition.CoverageGaps{Needs: []pod.Need{ads(eighties, 9), others(eighties, 9), bookends(9)}, Stations: []string{"WAAA"}}
	stub := &fetchStub{sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}}, room: 1}
	now := time.Unix(1_800_000_000, 0).UTC()
	fetcher := newFetcher(t, stub, limits(10, 2000)).WithClock(func() time.Time { return now }).WithOpenSearch(open).
		WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) { return gaps, nil })
	res, err := fetcher.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(stub.queued) != 1 || res.Queued != 1 || fetcher.WaitingForRoom().Bytes != 1 || !stub.asks {
		t.Fatalf("queued %v (counted %d) and waiting for the room of %d, want one queued and one waiting",
			stub.queued, res.Queued, fetcher.WaitingForRoom().Bytes)
	}
	gaps.Stations = nil
	now = now.Add(24 * time.Hour)
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := fetcher.WaitingForRoom().Bytes; got != 0 {
		t.Fatalf("still waiting for the room of %d hits with no station to search for", got)
	}
}

// askedLister is a provider that offers the same items to every check and keeps each check's terms.
type askedLister struct {
	items []source.Item
	asked []source.ListRequest
}

func (*askedLister) ID() source.ID                { return "archive" }
func (*askedLister) Describe() source.Description { return source.Description{Fetched: true} }
func (l *askedLister) List(_ context.Context, _ source.Source, req source.ListRequest) (source.Listing, error) {
	l.asked = append(l.asked, req)
	return source.Listing{Items: l.items}, nil
}

// The shortfall caps what a source may take, not how much of it is looked at: the source left with one
// item to find reads as far as the one before it.
func TestFetch_TheShortfallCapsWhatIsTakenNotWhatIsLookedAt(t *testing.T) {
	stub := &fetchStub{sources: []acquisition.FetchSource{
		{ID: "s1", Kind: "archive", URI: "one", Enabled: true},
		{ID: "s2", Kind: "archive", URI: "two", Enabled: true},
	}}
	lister := &askedLister{items: refs("a", "b", "c", "d", "e")}
	providers, err := source.NewRegistry(lister)
	if err != nil {
		t.Fatal(err)
	}
	fetcher := acquisition.NewFetcher(fetchStoreWithRemoteStates{fetchStub: stub}, providers, stub, limits(2, 2000), discardLog()).
		WithCoverageGaps(always(gapsOf(ads(eighties, 3))))
	if _, err := fetcher.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	var read []int
	for _, req := range lister.asked {
		read = append(read, req.List)
	}
	if want := []int{2, 2}; !slices.Equal(read, want) || len(stub.queuedIDs) != 3 {
		t.Fatalf("checks were asked to read %v and took %v, want %v read and three taken", read, stub.queuedIDs, want)
	}
}

// After a purge (#2035), an undersized pool refills unattended, without a pull or an approval: each
// pass fetches what the pool is short, however many sources are due, and the pass after the target
// is met fetches nothing.
func TestFetch_AnUndersizedPoolRefillsToItsTargetThenStops(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "s1", Kind: "archive", URI: "one", Enabled: true},
			{ID: "s2", Kind: "archive", URI: "two", Enabled: true},
			{ID: "s3", Kind: "archive", URI: "three", Enabled: true},
		},
		offers: refs("a", "b", "c", "d", "e"),
	}
	fetcher := newFetcher(t, stub, limits(2, 2000)).WithCoverageGaps(always(gapsOf(ads(eighties, 3))))
	res, err := fetcher.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 3 {
		t.Fatalf("pass = %+v queued %v, want the three the pool is short", res, stub.queuedIDs)
	}
	// The third source is not asked: what the first two queued fills the set.
	if !reflect.DeepEqual(stub.listed, []string{"one", "two"}) {
		t.Fatalf("listed %v, want the two sources that fill the set", stub.listed)
	}

	stub.queuedIDs = nil
	reads := 0
	fetcher = newFetcher(t, stub, limits(2, 2000)).WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) {
		reads++
		return acquisition.CoverageGaps{}, nil
	})
	for range 2 {
		res, err = fetcher.Run(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if res.Queued != 0 || res.SourcesPolled != 0 || res.StoppedBy != "target" {
			t.Fatalf("pass at target = %+v, want no source asked", res)
		}
	}
	if reads != 1 {
		t.Fatalf("two passes at target read the pool %d times, want once until the recheck", reads)
	}
	// The operator's click is not held to the target.
	if res, err := fetcher.RunSource(t.Context(), "s1"); err != nil || res.Queued == 0 {
		t.Fatalf("a manual check at target = %+v, %v; want it to fetch", res, err)
	}
}

// A selection that could not be queued fills nothing: the need stays open for the next source.
func TestFetch_AFailedQueueLeavesTheNeedOpen(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{
			{ID: "s1", Kind: "archive", URI: "one", Enabled: true},
			{ID: "s2", Kind: "archive", URI: "two", Enabled: true},
		},
		offers:    refs("a", "b"),
		ingestErr: errors.New("the queue is down"),
	}
	fetcher := newFetcher(t, stub, limits(2, 2000)).WithCoverageGaps(always(gapsOf(ads(eighties, 2))))
	res, _ := fetcher.Run(t.Context())
	if res.Queued != 0 || !slices.Equal(stub.listed, []string{"one", "two"}) {
		t.Fatalf("pass = %+v asked %v, want both sources asked and nothing counted", res, stub.listed)
	}
}

// Steering is an optimisation: a failed coverage read must not cost the source its refresh.
func TestFetch_UnavailableGapsDegradeToTheUnsteeredPass(t *testing.T) {
	stub := &fetchStub{
		sources: []acquisition.FetchSource{{ID: "s1", Kind: "archive", URI: "coll", Enabled: true}},
		offers:  refs("a", "b"),
	}
	fetcher := newFetcher(t, stub, limits(2, 2000)).WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) {
		return acquisition.CoverageGaps{}, errors.New("coverage unavailable")
	})
	res, err := fetcher.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 2 {
		t.Fatalf("queued %d, want the bounded refresh to proceed without steering", res.Queued)
	}
}

// The roles a download may arrive with all sit on a line, so its gap key counts it back.
func TestRoleGapKey_IsReadBackAsABookend(t *testing.T) {
	for _, role := range []clips.Role{clips.Bumper, clips.StationID} {
		got := acquisition.NewCoverageGaps([]pod.Need{bookends(1)}, map[string]int{acquisition.RoleGapKey(role, pod.EraRange{}): 1})
		if !got.Met() {
			t.Errorf("a %s on its way left %+v short", role, got.Needs)
		}
	}
}
