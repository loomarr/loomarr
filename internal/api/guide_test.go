package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/api"
	guideapi "github.com/loomarr/loomarr/internal/api/guide"
	"github.com/loomarr/loomarr/internal/api/httpcore"
	imagesapi "github.com/loomarr/loomarr/internal/api/images"
	playoutapi "github.com/loomarr/loomarr/internal/api/playout"
	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/media/images"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
	"github.com/loomarr/loomarr/internal/playout/timeline"
)

// GET /v1/guide — the time-grid endpoint (V13b). Distinct from /v1/playout/guide.xml, which the
// tests in playoutguide_test.go cover: same arithmetic underneath, different projection and a
// different auth model.

type guideBody struct {
	FromMs   int64  `json:"fromMs"`
	ToMs     int64  `json:"toMs"`
	Timezone string `json:"timezone"`
	Channels []struct {
		ChannelID    string `json:"channelId"`
		Name         string `json:"name"`
		Number       int    `json:"number"`
		ProgramCount int    `json:"programCount"`
		PendingCount int    `json:"pendingCount"`
		Decade       int    `json:"decade"`

		NothingToPlay *schedule.NothingToPlay `json:"nothingToPlay"`

		Airings []struct {
			Kind          string             `json:"kind"`
			Title         string             `json:"title"`
			Series        string             `json:"series"`
			StartMs       int64              `json:"startMs"`
			StopMs        int64              `json:"stopMs"`
			Nominal       bool               `json:"nominal"`
			RuntimeMs     int64              `json:"runtimeMs"`
			Provenance    string             `json:"provenance"`
			ThumbURL      string             `json:"thumbUrl"`
			ThumbImage    *httpcore.ImageDTO `json:"thumbImage"`
			LogoImage     *httpcore.ImageDTO `json:"logoImage"`
			BackdropImage *httpcore.ImageDTO `json:"backdropImage"`
			Pod           *struct {
				MatchLevel string `json:"matchLevel"`
				TotalMs    int64  `json:"totalMs"`
				Entries    []struct {
					Name        string `json:"name"`
					Role        string `json:"role"`
					Era         int    `json:"era"`
					Quality     string `json:"quality"`
					Brand       string `json:"brand"`
					Audience    string `json:"audience"`
					Category    string `json:"category"`
					VisibleText string `json:"visibleText"`
				} `json:"entries"`
			} `json:"pod"`
		} `json:"airings"`
	} `json:"channels"`
}

type fixedGuideThumbs struct {
	hash string
}

func (f fixedGuideThumbs) ThumbFor(_ context.Context, key string, _, _ int) (string, string) {
	if key == "" {
		return "", ""
	}
	return "/v1/images/" + f.hash + "/w300.jpg", f.hash
}

// slowGuideThumbs makes serial artwork resolution visible without involving the network. The real
// implementation performs one or two TMDB metadata calls and possibly an image download here; a
// single channel resolving those calls one after another was the Guide's first-paint regression.
type slowGuideThumbs struct {
	delay time.Duration

	mu        sync.Mutex
	active    int
	maxActive int
	calls     map[string]int
}

func (f *slowGuideThumbs) ThumbFor(_ context.Context, key string, season, episode int) (string, string) {
	id := key + "/" + strconv.Itoa(season) + "/" + strconv.Itoa(episode)
	f.mu.Lock()
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.calls[id]++
	f.mu.Unlock()

	time.Sleep(f.delay)

	f.mu.Lock()
	f.active--
	f.mu.Unlock()
	return "/v1/images/" + id + "/w300.jpg", ""
}

type guideHarnessConfig struct {
	Guide          playoutapi.PlayoutGuide
	Pods           guideapi.PodPreviewer
	TimelineThumbs guideapi.TimelineThumbResolver
	Images         imagesapi.ImageService
	Timezone       string
	RetentionHours int
}

// guideHarness hides the Guide route's production wiring behind the common API
// lifecycle. Its configuration names observable Guide behavior rather than
// exposing the generic api.Options bag to each test.
type guideHarness struct {
	*apiHarness
}

func newGuideHarness(t *testing.T, config guideHarnessConfig) *guideHarness {
	t.Helper()
	base := startAPIHarness(t, func(defaults apiHarnessDefaults) http.Handler {
		opts := api.Options{
			Store:   defaults.Store,
			Auth:    defaults.Auth,
			Log:     defaults.Log,
			Playout: api.PlayoutOptions{Guide: config.Guide},
			Guide:   api.GuideOptions{Pods: config.Pods, TimelineThumbs: config.TimelineThumbs},
			Images:  config.Images,
		}
		live := mapSettings{}
		if config.Timezone != "" {
			live["guide.timezone"] = config.Timezone
		}
		if config.RetentionHours != 0 {
			live["guide.retention_hours"] = config.RetentionHours
		}
		if len(live) > 0 {
			opts.LiveSettings = live
		}
		return api.Router(defaults.Log, opts)
	})
	return &guideHarness{apiHarness: base}
}

func seedGridChannel(t *testing.T, st store.Store, id string, number int) {
	t.Helper()
	if _, err := st.SaveChannel(context.Background(), channelstore.Channel{
		Channel: schedule.Channel{ID: id, Name: id, Number: number, Strategy: "sequential", Status: schedule.StatusLive},
	}); err != nil {
		t.Fatal(err)
	}
}

func getGuide(t *testing.T, srv *httptest.Server, query string) guideBody {
	t.Helper()
	resp := do(t, srv, http.MethodGet, "/v1/guide"+query, adminToken, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/guide%s → %d, want 200", query, resp.StatusCode)
	}
	defer func() { _ = resp.Body.Close() }()
	var body guideBody
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body
}

// ms renders an epoch-millisecond value for a query string.
func ms(v int64) string { return strconv.FormatInt(v, 10) }

