package app

import (
	"context"
	"fmt"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/source"
)

// sourceIngest is the request auto-fetch sends: items inside an archive.org source that is
// already registered, which downloads them and registers nothing.
func sourceIngest(urls ...string) acquisition.IngestRequest {
	items := make([]source.Item, 0, len(urls))
	for i, url := range urls {
		items = append(items, source.Item{ID: fmt.Sprintf("item-%d", i), URL: url})
	}
	return acquisition.NewSourceIngest("archive-collection", "archive", items)
}

// askedIngest is the request an operator's pasted URLs make: the URL path, where the provider is
// read from each URL, plus remembering each as a source when the adapter has a source store.
func askedIngest(urls ...string) acquisition.IngestRequest {
	return acquisition.NewAskedIngest(urls)
}

func pullIngest(
	pullID string,
	targets []acquisition.AcquisitionTarget,
	commit func(context.Context, acquisition.AcquisitionRun) error,
) acquisition.IngestRequest {
	return acquisition.NewPullIngest(pullID, targets, commit)
}
