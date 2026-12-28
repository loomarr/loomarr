package acquisition

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/source"
)

// fetchPass is one pass's shared state: its limits, what the pool is short of, and what the pass
// has queued so far.
type fetchPass struct {
	f         *Fetcher
	scheduled bool
	res       *FetchResult

	globalPerRun, providerLimit int
	providerQueued              map[string]int

	// inPass is the acquisition state the pass started from, plus what it has queued since.
	inPass    map[string]ExistingRemoteState
	gaps      CoverageGaps
	targeted  bool
	gapReason string
	// checkFailed is whether some source could not be checked.
	checkFailed bool
}

// passLimits are a pass's default per-source cap and its per-provider ceiling.
func (f *Fetcher) passLimits() (globalPerRun, providerLimit int) {
	globalPerRun = max(f.limits.MaxPerRun(), 1)
	providerLimit = 50
	if f.limits.MaxProviderPerRun != nil && f.limits.MaxProviderPerRun() > 0 {
		providerLimit = f.limits.MaxProviderPerRun()
	}
	return globalPerRun, providerLimit
}

// manualCap is a manual run's cap for its one source: the source's own, or the global one, held
// to the provider ceiling.
func (p *fetchPass) manualCap(srcs []FetchSource, sourceID string) (int, error) {
	i := slices.IndexFunc(srcs, func(src FetchSource) bool { return src.ID == sourceID })
	if i < 0 {
		return p.globalPerRun, ErrFetchSourceNotFound
	}
	limit := p.globalPerRun
	if srcs[i].MaxPerRun > 0 {
		limit = srcs[i].MaxPerRun
	}
	return min(limit, p.providerLimit), nil
}

// dueSources are the sources a pass checks: every enabled source with somewhere to fetch FROM
// whose provider lists it and whose automatic check is due, or for a manual run just the one
// named, due or not. A named source that is switched off is refused.
//
// A source whose provider has no Lister is never due: a scanned provider (folder, library) is read
// where it is, and an unregistered provider is inert until it is registered again. Dropping both
// here keeps a wake whose only sources are inert as cheap as an idle one.
//
// NextAutomaticCheck carries the source's NeverFetch opt-out, which is distinct from Enabled: a
// source can be on (searched, its clips counted) while opting out of UNATTENDED fetching.
func (f *Fetcher) dueSources(srcs []FetchSource, sourceID string, scheduled bool, now time.Time) ([]FetchSource, error) {
	due := make([]FetchSource, 0, len(srcs))
	for _, src := range srcs {
		if sourceID != "" && src.ID != sourceID {
			continue
		}
		if !src.Enabled || src.URI == "" {
			if sourceID != "" && !src.Enabled {
				return nil, cliplibrary.ErrSourceDisabled
			}
			continue
		}
		if _, fetched := f.providers.Lister(source.ID(src.Kind)); !fetched {
			if _, registered := f.providers.Get(source.ID(src.Kind)); !registered {
				f.reportInert(src)
			}
			continue
		}
		if scheduled {
			if next, automatic := src.NextAutomaticCheck(now); !automatic || next.After(now) {
				continue
			}
		}
		due = append(due, src)
	}
	return due, nil
}