// errGridBoom stands in for any per-channel failure (a store hiccup, a scheduler error).
var errGridBoom = errors.New("timeline unavailable")

func gridBlock(kind schedule.SlotKind, title string, offset time.Duration, mins int) timeline.Broadcast {
	start := time.Now().Add(offset)
	return timeline.Broadcast{
		Kind: kind, Title: title,
		Start: start, Stop: start.Add(time.Duration(mins) * time.Minute),
	}
}

// gridBlockAfter starts exactly where prev stopped. Two gridBlock calls read the clock twice, so
// blocks meant to touch can land a millisecond apart.
func gridBlockAfter(prev timeline.Broadcast, kind schedule.SlotKind, title string, mins int) timeline.Broadcast {
	return timeline.Broadcast{
		Kind: kind, Title: title,
		Start: prev.Stop, Stop: prev.Stop.Add(time.Duration(mins) * time.Minute),
	}
}

// THE GATE'S CENTRAL CLAUSE: a pending slot and a filler pod must be DISTINGUISHABLE. The
// endpoint this replaces collapsed both to `gap: true`, so the grid had no way to draw
// "commercials are playing" differently from "we are still acquiring this" — two completely
// different situations with one rendering.
func TestGuide_PendingAndFillerAreDistinguishable(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {
			gridBlock(schedule.SlotProgram, "Midnight at the Mapleton", 0, 60),
			gridBlock(schedule.SlotFiller, "Break", time.Hour, 2),
			{
				Kind: schedule.SlotPending, Title: "Marigold Protocol II", Nominal: true,
				Start: time.Now().Add(62 * time.Minute), Stop: time.Now().Add(92 * time.Minute),
			},
		},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	body := getGuide(t, srv, "")
	if len(body.Channels) != 1 {
		t.Fatalf("got %d channels, want 1", len(body.Channels))
	}
	kinds := map[string]bool{}
	for _, a := range body.Channels[0].Airings {
		kinds[a.Kind] = true
	}
	for _, want := range []string{"program", "filler", "pending"} {
		if !kinds[want] {
			t.Errorf("no %q block in the timeline; got kinds %v — the grid cannot draw what "+
				"the API will not distinguish", want, kinds)
		}
	}
}

