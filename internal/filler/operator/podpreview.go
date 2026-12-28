package operator

import (
	"context"
	"fmt"
	"time"

	"github.com/loomarr/loomarr/internal/channels"
	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// PodStore is the slice of the store the pod previews read.
type PodStore interface {
	GetChannel(ctx context.Context, id string) (channelstore.Channel, error)
	ListChannels(ctx context.Context) ([]channelstore.Channel, error)
	GetClip(ctx context.Context, id string) (clipstore.Clip, error)
	CountClips(ctx context.Context, filter clipstore.ClipFilter) (int, error)
	ClipTurnover(ctx context.Context, wear clips.Wear) (clips.Turnover, error)
}

// PodPreview bridges pod.Adapter → api.PodPreviewer (§12). It exists to
// derive the selection + seed from the channel using the SAME exported helpers the
// reconciler calls, so a preview and the next reconcile of that channel produce the
// identical pool. The API stays out of that derivation entirely.
type PodPreview struct {
	store PodStore
	pods  *pod.Adapter
}

// NewPodPreview returns the pod previewer over the store and the pod assembler.
func NewPodPreview(store PodStore, pods *pod.Adapter) PodPreview {
	return PodPreview{store: store, pods: pods}
}

// Preview assembles the pool for the channel's SAVED filler selection (the GET …/pods
// path).
func (a PodPreview) Preview(ctx context.Context, channelID string) (pod.Pod, error) {
	ch, err := a.store.GetChannel(ctx, channelID)
	if err != nil {
		return pod.Pod{}, err
	}
	return a.pods.Preview(ctx, ch.ID, channels.PodSeed(ch.ID), channels.SelectionForChannel(ch))
}

// PreviewAt assembles the pod for the break starting at a specific instant — what internal
// playout airs there, and what the guide's hover card promises.
//
// The SAME call both consumers make, for the §10 one-assembler reason: if the guide computed
// a break independently, the hover card would eventually list clips that are not the ones
// playing, and nobody would be able to reproduce the discrepancy on demand.
func (a PodPreview) PreviewAt(ctx context.Context, channelID string, slot pod.BreakSlot) (pod.Pod, error) {
	pods, err := a.PreviewAtMany(ctx, channelID, []pod.BreakSlot{slot})
	if err != nil {
		return pod.Pod{}, err
	}
	return pods[0], nil
}

// PreviewAtMany is PreviewAt for every break of one channel in a window (#1420): the channel is
// read once and the batch shares one catalog and exposure read, while each break keeps its own
// seed, snapshot and slot length — pod for pod what PreviewAt returns.
func (a PodPreview) PreviewAtMany(ctx context.Context, channelID string, slots []pod.BreakSlot) ([]pod.Pod, error) {
	ch, err := a.store.GetChannel(ctx, channelID)
	if err != nil {
		return nil, err
	}
	return a.pods.PreviewAtMany(ctx, ch.ID, channels.SelectionForChannel(ch), breakSeeds(ch.ID, slots))
}

// PreviewAtChannels is PreviewAtMany for several channels in one call: the Guide's hover cards for
// every row (#2147). slots[i] are the breaks of chans[i], and the pods at index i are pod for pod
// what PreviewAtMany returns for that channel. The whole batch shares one catalog and exposure
// read.
//
// It takes the channel rows the caller already read rather than reading each again: the Guide has
// just listed every channel, and a row is the same whichever query returned it.
func (a PodPreview) PreviewAtChannels(ctx context.Context, chans []channelstore.Channel, slots [][]pod.BreakSlot) ([][]pod.Pod, error) {
	if len(chans) != len(slots) {
		return nil, fmt.Errorf("preview pods: %d channels but %d slot lists", len(chans), len(slots))
	}
	reqs := make([]pod.ChannelBreaks, len(chans))
	for i, ch := range chans {
		reqs[i] = pod.ChannelBreaks{
			ChannelID: ch.ID, Selection: channels.SelectionForChannel(ch), Breaks: breakSeeds(ch.ID, slots[i]),
		}
	}
	return a.pods.PreviewChannels(ctx, reqs)
}

// breakSeeds is each break of a channel's timeline with the seed playout derives from its start.
func breakSeeds(channelID string, slots []pod.BreakSlot) []pod.Break {
	breaks := make([]pod.Break, len(slots))
	for i, s := range slots {
		ms := s.Start.UnixMilli()
		breaks[i] = pod.Break{Seed: channels.PodSeedAt(channelID, ms), Start: time.UnixMilli(ms).UTC(), Length: s.Length}
	}
	return breaks
}

// Coverage reports which ladder rung this channel's breaks would draw from (V29b-api).
//
// Resolved through `SelectionForChannel`, exactly like the previews above — coverage that
// derived a channel's selection its own way could report on a different window than the pods
// it claims to describe, which is the "lying meter" the whole phase exists to prevent.
func (a PodPreview) Coverage(ctx context.Context, channelID string) (pod.CoverageReport, error) {
	ch, err := a.store.GetChannel(ctx, channelID)
	if err != nil {
		return pod.CoverageReport{}, err
	}
	return a.pods.CoverageFor(ctx, ch.ID, channels.SelectionForChannel(ch))
}

// CoverageDraft is Coverage for an UNSAVED selection (§10 V51f).
//
// ⚠ It takes the selection already resolved by the caller — `channels.SelectionFrom` at the API
// boundary — for the same reason `PreviewDraft` does not re-apply the scope era: the era's
// inherit-vs-explicitly-any decision has exactly one writer, and a second application here could
// not tell an operator who chose "any era" from one who left the field alone.
func (a PodPreview) CoverageDraft(ctx context.Context, channelID string, sel pod.Selection) (pod.CoverageReport, error) {
	ch, err := a.store.GetChannel(ctx, channelID)
	if err != nil {
		return pod.CoverageReport{}, err
	}
	return a.pods.CoverageFor(ctx, ch.ID, sel)
}

// ClipFit reports how one clip relates to every channel's selection (§10 V35 item 1.7).
//
// ⚠ Resolved through `SelectionForChannel` per channel, exactly like Coverage above — the note
// beside a checkbox is a claim about what will play, and deriving the selection any other way
// is how a picker comes to disagree with the pods it is about to change.
//
// ⚠ EVERY channel, including paused and detached ones. Coverage and Pool exclude them because
// they report on breaks that are currently airing; this is a picker, and an operator pinning a
// clip to a paused channel is making a decision that takes effect when it resumes. Hiding the
// row would look like the channel had been deleted.
func (a PodPreview) ClipFit(ctx context.Context, clipPath string) (map[string]pod.Fit, error) {
	clip, err := a.store.GetClip(ctx, clipPath)
	if err != nil {
		return nil, err
	}
	chans, err := a.store.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]pod.Fit, len(chans))
	for _, ch := range chans {
		// `clipstore.Clip` embeds `clips.Clip`, so this is the same value the catalog load hands
		// the assembler — not a re-derivation.
		out[ch.ID] = a.pods.FitForChannel(ch.ID, channels.SelectionForChannel(ch), clip.Clip)
	}
	return out, nil
}

