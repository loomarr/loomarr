package acquisition

import (
	"context"
	"fmt"
	"time"

	"github.com/loomarr/loomarr/internal/filler/source"
)

// checkSource is one due source's bounded check: claim it, then list, select and queue. done
// reports that the pool's shortfall is already queued, which ends the pass.
func (p *fetchPass) checkSource(ctx context.Context, src FetchSource) (done bool, err error) {
	lister, _ := p.f.providers.Lister(source.ID(src.Kind))
	if p.providerQueued[src.Kind] >= p.providerLimit {
		p.res.StoppedBy = "provider"
		return false, nil
	}
	b, ok := p.budget(src)
	if !ok {
		p.res.StoppedBy = "target"
		return true, nil
	}
	checkAt := p.f.now()
	c := &sourceCheck{
		pass: p, src: src, leaseUntil: checkAt.Add(SourceCheckLease),
		checkpoint: src.ScanCheckpoint, outcomes: source.Outcomes{}, replaceOutcomes: true,
	}
	claimed, err := p.f.store.ClaimCheck(ctx, src.ID, src.LastCheckedAt, checkAt, c.leaseUntil)
	if err != nil {
		return false, fmt.Errorf("claim source %q: %w", src.ID, err)
	}
	if !claimed {
		if !p.scheduled {
			return false, fmt.Errorf("%w: %s", ErrSourceCheckInProgress, src.ID)
		}
		return false, nil
	}
	p.res.SourcesPolled++
	return false, c.run(ctx, lister, b)
}

// reportInert says once per provider that its sources are skipped because the provider is not
// registered here. The rows stay as they are.
func (f *Fetcher) reportInert(src FetchSource) {
	if _, reported := f.inertLogged.LoadOrStore(src.Kind, true); reported || f.log == nil {
		return
	}
	f.log.Info("filler auto-fetch: skipping sources whose provider is not registered or not fetched",
		"provider", src.Kind, "source", src.ID,
		"note", "the sources are kept and are fetched again once the provider is registered")
}

// sourceCheck is one claimed source's check: its lease, its scan checkpoint and the outcomes it
// records when it completes.
type sourceCheck struct {
	pass            *fetchPass
	src             FetchSource
	leaseUntil      time.Time
	checkpoint      source.Checkpoint
	outcomes        source.Outcomes
	replaceOutcomes bool
}

// run lists the source through its provider, selects from the listing and queues the selection.
func (c *sourceCheck) run(ctx context.Context, lister source.Lister, b sourceBudget) error {
	p, src := c.pass, c.src
	listing, err := lister.List(ctx,
		source.Source{ID: src.ID, URI: src.URI, Checkpoint: src.ScanCheckpoint}, c.listRequest(b))
	if err != nil {
		return c.fail(ctx, "check", "list", "filler auto-fetch: source could not be listed", err)
	}
	c.checkpoint, c.replaceOutcomes = listing.Checkpoint, listing.ReplaceOutcomes
	for outcome, count := range listing.Outcomes {
		c.outcomes[outcome] += count
	}
	p.res.Skipped += listing.Outcomes[source.OutcomeAlreadyKnown]

	// The scheduled path uses the same deterministic selector as explicit pulls. There are no
	// hard semantic constraints here—the remote listing cannot certify them—but declared rights,
	// representation quality, era-observation diversity, and stable identity now choose the
	// bounded prefix instead of whichever item the provider returned first.
	selection, err := PlanAcquisitionFor(AcquisitionIntent{
		Count:         b.take,
		CatalogReason: "Bounded scheduled refresh of a registered source." + p.gapReason,
	}, c.candidates(listing.Items), p.inPass, p.gaps)
	if err != nil {
		if completeErr := c.complete(ctx); completeErr != nil {
			return completeErr
		}
		return c.report("select", "filler auto-fetch: source candidates could not be selected", err)
	}
	for _, decision := range selection.Rejected {
		switch decision.Disposition {
		case CandidateAlreadyCatalogued, CandidateAlreadyQueued, CandidatePreviouslyDeclined, CandidateResting:
			p.res.Skipped++
			c.outcomes[source.OutcomeAlreadyKnown]++
		}
	}
	if len(selection.Selected) == 0 {
		return c.complete(ctx)
	}
	return c.queue(ctx, selection.Selected, b)
}

// listRequest is this check's terms for its provider: the budget, the station searches of a short
// pass, the clip envelope, and the two rules the provider cannot know — the rejection every
// provider is held to, and what the pass already has.
func (c *sourceCheck) listRequest(b sourceBudget) source.ListRequest {
	p, f, src := c.pass, c.pass.f, c.src
	req := source.ListRequest{
		Take: b.take, List: b.list, Now: f.now(),
		Reject: func(item source.Item) (source.Outcome, bool) {
			return f.sharedRejection(src, item)
		},
		Known: func(item source.Item) bool {
			return p.inPass[c.identity(item).Key()] != ""
		},
	}
	if p.scheduled && p.targeted {
		req.Stations = p.gaps.Stations
	}
	if f.limits.MinDuration != nil {
		req.MinDuration = f.limits.MinDuration()
	}
	if f.limits.MaxDuration != nil {
		req.MaxDuration = f.limits.MaxDuration()
	}
	return req
}

