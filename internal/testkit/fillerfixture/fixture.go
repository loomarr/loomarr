// Package fillerfixture holds the fakes the filler stage tests share.
package fillerfixture

import (
	"context"

	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/tools"
)

// SilentTools is a tools.MediaTools that finds nothing and changes nothing. A fake embeds it and
// overrides only the methods its test scripts.
type SilentTools struct{}

var _ tools.MediaTools = SilentTools{}

func (SilentTools) Chapters(context.Context, string) ([]tools.Chapter, error) { return nil, nil }

func (SilentTools) Boundaries(context.Context, string, int64, int64) ([]tools.Interval, []tools.Interval, error) {
	return nil, nil, nil
}

func (SilentTools) Transcribe(context.Context, string, int64, int64) ([]tools.TranscriptSegment, error) {
	return nil, nil
}

func (SilentTools) Fingerprint(context.Context, string, int64, int64) (creative.Fingerprint, error) {
	return creative.Fingerprint{}, nil
}

func (SilentTools) KeyframesIn(context.Context, string, int64, int64, int) ([][]byte, error) {
	return nil, nil
}

func (SilentTools) Keyframes(context.Context, string, int) ([][]byte, error) { return nil, nil }

func (SilentTools) VisionKeyframesIn(context.Context, string, int64, int64, int) ([][]byte, error) {
	return nil, nil
}

func (SilentTools) FrameHintsIn(context.Context, string, int64, int64, int) (tools.FrameHint, error) {
	return tools.FrameHint{}, nil
}

func (SilentTools) Cut(context.Context, string, int64, int64, string) error { return nil }
