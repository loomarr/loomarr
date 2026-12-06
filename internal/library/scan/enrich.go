package scan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	mp "github.com/loomarr/loomarr/internal/library/metadataprovider"
	"github.com/loomarr/loomarr/internal/library/scan/progress"
	"github.com/loomarr/loomarr/internal/library/tmdb"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
)

// Enricher defaults (decision 20).
const (
	// EnrichInterval is how often the Enricher looks for titles to fetch.
	EnrichInterval = time.Minute
	// EnrichRefresh is how old a record may grow before it is fetched again. Each tick refetches a
	// share of the cache, so the whole of it is refreshed once per period, spread out.
	EnrichRefresh = 90 * 24 * time.Hour
	// enrichNewBatch caps the titles fetched for the first time in one tick.
	enrichNewBatch = 200
	// enrichRetry holds a failed fetch back.
	enrichRetry = 6 * time.Hour
)

// catalogVersions is the shape of record each kind is read in now. Raising a kind's version when
// the scanner starts reading something a cached record lacks fetches every record of that kind
// again, ahead of the refresh, as if new; a kind not listed is version 0.
//
//	series 1: a series counts its other episode orderings (decision 53).
//	series 2: a series carries each season's poster.
//	movie 1, series 3: every studio or network, the tagline, countries and trailer (decision 46).
//	movie 2, series 4: the main cast and key crew, a series' creators (decision 49).
//	series 5: a series lists its other episode orders, not only counts them (decision 53).
var catalogVersions = map[string]int{string(mp.KindMovie): 2, string(mp.KindSeries): 5}

// EnrichStore is the cache the Enricher fills.
type EnrichStore interface {
	DueLibraryCatalog(ctx context.Context, due librarystore.LibraryCatalogDue) ([]librarystore.LibraryCatalogKey, error)
	CountLibraryCatalog(ctx context.Context) (int, error)
	CountDueLibraryCatalog(ctx context.Context, due librarystore.LibraryCatalogDue) (int, error)
	LibraryCatalogTitle(ctx context.Context, key librarystore.LibraryCatalogKey) (string, int, error)
	SaveLibraryCatalog(ctx context.Context, key librarystore.LibraryCatalogKey, record string, version int, language string, at time.Time) (bool, error)
	FailLibraryCatalog(ctx context.Context, key librarystore.LibraryCatalogKey, retryAt time.Time) error
	LibraryCatalogWaiting(ctx context.Context, now time.Time) (librarystore.LibraryCatalogWaiting, error)
	RewriteLibraryCatalogFiles(ctx context.Context, key librarystore.LibraryCatalogKey) ([]librarystore.LibraryFilePath, error)
}

// Enricher fetches the catalog records the walk asked for (#2151, decision 20): titles new to the
// cache first, then a share of the oldest, so every record is refreshed within EnrichRefresh. A
// record that changed sends its titles' folders to the scanner, which writes them again with it.
type Enricher struct {
	Store EnrichStore
	// Provider is the catalog (TMDB). One that is not configured fetches nothing, and is asked
	// again next tick.
	Provider mp.Provider
	// Rewrite asks for a pass over folders under a root.
	Rewrite func(root string, dirs ...string)
	// Settled reports whether every pass Rewrite asked for has run; nil is always settled. Step 3
	// ends only once it does, and whatever ends a pass must Wake the Enricher to see it.
	Settled func() bool
	// Language is the language records are read in now ("en-US"); a record cached in another is
	// fetched again first (decision 21). Nil, or "", checks none.
	Language func() string
	// Enabled is the scanner's kill switch; nil is on. Off, nothing is fetched.
	Enabled  func() bool
	Interval time.Duration
	Refresh  time.Duration
	Now      func() time.Time
	Log      *slog.Logger
	// Sleep waits between fetches, per the provider's rate hint; nil sleeps on the clock.
	Sleep func(ctx context.Context, d time.Duration) error
	// Tracker records the fetches of new titles, step 3 of an import; nil records none.
	Tracker *progress.Tracker

	// woken holds one ask to look up new titles ahead of the next tick; wakeOnce makes it.
	woken    chan struct{}
	wakeOnce sync.Once

	// lookups is how the last lookup went, for Settings → Library and the Library's line.
	mu      sync.Mutex
	lookups Lookups
}

// LookupState is whether details can be looked up now, and when not, why.
type LookupState string

const (
	// LookupsOK: the last lookup answered, or none has been tried.
	LookupsOK LookupState = "ok"
	// LookupsNoKey: the catalog has no key, so nothing is looked up until one is added.
	LookupsNoKey LookupState = "no_key"
	// LookupsKeyRefused: the catalog turned the key down.
	LookupsKeyRefused LookupState = "key_refused"
	// LookupsUnreachable: the catalog didn't answer, or answered with an error.
	LookupsUnreachable LookupState = "unreachable"
)

