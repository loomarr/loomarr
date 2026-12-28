package fillerroom

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/upkeep"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/playout/timeline"
	"github.com/loomarr/loomarr/internal/playout/tunarr"
	"github.com/loomarr/loomarr/internal/playout/tunarr/tunarrtest"
)

type roomStore struct {
	channels []channelstore.Channel
	clips    []clipstore.Clip
}

func (s roomStore) ListClips(context.Context, clipstore.ClipFilter) ([]clipstore.Clip, error) {
	return s.clips, nil
}

func (s roomStore) ListChannels(context.Context) ([]channelstore.Channel, error) {
	return s.channels, nil
}
func (roomStore) FillerAirings(context.Context) ([]clips.Airing, error) { return nil, nil }

type roomPods struct {
	slots       map[string][]pod.BreakSlot // what each channel was asked to assemble
	pods        map[string][]pod.Pod
	err         error
	standing    pod.Standing
	standingErr error
	clips       *int // how many the ad sets take, nil for a read that fails
}

func (p roomPods) Clips(context.Context, []clips.Airing, time.Duration, time.Time) (int, error) {
	if p.clips == nil {
		return 0, errors.New("channels down")
	}
	return *p.clips, nil
}

func (p roomPods) Standing(context.Context, []clips.Airing, time.Duration, time.Time) (pod.Standing, error) {
	return p.standing, p.standingErr
}

