package acquisition

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/listing"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/split"
)

// AcquisitionIntentVersion is persisted with every pull so a later ranking change never
// rewrites what an operator was shown.
const AcquisitionIntentVersion = "filler-acquisition-intent/v2"

var (
	ErrInvalidAcquisitionIntent = errors.New("invalid filler acquisition intent")
	ErrNoSources                = errors.New("no eligible filler acquisition sources")
	ErrNoCandidates             = errors.New("no filler acquisition candidates satisfy the intent")
	ErrProviderPaused           = errors.New("filler provider is paused")
)

// AcquisitionIntent is the closed, inspectable request a deterministic planner satisfies.
// Zero values mean the operator did not request that constraint; they never mean that missing
// candidate metadata satisfies it.
type AcquisitionIntent struct {
	Version         string           `json:"version"`
	Roles           []clips.Role     `json:"roles,omitempty"`
	EraStart        int              `json:"eraStart,omitempty"`
	EraEnd          int              `json:"eraEnd,omitempty"`
	Audiences       []clips.Audience `json:"audiences,omitempty"`
	Geography       pod.Geography    `json:"geography,omitempty"`
	MaxDurationMS   int              `json:"maxDurationMs,omitempty"`
	TaxonomyGaps    []string         `json:"taxonomyGaps,omitempty"`
	SourceAllowlist []string         `json:"sourceAllowlist,omitempty"`
	MinHeight       int              `json:"minHeight,omitempty"`
	Count           int              `json:"count"`
	CatalogReason   string           `json:"catalogReason"`
}

// Normalize supplies version/defaults and canonicalises set-like fields. It does not relax a
// requested constraint.
func (i AcquisitionIntent) Normalize() AcquisitionIntent {
	if i.Version == "" {
		i.Version = AcquisitionIntentVersion
	}
	if i.Count == 0 {
		i.Count = 12
	}
	i.Geography = i.Geography.Normalize()
	i.CatalogReason = strings.TrimSpace(i.CatalogReason)
	i.Roles = uniqueRoles(i.Roles)
	i.Audiences = uniqueAudiences(i.Audiences)
	i.TaxonomyGaps = split.UniqueStrings(i.TaxonomyGaps)
	i.SourceAllowlist = split.UniqueStrings(i.SourceAllowlist)
	return i
}

func (i AcquisitionIntent) Validate() error {
	i = i.Normalize()
	if i.Version != AcquisitionIntentVersion {
		return fmt.Errorf("unsupported acquisition intent version %q", i.Version)
	}
	if (i.EraStart != 0 && (i.EraStart < 1800 || i.EraStart > 2200)) ||
		(i.EraEnd != 0 && (i.EraEnd < 1800 || i.EraEnd > 2200)) ||
		(i.EraStart > 0 && i.EraEnd > 0 && i.EraStart > i.EraEnd) {
		return fmt.Errorf("invalid era observation range %d-%d", i.EraStart, i.EraEnd)
	}
	if i.MaxDurationMS < 0 || i.MinHeight < 0 || i.MinHeight > 4320 {
		return fmt.Errorf("invalid duration ceiling or representation-quality floor")
	}
	if i.Count < 1 || i.Count > 50 {
		return fmt.Errorf("requested item count %d is outside 1-50", i.Count)
	}
	if err := i.Geography.Validate(); err != nil {
		return fmt.Errorf("acquisition geography: %w", err)
	}
	for _, role := range i.Roles {
		if !role.ValidConcrete() {
			return fmt.Errorf("unknown content role %q", role)
		}
	}
	for _, audience := range i.Audiences {
		if !validAudience(audience) {
			return fmt.Errorf("unknown audience %q", audience)
		}
	}
	return nil
}

// FamilyKey groups decisions made under the same semantic constraints. Presentation-only reason
// text and requested count do not change whether a previously declined item should be proposed
// again; every selection constraint does.
func (i AcquisitionIntent) FamilyKey() string {
	i = i.Normalize()
	i.Count = 0
	i.CatalogReason = ""
	b, _ := json.Marshal(i) // AcquisitionIntent contains no values json.Marshal can reject.
	return fmt.Sprintf("intent_%x", sha256.Sum256(b))
}

