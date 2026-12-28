package operator

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

type standingStore struct {
	chans    []channelstore.Channel
	turnover clips.Turnover
}

func (s standingStore) GetChannel(context.Context, string) (channelstore.Channel, error) {
	return channelstore.Channel{}, nil
}
func (s standingStore) ListChannels(context.Context) ([]channelstore.Channel, error) {
	return s.chans, nil
}
func (standingStore) GetClip(context.Context, string) (clipstore.Clip, error) {
	return clipstore.Clip{}, nil
}
func (standingStore) CountClips(context.Context, clipstore.ClipFilter) (int, error) { return 0, nil }
func (s standingStore) ClipTurnover(context.Context, clips.Wear) (clips.Turnover, error) {
	return clips.Turnover{Worn: maps.Clone(s.turnover.Worn), Fresh: maps.Clone(s.turnover.Fresh)}, nil
}

type standingCatalog []pod.Clip

func (c standingCatalog) AllClips(context.Context) ([]pod.Clip, error) { return c, nil }

func standingChannel(id string, status schedule.ChannelStatus, excluded ...string) channelstore.Channel {
	return channelstore.Channel{Channel: schedule.Channel{
		ID: id, Status: status,
	}, Policy: schedule.ChannelPolicy{Filler: &schedule.FillerSelection{Excluded: excluded}}}
}

// A curated source suits a household for its paused channels too, so pausing the last one that uses
// a source switches nothing off. A detached channel is no longer Loomarr's to find ads for.
func TestSuitedCountsAPausedChannelButNotADetachedOne(t *testing.T) {
	adapter := pod.NewAdapter(standingCatalog{}, nil,
		func() pod.Policy { return pod.Policy{Geography: pod.Geography{Country: "US"}} }, slog.New(slog.DiscardHandler))
	source := filler.CuratedSource{Kind: "archive", Target: "ads", EraFrom: 1990, EraTo: 1999, Country: "US"}
	for status, want := range map[schedule.ChannelStatus]bool{
		schedule.StatusLive: true, schedule.StatusPaused: true, schedule.StatusDetached: false,
	} {
		preview := NewPodPreview(standingStore{chans: []channelstore.Channel{standingChannel("one", status)}}, adapter)
		suited, err := preview.Suited(t.Context(), []filler.CuratedSource{source})
		if err != nil || suited[source.SourceID()] != want {
			t.Errorf("a household of one %s channel: suited %v, %v; want %v", status, suited, err, want)
		}
	}
}

// A paused channel resumes, so the clips only it can air are not idle: pausing a channel is not
// deleting its filler. A detached channel is no longer Loomarr's, so clips only it can air are.
// The pool strip, which reports on breaks that are airing, still leaves the paused channel out.
func TestStandingCountsAPausedChannelButNotADetachedOne(t *testing.T) {
	ad := func(hash string) pod.Clip {
		return pod.Clip{Hash: hash, Path: hash + ".mp4", Role: pod.Commercial, Era: 1994, Audience: pod.General, DurationMs: 30_000}
	}
	// Each of the first two excludes what the other channels may not use: "paused only" is
	// something only the paused channel can air, "detached only" only the detached one.
	store := standingStore{chans: []channelstore.Channel{
		standingChannel("live", schedule.StatusLive, "paused only", "detached only"),
		standingChannel("paused", schedule.StatusPaused, "detached only"),
		standingChannel("detached", schedule.StatusDetached, "paused only"),
	}}
	adapter := pod.NewAdapter(standingCatalog{ad("for everyone"), ad("paused only"), ad("detached only")}, nil,
		func() pod.Policy { return pod.Policy{PodMax: 4, BreakDurationMs: 120_000, Cooldown: time.Hour} }, slog.New(slog.DiscardHandler))
	preview := NewPodPreview(store, adapter)

	got, err := preview.Standing(context.Background(), nil, time.Hour, time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Idle, []string{"detached only"}) || len(got.Surplus) != 0 {
		t.Fatalf("standing = %+v, want only the clip no managed channel can air idle", got)
	}

	pool, err := preview.liveChannels(context.Background())
	if err != nil || len(pool) != 1 || pool[0].ChannelID != "live" {
		t.Fatalf("live channels = %+v, %v; want the live channel only", pool, err)
	}
}

// Where nothing wears out nothing is replaced either, so no clip is worn and none is fresh.
func TestNothingIsWornWithoutALimit(t *testing.T) {
	store := standingStore{turnover: clips.Turnover{Fresh: map[string]bool{"fresh": true}}}
	got, err := NewTurnover(store).ClipTurnover(t.Context(), clips.Wear{})
	if err != nil || len(got.Worn) != 0 || len(got.Fresh) != 0 {
		t.Errorf("turnover = %+v, %v; want none", got, err)
	}
}

// An ad some channel pins never wears out, whatever that channel's status: nothing is fetched to
// replace it, and a fresh ad lets another go.
func TestAPinnedAdNeverWearsOut(t *testing.T) {
	now := time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC)
	ad := func(hash string, role pod.Role) pod.Clip {
		return pod.Clip{Hash: hash, Path: hash + ".mp4", Role: role, Era: 1994, Audience: pod.General, DurationMs: 30_000}
	}
	var catalog standingCatalog
	for i := range 65 {
		catalog = append(catalog, ad(fmt.Sprintf("ad%02d", i), pod.Commercial))
	}
	for i := range 15 {
		catalog = append(catalog, ad(fmt.Sprintf("psa%02d", i), pod.PSA))
	}
	catalog = append(catalog, ad("fresh", pod.Commercial))
	for _, status := range []schedule.ChannelStatus{schedule.StatusLive, schedule.StatusPaused, schedule.StatusDetached} {
		pinning := standingChannel("pinning", status)
		pinning.Policy.Filler.Pinned = []string{"ad07"}
		store := standingStore{chans: []channelstore.Channel{standingChannel("live", schedule.StatusLive), pinning}}
		store.turnover = clips.Turnover{Worn: map[string]bool{"ad07": true}, Fresh: map[string]bool{"fresh": true}}
		adapter := pod.NewAdapter(catalog, nil, func() pod.Policy {
			return pod.Policy{PodMax: 4, BreakDurationMs: 120_000, Cooldown: time.Hour, WearsAfter: clips.Wear{Airings: 5}}
		}, slog.New(slog.DiscardHandler))
		wanted := func() (int, []pod.Replacement) {
			t.Helper()
			preview := NewPodPreview(store, adapter)
			needs, err := preview.Needs(t.Context(), nil, time.Hour, now)
			if err != nil {
				t.Fatal(err)
			}
			standing, err := preview.Standing(t.Context(), nil, time.Hour, now)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range needs {
				if n.Line == pod.LineCommercials {
					return n.Short, standing.Replaced
				}
			}
			return 0, standing.Replaced
		}
		if short, replaced := wanted(); short != 0 || len(replaced) != 0 {
			t.Errorf("pinned on a %s channel: %d ads are wanted and %v make way, want neither", status, short, replaced)
		}
		store.turnover.Worn["ad08"], store.turnover.Worn["ad09"] = true, true
		if short, replaced := wanted(); short != 1 || !slices.Equal(replaced, []pod.Replacement{{Worn: "ad08", Fresh: "fresh"}}) && !slices.Equal(replaced, []pod.Replacement{{Worn: "ad09", Fresh: "fresh"}}) {
			t.Errorf("pinned on a %s channel: %d ads are wanted and %v make way, want one of each", status, short, replaced)
		}
	}
}
