package acquisition

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/listing"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/split"
)

// PlanAcquisitionFor applies hard constraints first, then selects a diverse stable prefix,
// steered toward the coverage gaps (#749): a candidate whose listing says it fills one (Facts) ranks
// ahead of every candidate that is not known to. Each selection counts toward the gaps, so the next
// one is chosen against what is left.
//
// ⚠ The gaps are not part of the persisted intent: a stored pull keeps decoding under the same
// intent version. They only rank, unless gaps.Only holds the plan to them (an unattended pass);
// then an item whose listing says it fits none is passed over. One that states no year or no role
// is still taken for a commercial line, so a source with bare listings keeps supplying the catalog.
func PlanAcquisitionFor(intent AcquisitionIntent, candidates []Candidate, existing map[string]ExistingRemoteState, gaps CoverageGaps) (Plan, error) {
	intent = intent.Normalize()
	if err := intent.Validate(); err != nil {
		return Plan{}, fmt.Errorf("%w: %v", ErrInvalidAcquisitionIntent, err)
	}
	plan := Plan{Intent: intent, Selected: []Decision{}, Rejected: []Decision{}}
	eligible := make([]Decision, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		decision := Decision{Candidate: normalizeCandidate(candidate)}
		key := decision.Candidate.Identity.Key()
		if err := decision.Candidate.Identity.Validate(); err != nil || strings.TrimSpace(decision.Candidate.URL) == "" {
			decision.Disposition, decision.Detail = CandidateDuplicateRemote, "candidate has no actionable registered identity or URL"
		} else if seen[key] {
			decision.Disposition, decision.Detail = CandidateDuplicateRemote, "the same provider item appeared more than once"
		} else if state := existing[key]; state != "" {
			decision.Disposition, decision.Detail = dispositionForExisting(state), "the exact registered provider item was already "+string(state)
		} else if disposition, detail := rejectByIntent(intent, decision.Candidate); disposition != "" {
			decision.Disposition, decision.Detail = disposition, detail
		} else {
			eligible = append(eligible, decision)
		}
		seen[key] = true
		if decision.Disposition != "" {
			plan.Rejected = append(plan.Rejected, decision)
		}
	}

	gaps.Needs = slices.Clone(gaps.Needs)
	unneeded := func(d Decision) bool { return gaps.Only && !gaps.wants(d.Candidate) }
	usedSources := map[string]bool{}
	usedYears := map[pod.EraRange]bool{}
	for len(plan.Selected) < intent.Count {
		sort.SliceStable(eligible, func(a, b int) bool {
			return candidateBetter(eligible[a].Candidate, eligible[b].Candidate, usedSources, usedYears, gaps)
		})
		next := slices.IndexFunc(eligible, func(d Decision) bool { return !unneeded(d) })
		if next < 0 {
			break
		}
		decision := eligible[next]
		eligible = slices.Delete(eligible, next, next+1)
		decision.Disposition = CandidateSelected
		decision.Detail = "selected by deterministic quality, diversity, and identity ranking"
		decision.Gap = gaps.keyOf(decision.Candidate)
		if gaps.knownToFill(decision.Candidate) {
			decision.Detail = "selected first: it fills a channel coverage gap (" + decision.Gap + ")"
			if gaps.stationHit(decision.Candidate) {
				decision.Detail = "selected first: a search for " + decision.Candidate.StationSearch + ", a station near a channel's place, found it"
			} else if strings.HasPrefix(decision.Gap, eraKeyPrefix) {
				decision.Detail = "selected first: its listing dates it " + formatEra(decision.Candidate.Facts.Era) + ", in a channel coverage gap"
			}
		}
		gaps.take(decision.Candidate)
		plan.Selected = append(plan.Selected, decision)
		usedSources[decision.Candidate.Identity.SourceID] = true
		usedYears[decision.Candidate.Facts.Era] = true
	}
	for _, decision := range eligible {
		decision.Disposition = CandidateRankedBelowLimit
		decision.Detail = fmt.Sprintf("ranked outside the requested %d items", intent.Count)
		if unneeded(decision) {
			decision.Disposition = CandidateNotNeeded
			decision.Detail = "no ad set is short of what its listing describes"
		}
		plan.Rejected = append(plan.Rejected, decision)
	}
	sort.SliceStable(plan.Rejected, func(a, b int) bool {
		return plan.Rejected[a].Candidate.Identity.Key() < plan.Rejected[b].Candidate.Identity.Key()
	})
	return plan, nil
}

// DefaultAcquisitionIntent derives its rationale from the same pool projection the UI reads.
func DefaultAcquisitionIntent(pool pod.PoolReport, geography pod.Geography) AcquisitionIntent {
	reason := "Increase the eligible filler catalog."
	if weakest := pool.Weakest(); weakest != nil {
		reason = fmt.Sprintf("Improve filler coverage for %s; its current match level is %s.", weakest.Name, weakest.Report.Level)
	}
	return AcquisitionIntent{
		Version: AcquisitionIntentVersion, Geography: geography.Normalize(),
		Count: 12, CatalogReason: reason,
	}
}