// #2727: a channel still downloading its titles reads "3 of 12 downloaded" in the guide and on
// Home, so its row carries the ready count beside the pending one, from the same lineup.
func TestGuide_RowCarriesReadyAndPendingTitleCounts(t *testing.T) {
	harness := newGuideHarness(t, guideHarnessConfig{Guide: &fakeXMLTVGuide{}})
	srv, st := harness.Server, harness.Store
	if _, err := st.SaveChannel(context.Background(), channelstore.Channel{
		Channel: schedule.Channel{ID: "ch1", Name: "ch1", Number: 1, Strategy: "sequential", Status: schedule.StatusLive},
		Desired: []schedule.Slot{
			{Kind: schedule.SlotProgram, Key: "movie:tmdb:90000101", Title: "Ready"},
			{Kind: schedule.SlotPending, Key: "movie:tmdb:90000102", Title: "Coming"},
			{Kind: schedule.SlotPending, Key: "movie:tmdb:90000103", Title: "Also coming"},
			{Kind: schedule.SlotFiller, Title: "Break"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	body := getGuide(t, srv, "")
	if len(body.Channels) != 1 {
		t.Fatalf("got %d channels, want 1", len(body.Channels))
	}
	if got := body.Channels[0]; got.ProgramCount != 1 || got.PendingCount != 2 {
		t.Fatalf("counts = %d ready, %d pending; want 1 and 2", got.ProgramCount, got.PendingCount)
	}
}

// #3357: a channel with nothing to play says why on its guide row, in the channel list's own words
// for it, so a viewer isn't shown an empty row.
func TestGuide_RowSaysWhyAChannelHasNothingToPlay(t *testing.T) {
	harness := newGuideHarness(t, guideHarnessConfig{Guide: &fakeXMLTVGuide{}})
	srv, st := harness.Server, harness.Store
	saveOffAirChannel(t, st, "lost", 1, schedule.UnairableFileNotFound, schedule.UnairableNotInLibrary)
	if _, err := st.SaveChannel(context.Background(), channelstore.Channel{
		Channel:  schedule.Channel{ID: "on", Name: "on", Number: 2, Strategy: "sequential", Status: schedule.StatusLive},
		Desired:  []schedule.Slot{{Kind: schedule.SlotProgram, Key: "movie:tmdb:90000101", Title: "Ready"}},
		Findings: schedule.ReconcileFindings{Unairable: []schedule.UnairableTitle{{Key: "movie:tmdb:90000102", Reason: schedule.UnairableFileNotFound}}},
	}); err != nil {
		t.Fatal(err)
	}
	want := schedule.NothingToPlay{Reason: schedule.NothingToPlayFilesNotFound, Titles: 1}

	rows := getGuide(t, srv, "").Channels
	if len(rows) != 2 {
		t.Fatalf("got %d channels, want 2", len(rows))
	}
	if got := rows[0].NothingToPlay; got == nil || *got != want {
		t.Errorf("the off-air row says %+v, want %+v", got, want)
	}
	if got := rows[1].NothingToPlay; got != nil {
		t.Errorf("a channel with a programme says %+v, want nothing", got)
	}

	resp := do(t, srv, http.MethodGet, "/v1/channels/lost", adminToken, "")
	defer func() { _ = resp.Body.Close() }()
	var channel struct {
		NothingToPlay *schedule.NothingToPlay `json:"nothingToPlay"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&channel); err != nil {
		t.Fatal(err)
	}
	if channel.NothingToPlay == nil || *channel.NothingToPlay != want {
		t.Errorf("the channel says %+v, want the guide's %+v", channel.NothingToPlay, want)
	}
}

// saveOffAirChannel stores a channel whose last reconcile found nothing to air, with one title for
// each reason.
func saveOffAirChannel(t *testing.T, st store.Store, id string, number int, reasons ...schedule.UnairableReason) {
	t.Helper()
	ch := channelstore.Channel{Channel: schedule.Channel{
		ID: id, Name: id, Number: number, Strategy: "sequential", Status: schedule.StatusEmpty,
	}}
	ch.Policy.Playout = &schedule.PlayoutPolicy{Backend: schedule.PlayoutBackendInternal}
	for i, reason := range reasons {
		ch.Findings.Unairable = append(ch.Findings.Unairable, schedule.UnairableTitle{
			Key: provision.Key("movie:tmdb:" + strconv.Itoa(90000100+i)), Title: "Title", Reason: reason,
		})
	}
	if _, err := st.SaveChannel(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
}

// #2767: a guide row carries the channel's decade so its number block can take the decade's colour;
// a channel with no single-decade era leaves it out.
func TestGuide_RowCarriesTheEraDecade(t *testing.T) {
	harness := newGuideHarness(t, guideHarnessConfig{Guide: &fakeXMLTVGuide{}})
	srv, st := harness.Server, harness.Store
	save := func(id string, number int, policy schedule.ChannelPolicy) {
		t.Helper()
		if _, err := st.SaveChannel(context.Background(), channelstore.Channel{
			Channel: schedule.Channel{ID: id, Name: id, Number: number, Strategy: "sequential", Status: schedule.StatusLive},
			Policy:  policy,
		}); err != nil {
			t.Fatal(err)
		}
	}
	save("ch1", 1, schedule.ChannelPolicy{Scope: schedule.ScopePolicy{
		Dates: schedule.EraDates(schedule.Range{From: 1990, To: 1999}),
	}})
	save("ch2", 2, schedule.ChannelPolicy{})

	body := getGuide(t, srv, "")
	if len(body.Channels) != 2 {
		t.Fatalf("got %d channels, want 2", len(body.Channels))
	}
	if got := body.Channels[0].Decade; got != 1990 {
		t.Fatalf("row 1 decade = %d, want 1990", got)
	}
	if got := body.Channels[1].Decade; got != 0 {
		t.Fatalf("row 2 decade = %d, want 0 (absent)", got)
	}
}

// A pending block's times are INVENTED (a nominal display width), and the wire format must say
// so. A client that treated them as scheduled airtime would promise the user a programme at a
// moment nothing will actually air.
func TestGuide_PendingBlocksAreMarkedNominal(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {
			gridBlock(schedule.SlotProgram, "Midnight at the Mapleton", 0, 60),
			{
				Kind: schedule.SlotPending, Title: "Marigold Protocol II", Nominal: true,
				Start: time.Now().Add(30 * time.Minute), Stop: time.Now().Add(60 * time.Minute),
			},
		},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	for _, a := range getGuide(t, srv, "").Channels[0].Airings {
		if a.Kind == "pending" && !a.Nominal {
			t.Error("a pending block was not marked nominal — a client would render invented " +
				"times as a real listing")
		}
		if a.Kind == "program" && a.Nominal {
			t.Error("a real programme was marked nominal")
		}
	}
}

// THE GATE'S THIRD CLAUSE: Upcoming()'s gap-filtering must not come back. Dropping a break is
// right for a "what's on next" strip and fatal for a grid — every later block silently slides
// into the hole, so the timeline stops matching the clock.
func TestGuide_GapsArePreservedNotFiltered(t *testing.T) {
	programme := gridBlock(schedule.SlotProgram, "Midnight at the Mapleton", 0, 60)
	brk := gridBlockAfter(programme, schedule.SlotFiller, "Break", 2)
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {programme, brk, gridBlockAfter(brk, schedule.SlotProgram, "Emberfall Canyon", 30)},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	airings := getGuide(t, srv, "").Channels[0].Airings
	if len(airings) != 3 {
		t.Fatalf("got %d blocks, want 3 — a filtered gap leaves a hole later blocks slide into",
			len(airings))
	}
	// Contiguous: each block starts exactly where the previous one stopped.
	for i := 1; i < len(airings); i++ {
		if airings[i].StartMs != airings[i-1].StopMs {
			t.Errorf("block %d starts at %d but %d stopped at %d — the timeline has a hole",
				i, airings[i].StartMs, i-1, airings[i-1].StopMs)
		}
	}
}

// THE GATE'S FIRST CLAUSE: a window spanning past AND future returns per-channel timelines. The
// grid scrolls backwards to "what did I miss", so a window that begins before now is normal.
func TestGuide_WindowSpanningPastAndFutureReturnsTimelines(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {gridBlock(schedule.SlotProgram, "Midnight at the Mapleton", -30*time.Minute, 60)},
		"ch2": {gridBlock(schedule.SlotProgram, "Ashgrove Anomaly", -10*time.Minute, 90)},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)
	seedGridChannel(t, st, "ch2", 2)

	now := time.Now()
	body := getGuide(t, srv, "?from="+ms(now.Add(-time.Hour).UnixMilli())+
		"&to="+ms(now.Add(time.Hour).UnixMilli()))

	if len(body.Channels) != 2 {
		t.Fatalf("got %d channels, want both", len(body.Channels))
	}
	for _, ch := range body.Channels {
		if len(ch.Airings) == 0 {
			t.Errorf("channel %s has no timeline over a past+future window", ch.ChannelID)
		}
	}
	if body.FromMs >= body.ToMs {
		t.Errorf("echoed window is empty: %d..%d", body.FromMs, body.ToMs)
	}
}

// A window far larger than the cap is CLAMPED, not rejected: a fast scroll must not blank the
// grid with a 400. The response echoes what was actually served so the client can tell.
func TestGuide_OversizedWindowIsClampedNotRejected(t *testing.T) {
	g := &fakeXMLTVGuide{}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	now := time.Now()
	body := getGuide(t, srv, "?from="+ms(now.UnixMilli())+
		"&to="+ms(now.Add(365*24*time.Hour).UnixMilli()))

	if span := time.Duration(body.ToMs-body.FromMs) * time.Millisecond; span > 8*24*time.Hour {
		t.Errorf("served a %v window; an unbounded walk would produce a multi-megabyte document",
			span)
	}
}

// ONE channel failing must not empty the grid — the row survives with no blocks, which reads as
// "nothing scheduled here" rather than as a deleted channel.
func TestGuide_OneChannelFailingKeepsTheRest(t *testing.T) {
	g := &fakeXMLTVGuide{
		withPending: map[string][]timeline.Broadcast{
			"ok": {gridBlock(schedule.SlotProgram, "Midnight at the Mapleton", 0, 60)},
		},
		errFor: map[string]error{"broken": errGridBoom},
	}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ok", 1)
	seedGridChannel(t, st, "broken", 2)

	body := getGuide(t, srv, "")
	if len(body.Channels) != 2 {
		t.Fatalf("got %d channels, want both (a failing channel still has a row)", len(body.Channels))
	}
	for _, ch := range body.Channels {
		if ch.ChannelID == "ok" && len(ch.Airings) == 0 {
			t.Error("the healthy channel lost its timeline because another channel failed")
		}
		if ch.ChannelID == "broken" && ch.Airings == nil {
			t.Error("airings must be an empty array, not null — clients iterate it")
		}
	}
}

// With no timeline resolver wired the grid is EMPTY, not a 501: the page renders its "nothing
// scheduled" state rather than an error.
func TestGuide_NoResolverIsEmptyNotAnError(t *testing.T) {
	harness := newGuideHarness(t, guideHarnessConfig{})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	body := getGuide(t, srv, "")
	if len(body.Channels) != 0 {
		t.Errorf("got %d channels with no resolver wired", len(body.Channels))
	}
}

// The grid shows EVERY channel, including Tunarr-backed ones. The tuner M3U filters to the
// internal backend so a media server does not see two tuners offering one channel — but this is
// Loomarr's own UI, where hiding a channel would look like it had been deleted.
func TestGuide_IncludesTunarrBackedChannels(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"tunarr-ch": {gridBlock(schedule.SlotProgram, "Midnight at the Mapleton", 0, 60)},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g})
	srv, st := harness.Server, harness.Store
	if _, err := st.SaveChannel(context.Background(), channelstore.Channel{
		Channel: schedule.Channel{ID: "tunarr-ch", Name: "Tunarr", Number: 7, Strategy: "sequential", Status: schedule.StatusLive},
		Policy: schedule.ChannelPolicy{
			OperatorPolicy: schedule.OperatorPolicy{
				Playout: &schedule.PlayoutPolicy{Backend: "tunarr"},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	if body := getGuide(t, srv, ""); len(body.Channels) != 1 {
		t.Errorf("got %d channels; a Tunarr-backed channel is still one of the user's channels",
			len(body.Channels))
	}
}

// The guide is VIEWER-FACING (§8.1): a member browsing what's on must not be met with an admin
// wall. This mirrors GET /v1/channels, which is likewise not admin-gated.
//
// Deliberately asserts "not 403" rather than "401 when anonymous": authorization here is
// two-state (a route either calls requireAdmin or it does not), so there is no authenticated-
// but-not-admin gate to assert against. The regression worth catching is someone later adding
// requireAdmin to this route and silently removing the grid from every non-admin account.
func TestGuide_IsNotAdminGated(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {gridBlock(schedule.SlotProgram, "Midnight at the Mapleton", 0, 60)},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	// A real MEMBER, not an anonymous caller. This previously passed "" and asserted the
	// guide was reachable — which proved an ANONYMOUS caller could read it, not a member.
	// The distinction is the whole point of §8.1 being viewer-facing rather than public.
	resp := do(t, srv, http.MethodGet, "/v1/guide", memberToken, "")
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		t.Errorf("GET /v1/guide → %d for a MEMBER; the guide is viewer-facing (§8.1), so "+
			"members must be able to see what is on", resp.StatusCode)
	}
}

// --- V13b gaps 5–8: pod composition, metadata, timezone, retention ---

// GAP 5: a filler block carries the ACTUAL clips that will air in THAT break — the hover
// card's whole purpose. Without it, "why are my commercials wrong" has no answer on the
// surface where the question occurs.
func TestGuide_FillerBlocksCarryTheirPodComposition(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {gridBlock(schedule.SlotFiller, "Break", 0, 4)},
	}}
	fp := &fakePods{pod: pod.Pod{
		MatchLevel: pod.MatchExact,
		TotalMs:    65000,
		Entries: []pod.Entry{
			{Name: "Channel bumper", Role: clips.Bumper, DurationMs: 5000, Era: 1994, Quality: "480p"},
			{Name: "Fizzbolt", Role: clips.Commercial, DurationMs: 30000, Era: 1994, Quality: "480p"},
		},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, Pods: fp})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	airings := getGuide(t, srv, "").Channels[0].Airings
	if len(airings) != 1 || airings[0].Pod == nil {
		t.Fatalf("filler block has no pod composition: %+v", airings)
	}
	brk := airings[0].Pod
	if len(brk.Entries) != 2 {
		t.Fatalf("pod has %d entries, want the clips that actually play", len(brk.Entries))
	}
	if brk.MatchLevel == "" {
		t.Error("no match level — the answer to 'why are my commercials wrong' is missing")
	}
	if brk.Entries[0].Quality == "" || brk.Entries[0].Era == 0 {
		t.Errorf("entry lacks era/quality context: %+v", brk.Entries[0])
	}
}

// #1980: a clip with no curated title keeps its filename stem as its catalogue name. The Guide
// feeds every viewer now/next line, so that stem, and the clip's file location, never reach the
// wire; a curated name in the same break still does.
func TestGuide_FillerPodNeverSendsAFileSlug(t *testing.T) {
	const slug = "commercial-widgetmax-1991"
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {gridBlock(schedule.SlotFiller, "", 0, 4)},
	}}
	fp := &fakePods{pod: pod.Pod{
		MatchLevel: pod.MatchExact,
		TotalMs:    60000,
		Entries: []pod.Entry{
			{Hash: "h-slug", Path: slug + ".mp4", Name: slug, Role: clips.Commercial, DurationMs: 30000},
			{Hash: "h-curated", Path: "ab/cd/h-curated.mp4", Name: "Fizzbolt", Role: clips.Commercial, DurationMs: 30000},
		},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, Pods: fp})
	seedGridChannel(t, harness.Store, "ch1", 1)

	resp := do(t, harness.Server, http.MethodGet, "/v1/guide", adminToken, "")
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/guide → %d, want 200", resp.StatusCode)
	}
	for _, leaked := range []string{slug, ".mp4", "ab/cd"} {
		if strings.Contains(string(raw), leaked) {
			t.Errorf("the guide sent a viewer the file identity %q:\n%s", leaked, raw)
		}
	}
	var body guideBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	entries := body.Channels[0].Airings[0].Pod.Entries
	if entries[0].Name != "" || entries[1].Name != "Fizzbolt" {
		t.Errorf("names = %q, %q; want the slug blanked and the curated name kept", entries[0].Name, entries[1].Name)
	}
}

// #1988: the Guide decides by provenance, not shape. A filename stem that is spaced and capitalised
// like a title never reaches a member; an operator's segment name and a sidecar title do, even a
// slug-shaped one, because their recorded source says they are copy.
func TestGuide_FillerPodWithholdsFilenameByProvenance(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {gridBlock(schedule.SlotFiller, "", 0, 4)},
	}}
	fp := &fakePods{pod: pod.Pod{
		MatchLevel: pod.MatchExact,
		TotalMs:    90000,
		Entries: []pod.Entry{
			{Hash: "h-stem", Name: "Widgetmax Ad 1991", NameSource: clips.NameFromFilename,
				Role: clips.Commercial, DurationMs: 30000},
			{Hash: "h-curated", Name: "Zap Cola", NameSource: clips.NameFromCurated,
				Role: clips.Commercial, DurationMs: 30000},
			{Hash: "h-sidecar", Name: "zx-qt", NameSource: clips.NameFromSidecar,
				Role: clips.Commercial, DurationMs: 30000},
		},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, Pods: fp})
	seedGridChannel(t, harness.Store, "ch1", 1)

	resp := do(t, harness.Server, http.MethodGet, "/v1/guide", memberToken, "")
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/guide as a member → %d, want 200", resp.StatusCode)
	}
	if strings.Contains(string(raw), "Widgetmax") {
		t.Errorf("the guide sent a member a filename-sourced name:\n%s", raw)
	}
	var body guideBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	entries := body.Channels[0].Airings[0].Pod.Entries
	if entries[0].Name != "" || entries[1].Name != "Zap Cola" || entries[2].Name != "zx-qt" {
		t.Errorf("names = %q, %q, %q; want the filename withheld and both titles kept",
			entries[0].Name, entries[1].Name, entries[2].Name)
	}
}

// The Guide hover card is the public inspection surface for BOTH schedule shapes. A programme
// gets its episode still/movie backdrop; a filler block gets artwork from the actual pod it carries,
// preferring the clip's animated hover image over its still. The Watch timeline already resolved
// programme artwork, but /v1/guide used the shared DTO without populating either shape.
func TestGuide_HoverCardsCarryProgrammeAndFillerArtwork(t *testing.T) {
	now := time.Now()
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {
			{
				Kind: schedule.SlotProgram, Key: "movie:tmdb:90000089", Title: "Bellwether Junction",
				Start: now, Stop: now.Add(2 * time.Hour),
			},
			{
				Kind: schedule.SlotFiller, Start: now.Add(2 * time.Hour),
				Stop: now.Add(2*time.Hour + 2*time.Minute),
			},
		},
	}}
	fp := &fakePods{pod: pod.Pod{
		MatchLevel: pod.MatchExact,
		TotalMs:    30_000,
		Entries: []pod.Entry{{
			Hash: "clip-1", Path: "clip-1.mp4", Name: "Period commercial",
			Role: clips.Commercial, DurationMs: 30_000,
		}},
	}}
	img := newFakeImageService()
	img.records["program-art"] = images.Image{
		Hash: "program-art", Role: images.RoleBackdrop, Width: 320, Height: 180,
		Visibility: images.VisibilityMember,
	}
	img.records["filler-still"] = images.Image{
		Hash: "filler-still", Role: images.RoleThumb, Width: 320, Height: 240,
		Visibility: images.VisibilityMember,
	}
	img.records["filler-hover"] = images.Image{
		Hash: "filler-hover", Role: images.RoleThumb, Width: 320, Height: 240, Animated: true,
		Visibility: images.VisibilityMember,
	}

	harness := newGuideHarness(t, guideHarnessConfig{
		Guide: g, Pods: fp, TimelineThumbs: fixedGuideThumbs{hash: "program-art"}, Images: img,
	})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)
	if err := st.UpsertClip(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: "clip-1", Path: "clip-1.mp4", Name: "Period commercial", Role: clips.Commercial,
		DurationMs: 30_000, ThumbImageHash: "filler-still", HoverImageHash: "filler-hover",
	}}); err != nil {
		t.Fatal(err)
	}

	airings := getGuide(t, srv, "?from="+ms(now.Add(-time.Minute).UnixMilli())+
		"&to="+ms(now.Add(3*time.Hour).UnixMilli())).Channels[0].Airings
	if len(airings) != 2 {
		t.Fatalf("got %d airings, want programme + filler", len(airings))
	}
	if got := airings[0].ThumbImage; got == nil || got.Hash != "program-art" {
		t.Errorf("programme hover image = %+v, want program-art", got)
	}
	if got := airings[1].ThumbImage; got == nil || got.Hash != "filler-hover" || !got.Animated {
		t.Errorf("filler hover image = %+v, want animated filler-hover (preferred over still)", got)
	}
}

// A programme carries its TITLE's clear logo and fanart from the Library (#2567): a film its own,
// an episode its show's, beside the block's own preview. A logo still being fetched, and a title
// the Library doesn't hold, send neither field.
func TestGuide_ProgrammesCarryTheirTitlesLogoAndBackdrop(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {
			{Kind: schedule.SlotProgram, Key: "movie:tmdb:90000091", Title: "Bellwether Junction",
				Start: now, Stop: now.Add(2 * time.Hour)},
			{Kind: schedule.SlotProgram, Key: "series:tvdb:90000092", Title: "The Lantern Fair",
				SeriesTitle: "Copperfield Lane", Season: 1, Episode: 2,
				Start: now.Add(2 * time.Hour), Stop: now.Add(150 * time.Minute)},
			{Kind: schedule.SlotProgram, Key: "movie:tmdb:90000093", Title: "Not In The Library",
				Start: now.Add(150 * time.Minute), Stop: now.Add(4 * time.Hour)},
		},
	}}
	img := newFakeImageService()
	for hash, role := range map[string]images.Role{
		"film-logo": images.RoleLogo, "film-fanart": images.RoleBackdrop, "show-fanart": images.RoleBackdrop,
	} {
		img.records[hash] = images.Image{Hash: hash, Role: role, Width: 800, Height: 310, Visibility: images.VisibilityMember}
	}
	// The show's logo is a TMDB image not fetched yet.
	img.records["show-logo"] = images.Image{Hash: "show-logo", Role: images.RoleLogo, Origin: images.OriginRemote,
		Visibility: images.VisibilityMember}

	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, Images: img})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)
	if err := st.SaveLibraryItems(ctx, []librarystore.LibraryItem{
		{ID: "film", Kind: "movie", Name: "Bellwether Junction", IDs: []librarystore.LibraryID{{Namespace: "tmdb", Value: "90000091"}}},
		{ID: "show", Kind: "series", Name: "Copperfield Lane", IDs: []librarystore.LibraryID{{Namespace: "tvdb", Value: "90000092"}}},
		{ID: "show-e2", Kind: "episode", Name: "Copperfield Lane E2", SeriesID: "show"},
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveLibraryFiles(ctx, []librarystore.LibraryFile{
		{Path: "/m/film.mkv", Root: "/m", Size: 1, ModifiedNs: 1, Kind: "movie", Header: librarystore.LibraryHeaderRead,
			SeenAt: now, ItemID: "film"},
		{Path: "/m/show/e2.mkv", Root: "/m", Size: 1, ModifiedNs: 1, Kind: "episode", Header: librarystore.LibraryHeaderRead,
			SeenAt: now, ItemID: "show-e2", SeriesID: "show"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []clipstore.ImageRef{
		{ImageHash: "film-logo", OwnerID: "film", Role: "logo"},
		{ImageHash: "film-fanart", OwnerID: "film", Role: "backdrop"},
		{ImageHash: "show-fanart", OwnerID: "show", Role: "backdrop"},
		{ImageHash: "show-logo", OwnerID: "show", Role: "logo"},
	} {
		ref.OwnerKind = librarystore.LibraryItemImageOwner
		if err := st.PutImage(ctx, clipstore.Image{Hash: ref.ImageHash, Role: ref.Role, Width: 1, Height: 1,
			Visibility: "member", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.PutImageRef(ctx, ref); err != nil {
			t.Fatal(err)
		}
	}

	airings := getGuide(t, srv, "?from="+ms(now.Add(-time.Minute).UnixMilli())+
		"&to="+ms(now.Add(4*time.Hour).UnixMilli())).Channels[0].Airings
	if len(airings) != 3 {
		t.Fatalf("got %d airings, want three programmes", len(airings))
	}
	if film := airings[0]; film.LogoImage == nil || film.LogoImage.Hash != "film-logo" ||
		film.BackdropImage == nil || film.BackdropImage.Hash != "film-fanart" {
		t.Errorf("film art = logo %+v, backdrop %+v; want its own logo and fanart", film.LogoImage, film.BackdropImage)
	}
	if episode := airings[1]; episode.LogoImage != nil || episode.BackdropImage == nil ||
		episode.BackdropImage.Hash != "show-fanart" {
		t.Errorf("episode art = logo %+v, backdrop %+v; want the show's fanart and no logo while it is fetched",
			episode.LogoImage, episode.BackdropImage)
	}
	if other := airings[2]; other.LogoImage != nil || other.BackdropImage != nil {
		t.Errorf("a title the Library doesn't hold = logo %+v, backdrop %+v; want neither", other.LogoImage, other.BackdropImage)
	}
}

// Programme artwork is interactive but it must not serialize first paint. A four-hour window can
// repeat the same movie or episode and can expose several distinct programmes in one channel; the
// Guide resolves the UNIQUE set as one bounded concurrent batch. This is deliberately a timing
// test as well as a call-shape test: eight 60ms calls in series reproduce the user-visible pause,
// while four unique calls in parallel leave ample margin beneath the threshold.
func TestGuide_BatchesProgrammeArtworkWithoutSerializingFirstPaint(t *testing.T) {
	const delay = 60 * time.Millisecond
	now := time.Now()
	blocks := make([]timeline.Broadcast, 0, 8)
	for i := range 8 {
		// Four identities, each repeated once. Dedupe is across airings, not merely adjacent blocks.
		identity := i % 4
		blocks = append(blocks, timeline.Broadcast{
			Kind: schedule.SlotProgram, Key: provision.Key("movie:tmdb:" + strconv.Itoa(90000100+identity)),
			Title: "Movie " + strconv.Itoa(identity), Start: now.Add(time.Duration(i) * time.Hour),
			Stop: now.Add(time.Duration(i+1) * time.Hour),
		})
	}
	thumbs := &slowGuideThumbs{delay: delay, calls: map[string]int{}}
	harness := newGuideHarness(t, guideHarnessConfig{
		Guide:          &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{"ch1": blocks}},
		TimelineThumbs: thumbs,
	})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	started := time.Now()
	airings := getGuide(t, srv, "?from="+ms(now.Add(-time.Minute).UnixMilli())+
		"&to="+ms(now.Add(9*time.Hour).UnixMilli())).Channels[0].Airings
	elapsed := time.Since(started)

	if len(airings) != len(blocks) {
		t.Fatalf("got %d airings, want %d", len(airings), len(blocks))
	}
	if len(thumbs.calls) != 4 {
		t.Errorf("resolved %d unique programme identities, want 4", len(thumbs.calls))
	}
	for id, calls := range thumbs.calls {
		if calls != 1 {
			t.Errorf("programme %s resolved %d times, want one deduplicated call", id, calls)
		}
	}
	if thumbs.maxActive < 2 {
		t.Errorf("maximum concurrent artwork resolutions = %d, want at least 2", thumbs.maxActive)
	}
	if elapsed >= 4*delay {
		t.Errorf("Guide took %v for four unique %v artwork calls; they were serialized", elapsed, delay)
	}
}

// V44: the richer clip metadata (brand, audience, category, visibleText) rides the hover card
// alongside era/quality, so the break can explain what it is FOR ("Brightfield's · cereal · kids"),
// not just when it is from. These are display-only passengers carried straight from the catalog
// row — the mapper must not drop them, or the whole V44 surfacing is invisible to the guide.
func TestGuide_FillerPodCarriesRicherClipMetadata(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {gridBlock(schedule.SlotFiller, "Break", 0, 4)},
	}}
	fp := &fakePods{pod: pod.Pod{
		MatchLevel: pod.MatchExact,
		TotalMs:    30000,
		Entries: []pod.Entry{{
			Name: "Crunchlings", Role: clips.Commercial, DurationMs: 30000,
			Era: 1994, Quality: "480p",
			// Grounded at the source (§8): each of these persisted on the clip only because a
			// text/visual signal literally contained it. Here the mapper merely carries them.
			Brand: "Brightfield's", Audience: clips.Kids, Category: "cereal",
			VisibleText: "BRIGHTFIELD'S CRUNCHLINGS",
		}},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, Pods: fp})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	airings := getGuide(t, srv, "").Channels[0].Airings
	if len(airings) != 1 || airings[0].Pod == nil || len(airings[0].Pod.Entries) != 1 {
		t.Fatalf("filler block has no pod entry: %+v", airings)
	}
	e := airings[0].Pod.Entries[0]
	// Each field must survive the Clip → pod.Entry → PodEntryDTO trip. Sabotage check: drop any
	// one of these in podToPoolDTO and exactly its assertion goes red.
	if e.Brand != "Brightfield's" {
		t.Errorf("brand = %q, want it carried to the hover card", e.Brand)
	}
	if e.Audience != "kids" {
		t.Errorf("audience = %q, want it carried through as the Audience string", e.Audience)
	}
	if e.Category != "cereal" {
		t.Errorf("category = %q, want it carried to the hover card", e.Category)
	}
	if e.VisibleText != "BRIGHTFIELD'S CRUNCHLINGS" {
		t.Errorf("visibleText = %q, want the on-screen text that grounds the brand (auditable, §8)",
			e.VisibleText)
	}
}

// V44 omitempty: an untagged/ungrounded clip carries NONE of the richer fields, and the wire
// must OMIT them rather than ship empty strings. "" is the honest common case (§8 — no brand is
// not a failure), and a present-but-empty `brand` would read as "we looked and found none" when
// we simply never grounded one. Proven at the JSON level, since that is where omitempty acts.
func TestGuide_UntaggedClipOmitsRicherMetadata(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {gridBlock(schedule.SlotFiller, "Break", 0, 4)},
	}}
	fp := &fakePods{pod: pod.Pod{
		Entries: []pod.Entry{{Name: "Mystery spot", Role: clips.Commercial, DurationMs: 30000}},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, Pods: fp})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	// Read the RAW JSON, not the decoded struct: omitempty is a wire fact, and decoding into a
	// struct with the fields present would hide a missing key behind its zero value.
	resp := do(t, srv, http.MethodGet, "/v1/guide", adminToken, "")
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"brand"`, `"audience"`, `"category"`, `"visibleText"`} {
		if bytes.Contains(raw, []byte(key)) {
			t.Errorf("untagged clip shipped %s — an empty value reads as 'we found none' rather "+
				"than 'never grounded' (§8)", key)
		}
	}
}

// GAP 5, the part that makes it per-AIRING: each break is resolved at its OWN start, so
// consecutive breaks can differ. Asking once per channel would show one representative pod
// and quietly misdescribe every other break.
func TestGuide_ResolvesEachBreakAtItsOwnStart(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {
			gridBlock(schedule.SlotFiller, "Break", 0, 4),
			gridBlock(schedule.SlotFiller, "Break", 30*time.Minute, 4),
		},
	}}
	fp := &fakePods{pod: pod.Pod{
		Entries: []pod.Entry{{Name: "Ad", Role: clips.Commercial, DurationMs: 30000}},
	}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, Pods: fp})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)
	_ = getGuide(t, srv, "")

	if len(fp.atAsked) != 2 {
		t.Fatalf("asked for %d pods, want one per break", len(fp.atAsked))
	}
	if fp.atAsked[0].Start.Equal(fp.atAsked[1].Start) {
		t.Error("both breaks were resolved at the same instant — every break would show the " +
			"same clips regardless of when it airs")
	}
	// Each card is assembled to its own slot, as airtime assembles it: a card built to the
	// configured break length would list an ad that the slot cuts off.
	for i, slot := range fp.atAsked {
		if slot.Length != 4*time.Minute {
			t.Errorf("break %d resolved for a %v slot, want the block's own 4m", i, slot.Length)
		}
	}
	// #1420: resolved per break, but in ONE batch. Each per-break call re-read the channel, the
	// whole catalog and the play history.
	if fp.gridBatches != 1 || fp.batches != 0 {
		t.Errorf("pod batches = %d grid, %d per channel; want one for the grid", fp.gridBatches, fp.batches)
	}
}

