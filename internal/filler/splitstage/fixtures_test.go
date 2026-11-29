package splitstage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// ground is groundFromSource for the clip's own file rather than a proposal's evidence derivative.
func (s *Stage) ground(ctx context.Context, c clipstore.Clip, segs []split.Segment) groundPass {
	file := ""
	if s.vision != nil {
		file = filepath.Join(s.vision.ClipDir, filepath.FromSlash(c.Path))
	}
	return s.groundAt(ctx, c, file, split.SourceAsset{}, segs)
}

// cleanSound is a cut with quiet at both of its edges.
func cleanSound() *split.CutSound {
	return &split.CutSound{MedianDb: -22, StartDb: -40, EndDb: -40, InsideDb: -6}
}

func structureObservation(id string, kind split.ObservationKind, effect split.ObservationEffect, startMs, endMs int64) split.Observation {
	return split.Observation{
		ID: id, Kind: kind, Effect: effect, StartMs: startMs, EndMs: endMs,
		Producer: "fixture:v1", EvidenceSHA256: strings.Repeat("c", 64),
	}
}

func assessStructure(t *testing.T, durationMs int64, observations []split.Observation, claims []split.RoleClaim) split.Assessment {
	t.Helper()
	assessment, err := split.Assess(split.Input{
		Source: structureSource(durationMs), Observations: observations, RoleClaims: claims,
		AssessedAt: time.Date(2026, time.September, 3, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	return assessment
}

func structureSource(durationMs int64) split.SourceAsset {
	return split.SourceAsset{
		Role: split.SourceLegacyPlayback, SHA256: strings.Repeat("a", 64), Bytes: 1024,
		ClipHash: strings.Repeat("b", 64), Path: "aa/bb/source.mp4", DurationMs: durationMs,
	}
}
