package listing_test

import (
	"testing"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/listing"
	"github.com/loomarr/loomarr/internal/filler/pod"
)

// The brands are invented; the networks and broadcasters are real because the rules match real ones.

func TestRead_TheRoleOfAnItem(t *testing.T) {
	for _, c := range []struct {
		title, description string
		want               clips.Role
	}{
		{"Fizzwell Cola commercial 1987", "", clips.Commercial},
		{"Fizzwell Cola Advert", "", clips.Commercial},
		{"Seat belts PSA", "", clips.PSA},
		{"WAAA station ID 1984", "", clips.StationID},
		// The title's own role outranks the description's.
		{"Brambly Movie trailer", "Taped with the commercials of the day.", clips.Trailer},
		{"Fizzwell Cola 1987", "A television commercial for Fizzwell Cola.", clips.Commercial},
		// Wording that names a campaign ad outranks a commercial's, as it does on arrival.
		{"2016 Political Ad by Friends of Fizzwell", "", clips.Political},
		{"Fizzwell ad", "I'm Pat Brambly and I approve this message.", clips.Political},
		{"WAAA Eyewitness News 1984", "", clips.News},
		{"Fizzwell Cola 1987", "", clips.Unclassified},
		// A station's own pieces are filed as interstitials, as a cut promo is.
		{"WAAA Halloween Promo (1979)", "", clips.Interstitial},
		{"WAAA Sign-Off 1985", "", clips.Interstitial},
		{"WAAA Station Sign Off 1985", "", clips.Interstitial},
		{"WAAA 6pm Newscast (June 7, 1997)", "", clips.News},
		{"WAAA 6pm Newscast Promo 1984", "", clips.Interstitial},
		{"Brambly Show all new episode tonight 1996", "", clips.Interstitial},
		// A description is often of the tape an item came from, so the title's words come before it.
		{"WAAA Halloween Promo (1979)", "From a tape of 1979 commercials.", clips.Interstitial},
		// A sign that hangs somewhere is not a station's.
		{"Neon Sign on Main Street 1984", "", clips.Unclassified},
		{"Neon Sign on 5th Avenue 1984", "", clips.Unclassified},
		{"WAAA Sign On 2-13-85", "", clips.Interstitial},
		{"WAAA Sign Off and National Anthem 1983", "", clips.Interstitial},
		{"WAAA 11pm Newscast with original promos 1987", "", clips.News},
		// A film with "Episode" in its name has ads.
		{"Brambly Wars Episode I Toys 1999", "A television commercial.", clips.Commercial},
		// The words of an ad outrank them.
		{"Brambly Movie promo commercial 1987", "", clips.Commercial},
		{"Brambly Show full episode with commercials", "", clips.Commercial},
	} {
		got := listing.Read(listing.Text{Title: c.title, Description: c.description})
		if got.Role != c.want || got.StatesRole() != (c.want != clips.Unclassified) {
			t.Errorf("%q / %q reads as %q (stated %v), want %q", c.title, c.description, got.Role, got.StatesRole(), c.want)
		}
	}
}

func TestRead_WhetherAnItemIsAProgramme(t *testing.T) {
	for title, want := range map[string]bool{
		"The Brambly Show Episode 26 (1986)":         true,
		"Brambly full movie":                         true,
		"WAAA Postgame coverage 1984":                true,
		"1994 Brambly Santa Claus Parade":            true,
		"Brambly Show full episode with commercials": false,
		"Promo for the 1st episode of Brambly":       false,
		"Fizzwell Cola 1987":                         false,
		"WAAA Pregame (Smith/Jones) 2003":            true,
		"Brambly Next Episode Preview 1995":          false,
		"Fizzwell Hit Parade Cigarettes 1957":        false,
		"Fizzwell Pudding Pregame Snack 1988":        false,
	} {
		// What the description says of the broadcast doesn't make a programme an ad.
		if got := listing.Read(listing.Text{Title: title, Description: "Original broadcast, with commercials."}).Programme; got != want {
			t.Errorf("%q is a programme = %v, want %v", title, got, want)
		}
	}
}

