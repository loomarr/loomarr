package schedule

import (
	"strings"
	"unicode"

	"github.com/loomarr/loomarr/internal/platform/rating"
)

// DerivedFiller is the filler context a channel implies through its programming, for the
// fields its operator left unset (§10). It is computed live, never persisted: a stored copy
// would go stale the moment the lineup changes, and would be indistinguishable from an
// operator's answer.
type DerivedFiller struct {
	Audience string // "" = nothing derivable; else kids|family|general
	Era      *Range // nil = nothing derivable
	// Network is the broadcast network most of the lineup's series premiered on, as a
	// NetworkKey (#4432): a channel airs only that network's branded filler. "" = none, which a
	// tie, an all-movie lineup and unstamped entries all give; such a channel airs no network's.
	Network string
	// NetworkUnsettled says enough series have no network stamped to put another network ahead of
	// Network: their details have not arrived, or the channel is paused and is not reconciled. Such a
	// channel may turn out to be any network's, so it is no reason to let go of one's clips.
	NetworkUnsettled bool
}

// networkBlocks names the network whose block or fuller name this is, by NetworkKey's form. A
// network's children's block is the network: the Library can list a series under either.
var networkBlocks = map[string]string{
	"FOXKIDS": "FOX", "FOXNETWORK": "FOX", "PBSKIDS": "PBS", "KIDSWB": "WB",
}

// NetworkKey is a broadcast network's name reduced to what two sources agree on, so a clip's
// "CBS" meets a series' "CBS" and "The WB" meets "WB": upper case, without a leading "THE" or a
// trailing "(US)", letters and digits only, and a network's block as the network. Another country's
// mark stays, since it tells two networks of one name apart. "" stays "".
func NetworkKey(name string) string {
	name = strings.ToUpper(strings.TrimSpace(name))
	name = strings.TrimSuffix(strings.TrimPrefix(name, "THE "), "(US)")
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	if network, ok := networkBlocks[b.String()]; ok {
		return network
	}
	return b.String()
}

// majorityNetwork is the network the most entries premiered on (their first network); "" when
// none has one or two networks tie for the most. unsettled says the series with no network stamped
// are enough to put another one ahead.
func majorityNetwork(lineup []LineupEntry) (network string, unsettled bool) {
	counts, unstamped := map[string]int{}, 0
	for _, e := range lineup {
		switch {
		case len(e.Networks) > 0 && NetworkKey(e.Networks[0]) != "":
			counts[NetworkKey(e.Networks[0])]++
		case e.Key.IsSeries():
			unstamped++
		}
	}
	most, next := 0, 0
	for k, n := range counts {
		if n > most {
			network, most, next = k, n, most
		} else {
			next = max(next, n)
		}
	}
	if most == next {
		network = ""
	}
	return network, unstamped > most-next
}

// DeriveFiller reads a channel's programming for the filler context it implies.
//
// Audience: the channel's audience ceiling when it has one, otherwise the HIGHEST-ranked
// content rating in its lineup — so a single adult title keeps a mostly-kids lineup out of
// `kids`, the safe direction. Unrated entries are ignored; a lineup with no ratings derives
// nothing (the channel then behaves as it always did, with no audience narrowing).
//
// Era: the span of the lineup's known release years. Scope-declared eras are resolved by the
// caller first and win over this; a year of 0 is unknown and never widens the span.
func DeriveFiller(policy ChannelPolicy, lineup []LineupEntry) DerivedFiller {
	var out DerivedFiller

	if policy.Audience.Ceiling != "" {
		out.Audience = fillerAudienceForCeiling(policy.Audience.Ceiling)
	} else {
		top, found := -1, rating.Rating("")
		for _, e := range lineup {
			r := rating.Normalize(string(e.OfficialRating))
			if rank, ok := r.Rank(); ok && rank > top {
				top, found = rank, r
			}
		}
		if top >= 0 {
			out.Audience = fillerAudienceForCeiling(found)
		}
	}

	var era Range
	for _, e := range lineup {
		if e.Year <= 0 {
			continue
		}
		if era.From == 0 || e.Year < era.From {
			era.From = e.Year
		}
		if e.Year > era.To {
			era.To = e.Year
		}
	}
	if era.From > 0 {
		out.Era = &era
	}
	out.Network, out.NetworkUnsettled = majorityNetwork(lineup)
	return out
}
