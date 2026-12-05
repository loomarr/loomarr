package app

import (
	"context"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
)

func manualIngest(urls ...string) acquisition.IngestRequest {
	return acquisition.NewManualIngest(urls)
}

func pullIngest(
	pullID string,
	targets []acquisition.AcquisitionTarget,
	commit func(context.Context, acquisition.AcquisitionRun) error,
) acquisition.IngestRequest {
	return acquisition.NewPullIngest(pullID, targets, commit)
}