// channelsWhere is the channels keep accepts, with the selection each resolves to.
func (a PodPreview) channelsWhere(ctx context.Context, keep func(schedule.ChannelStatus) bool) ([]pod.PoolChannel, error) {
	chans, err := a.store.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]pod.PoolChannel, 0, len(chans))
	for _, ch := range chans {
		if !keep(ch.Status) {
			continue
		}
		years := make([]int, len(ch.Lineup))
		for i, entry := range ch.Lineup {
			years[i] = entry.Year
		}
		out = append(out, pod.PoolChannel{
			ChannelID: ch.ID, Name: ch.Name, Number: ch.Number, Selection: channels.SelectionForChannel(ch),
			Years: years, Paused: ch.Status == schedule.StatusPaused,
		})
	}
	return out, nil
}

// liveChannels is the channels whose breaks are airing.
//
// Only channels whose breaks are airing: Reconcilable is the one definition of "not paused, not
// detached" (every managed state qualifies, drifted included — a transient "the guide is catching
// up", not a channel that stopped airing).
func (a PodPreview) liveChannels(ctx context.Context) ([]pod.PoolChannel, error) {
	return a.channelsWhere(ctx, schedule.ChannelStatus.Reconcilable)
}

// Needs reads what the live channels' ad sets are short of, for fetching to fill.
func (a PodPreview) Needs(ctx context.Context, airings []clips.Airing, spacing time.Duration, now time.Time) ([]pod.Need, error) {
	live, err := a.liveChannels(ctx)
	if err != nil {
		return nil, err
	}
	turnover, err := a.turnover(ctx)
	if err != nil {
		return nil, err
	}
	return a.pods.NeedsFor(ctx, live, airings, turnover, spacing, now)
}

// turnover is the clips the household has had enough of (clips.Wear), and the fresh ones to take
// their places (#5154). A clip some channel pins never wears out, whatever that channel's status: a
// pin keeps the clip, so a replacement fetched for it would replace nothing.
func (a PodPreview) turnover(ctx context.Context) (clips.Turnover, error) {
	wear := a.pods.WearsAfter()
	if wear == (clips.Wear{}) {
		return clips.Turnover{}, nil
	}
	turnover, err := a.store.ClipTurnover(ctx, wear)
	if err != nil {
		return clips.Turnover{}, err
	}
	every, err := a.channelsWhere(ctx, func(schedule.ChannelStatus) bool { return true })
	if err != nil {
		return clips.Turnover{}, err
	}
	for _, ch := range every {
		for _, hash := range ch.Selection.Pinned {
			delete(turnover.Worn, hash)
		}
	}
	return turnover, nil
}