// #2147: every row's breaks resolve in ONE batch for the whole grid, and each row still gets the
// pods of its own breaks. A batch per row would read the whole catalog and the play history once
// per channel, and the Guide's timelines phase would wait on those reads.
func TestGuide_ResolvesEveryRowsBreaksInOneBatch(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {
			gridBlock(schedule.SlotFiller, "Break", 0, 4),
			gridBlock(schedule.SlotProgram, "Midnight at the Mapleton", 4*time.Minute, 26),
			gridBlock(schedule.SlotFiller, "Break", 30*time.Minute, 2),
		},
		"ch2": {gridBlock(schedule.SlotFiller, "Break", 10*time.Minute, 3)},
		"ch3": {gridBlock(schedule.SlotProgram, "Quiet Engines", 0, 90)},
	}}
	fp := &fakePods{pod: pod.Pod{Entries: []pod.Entry{{Name: "Ad", Role: clips.Commercial, DurationMs: 30000}}}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, Pods: fp})
	for i, id := range []string{"ch1", "ch2", "ch3"} {
		seedGridChannel(t, harness.Store, id, i+1)
	}
	body := getGuide(t, harness.Server, "")

	if fp.gridBatches != 1 || fp.batches != 0 {
		t.Fatalf("pod batches = %d grid, %d per channel; want one for the grid", fp.gridBatches, fp.batches)
	}
	if want := []string{"ch1", "ch2"}; !slices.Equal(fp.asked, want) {
		t.Errorf("batch asked for channels %v, want %v: only rows with breaks", fp.asked, want)
	}
	lengths := make([]time.Duration, len(fp.atAsked))
	for i, slot := range fp.atAsked {
		lengths[i] = slot.Length
	}
	if want := []time.Duration{4 * time.Minute, 2 * time.Minute, 3 * time.Minute}; !slices.Equal(lengths, want) {
		t.Errorf("batch break lengths = %v, want %v", lengths, want)
	}
	for _, row := range body.Channels {
		for _, a := range row.Airings {
			if (a.Kind == "filler") != (a.Pod != nil) {
				t.Errorf("%s %s block at %d: pod present = %v", row.ChannelID, a.Kind, a.StartMs, a.Pod != nil)
			}
		}
	}
}

