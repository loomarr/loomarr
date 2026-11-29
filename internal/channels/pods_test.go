package channels_test

import (
	"context"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels"
	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/playout/timeline"
	"github.com/loomarr/loomarr/internal/playout/tunarr/tunarrtest"
	"github.com/loomarr/loomarr/internal/testkit"
)

// chTunarrID returns the server-assigned Tunarr id a reconcile persisted for a
// channel (so tests can look up its attached filler list).
func chTunarrID(t *testing.T, st store.Store, id string) string {
	t.Helper()
	ch, err := st.GetChannel(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return ch.TunarrID
}

// fakePods returns a fixed two-clip pool for a channel, recording the seed it was
// asked with (§10 redesign: BuildFillerList returns program uuids for the channel's
// Tunarr filler-list, not per-gap slots).
type fakePods struct {
	calls         int
	durationCalls int
	seeds         []int64
	sels          []pod.Selection // the selection each call received
	ids           []string        // the pool to return; nil → ok=false (no filler)
	duration      int64
	fitChannels   map[string]bool
}

type fixedClipCatalog []clips.Clip

func (catalog fixedClipCatalog) AllClips(context.Context) ([]clips.Clip, error) {
	return catalog, nil
}

func (f *fakePods) FitForChannel(channelID string, _ pod.Selection, _ clips.Clip) pod.Fit {
	if f.fitChannels == nil || f.fitChannels[channelID] {
		return pod.Fit{}
	}
	return pod.Fit{Reason: pod.FitAudience}
}

// TunarrFillerIDs mirrors the real adapter: BuildFillerList's ids, without counting a call. The
// double keys on the same `ids` so a test that seeds clips gets breaks, and one that seeds none
// does not.
func (f *fakePods) TunarrFillerIDs(_ context.Context, _ string, _ int64, _ pod.Selection) []string {
	return f.ids
}

func (f *fakePods) PlayableDurationMs(_ context.Context, _ string, _ int64, _ pod.Selection) int64 {
	f.durationCalls++
	if f.duration > 0 {
		return f.duration
	}
	return int64(len(f.ids)) * 30_000
}

func (f *fakePods) BuildFillerList(_ context.Context, channelID string, seed int64, sel pod.Selection) ([]string, bool) {
	f.calls++
	f.seeds = append(f.seeds, seed)
	f.sels = append(f.sels, sel)
	if len(f.ids) == 0 {
		return nil, false
	}
	return f.ids, true
}

// With a PodFiller wired, a channel's matched clip pool is built and attached to
// Tunarr as a filler-list during reconcile (§10 redesign). The interleaved break
// gaps stay FLEX in the pushed lineup (Tunarr fills them from the list) — they are
// NOT inline-expanded into content slots.
func TestReconcile_PodsBuildAndAttachFillerList(t *testing.T) {
	st := newStore(t)
	tun := tunarrtest.NewTunarr()
	avail := mapAvail{"movie:tmdb:90000001": "lib-1"}
	pods := &fakePods{ids: []string{"clip-a", "clip-b"}}
	e := newEngineWith(st, tun, avail, nil, channels.Config{Pods: pods})
	seedChannel(t, st, "c1", 5, entry("movie:tmdb:90000001", "A"), entry("movie:tmdb:90000002", "B"))

	if err := e.Reconcile(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	if pods.calls == 0 {
		t.Fatal("PodFiller was never asked to build the filler list")
	}
	// The filler-list was attached to Tunarr with the matched pool.
	if got := tun.FillerListFor(chTunarrID(t, st, "c1")); len(got) != 2 || got[0] != "clip-a" {
		t.Errorf("filler list not attached with the pool: %v", got)
	}
	// The desired lineup carries NO inline filler content — filler stays flex/empty
	// (Tunarr plays the filler-list into it).
	ch, _ := st.GetChannel(context.Background(), "c1")
	for _, s := range ch.Desired {
		if s.Kind == schedule.SlotFiller && s.LibraryItemID != "" {
			t.Errorf("filler was inline-expanded into content (should be flex): %+v", s)
		}
	}
	// The program slot is untouched (filler never displaces a program).
	if programCount(ch) != 1 {
		t.Errorf("program count changed: %+v", ch.Desired)
	}
}

func TestReconcile_UnclassifiedClipCannotProjectCommercialBreak(t *testing.T) {
	st := newStore(t)
	tun := tunarrtest.NewTunarr()
	// Deliberately bypass persistence and its held invariant. Even if a caller supplies this
	// impossible unheld row, the real pod adapter must not turn it into a scheduled break.
	pods := pod.NewAdapter(fixedClipCatalog{{
		Hash: "unclassified", Path: "unclassified.mp4", TunarrProgramID: "unclassified-program",
		Name: "Unknown clip", Role: clips.Unclassified, DurationMs: 30_000,
	}}, nil, func() pod.Policy {
		return pod.Policy{PodMax: 4, BreakDurationMs: 30_000}
	}, testkit.Logger())
	e := newEngineWith(st, tun, mapAvail{
		"movie:tmdb:90000001": "lib-1",
		"movie:tmdb:90000002": "lib-2",
	}, nil, channels.Config{Pods: pods})
	seedChannel(t, st, "unclassified", 5,
		entry("movie:tmdb:90000001", "A"), entry("movie:tmdb:90000002", "B"))

	if err := e.Reconcile(t.Context(), "unclassified"); err != nil {
		t.Fatal(err)
	}
	channel, err := st.GetChannel(t.Context(), "unclassified")
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range channel.Desired {
		if slot.Kind == schedule.SlotFiller {
			t.Fatalf("unclassified clip projected a scheduled break: %+v", channel.Desired)
		}
	}
	if got := tun.FillerListFor(chTunarrID(t, st, "unclassified")); len(got) != 0 {
		t.Fatalf("unclassified clip projected into a backend filler list: %v", got)
	}
}

func TestReconcileFillerChange_TargetsOnlyCompatibleChannels(t *testing.T) {
	st := newStore(t)
	tun := tunarrtest.NewTunarr()
	seedChannel(t, st, "fits", 5, entry("movie:tmdb:90000001", "A"))
	seedChannel(t, st, "does-not-fit", 6, entry("movie:tmdb:90000001", "A"))
	pods := &fakePods{ids: []string{"clip-a"}, fitChannels: map[string]bool{"fits": true}}
	e := newEngineWith(st, tun, mapAvail{"movie:tmdb:90000001": "lib-1"}, nil, channels.Config{Pods: pods})

	if err := e.ReconcileFillerChange(context.Background(), []clips.Clip{{Hash: "clip-a", Role: clips.Commercial}}); err != nil {
		t.Fatal(err)
	}
	fit, _ := st.GetChannel(context.Background(), "fits")
	notFit, _ := st.GetChannel(context.Background(), "does-not-fit")
	if len(fit.Desired) == 0 {
		t.Fatal("compatible channel was not reconciled")
	}
	if len(notFit.Desired) != 0 {
		t.Fatalf("incompatible channel was reconciled: %+v", notFit.Desired)
	}
}

// Internal playout fills breaks from local clip paths, not Tunarr program uuids. Reconcile
// must ask the pod's playable duration and persist the break gaps without ever building a Tunarr filler-list.
func TestReconcile_InternalUsesBackendIndependentFillerPool(t *testing.T) {
	st := newStore(t)
	avail := mapAvail{"movie:tmdb:90000001": "lib-1", "movie:tmdb:90000002": "lib-2"}
	pods := &fakePods{ids: []string{"local-clip"}}
	e := channels.New(st, nil, avail, nil, channels.Config{
		ReconcileTTL:  10 * time.Minute,
		BreaksPerHour: 30,
		ResolvePlayoutBackendContext: func(context.Context) (string, error) {
			return schedule.PlayoutBackendInternal, nil
		},
		Pods: pods,
	}, func() time.Time { return time.Unix(1_800_000_000, 0).UTC() }, testkit.Logger())
	seedChannel(t, st, "internal-pods", 5,
		entry("movie:tmdb:90000001", "A"), entry("movie:tmdb:90000002", "B"))

	if err := e.Reconcile(context.Background(), "internal-pods"); err != nil {
		t.Fatal(err)
	}
	if pods.durationCalls != 1 {
		t.Fatalf("PlayableDurationMs calls = %d, want 1", pods.durationCalls)
	}
	if pods.calls != 0 {
		t.Fatalf("internal reconcile built a Tunarr filler-list %d times", pods.calls)
	}
	ch, err := st.GetChannel(context.Background(), "internal-pods")
	if err != nil {
		t.Fatal(err)
	}
	breaks := 0
	for _, slot := range ch.Desired {
		if slot.Kind == schedule.SlotFiller {
			breaks++
		}
	}
	if breaks == 0 {
		t.Fatalf("local filler pool did not materialize break gaps: %+v", ch.Desired)
	}
}

func TestReconcile_InternalBreakEndsWhenItsPodIsExhausted(t *testing.T) {
	st := newStore(t)
	avail := mapAvail{"movie:tmdb:90000001": "lib-1", "movie:tmdb:90000002": "lib-2"}
	pods := &fakePods{ids: []string{"commercial-a", "commercial-b"}, duration: 40_000}
	e := channels.New(st, nil, avail, nil, channels.Config{
		ReconcileTTL:  10 * time.Minute,
		BreaksPerHour: 30,
		BreakDuration: 5 * time.Minute,
		ResolvePlayoutBackendContext: func(context.Context) (string, error) {
			return schedule.PlayoutBackendInternal, nil
		},
		Pods: pods,
	}, func() time.Time { return time.Unix(1_800_000_000, 0).UTC() }, testkit.Logger())
	seedChannel(t, st, "underfilled", 5,
		entry("movie:tmdb:90000001", "A"), entry("movie:tmdb:90000002", "B"))

	if err := e.Reconcile(context.Background(), "underfilled"); err != nil {
		t.Fatal(err)
	}
	ch, err := st.GetChannel(context.Background(), "underfilled")
	if err != nil {
		t.Fatal(err)
	}
	_, preview, _, _, err := e.CyclePreview(context.Background(), "underfilled", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range preview {
		if slot.Kind == schedule.SlotFiller && slot.Key == "" && slot.DurationMs != 40_000 {
			t.Fatalf("preview break duration = %dms, want accepted duration 40000ms", slot.DurationMs)
		}
	}
	var beforeBreak time.Duration
	for _, slot := range ch.Desired {
		if slot.Kind == schedule.SlotFiller && slot.Key == "" {
			if slot.DurationMs != 40_000 {
				t.Fatalf("commercial break duration = %dms, want the two configured clips' 40000ms", slot.DurationMs)
			}
			atBoundary := timeline.AiringAt(ch.Desired, ch.PlayoutAnchor,
				ch.PlayoutAnchor.Add(beforeBreak+40*time.Second))
			if atBoundary.Kind != schedule.SlotProgram || atBoundary.LibraryItemID != "lib-2" {
				t.Fatalf("airing after commercial two = %+v, want the following programme", atBoundary)
			}
			return
		}
		beforeBreak += time.Duration(slot.DurationMs) * time.Millisecond
	}
	t.Fatal("no commercial break was interleaved")
}

// Idempotency (§9/§10): a second reconcile with an unchanged pool makes NO new
// filler-list write — the contents aren't part of the lineup diff, so the attach
// must be internally idempotent or it churns Tunarr every sweep.
func TestReconcile_FillerListIdempotent(t *testing.T) {
	st := newStore(t)
	tun := tunarrtest.NewTunarr()
	pods := &fakePods{ids: []string{"clip-a", "clip-b"}}
	e := newEngineWith(st, tun, mapAvail{}, nil, channels.Config{Pods: pods})
	seedChannel(t, st, "c1", 5, entry("movie:tmdb:90000002", "B"))

	_ = e.Reconcile(context.Background(), "c1")
	firstWrites := tun.FillerWrites
	_ = e.Reconcile(context.Background(), "c1")
	if tun.FillerWrites != firstWrites {
		t.Errorf("second reconcile re-wrote an unchanged filler list: %d → %d", firstWrites, tun.FillerWrites)
	}
	// And the seed is deterministic across reconciles (same pool rebuilds).
	if len(pods.seeds) < 2 || pods.seeds[0] != pods.seeds[1] {
		t.Errorf("filler seed not deterministic across reconciles: %v", pods.seeds)
	}
}

// An empty catalog (BuildFillerList ok=false) attaches no filler list — the channel
// falls back to flex / the bumper card, never dead air (§10).
func TestReconcile_EmptyCatalogNoFillerList(t *testing.T) {
	st := newStore(t)
	tun := tunarrtest.NewTunarr()
	pods := &fakePods{} // ids nil → ok=false
	e := newEngineWith(st, tun, mapAvail{}, nil, channels.Config{Pods: pods})
	seedChannel(t, st, "c1", 5, entry("movie:tmdb:90000002", "B"))

	if err := e.Reconcile(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	if got := tun.FillerListFor(chTunarrID(t, st, "c1")); len(got) != 0 {
		t.Errorf("empty catalog should attach no filler list, got %v", got)
	}
	// The break gaps remain empty filler (flex) in the desired lineup.
	ch, _ := st.GetChannel(context.Background(), "c1")
	var emptyFiller bool
	for _, s := range ch.Desired {
		if s.Kind == schedule.SlotFiller && s.LibraryItemID == "" {
			emptyFiller = true
		}
	}
	if !emptyFiller {
		t.Error("break gap should remain an empty (flex) filler slot")
	}
}

// Breaks are only interleaved when a filler pool exists (the empty-filler fix):
// inserting commercial-break gaps with no clips to fill them leaves empty flex that
// Tunarr renders as large channel-named blocks in the guide. With BreaksPerHour set,
// a channel with a pool gets break slots between its programs; the SAME channel with
// an empty catalog gets NONE — its programs play back-to-back. Self-heals once clips land.
func TestReconcile_NoBreaksWhenNoFillerPool(t *testing.T) {
	// Two AVAILABLE programs so interleaveBreaks has a gap to fill (a single program
	// never gets a trailing break). BreaksPerHour high enough to force a break between them.
	seed := func() (store.Store, *tunarrtest.Tunarr) {
		st := newStore(t)
		tun := tunarrtest.NewTunarr()
		seedChannel(t, st, "c1", 5, entry("movie:tmdb:90000001", "A"), entry("movie:tmdb:90000002", "B"))
		return st, tun
	}
	avail := mapAvail{"movie:tmdb:90000001": "lib-1", "movie:tmdb:90000002": "lib-2"}
	breaks := func(st store.Store, tun *tunarrtest.Tunarr, pods *fakePods) *channels.Engine {
		cfg := channels.Config{ReconcileTTL: 10 * time.Minute, BreaksPerHour: 30} // 30/hr → a break between hour-scale gaps
		if pods != nil {
			cfg.Pods = pods
		}
		return channels.New(st, tun, avail, nil, cfg,
			func() time.Time { return time.Unix(1_800_000_000, 0).UTC() }, testkit.Logger())
	}
	countBreaks := func(ch channelstore.Channel) int {
		n := 0
		for _, s := range ch.Desired {
			if s.Kind == schedule.SlotFiller {
				n++
			}
		}
		return n
	}

	// With a real pool: breaks ARE interleaved (filler slots present).
	stP, tunP := seed()
	if err := breaks(stP, tunP, &fakePods{ids: []string{"clip-a"}}).Reconcile(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	chP, _ := stP.GetChannel(context.Background(), "c1")
	withPool := countBreaks(chP)
	if withPool == 0 {
		t.Fatal("with a filler pool + BreaksPerHour, expected break slots between programs, got none")
	}

	// With an empty catalog (ok=false): NO breaks — programs play back-to-back, no empty flex.
	stE, tunE := seed()
	if err := breaks(stE, tunE, &fakePods{}).Reconcile(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	chE, _ := stE.GetChannel(context.Background(), "c1")
	if got := countBreaks(chE); got != 0 {
		t.Errorf("empty catalog must insert NO break slots (else empty flex → channel-named guide blocks), got %d", got)
	}

	// And with no PodFiller at all (nil pods): also no breaks.
	stN, tunN := seed()
	if err := breaks(stN, tunN, nil).Reconcile(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	chN, _ := stN.GetChannel(context.Background(), "c1")
	if got := countBreaks(chN); got != 0 {
		t.Errorf("no PodFiller must insert NO break slots, got %d", got)
	}
}

// Without a PodFiller, the engine behaves exactly as Phase 10 (flex-only) — a
// filler gap stays an empty filler slot and no filler-list is attached.
func TestReconcile_NoPodFillerLeavesFlex(t *testing.T) {
	st := newStore(t)
	tun := tunarrtest.NewTunarr()
	e := newEngine(st, tun, mapAvail{}, nil) // no Pods
	seedChannel(t, st, "c1", 5, entry("movie:tmdb:90000002", "B"))

	if err := e.Reconcile(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	ch, _ := st.GetChannel(context.Background(), "c1")
	var emptyFiller bool
	for _, s := range ch.Desired {
		if s.Kind == schedule.SlotFiller && s.LibraryItemID == "" {
			emptyFiller = true
		}
	}
	if !emptyFiller {
		t.Error("without a PodFiller the gap should remain an empty (flex) filler slot")
	}
	if tun.FillerWrites != 0 {
		t.Errorf("no PodFiller → no filler-list writes, got %d", tun.FillerWrites)
	}
}
