package acquisition

import (
	"context"

	"github.com/loomarr/loomarr/internal/filler/source"
)

// searchOpen comes after the sources (#2059 decision 10): only an unattended pass the sources left
// short asks the whole provider, and only for nearby stations in the eras it is short of.
func (p *fetchPass) searchOpen(ctx context.Context) error {
	gaps := p.gaps
	if !p.scheduled || !p.targeted || p.f.open == nil || p.res.StoppedBy == "target" || len(gaps.Stations) == 0 || len(gaps.Eras) == 0 {
		return nil
	}
	count := p.globalPerRun
	if gaps.Short > 0 {
		count = min(count, gaps.Short-p.res.Queued)
	}
	provider := string(p.f.open.Provider())
	count = min(count, p.providerLimit-p.providerQueued[provider])
	if count <= 0 {
		return nil
	}
	queued, err := p.f.openSearch(ctx, gaps, p.inPass, count)
	if err != nil {
		return err
	}
	p.res.Queued += queued
	p.providerQueued[provider] += queued
	return nil
}

// sharedRejection is the rejection every provider's items are held to: a compilation reel waits
// while `filler.acquisition.compilations` defers it (#1773). What a provider's own metadata rules
// out is the provider's.
func (f *Fetcher) sharedRejection(src FetchSource, item source.Item) (source.Outcome, bool) {
	if f.limits.Compilations.Defers(src.Kind, int64(item.DurationMS)) {
		return source.OutcomeTooLong, true
	}
	return "", false
}

// openSearch searches the whole provider for up to OpenSearchesPerPass of the pass's call signs and
// queues at most count of the hits its listing gate admits. A failed search or gate costs only the
// open search; only a context error ends the pass.
func (f *Fetcher) openSearch(ctx context.Context, gaps CoverageGaps, inPass map[string]ExistingRemoteState, count int) (int, error) {
	gate, err := f.open.Gate(ctx)
	if err != nil {
		f.log.Warn("filler auto-fetch: open search skipped; its listing gate is unavailable", "err", err)
		return 0, nil
	}
	n := min(OpenSearchesPerPass, len(gaps.Stations))
	start := int(f.now().Unix()/3600) % len(gaps.Stations)
	seen := map[string]bool{}
	refused := map[string]int{}
	var candidates []Candidate
	for i := range n {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		sign := gaps.Stations[(start+i)%len(gaps.Stations)]
		refs, err := f.open.OpenSearch(ctx, sign, count*4)
		if err != nil {
			f.log.Warn("filler auto-fetch: open search failed", "call_sign", sign, "err", err)
			continue
		}
		for _, ref := range refs {
			if ref.ID == "" || seen[ref.ID] {
				continue
			}
			seen[ref.ID] = true
			callSign, why := gate.Admit(ref, gaps.Eras)
			if why != "" {
				refused[why]++
				continue
			}
			candidates = append(candidates, Candidate{
				Identity: RemoteIdentity{Provider: string(f.open.Provider()), SourceID: OpenSearchSourceID, RemoteID: ref.ID},
				URL:      ref.URL, Title: ref.Title, License: ref.License,
				ObservedYear: ref.ObservedYear, PublishedAt: ref.PublishedAt,
				DurationMS: ref.DurationMS, Height: ref.Height,
				StationSearch: callSign,
			})
		}
	}
	if len(candidates) == 0 {
		f.log.Info("filler auto-fetch: open search admitted nothing", "searched", n, "refused", refused)
		return 0, nil
	}
	selection, err := PlanAcquisitionFor(AcquisitionIntent{
		Count:         count,
		CatalogReason: "Open search for a nearby station: the registered sources left the pool short.",
	}, candidates, inPass, gaps)
	if err != nil {
		f.log.Warn("filler auto-fetch: open-search hits could not be selected", "err", err)
		return 0, nil
	}
	items := make([]source.Item, 0, len(selection.Selected))
	for _, decision := range selection.Selected {
		c := decision.Candidate
		items = append(items, source.Item{ID: c.Identity.RemoteID, URL: c.URL, Title: c.Title,
			License: c.License, ObservedYear: c.ObservedYear, PublishedAt: c.PublishedAt,
			DurationMS: c.DurationMS, Height: c.Height, Gap: decision.Gap})
	}
	if len(items) == 0 {
		return 0, nil
	}
	_, err = f.ingest.Ingest(ctx, IngestRequest{
		Origin: OriginSource, SourceID: OpenSearchSourceID, SourceKind: string(f.open.Provider()), Items: items,
	})
	if err != nil {
		f.log.Warn("filler auto-fetch: queueing open-search hits failed", "err", err)
		return 0, nil
	}
	for _, decision := range selection.Selected {
		inPass[decision.Candidate.Identity.Key()] = RemoteQueued
	}
	f.log.Info("filler auto-fetch: open search", "searched", n, "queued", len(items), "refused", refused)
	return len(items), nil
}

// logStop reports a limit that ended a pass. ⚠ At Info, not Debug: this is the answer to "why
// did my catalog stop growing", and an operator who cannot find it concludes the feature is
// broken (§10).
func (f *Fetcher) logStop(which string, have, max int) {
	if f.log == nil {
		return
	}
	f.log.Info("filler auto-fetch paused at its limit",
		"limit", which, "have", have, "max", max,
		"note", "raise filler.fetch.max_catalog_clips to continue, or queue clips by hand")
}
