package acquisition

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loomarr/loomarr/internal/filler/source"
)

// Auto-fetch (§10 V38b): a registered, enabled source is polled on a schedule and new items
// download without anyone asking.
//
// This supersedes §15's "there is no unattended crawler". ⚠ **The superseded rule's concern was
// legitimate — unattended fetching can fill a stranger's disk — so it survives as LIMITS rather
// than as a prohibition**, and every one of them fails toward doing less. The failure mode being
// designed against is "add a source, wake up to 8,000 files".
//
// Three properties §10 marks non-negotiable, each enforced here:
//
//  1. Only registered, ENABLED sources are polled. The Sources switch claims Loomarr "stops
//     scanning, searching and downloading" from a source that is off; auto-fetch honouring
//     anything less makes that copy false.
//  2. Everything fetched arrives HELD. Auto-fetch does not bypass the lifecycle — the clip is
//     still conditioned and classified by the pipeline before it can play. The unattended
//     step is ACQUISITION, never ADMISSION.
//  3. A limit that stops the fetch is REPORTED. A crawler that quietly does nothing is
//     indistinguishable from one that is broken.

// FetchStore is the slice of the store the fetch job needs.
type FetchStore interface {
	ListFetchSources(ctx context.Context) ([]FetchSource, error)
	// ListAcquisitionRemoteStates is the typed, durable authority for remote-item identity.
	// Paths cannot prove which provider/source produced a filename.
	ListAcquisitionRemoteStates(ctx context.Context) (map[string]ExistingRemoteState, error)
	// CatalogSize is how many clips count toward the catalog limit: those on air and those held, which
	// are on disk as well. A removed clip does not, so one that Loomarr lets go makes room for its
	// replacement.
	CatalogSize(ctx context.Context) (int, error)
	ClaimCheck(ctx context.Context, id string, observedLastCheck, now, leaseUntil time.Time) (bool, error)
	CompleteCheck(ctx context.Context, id string, leaseUntil time.Time, completion SourceCheckCompletion) error
	// ListWaiting returns the items earlier checks of a source left (SourceCheckCompletion.Waiting).
	// One acquired since by another route is among them until a check settles it.
	ListWaiting(ctx context.Context, id string) ([]source.Item, error)
	FailCheck(ctx context.Context, id string, leaseUntil, retryAt time.Time) error
	// MarkFetched stamps a source that successfully queued at least one item.
	//
	// ⚠ Without this the Sources tab reads "never fetched" forever while auto-fetch runs behind
	// it — the row would describe a source nobody had touched, on an install downloading from it
	// every six hours. `MarkFillerSourceFetched` shipped with V33 and had no production caller
	// until now, which is exactly how it stayed easy to forget.
	MarkFetched(ctx context.Context, id string, at time.Time) error
}

// FetchIngestor hands URLs to the ordinary ingest path.
//
// ⚠ The SAME path a queued search result or an approved pull uses. A second downloader is the
// shape §10 rejects by name, and it is how one route would quietly stop honouring the lifecycle.
type FetchIngestor interface {
	Ingest(ctx context.Context, req IngestRequest) (string, error)
}

// Fetcher polls registered sources.
type Fetcher struct {
	store FetchStore
	// providers lists each source; Kind names the provider that does.
	providers *source.Registry
	ingest    FetchIngestor
	limits    FetchLimits
	log       *slog.Logger
	now       func() time.Time
	gaps      func(context.Context) (CoverageGaps, error)
	open      OpenSearcher
	// inertLogged holds the provider IDs a pass has already reported as not fetched, so a source
	// that stays due is reported once rather than every minute.
	inertLogged sync.Map
	// downloads remembers the items whose download failed, so the pass leaves a resting one alone
	// and retries a due one. Nil leaves failures to the next listing.
	downloads DownloadLedger
	// rested lists the ads that may be fetched again (WithReturns). Nil lets none return.
	rested func(context.Context) ([]RestedAd, error)
	// metUntil is when a met pool target is next read again, in Unix milliseconds. A met pass
	// claims no source, so every source stays due and each minute's wake would otherwise re-read
	// every channel's coverage and the household's airings.
	metUntil atomic.Int64
	// room is what the last checks lacked disk or a place in the catalog for (WaitingForRoom,
	// WaitingForPlaces).
	room roomAsks
}

