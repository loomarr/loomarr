// Package fillerroom says what filler may be let go of, and how much room is wanted: the one place that
// joins the storage governor, the ad sets and the channels' coming breaks for upkeep.
package fillerroom

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/upkeep"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/playout/timeline"
)

// guideWindow is how far ahead a break's clips are protected from eviction: the window the guide
// opens on. A break inside it is one a viewer can be shown or tune into.
const guideWindow = 4 * time.Hour

// airingBreakGrace reaches back past now so a break already on air, whose clips are being resolved
// one at a time, is inside the window.
const airingBreakGrace = 15 * time.Minute

// Store is what the room reads from the store.
type Store interface {
	ListChannels(ctx context.Context) ([]channelstore.Channel, error)
	FillerAirings(ctx context.Context) ([]clips.Airing, error)
	ListClips(ctx context.Context, filter clipstore.ClipFilter) ([]clipstore.Clip, error)
}

// Tunarr is how the room learns what the channels Tunarr plays may air. Loomarr sees no airings there,
// so it goes by their filler lists. The zero value is an install without Tunarr.
type Tunarr struct {
	// Lists reads the program ids on these Tunarr channels' lists (tunarr.Tunarr.FillerListPrograms).
	Lists func(ctx context.Context, tunarrIDs []string) ([]string, error)
	// Names reads the program id of every clip file Tunarr knows, by the file's name without its extension.
	Names func(ctx context.Context) (map[string]string, error)
	// Backends is the playout backends of a channel that names none: the one that airs it, and while
	// the household switches, the one it moves to as well (backendtransition.Snapshot.Backends).
	Backends func(ctx context.Context) ([]string, error)
}