// Standing reads how the channels stand toward the clips on air, for a full budget to evict by
// (#3855): the clips that fit no channel, then the surplus beyond what the channels' ad sets need.
//
// ⚠ A paused channel still counts, unlike in the pool strip: pausing is "off air, but keep it" and
// resumes, so evicting the clips only it can air would turn a pause into a deletion. Only a
// detached channel, which Loomarr no longer manages, is left out.
func (a PodPreview) Standing(ctx context.Context, airings []clips.Airing, spacing time.Duration, now time.Time) (pod.Standing, error) {
	kept, err := a.managedChannels(ctx)
	if err != nil {
		return pod.Standing{}, err
	}
	turnover, err := a.turnover(ctx)
	if err != nil {
		return pod.Standing{}, err
	}
	return a.pods.StandingFor(ctx, kept, airings, turnover, spacing, now)
}

// Clips is the most clips the channels' ad sets take when nothing is missing, for the library's
// storage allowance to be sized by. A paused channel counts, as in Standing.
func (a PodPreview) Clips(ctx context.Context, airings []clips.Airing, spacing time.Duration, now time.Time) (int, error) {
	kept, err := a.managedChannels(ctx)
	if err != nil {
		return 0, err
	}
	return a.pods.ClipsFor(kept, airings, spacing, now), nil
}

// managedChannels is every channel Loomarr keeps, the paused ones included.
func (a PodPreview) managedChannels(ctx context.Context) ([]pod.PoolChannel, error) {
	return a.channelsWhere(ctx, func(s schedule.ChannelStatus) bool { return s != schedule.StatusDetached })
}

// Suited is the ids of the curated sources some managed channel can use (#5142). A paused channel
// counts, as in Standing, so pausing one switches no source off.
func (a PodPreview) Suited(ctx context.Context, sources []filler.CuratedSource) (map[string]bool, error) {
	kept, err := a.managedChannels(ctx)
	if err != nil {
		return nil, err
	}
	suited := map[string]bool{}
	for _, s := range sources {
		if a.pods.AirsAny(kept, pod.EraRange{From: s.EraFrom, To: s.EraTo}, s.Country) {
			suited[s.SourceID()] = true
		}
	}
	return suited, nil
}

// Pool reports catalog-wide filler health for the Filler page's pool strip (§10 V35).
//
// ⚠ **Every per-channel number here comes from the SAME `Coverage` call the channel page makes**,
// once per live channel. That is the whole design: an aggregate that computed its own answer
// would be a second opinion about the ladder, and the two would eventually contradict each other
// on the two pages an operator compares when something looks wrong. Aggregating the real answer
// costs one catalog load per channel and cannot drift.
//
// Paused and detached channels are excluded: their breaks are not airing, so counting them as
// "uncovered" would report a problem the operator deliberately created.
func (a PodPreview) Pool(ctx context.Context) (pod.PoolReport, error) {
	poolChannels, err := a.liveChannels(ctx)
	if err != nil {
		return pod.PoolReport{}, err
	}
	// ⚠ ONE catalog load answers the counts and every channel's coverage (PoolFor), and each channel's
	// number is the SAME `Coverage` derivation the channel page shows — the invariant this function
	// is built on.
	report, err := a.pods.PoolFor(ctx, poolChannels)
	if err != nil {
		return pod.PoolReport{}, err
	}

	// Counted in SQL rather than recomputed here — "untagged" is the AI-tagging job's own
	// predicate (clipstore's `UntaggedOnly`), and a second Go definition of the word would be free to
	// disagree with the job that acts on it.
	//
	// ⚠ **The predicate is shared; the SCOPE is not.** The tagging job sets `IncludeHeld: true`
	// on purpose, because held clips are exactly what the tagger must tag. Reusing that scope
	// here would count held clips while every OTHER number in this report counts the catalog
	// alone — an install with 1 Ready clip and 12 held ones would render "CLIPS 1 / 12 clips
	// still need tagging", a headline its own subtext contradicts.
	//
	// Counting held clips here is not merely inconsistent, it is unactionable: the strip's advice
	// is to go and tag them, and they are not in the Catalog to tag. Incoming carries its own
	// count for that queue.
	// Counted in SQL, not materialised.
	report.Untagged, err = a.store.CountClips(ctx, clipstore.ClipFilter{UntaggedOnly: true})
	if err != nil {
		return pod.PoolReport{}, err
	}
	return report, nil
}

// PreviewDraft assembles the pool for a DRAFT selection (the POST …/pods/preview
// sandbox) — the same seed as the saved preview (so only the selection differs), but the
// caller's unsaved selection in place of the persisted one.
//
// ⚠ **It does not re-apply the scope era, and that is a correctness rule (V51f).** With the era a
// real range and "explicitly any" a reachable state, a copy keyed off `sel.Era == 0` cannot tell
// *unset* from an operator who chose ANY, so it would re-inherit the channel's era over the top of
// an explicit choice. `channels.SelectionFrom` is the single writer, applied at the API boundary
// where the draft policy (and therefore the DRAFT's scope, not the saved channel's) is known.
func (a PodPreview) PreviewDraft(ctx context.Context, channelID string, sel pod.Selection) (pod.Pod, error) {
	ch, err := a.store.GetChannel(ctx, channelID)
	if err != nil {
		return pod.Pod{}, err
	}
	return a.pods.Preview(ctx, ch.ID, channels.PodSeed(ch.ID), sel)
}