// TargetRecheck is how long an unattended pass that found the pool target met waits before reading
// it again.
const TargetRecheck = 15 * time.Minute

// WithCoverageGaps steers each pass toward what the live channels' ad sets are short of (#749,
// NewCoverageGaps). Optional: without it a pass ranks by quality and diversity alone, and what it is
// refused room for has none made for it.
func (f *Fetcher) WithCoverageGaps(gaps func(context.Context) (CoverageGaps, error)) *Fetcher {
	f.gaps = gaps
	return f
}

// WithDownloads gives the Fetcher the record of failed downloads (#3855): a source check skips an
// item that is resting, and a scheduled pass retries each item whose time has come, including one
// no listing offers any more.
func (f *Fetcher) WithDownloads(ledger DownloadLedger) *Fetcher {
	f.downloads = ledger
	return f
}

// WithOpenSearch lets a pass the sources left short search the whole provider for nearby stations
// (#2059 decisions 10 and 11). Optional: without it a pass searches only inside its sources.
func (f *Fetcher) WithOpenSearch(open OpenSearcher) *Fetcher {
	f.open = open
	return f
}

// NewFetcher builds the automatic-download worker. Source policy, including whether any source
// should run at all, arrives through ListFetchSources on every pass so global and per-source edits
// hot-apply through one authority.
func NewFetcher(store FetchStore, providers *source.Registry, ingest FetchIngestor, limits FetchLimits, log *slog.Logger) *Fetcher {
	return &Fetcher{
		store: store, providers: providers, ingest: ingest, limits: limits, log: log, now: time.Now,
	}
}

// WithClock injects the clock, so a test can assert WHAT was stamped rather than merely that
// something was.
func (f *Fetcher) WithClock(now func() time.Time) *Fetcher {
	f.now = now
	return f
}

// FetchResult reports what one pass did — and, when it did nothing, WHY.
type FetchResult struct {
	SourcesPolled int
	Queued        int
	// Skipped counts items already in the catalog.
	Skipped int
	// Outcomes is the closed explanation of the items considered by this pass.
	Outcomes source.Outcomes
	// MaxPerCheck is the selected source's effective cap on a manual run.
	MaxPerCheck int
	// StoppedBy names the limit that ended the pass early ("catalog", "provider", "target" for a
	// met pool target, "room" for a batch cut to what the disk had room for, or ""). ⚠ Reported
	// rather than logged-and-forgotten: an operator whose catalog stopped growing must be able
	// to see which ceiling stopped it (§10).
	StoppedBy string
}

// FetchStatus is the current answer to “why will auto-fetch do no work?”. It is recomputed from the
// same live catalog limit Run uses, so the UI does not infer health from a
// stale last-run log line.
type FetchStatus struct {
	Enabled bool
	// StoppedBy is "catalog" when the catalog is at its limit, a set is short, and too few clips can make
	// way, or for a day nobody could tell. A catalog at its limit whose sets are full, or that has clips to
	// spare, needs nobody's attention.
	StoppedBy    string
	CatalogClips int
	MaxCatalog   int
}

func (f *Fetcher) Status(ctx context.Context) (FetchStatus, error) {
	status := FetchStatus{}
	sources, err := f.store.ListFetchSources(ctx)
	if err != nil {
		return status, fmt.Errorf("list sources: %w", err)
	}
	for _, src := range sources {
		if _, fetched := f.providers.Lister(source.ID(src.Kind)); fetched && src.Enabled && !src.NeverFetch && src.URI != "" {
			status.Enabled = true
			break
		}
	}
	if status.CatalogClips, err = f.store.CatalogSize(ctx); err != nil {
		return status, fmt.Errorf("count catalog: %w", err)
	}
	status.MaxCatalog = f.limits.MaxCatalogClips()
	if status.Enabled && status.MaxCatalog > 0 && status.CatalogClips >= status.MaxCatalog && f.room.tooSmall(f.now()) {
		status.StoppedBy = "catalog"
	}
	return status, nil
}