func TestRead_TheYearsOfAnItem(t *testing.T) {
	year := func(y int) pod.EraRange { return pod.EraRange{From: y, To: y} }
	decade := func(from int) pod.EraRange { return pod.EraRange{From: from, To: from + 9} }
	for _, c := range []struct {
		title, description string
		year               int
		want               pod.EraRange
	}{
		{"Fizzwell Cola 1987", "", 2015, year(1987)},
		{"Fizzwell Cola", "Broadcast in December 1987.", 2015, year(1987)},
		{"Fizzwell Cola 1987", "Uploaded in 2011.", 0, year(1987)},
		{"Fizzwell Cola", "", 1987, year(1987)},
		{"Fizzwell Cola (1987 or 1989)", "", 0, pod.EraRange{From: 1987, To: 1989}},
		{"80s cereal commercials", "", 0, decade(1980)},
		{"90s cereal commercials", "", 0, decade(1990)},
		{"Commercials of the 90s", "", 0, decade(1990)},
		{"1970s and 1980s commercials", "", 0, pod.EraRange{From: 1970, To: 1989}},
		{"Commercials of the '60s", "", 0, decade(1960)},
		{"1980’s commercials", "", 0, decade(1980)},
		{"Commercials of the 2000's", "", 0, decade(2000)},
		{"90's commercials", "", 0, decade(1990)},
		{"Commercials of the 90’s", "", 0, decade(1990)},
		{"Early 90's toy ads", "", 0, decade(1990)},
		{"Commercials of the 60s", "", 0, decade(1960)},
		{"TV commercials from the 80s and 90s", "", 0, pod.EraRange{From: 1980, To: 1999}},
		{"Commercials 80s 90s", "", 0, pod.EraRange{From: 1980, To: 1999}},
		{"80's and 90's commercials", "", 0, pod.EraRange{From: 1980, To: 1999}},
		{"Commercials of the 70s, 80s & 90s", "", 0, pod.EraRange{From: 1970, To: 1999}},
		{"60s/70s commercials", "", 0, pod.EraRange{From: 1960, To: 1979}},
		{"Commercials of the ‘90s", "", 2012, decade(1990)},
		// Of several ads, "90s" is a decade wherever it stands; of one, it may be a length.
		{"90s TV commercials", "", 2012, decade(1990)},
		{"90s Commercial Break", "", 2012, decade(1990)},
		{"Toy commercials 90s", "", 2012, decade(1990)},
		{"60s television commercials", "", 2012, decade(1960)},
		{"Fizzwell Movie 60s trailer", "", 2012, year(2012)},
		{"Fizzwell seat belt 60s PSA", "", 2012, year(2012)},
		{"Fizzwell Cola 40s cinema ad", "", 2012, year(2012)},
		// A year is more exact than a decade.
		{"80s cereal commercial 1987", "", 0, year(1987)},
		{"Fizzwell Cola", "A 1980s spot.", 0, decade(1980)},
		// A decade a description mentions may be in passing, so the provider's year comes first.
		{"Fizzwell Cola", "A favourite of the 80s.", 1991, year(1991)},
		// Years far apart are a history, not a date.
		{"Founded 1931 Fizzwell commercial 1994", "", 0, pod.EraRange{}},
		{"Founded 1931 Fizzwell commercial 1994", "Broadcast in 1994.", 0, year(1994)},
		{"Fizzwell Cola", "Founded in 1931, sold in 1987.", 0, pod.EraRange{}},
		{"Fizzwell Cola", "Taped in 1987 and 1988.", 0, pod.EraRange{From: 1987, To: 1988}},
		// The provider's year settles a wide spread only from inside it.
		{"TV commercials 1980-1995", "", 2012, pod.EraRange{}},
		{"TV commercials 1980-1995", "", 1985, year(1985)},
		{"TV commercials 1980-1995", "Uploaded in 2012.", 0, pod.EraRange{}},
		// Neither an ad's length nor an age is a decade.
		{"Fizzwell Cola TV ad 40s", "", 2008, year(2008)},
		{"Fizzwell Cola 50s spot", "", 2008, year(2008)},
		{"Fizzwell Cola 90s version", "", 2008, year(2008)},
		{"Fizzwell Cola 30s and 60s spots", "", 2008, year(2008)},
		{"Under 40s life cover ad", "", 2008, year(2008)},
		{"Fizzwell cream for women in their 40s", "", 2008, year(2008)},
		{"Fizzwell Cola 30s", "", 0, pod.EraRange{}},
		{"Fizzwell Cola 60s spot", "", 0, pod.EraRange{}},
		{"Fizzwell cinema spot 90s", "", 2008, year(2008)},
		{"Over 50s life cover commercial", "", 2008, year(2008)},
		{"Fizzwell life", "For the over-80s.", 0, pod.EraRange{}},
		{"Fizzwell Cola", "", 0, pod.EraRange{}},
	} {
		got := listing.Read(listing.Text{Title: c.title, Description: c.description, Year: c.year})
		if got.Era != c.want {
			t.Errorf("%q / %q (%d) reads as %+v, want %+v", c.title, c.description, c.year, got.Era, c.want)
		}
	}
}