// RemoteIdentity is the stable identity of one provider item inside one registered source.
// URL is deliberately absent: it is mutable transport payload, not identity.
type RemoteIdentity struct {
	Provider string `json:"provider"`
	SourceID string `json:"sourceId"`
	RemoteID string `json:"remoteId"`
}

func (i RemoteIdentity) Key() string {
	return strings.ToLower(strings.TrimSpace(i.Provider)) + "\x00" +
		strings.TrimSpace(i.SourceID) + "\x00" + strings.TrimSpace(i.RemoteID)
}

// Token is a JSON/URL-safe stable handle for operator edits. The canonical key contains NUL
// separators to avoid ambiguous concatenation, so it is not exposed directly on the wire.
func (i RemoteIdentity) Token() string {
	return fmt.Sprintf("candidate_%x", sha256.Sum256([]byte(i.Key())))
}

func (i RemoteIdentity) Validate() error {
	if strings.TrimSpace(i.Provider) == "" || strings.TrimSpace(i.SourceID) == "" || strings.TrimSpace(i.RemoteID) == "" {
		return fmt.Errorf("remote identity requires provider, source, and item ids")
	}
	return nil
}

// Candidate contains metadata-only observations. ObservedYear and PublishedAt are
// weak remote hints and must never be copied into an admitted clip as grounded era evidence.
type Candidate struct {
	Identity      RemoteIdentity   `json:"identity"`
	URL           string           `json:"url"`
	Title         string           `json:"title,omitempty"`
	License       string           `json:"license,omitempty"`
	ObservedYear  int              `json:"observedYear,omitempty"`
	PublishedAt   string           `json:"publishedAt,omitempty"`
	DurationMS    int              `json:"durationMs,omitempty"`
	Height        int              `json:"height,omitempty"`
	Geography     pod.Geography    `json:"geography,omitempty"`
	ObservedRoles []clips.Role     `json:"observedRoles,omitempty"`
	Audiences     []clips.Audience `json:"audiences,omitempty"`
	Taxonomy      []string         `json:"taxonomy,omitempty"`
	// Facts are what the item's listing states. A planner that has more of the listing than the title
	// and year reads them itself; any other candidate has them read from those. They are for choosing,
	// never stored: the clip's own facts are established on arrival.
	Facts listing.Facts `json:"-"`
	// StationSearch is the call sign whose station search found this item (#2059 decision 9). The
	// hit's title names the station, which proves nothing about its locality: that is still decided
	// on arrival. It ranks the item as filling a station gap.
	StationSearch string `json:"stationSearch,omitempty"`
	// Waited ranks an item an earlier check left after one that is new, for a person who asks a source
	// for new clips.
	Waited bool `json:"-"`
	// Front ranks an item from where its source lists new uploads ahead of the older ones read with it,
	// which can be hundreds.
	Front bool `json:"-"`
}

// CandidateDisposition is a stable explanation for a selected or excluded remote item.
type CandidateDisposition string

