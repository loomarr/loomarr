package app

import (
	"context"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
)

func manualIngest(urls ...string) acquisition.IngestRequest {
	return acquisition.IngestRequest{Origin: acquisition.OriginManual, URLs: urls}
}

func pullIngest(
	pullID string,
	targets []acquisition.AcquisitionTarget,
	commit func(context.Context, acquisition.AcquisitionRun) error,
) acquisition.IngestRequest {
	return acquisition.IngestRequest{Origin: acquisition.OriginPull, PullID: pullID, Targets: targets, Commit: commit}
}
