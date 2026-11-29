package filler

import (
	"context"
	"fmt"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/mediaassets"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
)

func (s *TranscodeStage) prepareEvidenceDerivative(ctx context.Context, source asset.Identity, input tools.Probed, ffmpeg string, enc encodeTarget, storage *storagegovernor.WriteTracker) (*asset.DerivativeLineage, tools.MediaToolIdentity, error) {
	if s.evidenceTranscode == nil {
		return nil, tools.MediaToolIdentity{}, nil
	}
	if s.identifyFFmpeg == nil {
		return nil, tools.MediaToolIdentity{}, fmt.Errorf("media tool identity is unavailable")
	}
	tool, err := s.identifyFFmpeg(ctx, ffmpeg)
	if err != nil {
		return nil, tools.MediaToolIdentity{}, err
	}
	built, err := mediaassets.BuildDerivative(ctx, mediaassets.DerivativeRequest{
		ClipDir: s.clipDir, Source: source, Input: input,
		Recipe: tools.EvidenceDerivativeRecipe(enc.profile), Host: enc.host, Tool: tool,
		FFmpegPath: ffmpeg, Probe: s.probe, Diagnostics: s.diagnostics,
		Transcode: s.evidenceTranscode, Verify: s.verifyDerivative,
		OnProgress: func(percent int) { pipelinestate.ReportProgress(ctx, pipelinestate.StageTranscode, percent*40/100) },
		Storage:    storage,
	})
	if err != nil {
		return nil, tools.MediaToolIdentity{}, err
	}
	return &built, tool, nil
}