func (c *sourceCheck) identity(item source.Item) RemoteIdentity {
	return RemoteIdentity{Provider: c.src.Kind, SourceID: c.src.ID, RemoteID: item.ID}
}

// candidates are the items the provider offered, as the selector takes them.
func (c *sourceCheck) candidates(items []source.Item) []Candidate {
	candidates := make([]Candidate, 0, len(items))
	for _, item := range items {
		candidates = append(candidates, Candidate{
			Identity: c.identity(item),
			URL:      item.URL, Title: item.Title, License: item.License,
			ObservedYear: item.ObservedYear, PublishedAt: item.PublishedAt,
			DurationMS: item.DurationMS, Height: item.Height,
			StationSearch: item.Station,
		})
	}
	return candidates
}

// queue hands the selection to ingest and, once it is queued, records it: in-pass state, the
// pass's counts and the source's last-fetched stamp.
func (c *sourceCheck) queue(ctx context.Context, selected []Decision, b sourceBudget) error {
	p, f, src := c.pass, c.pass.f, c.src
	items := make([]source.Item, 0, len(selected))
	for _, decision := range selected {
		items = append(items, source.Item{
			ID: decision.Candidate.Identity.RemoteID, URL: decision.Candidate.URL,
			Title: decision.Candidate.Title, License: decision.Candidate.License,
			ObservedYear: decision.Candidate.ObservedYear, PublishedAt: decision.Candidate.PublishedAt,
			DurationMS: decision.Candidate.DurationMS, Height: decision.Candidate.Height,
			Gap: decision.Gap,
		})
	}
	_, err := f.ingest.Ingest(ctx, IngestRequest{Origin: OriginSource, SourceID: src.ID, SourceKind: src.Kind, Items: items})
	if err != nil {
		return c.fail(ctx, "queue", "queue", "filler auto-fetch: queueing failed", err)
	}
	c.outcomes[source.OutcomeQueued] += len(items)
	// Only a successful queue becomes in-pass state. A failed queue must leave an exact
	// identity eligible for a healthy retry later in this pass.
	for _, decision := range selected {
		p.inPass[decision.Candidate.Identity.Key()] = RemoteQueued
	}
	p.res.Queued += len(items)
	p.providerQueued[src.Kind] += len(items)
	// ⚠ Stamped only AFTER a successful queue, and only when something was actually queued —
	// a source whose whole page was already catalogued completes in run without reaching
	// this. "Last fetched" must mean "last brought something in", or a source that has been
	// polled fruitlessly for a week reads as freshly productive.
	//
	// A failure here is logged, not fatal: the clips ARE queued, and losing the whole pass
	// over a cosmetic timestamp would be the worse trade.
	if err := f.store.MarkFetched(ctx, src.ID, f.now()); err != nil {
		f.log.Warn("filler auto-fetch: could not stamp the source", "source", src.ID, "err", err)
	}
	if err := c.complete(ctx); err != nil {
		return err
	}
	if b.providerBound && p.providerQueued[src.Kind] >= p.providerLimit && c.checkpoint.Cursor != "" {
		p.res.StoppedBy = "provider"
	}
	return nil
}

// complete ends the check: the store records its checkpoint and outcomes and releases the lease,
// and the outcomes join the pass's.
func (c *sourceCheck) complete(ctx context.Context) error {
	f, res := c.pass.f, c.pass.res
	if err := f.store.CompleteCheck(ctx, c.src.ID, c.leaseUntil, SourceCheckCompletion{
		CheckedAt: f.now(), Checkpoint: c.checkpoint,
		Outcomes: c.outcomes, ReplaceOutcomes: c.replaceOutcomes,
	}); err != nil {
		return fmt.Errorf("complete source %q check: %w", c.src.ID, err)
	}
	if len(c.outcomes) > 0 && res.Outcomes == nil {
		res.Outcomes = source.Outcomes{}
	}
	for outcome, count := range c.outcomes {
		res.Outcomes[outcome] += count
	}
	return nil
}

// fail records a failed check, so the source retries after its backoff, then reports cause.
// stage names the failure in the record's error; verb names the step in the reported one.
func (c *sourceCheck) fail(ctx context.Context, stage, verb, warning string, cause error) error {
	f := c.pass.f
	retryAt := f.now().Add(SourceCheckRetryDelay(c.src.CheckFailureCount + 1))
	if err := f.store.FailCheck(ctx, c.src.ID, c.leaseUntil, retryAt); err != nil {
		return fmt.Errorf("record source %q %s failure: %w", c.src.ID, stage, err)
	}
	return c.report(verb, warning, cause)
}

// report is a failure's effect on the pass: a manual run fails with it, while a scheduled pass
// logs it and moves on to its next source.
func (c *sourceCheck) report(verb, warning string, cause error) error {
	if !c.pass.scheduled {
		return fmt.Errorf("%s source %q: %w", verb, c.src.ID, cause)
	}
	c.pass.f.log.Warn(warning, "source", c.src.ID, "err", cause)
	return nil
}