// Run retries the failed downloads that are due, then polls the enabled sources whose effective
// interval has elapsed. The retries come first so that an item the listing also offers is queued
// once: a retry's claim leaves it resting, and the check skips a resting item.
func (f *Fetcher) Run(ctx context.Context) (FetchResult, error) {
	var retried FetchResult
	if err := f.retryDownloads(ctx, &retried); err != nil {
		return retried, err
	}
	res, err := f.run(ctx, "", true)
	res.Queued += retried.Queued
	res.Skipped += retried.Skipped
	if res.StoppedBy == "" {
		res.StoppedBy = retried.StoppedBy
	}
	return res, err
}

// RunSource performs one deliberate, bounded pass for a single registered source. The operator's
// click is not an unattended schedule, so it ignores the global/per-source timing opt-outs while
// retaining the source's enabled switch and every disk/catalog/per-run safety ceiling.
func (f *Fetcher) RunSource(ctx context.Context, sourceID string) (FetchResult, error) {
	return f.run(ctx, sourceID, false)
}

// run is one fetch pass: the due sources in region order, each checked by checkSource, then open
// search for whatever the sources left short, then the ads that may return for what is left of that.
func (f *Fetcher) run(ctx context.Context, sourceID string, scheduled bool) (FetchResult, error) {
	var res FetchResult
	srcs, err := f.store.ListFetchSources(ctx)
	if err != nil {
		return res, fmt.Errorf("list sources: %w", err)
	}
	f.room.keep(srcs, f.now())
	p := &fetchPass{f: f, scheduled: scheduled, res: &res, providerQueued: map[string]int{}}
	p.globalPerRun, p.providerLimit = f.passLimits()
	if sourceID != "" {
		if res.MaxPerCheck, err = p.manualCap(srcs, sourceID); err != nil {
			return res, err
		}
	}

	// Resolve the due set before reading catalog or filesystem capacity. The scheduler wakes once
	// a minute, while an ordinary source is due every six hours; an idle wake must remain a cheap
	// source-state read rather than walking the filler directory 359 extra times between checks.
	now := f.now()
	due, err := f.dueSources(srcs, sourceID, scheduled, now)
	if err != nil {
		return res, err
	}
	if len(due) == 0 {
		if scheduled {
			f.room.clearPlaces() // a full catalog leaves its sources due, so no check waits for a place
		}
		return res, nil
	}
	if scheduled && now.UnixMilli() < f.metUntil.Load() {
		res.StoppedBy = "target"
		return res, nil
	}
	// Home sources first, then each fallback country's in preference order (#2035): a per-provider
	// limit reached partway through the pass is then spent on the home country.
	slices.SortStableFunc(due, func(a, b FetchSource) int { return a.Region - b.Region })

	stop, err := p.prepare(ctx, now)
	if err != nil {
		return res, err
	}
	if p.gaps.Only { // sets that can't be read say nothing of what fits them
		f.room.setRest(p.gaps.missing(p.globalPerRun))
	}
	switch {
	case !scheduled: // a person's own check says nothing of what the sets wait for
	case stop && !p.targeted: // nor does a full catalog, of sets that can't be read
	case stop && res.StoppedBy == "catalog":
		// One source's share and not all the sets lack: whether any source has more is only known once it
		// is asked, and a clip that has made way for nothing is lost.
		f.room.setPlaces(min(p.gaps.Short(), p.globalPerRun), now)
	case stop:
		f.room.clear() // nothing is fetched until a set is short again
	default:
		f.room.clearPlaces()
	}
	if stop {
		return res, nil
	}
	for _, src := range due {
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		default:
		}
		done, err := p.checkSource(ctx, src)
		if err != nil {
			return res, err
		}
		if done {
			break
		}
	}
	if err := p.searchOpen(ctx); err != nil {
		return res, err
	}
	if err := p.bringBack(ctx, srcs, now); err != nil {
		return res, err
	}
	if p.targetMet() {
		f.room.clear()
	}
	if res.Queued > 0 {
		f.log.Info("filler auto-fetch", "sources", res.SourcesPolled, "queued", res.Queued, "skipped", res.Skipped)
	}
	if res.StoppedBy == "provider" && f.log != nil {
		f.log.Info("filler auto-fetch paused at the provider pass limit",
			"max_per_provider", p.providerLimit,
			"note", "remaining due sources will be considered on the next scheduler pass")
	}
	return res, nil
}
