package channels

import (
	"encoding/json"
	"hash/fnv"
	"strconv"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
)

// decisionInputsVersion is the layout of decisionInputs. Version 0 is the layout every stored
// dealt_from was hashed with, and it is omitted from the hashed bytes. Raising it changes every
// digest and re-deals the whole fleet once: a maintainer decision (#4706).
const decisionInputsVersion = 0

// decisionInputs is everything decisionDigest hashes, field by field. Its JSON is the digest's
// input, so field names, order, types and tags are part of every stored dealt_from.
type decisionInputs struct {
	Version       int `json:",omitempty"`
	Lineup        []decisionEntry
	Policy        decisionPolicy
	Strategy      schedule.Strategy
	BreaksPerHour int
	BreakLength   time.Duration
	Window        time.Duration
	Install       schedule.PendingPolicy
	Zone, Country string
	Holidays      any
}

// decisionEntry is the part of a lineup entry an operator decides. Library facts that reconcile
// heals (rating, franchise, runtime) are left out, so a library change never reads as an edit.
type decisionEntry struct {
	Key                  string
	SeasonMin, SeasonMax int
	Episodes             schedule.EpisodeSelection
}

// decisionPolicy is the ChannelPolicy fields the digest reads. Each field keeps ChannelPolicy's
// name, type, tag and order, so it encodes exactly as the policy's own JSON encodes.
// TestDecisionDigestClassifiesEveryPolicyField makes a new ChannelPolicy field choose: copy it
// here, and every channel that sets it re-deals; or leave it out, and the digest never sees it.
type decisionPolicy struct {
	Scope             schedule.ScopePolicy      `json:"scope,omitempty"`
	Audience          schedule.AudiencePolicy   `json:"audience,omitempty"`
	Separation        schedule.SeparationPolicy `json:"separation,omitempty"`
	Ordering          schedule.OrderingMode     `json:"ordering,omitempty"`
	Seasonal          schedule.SeasonalPolicy   `json:"seasonal,omitempty"`
	Rules             []schedule.SchedulingRule `json:"rules,omitempty"`
	Filler            *schedule.FillerSelection `json:"filler,omitempty"`
	BreaksPerHour     *int                      `json:"breaksPerHour,omitempty"`
	BreakDuration     *schedule.Duration        `json:"breakDuration,omitempty"`
	CommercialSpacing *schedule.Duration        `json:"commercialSpacing,omitempty"`
	MidRoll           *bool                     `json:"midRoll,omitempty"`
	Window            schedule.Duration         `json:"window,omitempty"`
	AutoCurate        *schedule.AutoCurate      `json:"autoCurate,omitempty"`
	Growth            *schedule.GrowthPolicy    `json:"growth,omitempty"`
	Playout           *schedule.PlayoutPolicy   `json:"playout,omitempty"`
	Watermark         *schedule.WatermarkPolicy `json:"watermark,omitempty"`
	OperatorSet       []schedule.PinnedField    `json:"operatorSet,omitempty"`
	AutomaticUnrated  schedule.UnratedPolicy    `json:"automaticUnrated,omitempty"`
}

func decisionPolicyOf(p schedule.ChannelPolicy) decisionPolicy {
	return decisionPolicy{
		Scope:             p.Scope,
		Audience:          p.Audience,
		Separation:        p.Separation,
		Ordering:          p.Ordering,
		Seasonal:          p.Seasonal,
		Rules:             p.Rules,
		Filler:            p.Filler,
		BreaksPerHour:     p.BreaksPerHour,
		BreakDuration:     p.BreakDuration,
		CommercialSpacing: p.CommercialSpacing,
		MidRoll:           p.MidRoll,
		Window:            p.Window,
		AutoCurate:        p.AutoCurate,
		Growth:            p.Growth,
		Playout:           p.Playout,
		Watermark:         p.Watermark,
		OperatorSet:       p.OperatorSet,
		AutomaticUnrated:  p.AutomaticUnrated,
	}
}

// decisionDigest is dealtFrom's <edited> half, over the pass's decisionInputs. It hashes JSON, not
// %v: policies hold optional fields behind pointers, which %v prints as addresses that differ on
// every read.
//
// ⚠ Every byte it hashes is part of every internal channel's stored dealt_from. A change to
// decisionInputs, or to how a type it holds marshals, re-deals the whole fleet after the programme
// on air at the first sweep after deploy. That includes a new field inside a policy type the digest
// already holds (ScopePolicy, FillerSelection, ...): it is safe only with `omitempty` and a zero
// default, and a non-pointer struct field is never safe (omitempty never omits a struct).
// TestDecisionDigestIsPinnedForRepresentativePolicies holds today's digests. What reconcile finds
// belongs in ReconcileFindings, never in ChannelPolicy, or every library change reads as an edit.
func decisionDigest(in scheduleInputs) string {
	entries := make([]decisionEntry, 0, len(in.Lineup))
	for _, l := range in.Lineup {
		entries = append(entries, decisionEntry{string(l.Key), l.SeasonMin, l.SeasonMax, l.EpisodeSelection})
	}
	s := in.Settings
	cal := s.Calendar
	zone := ""
	if cal.Zone != nil {
		zone = cal.Zone.String()
	}
	blob, err := json.Marshal(decisionInputs{
		Version: decisionInputsVersion,
		Lineup:  entries, Policy: decisionPolicyOf(in.Policy),
		Strategy: in.Channel.Strategy, BreaksPerHour: in.Channel.BreaksPerHour,
		BreakLength: s.BreakLength, Window: s.Window, Install: s.Pending,
		Zone: zone, Country: cal.Country, Holidays: cal.Holidays,
	})
	if err != nil {
		return "" // the same "" every sweep, so a policy that cannot marshal never reads as an edit
	}
	h := fnv.New64a()
	_, _ = h.Write(blob)
	return strconv.FormatUint(h.Sum64(), 16)
}
