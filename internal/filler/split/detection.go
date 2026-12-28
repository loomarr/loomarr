package split

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/media/tools"
)

// legacySplitObservationProducer names the detector's observations in stored assessments, so its
// value is part of the persisted format.
const legacySplitObservationProducer = "v34-split-shadow-v1"

// AssessDetection projects the V34 detector's durable facts into the V67 contract.
// It deliberately supplies no role claims, so this shadow assessment cannot authorize publication.
func AssessDetection(source SourceAsset, progress DetectionProgress, segments []Segment, assessedAt time.Time) (Assessment, error) {
	observations, err := normalizeStructureObservations(splitStructureObservations(source, progress, segments), source.DurationMs)
	if err != nil {
		return Assessment{}, err
	}
	discards, err := splitStructureDiscards(progress.Discarded, observations, fuseStructureBoundaries(observations, source.DurationMs))
	if err != nil {
		return Assessment{}, err
	}
	return Assess(Input{
		Source: source, Observations: observations, DiscardClaims: discards, AssessedAt: assessedAt,
	})
}

// ChapterEdges returns every distinct declared chapter bound in order, including the bounds of a
// chapter too short to become a segment.
func ChapterEdges(chapters []tools.Chapter) []int64 {
	var edges []int64
	for _, chapter := range chapters {
		edges = append(edges, chapter.StartMs, chapter.EndMs)
	}
	slices.Sort(edges)
	return slices.Compact(edges)
}

func splitStructureObservations(source SourceAsset, progress DetectionProgress, segments []Segment) []Observation {
	var observations []Observation
	appendObservation := func(kind ObservationKind, effect ObservationEffect, startMs, endMs int64, evidence string) {
		if startMs <= 0 || endMs >= source.DurationMs {
			return
		}
		observations = append(observations, newDetectorObservation(source, kind, effect, startMs, endMs, evidence))
	}
	for _, edge := range progress.ChapterEdges {
		appendObservation(ObservationChapterEdge, ObservationProposesBoundary, edge, edge, "declared-container-edge")
	}
	// A gap that reaches the recording's own edge proposes no boundary, since the edge already is one.
	// The detector still cuts at its midpoint, so it is kept as context: it is the only evidence for
	// the sliver that cut discards.
	appendGap := func(kind ObservationKind, gap tools.Interval, evidence string) {
		if gap.StartMs > 0 && gap.EndMs < source.DurationMs {
			appendObservation(kind, ObservationProposesBoundary, gap.StartMs, gap.EndMs, evidence)
			return
		}
		startMs, endMs := max(gap.StartMs, 0), min(gap.EndMs, source.DurationMs)
		if endMs < startMs {
			return
		}
		observations = append(observations, newDetectorObservation(source, kind, ObservationContextOnly, startMs, endMs, evidence))
	}
	for _, interval := range progress.Black {
		appendGap(ObservationBlackInterval, interval, "ffmpeg-blackdetect")
	}
	for _, interval := range progress.Silence {
		appendGap(ObservationSilenceInterval, interval, "ffmpeg-silencedetect")
	}
	seenTranscriptEdges := map[int64]struct{}{}
	for _, segment := range segments {
		for _, edge := range []struct {
			at  int64
			src BoundarySource
		}{{segment.StartMs, segment.StartSrc}, {segment.EndMs, segment.EndSrc}} {
			if edge.src&SrcTranscript == 0 || edge.at <= 0 || edge.at >= source.DurationMs {
				continue
			}
			if _, exists := seenTranscriptEdges[edge.at]; exists {
				continue
			}
			seenTranscriptEdges[edge.at] = struct{}{}
			appendObservation(ObservationTranscriptChange, ObservationProposesBoundary, edge.at, edge.at, segment.Transcript)
		}
	}
	sort.Slice(observations, func(i, j int) bool {
		if observations[i].StartMs != observations[j].StartMs {
			return observations[i].StartMs < observations[j].StartMs
		}
		if observations[i].Kind != observations[j].Kind {
			return observations[i].Kind < observations[j].Kind
		}
		return observations[i].EvidenceSHA256 < observations[j].EvidenceSHA256
	})
	for i := range observations {
		observations[i].ID = fmt.Sprintf("obs-%04d", i+1)
	}
	return observations
}

func newDetectorObservation(source SourceAsset, kind ObservationKind, effect ObservationEffect, startMs, endMs int64, evidence string) Observation {
	return Observation{
		Kind: kind, Effect: effect, StartMs: startMs, EndMs: endMs,
		Producer:       legacySplitObservationProducer,
		EvidenceSHA256: structureDerivedEvidenceSHA256(source.SHA256, string(kind), strconv.FormatInt(startMs, 10), strconv.FormatInt(endMs, 10), evidence),
	}
}

// splitStructureDiscards claims every interval the detector discarded. A claim must match a plan
// span exactly, and the plan is also cut at the fused boundaries. The detector cuts at the midpoint
// of overlapping gaps' union and fusion at the midpoint of their intersection, so a boundary can fall
// inside a discarded interval, which is then claimed in parts.
func splitStructureDiscards(discarded []tools.Interval, observations []Observation, boundaries []Boundary) ([]DiscardClaim, error) {
	if len(discarded) == 0 {
		return nil, nil
	}
	var claims []DiscardClaim
	for _, interval := range discarded {
		ids := structureEvidenceAtEdges(interval, observations)
		if len(ids) == 0 {
			return nil, fmt.Errorf("discarded interval %d..%d has no retained boundary evidence", interval.StartMs, interval.EndMs)
		}
		startMs := interval.StartMs
		claimTo := func(endMs int64) {
			claims = append(claims, DiscardClaim{
				StartMs: startMs, EndMs: endMs, Reason: DiscardBelowClipFloor, EvidenceIDs: slices.Clone(ids),
			})
			startMs = endMs
		}
		// Boundaries are in time order, and two of them can share a cut.
		for _, boundary := range boundaries {
			if startMs < boundary.AtMs && boundary.AtMs < interval.EndMs {
				claimTo(boundary.AtMs)
			}
		}
		claimTo(interval.EndMs)
	}
	return claims, nil
}

func structureEvidenceAtEdges(interval tools.Interval, observations []Observation) []string {
	var ids []string
	for _, observation := range observations {
		midpoint := (observation.StartMs + observation.EndMs) / 2
		if midpoint == interval.StartMs || midpoint == interval.EndMs || observation.StartMs <= interval.StartMs && interval.StartMs <= observation.EndMs || observation.StartMs <= interval.EndMs && interval.EndMs <= observation.EndMs {
			ids = append(ids, observation.ID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func structureDerivedEvidenceSHA256(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}