// prepare reads what the pass selects against: the catalog, each remote item's acquisition state
// and the pool's coverage gaps. stop reports a pass that ends here because its target is met or
// its catalog is full; res.StoppedBy says which.
func (p *fetchPass) prepare(ctx context.Context, now time.Time) (stop bool, err error) {
	f := p.f
	have, err := f.store.CatalogSize(ctx)
	if err != nil {
		return false, fmt.Errorf("count catalog: %w", err)
	}
	// Source-local history and acquisition intent determine whether a discovered item is eligible to
	// be offered again.
	existing, err := f.store.ListAcquisitionRemoteStates(ctx)
	if err != nil {
		return false, fmt.Errorf("read acquisition remote states: %w", err)
	}
	// Treat the store result as a snapshot: in-pass queue state must not mutate adapter-owned
	// fixture or store state across retry attempts.
	p.inPass = make(map[string]ExistingRemoteState, len(existing))
	for key, state := range existing {
		p.inPass[key] = state
	}
	// An unattended pass leaves a failed item alone until its retry is due; the operator's click is
	// a deliberate ask and offers it again.
	if p.scheduled && f.downloads != nil {
		resting, err := f.downloads.RestingDownloads(ctx, now)
		if err != nil {
			return false, fmt.Errorf("read resting downloads: %w", err)
		}
		for key := range resting {
			if p.inPass[key] == "" {
				p.inPass[key] = RemoteResting
			}
		}
	}
	// Channel coverage gaps steer which items this pass takes first (#749). Read once per pass
	// that has due work, never on an idle wake. A failed read degrades to the unsteered pass:
	// steering is an optimisation, and the source still deserves its bounded refresh.
	if f.gaps != nil {
		gaps, gapsErr := f.gaps(ctx)
		if gapsErr != nil {
			f.log.Warn("filler auto-fetch: coverage gaps unavailable; selecting without them", "err", gapsErr)
		} else {
			p.gaps, p.targeted = gaps, true
		}
	}
	// An unattended pass fetches what the ad sets lack and stops when they lack nothing (#2035). The
	// operator's click is not held to it: asking a source for more is a deliberate act.
	p.gaps.Only = p.scheduled && p.targeted
	if p.targetMet() {
		f.metUntil.Store(now.Add(TargetRecheck).UnixMilli())
		p.res.StoppedBy = "target"
		return true, nil
	}
	if !p.gaps.Met() {
		p.gapReason = " The channels' ad sets want " + formatNeeds(p.gaps.Needs) + "."
	}
	if max := f.limits.MaxCatalogClips(); max > 0 && have >= max {
		p.res.StoppedBy = "catalog"
		f.logStop("catalog", have, max)
		return true, nil
	}
	return false, nil
}

// sourceBudget is how many items one source may take this pass.
type sourceBudget struct {
	// take caps what is selected. list sizes the listing: it is take before the pool's shortfall
	// cut it, because a short over-list of a source whose newest items are all held would report
	// nothing new while the pool stays short.
	take, list int
	// providerBound is a take cut short by the provider ceiling.
	providerBound bool
}

// budget is src's share of the pass: its own cap or the global one, held to what its provider has
// left and, on an unattended pass, to the pool's shortfall. ok is false once that shortfall is
// queued, which ends the pass.
func (p *fetchPass) budget(src FetchSource) (b sourceBudget, ok bool) {
	// The source's own override, or the global. A busy collection and a small playlist want
	// different numbers, which one figure served badly.
	b.take = src.MaxPerRun
	if b.take < 1 {
		b.take = p.globalPerRun
	}
	if remaining := p.providerLimit - p.providerQueued[src.Kind]; b.take > remaining {
		b.take, b.providerBound = remaining, true
	}
	b.list = b.take
	if p.targetMet() {
		return b, false
	}
	if p.gaps.Only {
		b.take = min(b.take, p.gaps.Short())
	}
	return b, true
}

// targetMet reports an unattended pass with nothing left to fetch: no ad set is short once what the
// pass has queued arrives.
func (p *fetchPass) targetMet() bool { return p.gaps.Only && p.gaps.Met() }

// queued records a selection the ingest path accepted. Only a successful queue becomes in-pass
// state: a failed one must leave an exact identity, and the need it was for, open to a healthy retry
// later in this pass.
func (p *fetchPass) queued(provider string, selected []Decision) {
	for _, decision := range selected {
		p.inPass[decision.Candidate.Identity.Key()] = RemoteQueued
		p.gaps.take(decision.Candidate)
	}
	p.res.Queued += len(selected)
	p.providerQueued[provider] += len(selected)
}
