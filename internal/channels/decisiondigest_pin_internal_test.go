package channels

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/library/provision"
)

// pinnedPolicies are representative channel policies in their stored JSON form, with the digest
// each one hashes to. Every internal channel's dealt_from carries that digest, so a policy that
// hashes differently re-deals the channel after the programme on air. The values were recorded
// from the digest as deployed; a change to one is a fleet re-deal, a maintainer decision (#4706).
var pinnedPolicies = []struct {
	name, policy, want string
}{
	{name: "empty", policy: `{}`, want: "dbba94ac162ae4fa"},
	{name: "kids audience and seasonal", policy: `{
		"audience": {"ceiling": "TV-Y7", "unrated": "exclude"},
		"separation": {"episodeNoRepeat": "168h", "movieNoRepeat": "72h", "seriesMinGap": "2h", "blockMax": 3},
		"ordering": "shuffle",
		"seasonal": {"mode": "exclusive", "holidays": ["halloween", "christmas"], "offSeason": "loop",
			"strength": "heavy", "placement": "anytime"},
		"automaticUnrated": "exclude"
	}`, want: "e33fff2622f3ac23"},
	{name: "scope and rules", policy: `{
		"scope": {"series": ["series:tmdb:90000101"], "collections": ["juniper-vale"],
			"seasons": {"from": 1, "to": 3},
			"dates": {"movieRelease": [{"from": 1980, "to": 1989}], "seriesPremiere": [{"from": 1990}],
				"seriesAiring": [{"to": 2001}]},
			"genres": {"include": ["Comedy"], "exclude": ["Horror"]}, "runtimeMax": 3600},
		"rules": [{"id": "r1", "source": "operator", "label": "Saturday mornings", "priority": 2,
			"when": {"weekend": true, "days": [6], "hourFrom": 7, "hourTo": 11},
			"what": {"genres": {"include": ["Animation"]}}}]
	}`, want: "1348dab7e1f3c85c"},
	{name: "every operator field", policy: `{
		"filler": {"era": {"from": 1985, "to": 1995}, "audience": "family", "categories": ["toys"],
			"roles": ["commercial"], "pinned": ["clip-1"], "excluded": ["clip-2"],
			"geography": {"country": "GB", "place": "Leeds"}, "language": "en"},
		"breaksPerHour": 4, "breakDuration": "2m", "commercialSpacing": "4h", "midRoll": true,
		"window": "48h",
		"autoCurate": {"minScorePct": 60, "maxTitles": 40},
		"growth": {"keep": true, "declined": ["movie:tmdb:90000102"]},
		"playout": {"backend": "internal", "audioLanguage": "eng", "burnSubtitles": "eng"},
		"operatorSet": ["breaksPerHour", "window"]
	}`, want: "957745b7343314f1"},
	{name: "watermark", policy: `{
		"watermark": {"enabled": true, "corner": "bottom-left", "opacity": 0.6, "look": "plate",
			"color": "amber", "holiday": false, "motifs": {"christmas": "snow"}, "size": 0.08,
			"margin": 0.04, "image": "bug.png", "callsign": "JUNI"}
	}`, want: "edb189443c93515d"},
	{name: "watermark off", policy: `{"watermark": {"enabled": false}}`, want: "306a7b6fe46cb876"},
	{name: "breaks explicitly off", policy: `{"breaksPerHour": 0, "midRoll": false, "commercialSpacing": "0s"}`, want: "94383aae65c92e97"},
}

// pinnedInputs is the pass the pinned policies are hashed in: a lineup that exercises every
// hashed entry field, and settings that exercise every hashed setting.
func pinnedInputs(t *testing.T, policy string) scheduleInputs {
	t.Helper()
	in := scheduleInputs{
		Lineup: []schedule.LineupEntry{
			{Key: provision.Key("movie:tmdb:90000001"), Title: "A", DurationMs: 3_600_000},
			{Key: provision.Key("series:tmdb:90000002"), Title: "B", SeasonMin: 2, SeasonMax: 4},
		},
		Settings: scheduleSettings{BreakLength: time.Minute, Window: 24 * time.Hour, Pending: schedule.PodFill},
	}
	in.Channel.Strategy = schedule.Sequential
	in.Channel.BreaksPerHour = 2
	in.Settings.Calendar.Zone = time.FixedZone("Europe/London", 0)
	in.Settings.Calendar.Country = "GB"
	dec := json.NewDecoder(strings.NewReader(policy))
	dec.DisallowUnknownFields() // a misspelt key would pin a policy with the field unset
	if err := dec.Decode(&in.Policy); err != nil {
		t.Fatalf("policy does not decode: %v", err)
	}
	return in
}

// The digest's policy encodes byte for byte as the stored policy does, for every pinned policy.
func TestDecisionPolicyEncodesAsTheChannelPolicy(t *testing.T) {
	for _, tc := range pinnedPolicies {
		t.Run(tc.name, func(t *testing.T) {
			policy := pinnedInputs(t, tc.policy).Policy
			want, err := json.Marshal(policy)
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(decisionPolicyOf(policy))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Errorf("decisionPolicy encodes as\n%s\nwant the policy's\n%s", got, want)
			}
		})
	}
}

func TestDecisionDigestIsPinnedForRepresentativePolicies(t *testing.T) {
	for _, tc := range pinnedPolicies {
		t.Run(tc.name, func(t *testing.T) {
			if got := decisionDigest(pinnedInputs(t, tc.policy)); got != tc.want {
				t.Errorf("decisionDigest = %s, want %s: every channel with this policy would re-deal", got, tc.want)
			}
		})
	}
}