// listed is every clip on the list of a channel Tunarr plays, by hash. A paused channel counts, since
// Tunarr goes on airing it, and a detached one is no longer Loomarr's. A clip taken off the air stays on
// the list until reconcile writes it again, so held and removed clips count. So does a copy merged into a
// better one (#5169). It has no row, but its file is named by its hash. Two clips with one file name can
// have the same program id, and then both are listed.
func (t Tunarr) listed(ctx context.Context, st Store) (map[string]bool, error) {
	if t.Lists == nil {
		return nil, nil
	}
	chans, err := st.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	chans = slices.DeleteFunc(chans, func(ch channelstore.Channel) bool {
		return ch.TunarrID == "" || ch.Status == schedule.StatusDetached
	})
	if len(chans) == 0 {
		return nil, nil
	}
	backends, err := t.Backends(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the playout backend: %w", err)
	}
	var ids []string
	for _, ch := range chans {
		if slices.ContainsFunc(backends, func(backend string) bool { return !schedule.PlaysInternally(ch.Policy, backend) }) {
			ids = append(ids, ch.TunarrID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	programs, err := t.Lists(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read the Tunarr filler lists: %w", err)
	}
	onList := make(map[string]bool, len(programs))
	for _, id := range programs {
		onList[id] = true
	}
	all, err := st.ListClips(ctx, clipstore.ClipFilter{IncludeHeld: true, IncludeRemoved: true})
	if err != nil {
		return nil, err
	}
	out, known := map[string]bool{}, map[string]bool{}
	for _, c := range all {
		if c.TunarrProgramID != "" && onList[c.TunarrProgramID] {
			out[c.Hash], known[c.TunarrProgramID] = true, true
		}
	}
	if len(known) == len(onList) {
		return out, nil
	}
	names, err := t.Names(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the clip files Tunarr knows: %w", err)
	}
	for name, id := range names {
		if onList[id] {
			out[name] = true
		}
	}
	return out, nil
}

// Pods is the channel pod previewer (operator.PodPreview).
type Pods interface {
	Standing(ctx context.Context, airings []clips.Airing, spacing time.Duration, now time.Time) (pod.Standing, error)
	PreviewAtMany(ctx context.Context, channelID string, slots []pod.BreakSlot) ([]pod.Pod, error)
	Clips(ctx context.Context, airings []clips.Airing, spacing time.Duration, now time.Time) (int, error)
}

// clipBytes is what one clip on air takes on disk, as measured over a household's library of
// broadcast-era ads: 268 clips in 18 GiB.
const clipBytes = 64 << 20

// Size tells the governor how much room the channels need (decision 13 of #3838): the most clips their
// ad sets take and the holiday ads they keep, and half as much again for what is on the way to being
// one or on the way out, such as downloads, reels waiting to be cut, and files in their day of
// quarantine. It sizes the automatic allowance, and changes nothing where the operator set one.
func Size(ctx context.Context, governor *storagegovernor.Governor, st Store, pods Pods, spacing time.Duration, now time.Time) error {
	if governor == nil {
		return nil
	}
	airings, err := st.FillerAirings(ctx)
	if err != nil {
		return err
	}
	n, err := pods.Clips(ctx, airings, spacing, now)
	if err != nil {
		return err
	}
	governor.Need(storagegovernor.DomainFiller, int64(n)*clipBytes*3/2)
	return nil
}

// Timeline is the guide's timeline walk (playoutguide.Guide).
type Timeline interface {
	BroadcastsWithPending(ctx context.Context, channelID string, from, to time.Time) ([]timeline.Broadcast, error)
}

// Waiting is what fetching waits for (acquisition.Fetcher).
type Waiting interface {
	// WaitingForRoom is the library room it lacks.
	WaitingForRoom() acquisition.Room
	// WaitingForPlaces is the places it lacks in a catalog at its limit.
	WaitingForPlaces(ctx context.Context) (acquisition.Places, error)
	// PlacesMissing tells it how many of those no clip may be let go for.
	PlacesMissing(n int)
}

// New wires what clips on air are let go by, after a week without a channel (#5135), once they are worn
// and replaced (#5154), or for a full budget or catalog (#3855, #5152, decision 13 of #3838): what
// fetching waits for, how the channels stand toward each clip, the clips in breaks inside the guide
// window, and those on Tunarr channels' lists. A nil timeline (playout off) leaves InBreak unset, so no
// clip on air goes: without it a clip in a coming break cannot be told apart from one that is not.
func New(
	governor *storagegovernor.Governor, waiting Waiting, clipDir string, st Store, pods Pods,
	timeline Timeline, tunarr Tunarr, spacing func() time.Duration, now func() time.Time,
) upkeep.Room {
	if governor == nil {
		return upkeep.Room{}
	}
	room := upkeep.Room{
		Shortfall: func(ctx context.Context) (upkeep.Shortfall, error) {
			// Sized again first, since the channels change. While they cannot be read there is no answer:
			// against an allowance sized for no channel, a library that fits its channels reads as over.
			if err := Size(ctx, governor, st, pods, spacing(), now()); err != nil {
				return upkeep.Shortfall{}, err
			}
			// The governor knows only the largest single reservation it refused, and with room for one item
			// it reads short of nothing though the rest of a batch still waits (#5142). So fetching asks for
			// its batches itself, and what the governor knows of is other work.
			others := governor.LibraryShortfall(ctx, clipDir, storagegovernor.DomainFiller)
			fetching := waiting.WaitingForRoom()
			short := max(others, governor.ShortOf(ctx, clipDir, storagegovernor.DomainFiller, fetching.Bytes))
			if fetching.Rest {
				return upkeep.Shortfall{Bytes: short, OnAir: others}, nil
			}
			return upkeep.Shortfall{Bytes: short, OnAir: short}, nil
		},
		Places:        waiting.WaitingForPlaces,
		PlacesMissing: waiting.PlacesMissing,
		Standing: func(ctx context.Context) (upkeep.Standing, error) {
			airings, err := st.FillerAirings(ctx)
			if err != nil {
				return upkeep.Standing{}, err
			}
			standing, err := pods.Standing(ctx, airings, spacing(), now())
			if err != nil {
				return upkeep.Standing{}, err
			}
			out := upkeep.Standing{Idle: standing.Idle, Why: map[string]string{}, Surplus: standing.Surplus, Placed: standing.Placed}
			for hash, reason := range standing.Why {
				out.Why[hash] = string(reason)
			}
			for _, r := range standing.Replaced {
				out.Replaced = append(out.Replaced, upkeep.Replacement(r))
			}
			return out, nil
		},
		Listed: func(ctx context.Context) (map[string]bool, error) { return tunarr.listed(ctx, st) },
	}
	if timeline == nil {
		return room
	}
	room.InBreak = func(ctx context.Context) (map[string]bool, error) {
		return clipsInBreaks(ctx, st, pods, timeline, now())
	}
	return room
}

// clipsInBreaks is every clip in a break of a channel's timeline from now into the guide window,
// assembled as the guide assembles it (PreviewAtMany over the timeline's filler slots). A channel
// whose timeline or breaks cannot be read fails the whole answer: a clip is only evictable when
// every channel has said it is not in a coming break.
func clipsInBreaks(ctx context.Context, st Store, pods Pods, timeline Timeline, now time.Time) (map[string]bool, error) {
	chans, err := st.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, ch := range chans {
		if !ch.Status.Reconcilable() {
			continue
		}
		broadcasts, err := timeline.BroadcastsWithPending(ctx, ch.ID, now.Add(-airingBreakGrace), now.Add(guideWindow))
		if err != nil {
			return nil, fmt.Errorf("read channel %s's timeline: %w", ch.ID, err)
		}
		var slots []pod.BreakSlot
		for _, b := range broadcasts {
			if b.Kind == schedule.SlotFiller {
				slots = append(slots, pod.BreakSlot{Start: b.Start, Length: b.BreakLength()})
			}
		}
		if len(slots) == 0 {
			continue
		}
		pods, err := pods.PreviewAtMany(ctx, ch.ID, slots)
		if err != nil {
			return nil, fmt.Errorf("assemble channel %s's breaks: %w", ch.ID, err)
		}
		for _, p := range pods {
			for _, e := range p.Entries {
				if e.Hash != "" {
					in[e.Hash] = true
				}
			}
		}
	}
	return in, nil
}