// Lookups is how the Enricher's last lookup went.
type Lookups struct {
	State LookupState
	// RetryAt is when the next try is, after a failed one; zero otherwise.
	RetryAt time.Time
}

// Lookups reports how the last lookup went. Safe on a nil Enricher, which reads as ok.
func (e *Enricher) Lookups() Lookups {
	if e == nil {
		return Lookups{State: LookupsOK}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.lookups.State == "" {
		return Lookups{State: LookupsOK}
	}
	return e.lookups
}

// setLookups records how a lookup went, and says so in the log when that changed: a catalog that
// stopped answering is a warning, never only a debug line.
func (e *Enricher) setLookups(next Lookups, err error) {
	e.mu.Lock()
	was := e.lookups.State
	e.lookups = next
	e.mu.Unlock()
	if was == next.State || (was == "" && next.State == LookupsOK) {
		return
	}
	switch next.State {
	case LookupsOK:
		e.log().Info("library enrich: details are being looked up again")
	case LookupsNoKey:
		e.log().Info("library enrich: no catalog key; details wait until one is added")
	default:
		e.log().Warn("library enrich: the catalog can't be used; titles wait for their details",
			"why", string(next.State), "retry_at", next.RetryAt, "err", err)
	}
}

// Run fetches until ctx ends: everything due at each tick, and the titles new to the cache as soon
// as Wake asks.
func (e *Enricher) Run(ctx context.Context) {
	tick := time.NewTicker(orDuration(e.Interval, EnrichInterval))
	defer tick.Stop()
	refresh := true
	for {
		if err := e.tick(ctx, refresh); err != nil && ctx.Err() == nil {
			e.log().Warn("library enrich: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			refresh = true
		case <-e.wake():
			refresh = false
		}
	}
}

// Wake asks Run to look up the titles new to the cache without waiting for the next tick: an
// import wrote titles, and step 3 follows step 2 at once instead of up to a tick later. It never
// blocks, and asks made while a lookup runs fold into one. Safe on a nil Enricher.
func (e *Enricher) Wake() {
	if e == nil {
		return
	}
	select {
	case e.wake() <- struct{}{}:
	default:
	}
}

// wake is the one-slot channel Wake fills and Run drains.
func (e *Enricher) wake() chan struct{} {
	e.wakeOnce.Do(func() { e.woken = make(chan struct{}, 1) })
	return e.woken
}

// Tick fetches what is due now. It stops early when the catalog cannot be reached at all.
//
// Fetching the titles new to the cache is step 3 of an import ("Looking up details"): it runs
// from the first one fetched until a tick finds none due as new or the catalog can't be reached,
// and counts each fetched.
// The share of old records refreshed each tick is not part of it.
func (e *Enricher) Tick(ctx context.Context) error { return e.tick(ctx, true) }

// tick fetches the titles new to the cache and, when refresh is set, this tick's share of the
// oldest records. A lookup Wake asked for refreshes none: the share is sized for one tick per
// Interval, and every extra tick taking one would refresh the cache faster than Refresh says.
func (e *Enricher) tick(ctx context.Context, refresh bool) error {
	if e.Enabled != nil && !e.Enabled() {
		e.Tracker.End(progress.StepLookingUp)
		return nil
	}
	now := e.now()
	due := e.due(now)
	due.New = enrichNewBatch
	fresh, err := e.Store.DueLibraryCatalog(ctx, due)
	if err != nil {
		return err
	}
	var stale []librarystore.LibraryCatalogKey
	if refresh {
		total, err := e.Store.CountLibraryCatalog(ctx)
		if err != nil {
			return err
		}
		// Records the change feed named come before the oldest, and are not new titles: they
		// are no part of an import's step 3.
		due.New, due.Changed, due.Stale = 0, enrichNewBatch, e.staleShare(total)
		if stale, err = e.Store.DueLibraryCatalog(ctx, due); err != nil {
			return err
		}
	}
	isNew := map[librarystore.LibraryCatalogKey]bool{}
	for _, key := range fresh {
		isNew[key] = true
	}
	keys := slices.Concat(fresh, slices.DeleteFunc(stale, func(k librarystore.LibraryCatalogKey) bool { return isNew[k] }))
	gap := e.Provider.Capabilities().Rate.MinInterval
	for i, key := range keys {
		if i > 0 && gap > 0 {
			if err := e.sleep(ctx, gap); err != nil {
				return err
			}
		}
		var name string
		if isNew[key] {
			name = e.title(ctx, key)
			e.Tracker.Current(progress.StepLookingUp, name)
		}
		outcome, err := e.fetch(ctx, key, now)
		if err != nil {
			return err
		}
		switch outcome {
		case fetchUnconfigured:
			// Nothing is looked up until the catalog has a key, so nothing is shown running.
			e.Tracker.End(progress.StepLookingUp)
			return nil
		case fetchFailed:
			// The catalog can't be reached: nothing is moving, so nothing is shown running.
			e.Tracker.End(progress.StepLookingUp)
			return nil
		case fetchHeld:
			// That title waits its retry; the catalog answers, so the next title goes on.
			continue
		}
		if isNew[key] {
			if err := e.begin(ctx, name); err != nil {
				return err
			}
			e.Tracker.Advance(progress.StepLookingUp, 1)
		}
	}
	return e.track(ctx, e.due(e.now()))
}

// begin starts step 3 at the first title looked up (named first), counting it and what is left
// due as new. The step starts only once a lookup succeeds, so a catalog without a key or out of
// reach never shows it.
func (e *Enricher) begin(ctx context.Context, first string) error {
	if e.Tracker == nil || e.Tracker.Active(progress.StepLookingUp) {
		return nil
	}
	left, err := e.Store.CountDueLibraryCatalog(ctx, e.due(e.now()))
	if err != nil {
		return err
	}
	e.Tracker.Begin(progress.StepLookingUp, left+1)
	e.Tracker.Current(progress.StepLookingUp, first)
	return nil
}

// due is what is due at now, uncapped.
func (e *Enricher) due(now time.Time) librarystore.LibraryCatalogDue {
	return librarystore.LibraryCatalogDue{
		Now: now, StaleBefore: now.Add(-orDuration(e.Refresh, EnrichRefresh)),
		Versions: catalogVersions, Language: e.language(),
	}
}

// track counts the titles due as new and tells a running step 3: it grows as more become due and
// ends when none are left.
func (e *Enricher) track(ctx context.Context, due librarystore.LibraryCatalogDue) error {
	if e.Tracker == nil {
		return nil
	}
	left, err := e.Store.CountDueLibraryCatalog(ctx, due)
	switch {
	case err != nil:
		return err
	case left == 0:
		// Nothing is left to fetch, but the titles fetched are written again with their details
		// by a folder pass. Until that has run the step stays, done, rather than the import
		// reading as finished over titles still showing their file names.
		if e.Settled == nil || e.Settled() {
			e.Tracker.End(progress.StepLookingUp)
		} else {
			e.Tracker.Current(progress.StepLookingUp, "")
		}
	case e.Tracker.Active(progress.StepLookingUp):
		e.Tracker.Due(progress.StepLookingUp, left)
	}
	return nil
}

// title names a title being looked up: its name and year as the Library holds them, else its
// catalog key.
func (e *Enricher) title(ctx context.Context, key librarystore.LibraryCatalogKey) string {
	name, year, err := e.Store.LibraryCatalogTitle(ctx, key)
	switch {
	case err != nil || name == "":
		return key.String()
	case year > 0:
		return fmt.Sprintf("%s (%d)", name, year)
	default:
		return name
	}
}

// staleShare is how many old records one tick refreshes: enough that the whole cache is refreshed
// once per Refresh, at least one.
func (e *Enricher) staleShare(total int) int {
	ticks := int(orDuration(e.Refresh, EnrichRefresh) / orDuration(e.Interval, EnrichInterval))
	if ticks < 1 {
		ticks = 1
	}
	return total/ticks + 1
}

// Update fetches one title's record now, for "Update details" (decision 20), and writes its titles
// again when it changed. ErrNoCatalog when the catalog is not configured; ErrCatalogUnreachable
// when it failed, and the record is then tried again later as any failed fetch is.
func (e *Enricher) Update(ctx context.Context, key librarystore.LibraryCatalogKey) error {
	outcome, err := e.fetch(ctx, key, e.now())
	switch {
	case err != nil:
		return err
	case outcome == fetchUnconfigured:
		return ErrNoCatalog
	case outcome == fetchFailed, outcome == fetchHeld:
		return ErrCatalogUnreachable
	}
	return nil
}

// ErrCatalogUnreachable is a catalog fetch that failed: the catalog is down, slow or refused.
var ErrCatalogUnreachable = errors.New("the catalog could not be reached")

// fetchOutcome is how one fetch went.
type fetchOutcome int

const (
	// fetchDone fetched the record, or learned the catalog has no such title.
	fetchDone fetchOutcome = iota
	// fetchUnconfigured is a catalog with no key: nothing can be fetched until it has one.
	fetchUnconfigured
	// fetchFailed is a catalog that failed: the next key would fail too.
	fetchFailed
	// fetchHeld is a fetch that failed for this title alone: it waits enrichRetry, and the next
	// key goes on.
	fetchHeld
)

// catalogFault reports whether a failed fetch says the catalog can't be used now (no key, a key
// turned down, out of reach, overloaded) rather than something about the one title asked for. A
// catalog fault holds no title back: every title is tried again at the next tick, so none waits
// hours after the catalog is fixed.
func catalogFault(err error) bool {
	switch tmdb.FailureClass(err) {
	case tmdb.FailureNoKey, tmdb.FailureUnauthorized, tmdb.FailureRateLimited, tmdb.FailureServerError,
		tmdb.FailureTimeout, tmdb.FailureNetwork:
		return true
	}
	return false
}

// fetch fetches one key.
func (e *Enricher) fetch(ctx context.Context, key librarystore.LibraryCatalogKey, now time.Time) (fetchOutcome, error) {
	ref := mp.Ref{Kind: mp.Kind(key.Kind), ID: mp.ExternalID{Namespace: mp.Namespace(key.Provider), Value: key.ExternalID}}
	rec, fetchErr := e.Provider.Fetch(ctx, ref)
	record := ""
	switch {
	case fetchErr == nil:
		raw, err := json.Marshal(rec)
		if err != nil {
			return fetchDone, err
		}
		record = string(raw)
	case errors.Is(fetchErr, mp.ErrNotFound), errors.Is(fetchErr, mp.ErrUnsupported):
		// The catalog has no such title: remember that, so it is not asked again until the
		// refresh.
	case errors.Is(fetchErr, mp.ErrNotConfigured), errors.Is(fetchErr, tmdb.ErrAPIKeyRequired):
		// The catalog provider says mp.ErrNotConfigured without a key; the TMDB client itself,
		// tmdb.ErrAPIKeyRequired.
		// Not configured: nothing is fetched until it is, and no title is held back for it.
		e.setLookups(Lookups{State: LookupsNoKey}, nil)
		return fetchUnconfigured, nil
	case ctx.Err() != nil:
		return fetchFailed, ctx.Err()
	case catalogFault(fetchErr):
		// Every title would fail the same way: stop, and try them all at the next tick.
		state := LookupsUnreachable
		if tmdb.FailureClass(fetchErr) == tmdb.FailureUnauthorized {
			state = LookupsKeyRefused
		}
		e.setLookups(Lookups{State: state, RetryAt: now.Add(orDuration(e.Interval, EnrichInterval))}, fetchErr)
		return fetchFailed, nil
	default:
		// Something about this title alone: it waits enrichRetry, and the next one goes on.
		if err := e.Store.FailLibraryCatalog(ctx, key, now.Add(enrichRetry)); err != nil {
			return fetchFailed, err
		}
		e.log().Info("library enrich: a title's details couldn't be read; trying it again later",
			"catalog", key.String(), "retry_at", now.Add(enrichRetry), "err", fetchErr)
		return fetchHeld, nil
	}
	e.setLookups(Lookups{State: LookupsOK}, nil)
	// A record says the language it was read in; "the catalog has no such title" holds in any.
	language := rec.Language
	if fetchErr != nil {
		language = e.language()
	}
	changed, err := e.Store.SaveLibraryCatalog(ctx, key, record, catalogVersions[key.Kind], language, now)
	if err != nil {
		return fetchDone, err
	}
	// A title found by another catalog's id (an NFO's TVDB or IMDb id) is cached by the catalog's
	// own too: its titles are keyed by that, as its seasons and orders are (builder.resolve).
	if own := CatalogKeys(e.Provider.Capabilities().Resolves).For(rec.Kind, rec.IDs); fetchErr == nil && own.String() != "" && own != key {
		if _, err := e.Store.SaveLibraryCatalog(ctx, own, record, catalogVersions[own.Kind], language, now); err != nil {
			return fetchDone, err
		}
	}
	if !changed {
		return fetchDone, nil
	}
	files, err := e.Store.RewriteLibraryCatalogFiles(ctx, key)
	if err != nil {
		return fetchDone, err
	}
	rewriteFolders(files, e.Rewrite)
	return fetchDone, nil
}

func (e *Enricher) sleep(ctx context.Context, d time.Duration) error {
	return sleepFor(ctx, e.Sleep, d)
}

// sleepFor waits d with sleep, or on the clock when sleep is nil; it ends early with ctx.
func sleepFor(ctx context.Context, sleep func(context.Context, time.Duration) error, d time.Duration) error {
	if sleep != nil {
		return sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (e *Enricher) language() string {
	if e.Language != nil {
		return e.Language()
	}
	return ""
}

func (e *Enricher) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Enricher) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}