// Upkeep hears how the channels stand as the channels say it, reasons included, and hears of a read
// that failed: read as "nothing is idle" it would start every clip's week over.
func TestTheRoomPassesOnHowTheChannelsStand(t *testing.T) {
	dir := t.TempDir()
	governor, err := storagegovernor.NewFilesystem(
		[]storagegovernor.ManagedRoot{{Path: dir, Domain: storagegovernor.DomainFiller}},
		func(storagegovernor.Domain) storagegovernor.Policy { return storagegovernor.Policy{} })
	if err != nil {
		t.Fatal(err)
	}
	read := func(pods roomPods) (upkeep.Standing, error) {
		room := New(governor, func() int64 { return 0 }, dir, roomStore{}, pods, nil, Tunarr{}, func() time.Duration { return time.Hour }, time.Now)
		return room.Standing(context.Background())
	}

	got, err := read(roomPods{standing: pod.Standing{
		Idle: []string{"ad-1"}, Why: map[string]pod.FitReason{"ad-1": pod.FitEra}, Surplus: []string{"ad-2"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Idle, []string{"ad-1"}) || got.Why["ad-1"] != "era" || !slices.Equal(got.Surplus, []string{"ad-2"}) {
		t.Fatalf("standing = %+v, want ad-1 idle for its era and ad-2 surplus", got)
	}

	down := errors.New("catalog down")
	if _, err := read(roomPods{standingErr: down}); !errors.Is(err, down) {
		t.Fatalf("error = %v, want %v", err, down)
	}
}

// Upkeep makes room for whichever is more, the reservation the governor refused or what fetching waits
// for, less the room there already is (#5142).
func TestTheRoomIsShortOfWhatFetchingWaitsFor(t *testing.T) {
	const mib = int64(1 << 20)
	dir := t.TempDir()
	governor, err := storagegovernor.NewFilesystem(
		[]storagegovernor.ManagedRoot{{Path: dir, Domain: storagegovernor.DomainFiller}},
		func(storagegovernor.Domain) storagegovernor.Policy {
			return storagegovernor.Policy{SoftBudgetBytes: 100 * mib}
		})
	if err != nil {
		t.Fatal(err)
	}
	var waiting int64
	room := New(governor, func() int64 { return waiting }, dir, roomStore{}, roomPods{clips: new(int)}, nil, Tunarr{},
		func() time.Duration { return time.Hour }, time.Now)
	short := func() int64 {
		bytes, err := room.Shortfall(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return bytes / mib
	}

	if got := short(); got != 0 {
		t.Fatalf("short of %d MiB with nothing waiting, want 0", got)
	}
	waiting = 90 * mib
	if got := short(); got != 0 {
		t.Fatalf("short of %d MiB with room for all that waits, want 0", got)
	}
	waiting = 160 * mib
	if got := short(); got != 60 {
		t.Fatalf("short of %d MiB, want the 60 that what waits lacks", got)
	}
	if lease, _ := governor.Reserve(t.Context(), storagegovernor.Request{
		Path: dir, Domain: storagegovernor.DomainFiller, EstimatedBytes: 180 * mib, Mode: storagegovernor.Automatic,
	}); lease != nil {
		t.Fatal("setup: a reservation over the allowance was granted")
	}
	if got := short(); got != 80 {
		t.Fatalf("short of %d MiB, want the 80 the larger, refused reservation lacks", got)
	}
}

// Asking what the library is short of sizes an automatic allowance for the channels as they are, so
// one more channel makes room rather than costing another its clips. While the channels cannot be
// read there is no answer, since the allowance may be sized for none of them.
func TestTheRoomGrowsWithTheChannels(t *testing.T) {
	const gib = storagegovernor.GiB
	governor := storagegovernor.New(roomDisk{}, func(storagegovernor.Domain) storagegovernor.Policy {
		return storagegovernor.Policy{AutomaticBudget: true}
	})
	pods := roomPods{clips: new(int)}
	room := func(pods roomPods) upkeep.Room {
		return New(governor, func() int64 { return 30 * gib }, "/clips", roomStore{}, pods, nil, Tunarr{},
			func() time.Duration { return time.Hour }, time.Now)
	}
	if short, err := room(roomPods{}).Shortfall(t.Context()); err == nil || short != 0 {
		t.Fatalf("short of %d GiB, %v with the channels unread, want an error", short/gib, err)
	}
	if short, err := room(pods).Shortfall(t.Context()); err != nil || short != 10*gib {
		t.Fatalf("short of %d GiB, %v with no channel, want the 10 past the starting 20", short/gib, err)
	}
	*pods.clips = 400
	if short, err := room(pods).Shortfall(t.Context()); err != nil || short != 0 {
		t.Fatalf("short of %d GiB, %v with channels that need 400 clips, want 0", short/gib, err)
	}
	got := governor.Snapshot(t.Context(), "/clips").Snapshot.SoftBudgetBytes
	if want := 400 * int64(clipBytes) * 3 / 2; got != want {
		t.Fatalf("allowance = %d, want %d: 400 clips and half as much again", got, want)
	}
}

// roomDisk is an empty disk of 1000 GiB.
type roomDisk struct{}

func (roomDisk) Measure(context.Context, string) (storagegovernor.Measurement, error) {
	return storagegovernor.Measurement{ID: "disk", TotalBytes: 1000 * storagegovernor.GiB, FreeBytes: 1000 * storagegovernor.GiB}, nil
}

func (roomDisk) ManagedBytes(context.Context, string, storagegovernor.Domain) (int64, error) {
	return 0, nil
}

func (p roomPods) PreviewAtMany(_ context.Context, channelID string, slots []pod.BreakSlot) ([]pod.Pod, error) {
	p.slots[channelID] = slots
	return p.pods[channelID], p.err
}

type roomTimeline struct {
	byChannel map[string][]timeline.Broadcast
	err       error
	from, to  time.Time
}

func (tl *roomTimeline) BroadcastsWithPending(_ context.Context, channelID string, from, to time.Time) ([]timeline.Broadcast, error) {
	tl.from, tl.to = from, to
	return tl.byChannel[channelID], tl.err
}

func roomChannel(id string, status schedule.ChannelStatus) channelstore.Channel {
	return channelstore.Channel{Channel: schedule.Channel{ID: id, Status: status}}
}

func podOf(hashes ...string) pod.Pod {
	var p pod.Pod
	for _, h := range hashes {
		p.Entries = append(p.Entries, pod.Entry{Hash: h})
	}
	return p
}

// Every clip in a break from just before now to the end of the guide window is held back from
// eviction, on every channel whose breaks are airing: the break on air now, the ones the guide
// shows, and the ones a viewer can tune into. A paused channel airs nothing, so its breaks protect
// nothing.
func TestClipsInBreaksAreThoseOfEveryLiveChannelsGuideWindow(t *testing.T) {
	now := time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC)
	timeline := &roomTimeline{byChannel: map[string][]timeline.Broadcast{
		"ch-a": {
			{Kind: schedule.SlotProgram, Start: now, Stop: now.Add(20 * time.Minute)},
			{Kind: schedule.SlotFiller, Start: now.Add(20 * time.Minute), Stop: now.Add(22 * time.Minute)},
		},
		"ch-b":      {{Kind: schedule.SlotFiller, Start: now.Add(time.Hour), Stop: now.Add(time.Hour + 2*time.Minute)}},
		"ch-paused": {{Kind: schedule.SlotFiller, Start: now, Stop: now.Add(2 * time.Minute)}},
	}}
	pods := roomPods{slots: map[string][]pod.BreakSlot{}, pods: map[string][]pod.Pod{
		"ch-a":      {podOf("ad-1", "ad-2", "")},
		"ch-b":      {podOf("ad-2", "ad-3")},
		"ch-paused": {podOf("ad-9")},
	}}
	st := roomStore{channels: []channelstore.Channel{
		roomChannel("ch-a", schedule.StatusLive), roomChannel("ch-b", schedule.StatusDrifted), roomChannel("ch-paused", schedule.StatusPaused),
	}}

	got, err := clipsInBreaks(context.Background(), st, pods, timeline, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !got["ad-1"] || !got["ad-2"] || !got["ad-3"] {
		t.Fatalf("clips in breaks = %v, want ad-1, ad-2 and ad-3 (no empty hash, nothing from the paused channel)", got)
	}
	if want := now.Add(-airingBreakGrace); !timeline.from.Equal(want) || !timeline.to.Equal(now.Add(guideWindow)) {
		t.Fatalf("window = %v to %v, want from %v (the break on air) for the guide's window", timeline.from, timeline.to, want)
	}
	if len(pods.slots["ch-a"]) != 1 || pods.slots["ch-a"][0].Length != 2*time.Minute || len(pods.slots["ch-paused"]) != 0 {
		t.Fatalf("slots = %v, want one 2 minute break on ch-a only (filler slots, at their scheduled length)", pods.slots)
	}
}

// Tunarr may pick any clip on a channel's list for its next break, so each is held back like one in a
// coming break, on every channel Tunarr plays: a paused one too, which it goes on airing, but not a
// detached one, nor one Loomarr plays that Tunarr has an old list of. While Tunarr or the backend cannot
// be read there is no answer (#5154).
func TestClipsOnTunarrListsAreHeldBackAsInABreak(t *testing.T) {
	ctx := t.Context()
	server := tunarrtest.NewTunarr()
	st := roomStore{}
	add := func(id, tunarrID string, status schedule.ChannelStatus, backend string, programs ...string) {
		t.Helper()
		ch := roomChannel(id, status)
		ch.TunarrID = tunarrID
		if backend != "" {
			ch.Policy.Playout = &schedule.PlayoutPolicy{Backend: backend}
		}
		st.channels = append(st.channels, ch)
		if tunarrID != "" {
			if err := server.EnsureFillerList(ctx, tunarrID, programs, tunarr.FillerListPolicy{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("live", "t-1", schedule.StatusLive, "", "p-live", "p-twins", "p-unknown")
	add("paused", "t-2", schedule.StatusPaused, "", "p-paused")
	add("detached", "t-3", schedule.StatusDetached, "", "p-detached")
	add("own", "t-4", schedule.StatusLive, schedule.PlayoutBackendInternal, "p-own")
	add("never published", "", schedule.StatusLive, "")
	for hash, program := range map[string]string{
		"live": "p-live", "twin-1": "p-twins", "twin-2": "p-twins", "paused": "p-paused",
		"detached": "p-detached", "own": "p-own", "elsewhere": "p-elsewhere", "no program": "",
	} {
		var c clipstore.Clip
		c.Hash, c.TunarrProgramID = hash, program
		st.clips = append(st.clips, c)
	}
	governor, err := storagegovernor.NewFilesystem(
		[]storagegovernor.ManagedRoot{{Path: t.TempDir(), Domain: storagegovernor.DomainFiller}},
		func(storagegovernor.Domain) storagegovernor.Policy { return storagegovernor.Policy{} })
	if err != nil {
		t.Fatal(err)
	}
	backend := schedule.PlayoutBackendTunarr
	var backendErr error
	now := time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC)
	pods := roomPods{slots: map[string][]pod.BreakSlot{}, pods: map[string][]pod.Pod{"own": {podOf("in a break")}}}
	airs := &roomTimeline{byChannel: map[string][]timeline.Broadcast{
		"own": {{Kind: schedule.SlotFiller, Start: now, Stop: now.Add(time.Minute)}},
	}}
	room := New(governor, func() int64 { return 0 }, "", st, pods, airs, Tunarr{
		Lists: server.FillerListPrograms, Backend: func(context.Context) (string, error) { return backend, backendErr },
	}, func() time.Duration { return time.Hour }, func() time.Time { return now })
	want := func(what string, read func(context.Context) (map[string]bool, error), want ...string) {
		t.Helper()
		got, err := read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if hashes := slices.Sorted(maps.Keys(got)); !slices.Equal(hashes, want) {
			t.Errorf("%s = %v, want %v", what, hashes, want)
		}
	}
	want("listed", room.Listed, "live", "paused", "twin-1", "twin-2")
	want("in a break", room.InBreak, "in a break", "live", "paused", "twin-1", "twin-2")

	fails := func(what string, cause error) {
		t.Helper()
		if got, err := room.Listed(ctx); !errors.Is(err, cause) {
			t.Errorf("%s: listed = %v, %v; want %v", what, got, err, cause)
		}
		if got, err := room.InBreak(ctx); !errors.Is(err, cause) {
			t.Errorf("%s: in a break = %v, %v; want %v", what, got, err, cause)
		}
	}
	backendErr = errors.New("no checkpoint")
	fails("the backend unread", backendErr)
	backendErr, server.FillerListsErr = nil, errors.New("Tunarr down")
	fails("Tunarr down", server.FillerListsErr)

	// Tunarr is not asked where Loomarr plays every channel.
	backend = schedule.PlayoutBackendInternal
	want("listed with Loomarr playing", room.Listed)
	want("in a break with Loomarr playing", room.InBreak, "in a break")
}

// A channel whose timeline or breaks cannot be read fails the whole answer: a clip is only evictable
// when every channel has said it is not in a coming break.
func TestClipsInBreaksFailsWhenAChannelCannotBeRead(t *testing.T) {
	now := time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC)
	st := roomStore{channels: []channelstore.Channel{roomChannel("ch-a", schedule.StatusLive)}}
	broadcasts := map[string][]timeline.Broadcast{"ch-a": {{Kind: schedule.SlotFiller, Start: now, Stop: now.Add(time.Minute)}}}

	_, err := clipsInBreaks(context.Background(), st, roomPods{slots: map[string][]pod.BreakSlot{}},
		&roomTimeline{byChannel: broadcasts, err: errors.New("timeline down")}, now)
	if err == nil {
		t.Error("a timeline that failed was read as no breaks")
	}
	_, err = clipsInBreaks(context.Background(), st,
		roomPods{slots: map[string][]pod.BreakSlot{}, err: errors.New("catalog down")}, &roomTimeline{byChannel: broadcasts}, now)
	if err == nil {
		t.Error("breaks that failed to assemble were read as empty")
	}
}