func TestRead_WhereAnItemIsFrom(t *testing.T) {
	for _, c := range []struct{ title, description, want string }{
		{"Fizzwell Cola Advert", "An advert for Fizzwell Cola broadcast 1999 on Five.", "GB"},
		{"Fizzwell Cola on BBC 1", "", "GB"},
		{"Fizzwell Cola (UK, 1987)", "", "GB"},
		{"Fizzwell Cola USA 1987", "", "US"},
		{"Fizzwell Cola on BBC America", "", "US"},
		{"Fizzwell Cola - Canadian commercial 1987", "", "CA"},
		{"Fizzwell Cola 1987", "An American TV spot.", "US"},
		{"Fizzwell Cola Australian TV Ad", "", "AU"},
		// Several places, a brand's name, a word for something else, and a mention in passing are no place.
		{"British ads and American ads", "", ""},
		{"American Fizzwell card commercial 1987", "", ""},
		{"Toys for Us commercial 1994", "Contact us ads@example.com", ""},
		{"Fizzwell Cola 1987", "For viewers in the UK, see our other channel.", ""},
		{"Fizzwell Cola commercial 1987", "", ""},
		// These name a language, spoken in more than one country.
		{"French commercial 1994", "", ""},
		{"English commercial 1994", "", ""},
	} {
		if got := listing.Read(listing.Text{Title: c.title, Description: c.description}).Country; got != c.want {
			t.Errorf("%q / %q is from %q, want %q", c.title, c.description, got, c.want)
		}
	}
}

// An item suits a place unless its listing says otherwise.
func TestFacts_Suits(t *testing.T) {
	for _, c := range []struct {
		title                string
		countries, languages []string
		want                 bool
	}{
		{"Fizzwell Cola commercial", []string{"US"}, []string{"en"}, true},
		{"British commercial 1984", []string{"US", "CA"}, []string{"en"}, false},
		{"British commercial 1984", []string{"US", "GB"}, []string{"en"}, true},
		{"British commercial 1984", nil, nil, true},
		// "Advert" is said everywhere but in North America.
		{"Fizzwell Cola advert", []string{"US"}, []string{"en"}, false},
		{"Fizzwell Cola advert", []string{"US", "CA"}, []string{"en"}, false},
		{"Fizzwell Cola advert", []string{"US", "GB"}, []string{"en"}, true},
		{"Fizzwell Cola advert", []string{"IN"}, []string{"en"}, true},
		{"Fizzwell Cola advert", nil, nil, true},
		{"Canadian advert 1984", []string{"CA"}, []string{"en"}, true},
		{"American ads and British adverts 1984", []string{"US"}, []string{"en"}, true},
		{"Crying Indian PSA 1971", []string{"US"}, []string{"en"}, true},
		{"Old Dutch commercial 1987", nil, []string{"en"}, true},
		{"Fizzwell commercial in Dutch", nil, []string{"en"}, false},
		{"Spanish commercial 1984", []string{"US"}, []string{"en"}, false},
		{"Spanish commercial 1984", []string{"US"}, []string{"en", "es"}, true},
		{"English and Spanish commercials 1984", []string{"US"}, []string{"en"}, false},
		{"Fizzwell comercial en español", nil, []string{"en"}, false},
		{"Fizzwell commercial (Polish)", nil, []string{"en"}, false},
		{"French commercial 1994", []string{"CA"}, []string{"fr"}, true},
		// A product named for a place says nothing of what the ad speaks.
		{"Nail polish commercial 1994", nil, []string{"en"}, true},
		{"French fries commercial 1994", nil, []string{"en"}, true},
		{"Italian dressing commercial 1994", nil, []string{"en"}, true},
		{"реклама 1984", nil, []string{"en"}, false},
		{"реклама 1984", nil, nil, true},
		{"広告 1984", nil, []string{"ja"}, true},
		{"広告 1984", nil, []string{"zh"}, true},
		{"広告 1984", nil, []string{"ko"}, false},
	} {
		if got := listing.Read(listing.Text{Title: c.title}).Suits(c.countries, c.languages); got != c.want {
			t.Errorf("%q suits %v speaking %v = %v, want %v", c.title, c.countries, c.languages, got, c.want)
		}
	}
}

// A description that calls the item an advert says where it isn't from; one that mentions adverts doesn't.
func TestFacts_SuitsReadsAdvertInTheDescription(t *testing.T) {
	for description, want := range map[string]bool{"An advert for Fizzwell Cola.": false, "The whole show, no adverts.": true} {
		if got := listing.Read(listing.Text{Title: "Fizzwell Cola 1987", Description: description}).Suits([]string{"US"}, nil); got != want {
			t.Errorf("%q suits the US = %v, want %v", description, got, want)
		}
	}
}

func TestNamesReel(t *testing.T) {
	for title, want := range map[string]bool{
		"WAAA Commercial Breaks (2/27/1995)":  true,
		"80s cereal commercials":              true,
		"Fizzwell Cola ad compilation":        true,
		"Fizzwell Cola Commercial 1987":       false,
		"Breakfast bumper, commercial-free":   false,
		"Fizzwell Cola advert (uncut, 1987)":  false,
		"Fizzwell advertisement for Broadway": false,
	} {
		if got := listing.NamesReel(title); got != want {
			t.Errorf("NamesReel(%q) = %v, want %v", title, got, want)
		}
	}
}