// A non-filler block has no pod: a programme is not a break, and an empty pod object would
// make the client guard a case that cannot happen.
func TestGuide_ProgrammesCarryNoPod(t *testing.T) {
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{
		"ch1": {gridBlock(schedule.SlotProgram, "Midnight at the Mapleton", 0, 60)},
	}}
	fp := &fakePods{pod: pod.Pod{Entries: []pod.Entry{{Name: "Ad", DurationMs: 30000}}}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, Pods: fp})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	if brk := getGuide(t, srv, "").Channels[0].Airings[0].Pod; brk != nil {
		t.Errorf("a programme carried a pod: %+v", brk)
	}
}

// GAP 6: runtime and provenance ride on the block. Provenance is what turns a pending slot
// from a mystery into "requested · 41h left".
func TestGuide_CarriesRuntimeAndProvenance(t *testing.T) {
	b := gridBlock(schedule.SlotProgram, "Midnight at the Mapleton", 0, 60)
	b.RuntimeMs = 170 * 60 * 1000
	b.Provenance = "in library"
	g := &fakeXMLTVGuide{withPending: map[string][]timeline.Broadcast{"ch1": {b}}}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	a := getGuide(t, srv, "").Channels[0].Airings[0]
	if a.RuntimeMs == 0 {
		t.Error("no runtime — a 22m episode in a 30m slot would be indistinguishable from a full one")
	}
	if a.Provenance == "" {
		t.Error("no provenance — a pending slot stays a mystery without it")
	}
}