const (
	CandidateSelected           CandidateDisposition = "selected"
	CandidateAlreadyCatalogued  CandidateDisposition = "already_catalogued"
	CandidateAlreadyQueued      CandidateDisposition = "already_queued"
	CandidatePreviouslyDeclined CandidateDisposition = "previously_declined"
	// CandidateResting is an item whose download failed; it is offered again when its retry is due.
	CandidateResting           CandidateDisposition = "resting"
	CandidateDuplicateRemote   CandidateDisposition = "duplicate_remote"
	CandidateSourceNotAllowed  CandidateDisposition = "source_not_allowed"
	CandidateGeographyMismatch CandidateDisposition = "geography_mismatch"
	CandidateEraUnknown        CandidateDisposition = "era_unknown"
	CandidateEraMismatch       CandidateDisposition = "era_mismatch"
	CandidateDurationUnknown   CandidateDisposition = "duration_unknown"
	CandidateDurationExceeded  CandidateDisposition = "duration_exceeded"
	CandidateQualityUnknown    CandidateDisposition = "quality_unknown"
	CandidateQualityBelowFloor CandidateDisposition = "quality_below_floor"
	CandidateRoleUnknown       CandidateDisposition = "role_unknown"
	CandidateRoleMismatch      CandidateDisposition = "role_mismatch"
	CandidateAudienceUnknown   CandidateDisposition = "audience_unknown"
	CandidateAudienceMismatch  CandidateDisposition = "audience_mismatch"
	CandidateTaxonomyUnknown   CandidateDisposition = "taxonomy_unknown"
	CandidateTaxonomyMismatch  CandidateDisposition = "taxonomy_mismatch"
	CandidateRankedBelowLimit  CandidateDisposition = "ranked_below_limit"
	// CandidateNotNeeded is an item an unattended pass passes over: its listing says it is for no
	// line any ad set is short of.
	CandidateNotNeeded CandidateDisposition = "not_needed"
)

type ExistingRemoteState string

const (
	RemoteCatalogued ExistingRemoteState = "catalogued"
	RemoteQueued     ExistingRemoteState = "queued"
	RemoteDeclined   ExistingRemoteState = "declined"
	// RemoteResting is an item whose download failed and is not due for another attempt yet.
	RemoteResting ExistingRemoteState = "resting"
)

type Decision struct {
	Candidate   Candidate            `json:"candidate"`
	Disposition CandidateDisposition `json:"disposition"`
	Detail      string               `json:"detail"`
	// Gap is the channel coverage gap a selected candidate is for, by what its listing states
	// (EraGapKey, #749), "" for an undated commercial.
	Gap string `json:"gap,omitempty"`
}

type Plan struct {
	Intent   AcquisitionIntent           `json:"intent"`
	Selected []Decision                  `json:"selected"`
	Rejected []Decision                  `json:"rejected"`
	Sources  []AcquisitionSourceDecision `json:"sources"`
}

// SourceDisposition explains whether and how one registered source participated in
// planning. Source decisions are separate from candidate decisions because a disabled or failed
// source has no candidate that could honestly carry the explanation.
type SourceDisposition string

const (
	SourceEnumerated        SourceDisposition = "enumerated"
	SourceDisabled          SourceDisposition = "disabled"
	SourceNotFetchable      SourceDisposition = "not_fetchable"
	SourceNotAllowed        SourceDisposition = "not_allowed"
	SourceGeographyMismatch SourceDisposition = "geography_mismatch"
	SourceLimitExceeded     SourceDisposition = "source_limit"
	SourceEnumerationFailed SourceDisposition = "enumeration_failed"
)

// AcquisitionSourceDecision is the durable, bounded source snapshot behind a pull proposal.
type AcquisitionSourceDecision struct {
	SourceID       string            `json:"sourceId"`
	Provider       string            `json:"provider"`
	Label          string            `json:"label,omitempty"`
	Geography      pod.Geography     `json:"geography,omitempty"`
	Disposition    SourceDisposition `json:"disposition"`
	CandidateCount int               `json:"candidateCount"`
	Detail         string            `json:"detail"`
}

func uniqueRoles(in []clips.Role) []clips.Role {
	out := make([]clips.Role, 0, len(in))
	seen := map[clips.Role]bool{}
	for _, value := range in {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a] < out[b] })
	return out
}

func uniqueAudiences(in []clips.Audience) []clips.Audience {
	out := make([]clips.Audience, 0, len(in))
	seen := map[clips.Audience]bool{}
	for _, value := range in {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a] < out[b] })
	return out
}

func validAudience(value clips.Audience) bool {
	switch value {
	case clips.Kids, clips.Family, clips.General, clips.LateNight:
		return true
	default:
		return false
	}
}
