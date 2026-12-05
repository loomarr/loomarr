package acquisition

import (
	"context"
	"errors"
	"fmt"

	"github.com/loomarr/loomarr/internal/filler/source"
)

// Origin says which kind of caller asks for a download, and so which fields an IngestRequest
// carries.
type Origin string

const (
	// OriginManual downloads the URLs and registers nothing.
	OriginManual Origin = "manual"
	// OriginAsked is OriginManual for the one path where an operator named the target, which is
	// also remembered as a source.
	//
	// ⚠ Registration belongs to this origin alone: auto-fetch passes the URL of every ITEM inside
	// an already-registered collection, so registering those turns one fetch of 30 clips into 30
	// sources. Only the caller knows which it holds.
	OriginAsked Origin = "asked"
	// OriginSource downloads the exact items listed inside a registered source. The source
	// identity and provider kind are server-owned policy; an item's ID preserves provider
	// deduplication, and an item is never registered as another source.
	OriginSource Origin = "source"
	// OriginPull downloads an approved pull's exact plan, committing the approval before launch.
	OriginPull Origin = "pull"
)

// IngestRequest is one request to download filler. Its fields are unexported: each origin has one
// constructor that takes exactly the fields that origin carries, so a request that mixes origins
// cannot be written. The zero value has no origin and fails Validate.
type IngestRequest struct {
	origin Origin

	// urls are the targets of OriginManual and OriginAsked.
	urls []string

	// sourceID and sourceKind attribute an OriginSource download, and items are its targets.
	sourceID   string
	sourceKind string
	items      []source.Item

	// pullID, targets and commit belong to OriginPull. commit is required; it is called exactly
	// once with the queued run before the downloader launches, and its failure starts no work.
	pullID  string
	targets []AcquisitionTarget
	commit  func(context.Context, AcquisitionRun) error
}

// NewManualIngest requests a download of urls that registers nothing.
func NewManualIngest(urls []string) IngestRequest {
	return IngestRequest{origin: OriginManual, urls: urls}
}

// NewAskedIngest requests a download of urls an operator named, which also registers each as a
// source.
func NewAskedIngest(urls []string) IngestRequest {
	return IngestRequest{origin: OriginAsked, urls: urls}
}

// NewSourceIngest requests a download of items listed inside the registered source sourceID of
// provider kind sourceKind.
func NewSourceIngest(sourceID, sourceKind string, items []source.Item) IngestRequest {
	return IngestRequest{origin: OriginSource, sourceID: sourceID, sourceKind: sourceKind, items: items}
}

// NewPullIngest requests a download of an approved pull's exact targets. commit is called once
// with the queued run before the downloader launches.
func NewPullIngest(pullID string, targets []AcquisitionTarget, commit func(context.Context, AcquisitionRun) error) IngestRequest {
	return IngestRequest{origin: OriginPull, pullID: pullID, targets: targets, commit: commit}
}

// Origin is the kind of caller that made the request.
func (r IngestRequest) Origin() Origin { return r.origin }

// URLs are the named targets of an OriginManual or OriginAsked request.
func (r IngestRequest) URLs() []string { return r.urls }

// PullID is the pull an OriginPull request approves, or empty for any other origin.
func (r IngestRequest) PullID() string { return r.pullID }

// Commit is the approval hook of an OriginPull request, or nil for any other origin.
func (r IngestRequest) Commit() func(context.Context, AcquisitionRun) error { return r.commit }

// Validate reports a request the constructors cannot rule out: the zero value, which has no
// origin, and a pull without its commit. An empty target list is not judged here: the ingest
// refuses it once it knows downloading is available.
func (r IngestRequest) Validate() error {
	switch r.origin {
	case OriginManual, OriginAsked, OriginSource:
		return nil
	case OriginPull:
		if r.commit == nil {
			return errors.New("pull approval commit is required")
		}
		return nil
	default:
		return fmt.Errorf("unknown filler ingest origin %q", r.origin)
	}
}

// Trigger is what the durable run records as the initiating policy.
func (r IngestRequest) Trigger() Trigger {
	switch r.origin {
	case OriginSource:
		return TriggerSource
	case OriginPull:
		return TriggerPull
	default:
		return TriggerManual
	}
}

// AcquisitionTargets is what a valid request downloads.
func (r IngestRequest) AcquisitionTargets() []AcquisitionTarget {
	if r.origin == OriginPull {
		return r.targets
	}
	targets := make([]AcquisitionTarget, 0, len(r.urls)+len(r.items))
	for _, url := range r.urls {
		targets = append(targets, AcquisitionTarget{SourceID: r.sourceID, Kind: r.sourceKind, URL: url})
	}
	for _, item := range r.items {
		targets = append(targets, AcquisitionTarget{
			SourceID: r.sourceID, RemoteID: item.ID, Kind: r.sourceKind, URL: item.URL,
			DurationMS: int64(item.DurationMS), Height: item.Height, Gap: item.Gap,
		})
	}
	return targets
}