func rejectByIntent(intent AcquisitionIntent, c Candidate) (CandidateDisposition, string) {
	if len(intent.SourceAllowlist) > 0 && !containsFold(intent.SourceAllowlist, c.Identity.SourceID) {
		return CandidateSourceNotAllowed, "registered source is outside the intent allow-list"
	}
	if intent.Geography.Country != "" && !pod.SourceGeographicallyEligible(c.Geography, intent.Geography) {
		return CandidateGeographyMismatch, "candidate geography does not cover the target"
	}
	if intent.EraStart > 0 || intent.EraEnd > 0 {
		if c.ObservedYear == 0 {
			return CandidateEraUnknown, "the provider supplied no year observation"
		}
		if (intent.EraStart > 0 && c.ObservedYear < intent.EraStart) || (intent.EraEnd > 0 && c.ObservedYear > intent.EraEnd) {
			return CandidateEraMismatch, fmt.Sprintf("observed year %d is outside the requested range", c.ObservedYear)
		}
	}
	if intent.MaxDurationMS > 0 {
		if c.DurationMS == 0 {
			return CandidateDurationUnknown, "the provider supplied no duration"
		}
		if c.DurationMS > intent.MaxDurationMS {
			return CandidateDurationExceeded, fmt.Sprintf("remote duration %dms exceeds the ceiling", c.DurationMS)
		}
	}
	if intent.MinHeight > 0 {
		if c.Height == 0 {
			return CandidateQualityUnknown, "the provider supplied no video height"
		}
		if c.Height < intent.MinHeight {
			return CandidateQualityBelowFloor, fmt.Sprintf("remote height %dp is below the floor", c.Height)
		}
	}
	if len(intent.Roles) > 0 {
		if len(c.ObservedRoles) == 0 {
			return CandidateRoleUnknown, "the provider supplied no content-role observation"
		}
		if !roleOverlap(intent.Roles, c.ObservedRoles) {
			return CandidateRoleMismatch, "observed content role does not match the intent"
		}
	}
	if len(intent.Audiences) > 0 {
		if len(c.Audiences) == 0 {
			return CandidateAudienceUnknown, "the provider supplied no audience observation"
		}
		if !audienceOverlap(intent.Audiences, c.Audiences) {
			return CandidateAudienceMismatch, "observed audience does not match the intent"
		}
	}
	if len(intent.TaxonomyGaps) > 0 {
		if len(c.Taxonomy) == 0 {
			return CandidateTaxonomyUnknown, "the provider supplied no taxonomy observation"
		}
		if !stringOverlap(intent.TaxonomyGaps, c.Taxonomy) {
			return CandidateTaxonomyMismatch, "observed taxonomy does not address the requested gap"
		}
	}
	return "", ""
}

func candidateBetter(a, b Candidate, usedSources map[string]bool, usedYears map[pod.EraRange]bool, gaps CoverageGaps) bool {
	// Relevance to a channel that is short of material outranks representation quality: a sharp
	// modern spot does nothing for a channel whose breaks cannot fill from its own era.
	av, bv := gaps.knownToFill(a), gaps.knownToFill(b)
	if av != bv {
		return av
	}
	if a.Waited != b.Waited {
		return b.Waited
	}
	if a.Front != b.Front {
		return a.Front
	}
	if a.Height != b.Height {
		return a.Height > b.Height
	}
	av, bv = !usedSources[a.Identity.SourceID], !usedSources[b.Identity.SourceID]
	if av != bv {
		return av
	}
	av, bv = !a.Facts.Era.Any() && !usedYears[a.Facts.Era], !b.Facts.Era.Any() && !usedYears[b.Facts.Era]
	if av != bv {
		return av
	}
	return a.Identity.Key() < b.Identity.Key()
}

func dispositionForExisting(state ExistingRemoteState) CandidateDisposition {
	switch state {
	case RemoteCatalogued:
		return CandidateAlreadyCatalogued
	case RemoteQueued:
		return CandidateAlreadyQueued
	case RemoteDeclined:
		return CandidatePreviouslyDeclined
	case RemoteResting:
		return CandidateResting
	default:
		return CandidateDuplicateRemote
	}
}

func normalizeCandidate(c Candidate) Candidate {
	c.Identity.Provider = strings.ToLower(strings.TrimSpace(c.Identity.Provider))
	c.Identity.SourceID = strings.TrimSpace(c.Identity.SourceID)
	c.Identity.RemoteID = strings.TrimSpace(c.Identity.RemoteID)
	c.URL = strings.TrimSpace(c.URL)
	c.Title = strings.TrimSpace(c.Title)
	c.License = strings.TrimSpace(c.License)
	c.Geography = c.Geography.Normalize()
	c.ObservedRoles = uniqueRoles(c.ObservedRoles)
	c.Audiences = uniqueAudiences(c.Audiences)
	c.Taxonomy = split.UniqueStrings(c.Taxonomy)
	if c.Facts.Role == "" {
		c.Facts = listing.Read(listing.Text{Title: c.Title, Year: c.ObservedYear})
	}
	return c
}

func containsFold(haystack []string, needle string) bool {
	for _, value := range haystack {
		if strings.EqualFold(value, needle) {
			return true
		}
	}
	return false
}

func roleOverlap(a, b []clips.Role) bool {
	for _, left := range a {
		for _, right := range b {
			if left == right {
				return true
			}
		}
	}
	return false
}

func audienceOverlap(a, b []clips.Audience) bool {
	for _, left := range a {
		for _, right := range b {
			if left == right {
				return true
			}
		}
	}
	return false
}

func stringOverlap(a, b []string) bool {
	for _, left := range a {
		if containsFold(b, left) {
			return true
		}
	}
	return false
}
