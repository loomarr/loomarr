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
	// OriginSource downloads from a registered source, either its URLs or the exact items listed
	// inside it. The source identity and provider kind are server-owned policy; an item's ID
	// preserves provider deduplication, and an item is never registered as another source.
	OriginSource Origin = "source"
	// OriginPull downloads an approved pull's exact plan, committing the approval before launch.
	OriginPull Origin = "pull"
)

// IngestRequest is one request to download filler.
type IngestRequest struct {
	Origin Origin

	// URLs are the targets of OriginManual and OriginAsked, and of OriginSource without Items.
	URLs []string

	// SourceID and SourceKind attribute an OriginSource download.
	SourceID   string
	SourceKind string
	// Items are the listed items of an OriginSource download, instead of URLs.
	Items []source.Item

	// PullID, Targets and Commit belong to OriginPull. Commit is required; it is called exactly
	// once with the queued run before the downloader launches, and its failure starts no work.
	PullID  string
	Targets []AcquisitionTarget
	Commit  func(context.Context, AcquisitionRun) error
}

// Validate reports a request whose fields do not fit its origin. An empty target list is not
// judged here: the ingest refuses it once it knows downloading is available.
func (r IngestRequest) Validate() error {
	hasSource := r.SourceID != "" || r.SourceKind != ""
	hasPull := r.PullID != "" || r.Commit != nil || len(r.Targets) > 0
	switch r.Origin {
	case OriginManual, OriginAsked:
		if hasSource || hasPull || len(r.Items) > 0 {
			return fmt.Errorf("a %s filler ingest takes only URLs", r.Origin)
		}
	case OriginSource:
		if hasPull {
			return errors.New("a source filler ingest takes no pull fields")
		}
		if len(r.URLs) > 0 && len(r.Items) > 0 {
			return errors.New("a source filler ingest takes URLs or items, not both")
		}
	case OriginPull:
		if r.Commit == nil {
			return errors.New("pull approval commit is required")
		}
		if hasSource || len(r.URLs) > 0 || len(r.Items) > 0 {
			return errors.New("a pull filler ingest takes only its planned targets")
		}
	default:
		return fmt.Errorf("unknown filler ingest origin %q", r.Origin)
	}
	return nil
}

// Trigger is what the durable run records as the initiating policy.
func (r IngestRequest) Trigger() Trigger {
	switch r.Origin {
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
	if r.Origin == OriginPull {
		return r.Targets
	}
	targets := make([]AcquisitionTarget, 0, len(r.URLs)+len(r.Items))
	for _, url := range r.URLs {
		targets = append(targets, AcquisitionTarget{SourceID: r.SourceID, Kind: r.SourceKind, URL: url})
	}
	for _, item := range r.Items {
		targets = append(targets, AcquisitionTarget{
			SourceID: r.SourceID, RemoteID: item.ID, Kind: r.SourceKind, URL: item.URL,
			DurationMS: int64(item.DurationMS), Height: item.Height, Gap: item.Gap,
		})
	}
	return targets
}