// GAP 7: the guide states which timezone its times should be RENDERED in. The times stay
// absolute epoch ms — a timezone is a formatting choice, not a reinterpretation.
func TestGuide_ReportsTheConfiguredTimezone(t *testing.T) {
	g := &fakeXMLTVGuide{}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, Timezone: "America/New_York"})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	if tz := getGuide(t, srv, "").Timezone; tz != "America/New_York" {
		t.Errorf("timezone = %q, want the configured value", tz)
	}
}

// GAP 8: retention bounds how far back the grid may scroll. The past is recomputed from the
// CURRENT lineup, so an unbounded lookback would render fiction as history.
func TestGuide_ClampsToTheConfiguredRetention(t *testing.T) {
	g := &fakeXMLTVGuide{}
	harness := newGuideHarness(t, guideHarnessConfig{Guide: g, RetentionHours: 2})
	srv, st := harness.Server, harness.Store
	seedGridChannel(t, st, "ch1", 1)

	now := time.Now()
	// Ask for a week back; retention says two hours.
	body := getGuide(t, srv, "?from="+ms(now.Add(-7*24*time.Hour).UnixMilli())+
		"&to="+ms(now.UnixMilli()))

	back := now.Sub(time.UnixMilli(body.FromMs))
	if back > 3*time.Hour {
		t.Errorf("served %v of history against a 2h retention — the grid would show a "+
			"schedule that never aired", back)
	}
}
