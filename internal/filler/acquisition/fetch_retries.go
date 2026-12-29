package acquisition

import (
	"context"
	"fmt"
	"time"

	"github.com/loomarr/loomarr/internal/filler/source"
)

// downloadInFlight is how long a retried item stays claimed: long enough for its download to finish
// or fail and record that itself, so a slow download is not queued a second time.
const downloadInFlight = 6 * time.Hour

// downloadRetryBatch is how many due items one pass retries; the rest wait for the next.
const downloadRetryBatch = 10

// retryDownloads queues the failed items whose retry is due. Each is claimed first, which moves its
// next attempt out by DownloadWait, so a pass that cannot queue it (a provider paused, no room, the
// catalog full) counts nothing against it and the item is tried again after the wait. What the
// download then does is the Ingestor's to record: a failure counts, a success forgets the item.
func (f *Fetcher) retryDownloads(ctx context.Context, res *FetchResult) error {
	if f.downloads == nil {
		return nil
	}
	now := f.now()
	if now.UnixMilli() < f.metUntil.Load() {
		return nil // the pool target is met; nothing is owed a retry yet
	}
	due, err := f.downloads.ClaimDueDownloads(ctx, now, now.Add(downloadInFlight), downloadRetryBatch)
	if err != nil {
		return fmt.Errorf("claim download retries: %w", err)
	}
	if len(due) == 0 {
		return nil
	}
	// A source that was switched off, or deleted, is owed nothing: an item of a deleted one is
	// forgotten, an item of a disabled one waits for the source to come back.
	srcs, err := f.store.ListFetchSources(ctx)
	if err != nil {
		return fmt.Errorf("list sources: %w", err)
	}
	enabled, automatic := map[string]bool{}, map[string]bool{OpenSearchSourceID: true}
	for _, s := range srcs {
		enabled[s.ID] = s.Enabled
		_, automatic[s.ID] = s.NextAutomaticCheck(now)
	}
	kept := due[:0]
	for _, d := range due {
		if d.SourceID != "" && d.SourceID != OpenSearchSourceID {
			on, known := enabled[d.SourceID]
			if !known {
				if err := f.downloads.ClearDownload(ctx, d.Key()); err != nil {
					return fmt.Errorf("forget item of a deleted source: %w", err)
				}
				continue
			}
			if !on {
				continue
			}
		}
		kept = append(kept, d)
	}
	due = kept
	have, err := f.store.CatalogSize(ctx)
	if err != nil {
		return fmt.Errorf("count catalog: %w", err)
	}
	if max := f.limits.MaxCatalogClips(); max > 0 && have >= max {
		res.StoppedBy = "catalog"
		return nil
	}
	states, err := f.store.ListAcquisitionRemoteStates(ctx)
	if err != nil {
		return fmt.Errorf("read acquisition remote states: %w", err)
	}
	// An ad that was let go and may return is known as one that was brought in, by its first download.
	returning := map[string]bool{}
	if f.rested != nil {
		ads, err := f.rested(ctx)
		if err != nil {
			return fmt.Errorf("list rested ads: %w", err)
		}
		for _, ad := range ads {
			returning[ad.Key()] = true
		}
	}
	type group struct{ sourceID, kind string }
	var order []group
	byGroup := map[group][]source.Item{}
	for _, d := range due {
		if returning[d.Key()] && !automatic[d.SourceID] {
			continue // nobody asked for it, so it waits until its source is checked automatically again
		}
		if d.RemoteID != "" && !returning[d.Key()] {
			identity := RemoteIdentity{Provider: d.Kind, SourceID: d.SourceID, RemoteID: d.RemoteID}
			if state := states[identity.Key()]; state == RemoteCatalogued || state == RemoteQueued {
				// Another path already brought it in.
				if err := f.downloads.ClearDownload(ctx, d.Key()); err != nil {
					return fmt.Errorf("forget downloaded item: %w", err)
				}
				res.Skipped++
				continue
			}
		}
		g := group{d.SourceID, d.Kind}
		if _, seen := byGroup[g]; !seen {
			order = append(order, g)
		}
		byGroup[g] = append(byGroup[g], source.Item{
			ID: d.RemoteID, URL: d.URL, DurationMS: int(d.DurationMS), Height: d.Height, Gap: d.Gap,
			Again: returning[d.Key()], Retry: true,
		})
	}
	for _, g := range order {
		items := byGroup[g]
		fit, _, err := f.ingestWhatFits(ctx, g.sourceID, g.kind, items, false)
		res.Queued += fit
		if fit == len(items) {
			continue
		}
		why := "waiting for room"
		if err != nil {
			why = "could not be queued: " + err.Error()
			f.log.Warn("filler auto-fetch: could not queue failed downloads for a retry; they wait",
				"source", g.sourceID, "items", len(items), "err", err)
		}
		for _, item := range items[fit:] {
			d := downloadItemOf(g.sourceID, g.kind, item)
			if derr := f.downloads.DeferDownload(ctx, d, why, now.Add(DownloadWait), now); derr != nil {
				f.log.Warn("filler auto-fetch: could not schedule a waiting download", "err", derr)
			}
		}
	}
	return nil
}
