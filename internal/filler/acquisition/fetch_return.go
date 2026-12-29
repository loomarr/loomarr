package acquisition

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/listing"
	"github.com/loomarr/loomarr/internal/filler/source"
)

// RestedAd is an ad Loomarr fetched and let go long enough ago to be fetched once more (#5154).
type RestedAd struct {
	DownloadItem
	// Clip is the hash of the clip that was let go.
	Clip  string
	Title string
	// Facts are what the library learned of the clip while it held it.
	Facts listing.Facts
}

// Item is the provider's item, the same whichever source brought it.
func (a RestedAd) Item() string {
	return RemoteIdentity{Provider: a.Kind, RemoteID: a.RemoteID}.Key()
}

// RestedAds lists the ads let go before a time, the longest gone first. One that several sources
// brought is listed for each, since any of them may be switched off.
type RestedAds func(ctx context.Context, goneBefore time.Time) ([]RestedAd, error)

// WithReturns lets an unattended pass fetch an ad again once it has been gone for rest, when no source
// has an unseen one for the same place. rest is read on every pass.
func (f *Fetcher) WithReturns(ads RestedAds, rest func() time.Duration) *Fetcher {
	f.rested = func(ctx context.Context) ([]RestedAd, error) { return ads(ctx, f.now().Add(-rest())) }
	return f
}

// bringBack comes last, after the sources and open search. It queues rested ads for what the sets still
// lack, less what the sources have waiting: those are ads the household has not seen, and a later
// check takes them. A pass in which a check failed brings none back, since that source is asked again
// soon and may have new ones.
//
// Nothing durable names an item between the moment it is queued and the moment its file arrives, and
// the ad stays rested for all of that time. So each is claimed in the record of failed downloads first,
// as a retry is. A download that works forgets the claim; one that fails is retried and then rests like
// any other.
func (p *fetchPass) bringBack(ctx context.Context, srcs []FetchSource, now time.Time) error {
	f := p.f
	if !p.gaps.Only || p.gaps.Met() || p.checkFailed || f.rested == nil || f.downloads == nil {
		return nil
	}
	ads, err := f.rested(ctx)
	if err != nil {
		return fmt.Errorf("list rested ads: %w", err)
	}
	if len(ads) == 0 {
		return nil
	}
	resting, err := f.downloads.RestingDownloads(ctx, now)
	if err != nil {
		return fmt.Errorf("read resting downloads: %w", err)
	}
	kinds, lacking := map[string]string{}, p.gaps
	lacking.Needs = slices.Clone(p.gaps.Needs)
	for _, src := range srcs {
		if _, automatic := src.NextAutomaticCheck(now); !automatic {
			continue
		}
		kinds[src.ID] = src.Kind
		if err := p.leaveToSource(ctx, src, &lacking); err != nil {
			return err
		}
	}
	if f.open != nil {
		kinds[OpenSearchSourceID] = string(f.open.Provider())
	}

	// taken are the items and clips that are claimed: an ad several sources brought returns from one.
	taken := map[string]bool{}
	take := func(ad RestedAd) { taken[ad.Item()], taken[ad.Clip] = true, true }
	for _, ad := range ads {
		if _, waits := resting[ad.Key()]; waits {
			take(ad)
		}
	}

	var order []string
	bySource, byKind, picked := map[string][]Decision{}, map[string]int{}, 0
	for _, ad := range ads {
		if picked == p.globalPerRun || lacking.Met() {
			break
		}
		kind, on := kinds[ad.SourceID]
		if taken[ad.Item()] || taken[ad.Clip] || !on || kind != ad.Kind ||
			p.providerQueued[kind]+byKind[kind] >= p.providerLimit {
			continue
		}
		c := Candidate{
			Identity: RemoteIdentity{Provider: ad.Kind, SourceID: ad.SourceID, RemoteID: ad.RemoteID},
			URL:      ad.URL, Title: ad.Title, DurationMS: int(ad.DurationMS), Height: ad.Height, Facts: ad.Facts,
		}
		if !lacking.wants(c) {
			continue
		}
		if len(bySource[ad.SourceID]) == 0 {
			order = append(order, ad.SourceID)
		}
		bySource[ad.SourceID] = append(bySource[ad.SourceID], Decision{Candidate: c, Gap: lacking.keyOf(c)})
		lacking.take(c)
		take(ad)
		byKind[kind]++
		picked++
	}
	for _, id := range order {
		if err := p.queueReturns(ctx, id, kinds[id], bySource[id], now); err != nil {
			return err
		}
	}
	return nil
}

// leaveToSource counts the items a source has waiting toward what the sets lack.
func (p *fetchPass) leaveToSource(ctx context.Context, src FetchSource, lacking *CoverageGaps) error {
	waiting, err := p.f.store.ListWaiting(ctx, src.ID)
	if err != nil {
		return fmt.Errorf("read what source %q has waiting: %w", src.ID, err)
	}
	for _, item := range waiting {
		c := candidateOf(RemoteIdentity{Provider: src.Kind, SourceID: src.ID, RemoteID: item.ID}, item)
		if _, rejected := p.f.sharedRejection(src, item); !rejected && p.inPass[c.Identity.Key()] == "" && lacking.wants(c) {
			lacking.take(c)
		}
	}
	return nil
}

// queueReturns claims one source's returning ads and queues what there is room for. The rest wait an
// hour. A failure costs only these ads.
func (p *fetchPass) queueReturns(ctx context.Context, sourceID, kind string, chosen []Decision, now time.Time) error {
	f := p.f
	items := make([]source.Item, 0, len(chosen))
	for _, d := range chosen {
		c := d.Candidate
		item := source.Item{ID: c.Identity.RemoteID, URL: c.URL, Title: c.Title, DurationMS: c.DurationMS,
			Height: c.Height, Gap: d.Gap, Again: true}
		if err := f.downloads.DeferDownload(ctx, downloadItemOf(sourceID, kind, item), "being downloaded again", now.Add(downloadInFlight), now); err != nil {
			return fmt.Errorf("claim a returning ad: %w", err)
		}
		items = append(items, item)
	}
	fit, _, err := f.ingestWhatFits(ctx, sourceID, kind, items, false)
	if err != nil {
		f.log.Warn("filler auto-fetch: could not queue returning ads; they wait", "source", sourceID, "items", len(items), "err", err)
	}
	p.queued(kind, chosen[:fit])
	if fit > 0 {
		f.log.Info("filler auto-fetch: the sources have nothing new, so rested ads return", "source", sourceID, "queued", fit)
	}
	for _, item := range items[fit:] {
		if err := f.downloads.DeferDownload(ctx, downloadItemOf(sourceID, kind, item), "waiting for room", now.Add(DownloadWait), now); err != nil {
			f.log.Warn("filler auto-fetch: could not schedule a waiting download", "err", err)
		}
	}
	return nil
}

func downloadItemOf(sourceID, kind string, item source.Item) DownloadItem {
	return DownloadItem{Kind: kind, SourceID: sourceID, RemoteID: item.ID, URL: item.URL,
		DurationMS: int64(item.DurationMS), Height: item.Height, Gap: item.Gap}
}
