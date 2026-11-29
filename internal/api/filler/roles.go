package filler

import (
	"context"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/operator"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// Roles is what the filler routes ask of the filler subsystem (§10), one narrow interface per
// route group. Every field is optional: a nil role leaves its routes answering 501. Clip edits
// read and write the store directly; descriptive enrichment is automatic background work rather
// than an API command.
type Roles struct {
	// Readiness backs the overview's readiness report and storage cleanup.
	Readiness ReadinessService
	// Catalog backs the catalog sync and the operator's own URL ingest.
	Catalog CatalogService
	// Sources backs provider discovery, source checks and queueing a source's item.
	Sources SourceService
	// Discovery backs the read-only archive listings.
	Discovery DiscoveryService
	// Pulls backs pull approval.
	Pulls PullService
	// Splits backs compilation detection and cut confirmation.
	Splits SplitService
	// Rewinder backs Incoming's recovery actions.
	Rewinder Rewinder
	// FetchStatus backs the watch header's auto-fetch state.
	FetchStatus FetchStatusService
}

// ReadinessService answers the Filler overview and its storage cleanup.
type ReadinessService interface {
	// Readiness is the one server-owned operational summary used by the Filler overview.
	Readiness(ctx context.Context) (filler.Readiness, error)
	// PreviewStorageCleanup and CleanupStorage expose only terminal private staging proven safe
	// to remove. They never select catalog media or unresolved recovery evidence.
	PreviewStorageCleanup(ctx context.Context) (acquisition.StorageCleanupPreview, error)
	CleanupStorage(ctx context.Context) (acquisition.StorageCleanupResult, error)
}

// CatalogService brings clips into the catalog on an operator's request.
type CatalogService interface {
	// Sync reconciles the clip catalog from the media server's filler library.
	Sync(ctx context.Context) (total, added, updated, pruned int, err error)
	// Ingest downloads into the drop-folder, returning a job id immediately (§10). Downloads take
	// minutes to hours, so this is fire-and-report: progress arrives on the SSE bus as
	// `filler_ingest` frames, the same shape the model pull uses (§8.1).
	// ErrIngestUnavailable when the running image lacks the tooling.
	Ingest(ctx context.Context, req acquisition.IngestRequest) (jobID string, err error)
}

// SourceService backs the Sources page.
type SourceService interface {
	// SuggestSources and ResolveSource are read-only provider discovery. They create no registry
	// row and grant no acquisition authority; POST /v1/filler/sources remains that boundary.
	SuggestSources(ctx context.Context, provider, query string, limit int) ([]source.Suggestion, error)
	ResolveSource(ctx context.Context, provider, input string) (source.Suggestion, error)
	// Fetch runs one bounded acquisition pass over enabled remote sources. It is the same
	// operation the scheduled filler-fetch job runs; the Sources page uses it to run that policy
	// now rather than merely scanning local files and claiming a remote fetch succeeded.
	Fetch(ctx context.Context, sourceID string) (acquisition.FetchResult, error)
	// Sync catalogs what a source check brought in.
	Sync(ctx context.Context) (total, added, updated, pruned int, err error)
	// Ingest queues exact candidates discovered inside one registered source.
	Ingest(ctx context.Context, req acquisition.IngestRequest) (jobID string, err error)
}

// DiscoveryService lists candidate clips without downloading anything.
type DiscoveryService interface {
	// Discover searches archive.org for candidate clips WITHOUT downloading anything (§10,
	// V33). One search request whatever the result count — the operator is deciding what to
	// fetch, and making them download gigabytes to find out would defeat the point.
	//
	// ⚠ Unlike an ingest this is SYNCHRONOUS: it is one HTTP call to a public JSON API, fast
	// enough to answer in the request, so there is no job to report on. That asymmetry is
	// deliberate — a job id for a sub-second read would be ceremony the caller has to poll.
	Discover(ctx context.Context, query string, limit int) ([]DiscoveredClip, int, error)
	// DiscoverCollection lists ONE named collection, downloading nothing (§10, V17d). Same
	// contract as Discover — synchronous, listing-only — with the collection as the argument
	// instead of a keyword. This is the starter pack: a curated collection an operator keeps
	// or excludes from before anything is fetched, so a suggested pack and a search result
	// travel the same path rather than the pack growing its own acquisition route.
	//
	// `ref` accepts a full URL, a /details/<id> path, or a bare identifier — the spellings
	// an ingest takes, so an operator pasting a URL need not know which form is wanted.
	// When query is non-empty, results are filtered within the named collection. An empty query
	// lists the collection, preserving the starter-pack browse path.
	DiscoverCollection(ctx context.Context, ref, query string, limit int) ([]DiscoveredClip, int, error)
	// EnrichDiscovered fills in duration + quality for specific results, ON DEMAND.
	//
	// ⚠ Separate from Discover because it is a DIFFERENT cost, measured: a listing is one
	// request, while these fields are one `/metadata/<id>` call per row — 22.6s for a page of
	// 25 against the live API, and worse if the fan-out is widened, because archive.org
	// throttles. So a client asks only for the rows a person is actually looking at.
	//
	// Returns what it learned, keyed by id; an id it could not answer for is simply absent
	// rather than zero, because 0 means "unknown" to every caller and a map entry saying 0
	// would be indistinguishable from a genuinely empty clip.
	EnrichDiscovered(ctx context.Context, ids []string) (map[string]DiscoveredClipStats, error)
}

// PullService launches the downloads of an approved pull.
type PullService interface {
	// Ingest validates readiness, constructs the queued run, and calls the request's commit
	// before launching the ordinary downloader. A failed commit must not start any work.
	Ingest(ctx context.Context, req acquisition.IngestRequest) (jobID string, err error)
}

// SplitService proposes and commits the cuts of a compilation.
type SplitService interface {
	// Split proposes cuts for a compilation clip (§10, V34). Fire-and-report like an
	// ingest — detection runs minutes per file, so progress arrives on the SSE bus
	// as `filler_split` frames and the finished proposal is read back via
	// GET /v1/filler/splits/{id}. The clip must exist (ErrNotFound otherwise).
	Split(ctx context.Context, clipID string) (jobID string, err error)
	// ConfirmSplit commits the operator's reviewed cut list (§10, V34): the ONLY
	// path by which proposal segments become catalog clips. Synchronous — stream
	// copy cuts seek rather than decode, so this is seconds, not the detection's
	// minutes. splitjob.ErrSplitValidation ⇒ 422; a missing proposal ⇒ ErrNotFound.
	ConfirmSplit(ctx context.Context, proposalID string, segments []split.Segment) error
}

// Rewinder is the recovery seam behind the Incoming UI. A runtime without a pipeline leaves it nil
// and reports 501.
type Rewinder interface {
	Rewind(ctx context.Context, hash string, from pipelinestate.StageID, force bool) error
	RetryFailure(ctx context.Context, hash string) error
}

// FetchStatusService reports what auto-fetch is doing.
type FetchStatusService interface {
	FetchStatus(context.Context) (acquisition.FetchStatus, error)
}

// TaxonomyEditor is the deep graph-edit module used by taxonomy writes. The store still owns the
// atomic graph transaction; this seam adds an authoritative preview and post-commit channel
// convergence without making HTTP handlers understand either implementation.
type TaxonomyEditor interface {
	Preview(ctx context.Context, edit clipstore.TaxonomyEdit) (operator.Impact, error)
	Apply(ctx context.Context, edit clipstore.TaxonomyEdit) (operator.Impact, error)
}
