// Package tunarrtest holds the shared Tunarr test double and HTTP fixture server
// (AGENTS.md testing rules: unit tests never touch the network; extend this
// package rather than inventing a private mock). It lives alongside the real
// internal/playout/tunarr adapter so the double and the production client can't drift
// independently.
package tunarrtest

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/playout/tunarr"
)

// Tunarr is the shared Programmer test double (AGENTS.md: one mock per service,
// never private). It is an in-memory Tunarr that faithfully models the two
// contract facts the reconcile engine depends on: the server assigns channel ids
// (Phase-0 finding 1), and lineup pushes replace programming. It records call
// counts so tests can assert idempotency (a second reconcile makes no new pushes)
// and minimal-diff.
type Tunarr struct {
	mu       sync.Mutex
	seq      int                    // server id counter (assigns ids)
	channels map[string]*tunarrChan // by server-assigned id
	// Call counters for assertions.
	Creates      int
	Updates      int
	Pushes       int // SetLineup calls that actually happened
	Deletes      int
	FillerWrites int // EnsureFillerList calls that changed the attached list
	// Local filler-source observations let adapter tests prove optional Tunarr annotation
	// stays dormant while unconfigured and hot-enables without a network service.
	FillerSourceEnsures int
	FillerClipReads     int
	LocalFillerClips    []tunarr.LocalClip
	// Injectable failures (nil = success).
	SetLineupErr error
	GetLineupErr error
	// FillerListsErr fails FillerListPrograms.
	FillerListsErr error
	// SetLineupErrByChannel targets one server-assigned channel id while allowing a
	// fleet operation to continue exercising the remaining Programmer calls.
	SetLineupErrByChannel map[string]error
	// Optional synchronization hooks for deterministic concurrency tests. They run
	// BEFORE the fake takes its mutex, so a hook may block while the test commits a
	// competing store write without deadlocking Tunarr introspection. Production
	// interfaces do not expose these; they are observation points on the one shared
	// Programmer adapter rather than private per-package doubles.
	BeforeEnsureChannel func(tunarr.ChannelSpec)
	BeforeSetLineup     func(tunarrID string, slots []schedule.Slot)
	BeforeDeleteChannel func(tunarrID string)
	// NowMs is the fake's clock for stamping a new channel's loop anchor (epoch ms). 0 ⇒ a
	// fixed non-zero default so a create always has a plausible, non-1970 anchor a test can
	// assert against; a test can set it to script the "preserve on update" check.
	NowMs int64
	// fillerLists records the program ids last attached per channel, so the double
	// models EnsureFillerList's internal idempotency (a second identical call is a
	// no-op → FillerWrites unchanged), mirroring the real adapter (§10).
	fillerLists map[string][]string
	// localFillerSource records whether EnsureLocalFillerSource has already created the
	// shared source, preserving the real adapter's idempotent result shape.
	localFillerSource bool
	// Media-source state for tunarr-connect (§6): the Emby source Loomarr wires so
	// Tunarr can index the library. sourceID is empty until EnsureEmbySource.
	sourceID           string
	msLibs             []*msLibrary
	MediaSourceToken   string // captures the access token used (assert: the admin key, no user login)
	MediaSourceEnsures int    // EnsureEmbySource calls, including failed ones
	EnsureSourceErr    error  // when set, EnsureEmbySource fails with it (Tunarr unreachable)
	Scans              int    // library scans triggered
}

// msLibrary models one of Tunarr's enumerated media-server libraries (movies/shows/…).
type msLibrary struct {
	mediaType string
	enabled   bool
}

type tunarrChan struct {
	spec      tunarr.ChannelSpec
	lineup    []schedule.Slot
	set       bool  // whether programming has been set (else GetLineup mimics 400→empty)
	startTime int64 // the loop anchor (epoch ms), stamped on create, preserved on update
}

// NewTunarr builds an empty in-memory Tunarr.
func NewTunarr() *Tunarr {
	return &Tunarr{channels: map[string]*tunarrChan{}, fillerLists: map[string][]string{}}
}

// defaultNowMs is a fixed, plausible epoch-ms anchor (2023-11-14T22:13:20Z) used when a
// test doesn't set NowMs — chosen far from 0/1970 so a "start time isn't epoch 0" assertion
// is meaningful.
const defaultNowMs int64 = 1_700_000_000_000

func (m *Tunarr) nowMs() int64 {
	if m.NowMs != 0 {
		return m.NowMs
	}
	return defaultNowMs
}

// EnsureLocalFillerSource models the idempotent local-source registration used by filler
// annotation. It is part of the shared Tunarr service double so unit tests never need a
// private HTTP server for this programmer slice.
func (m *Tunarr) EnsureLocalFillerSource(
	_ context.Context, _ string,
) (tunarr.EnsureLocalSourceResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.FillerSourceEnsures++
	added := !m.localFillerSource
	m.localFillerSource = true
	return tunarr.EnsureLocalSourceResult{
		SourceID: "local-source", LibraryIDs: []string{"local-library"},
		SourceAdded: added, Scanned: true,
	}, nil
}

// ListLocalFillerClipsAll returns the configured in-memory local clips and records the read.
func (m *Tunarr) ListLocalFillerClipsAll(context.Context) ([]tunarr.LocalClip, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.FillerClipReads++
	return append([]tunarr.LocalClip(nil), m.LocalFillerClips...), nil
}

func (m *Tunarr) EnsureChannel(_ context.Context, spec tunarr.ChannelSpec) (string, error) {
	if m.BeforeEnsureChannel != nil {
		m.BeforeEnsureChannel(spec)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if spec.TunarrID == "" {
		// ⚠ **A DUPLICATE NUMBER IS REFUSED, because the real Tunarr refuses it** (§9 V54). A fake
		// that accepts any number on create lets every test pass while production fails:
		// Tunarr answers `POST /api/channels` with `500` and an EMPTY BODY when the number is
		// taken, which stranded a channel permanently. A double that cannot say no cannot catch
		// the bug — the same lesson as the context-ignoring doubles in filler and the scheduler.
		for _, existing := range m.channels {
			if existing.spec.Number == spec.Number {
				return "", fmt.Errorf("create channel %d: status 500: {}", spec.Number)
			}
		}
		// Create: assign a fresh server id, IGNORING any client-supplied id
		// (Phase-0 finding 1). Stamp the loop anchor NOW (mirrors the real adapter's
		// StartTime = now().UnixMilli()), so a later update can be checked for preserving it.
		m.seq++
		id := fmt.Sprintf("srv-%d", m.seq)
		spec.TunarrID = id
		m.channels[id] = &tunarrChan{spec: spec, startTime: m.nowMs()}
		m.Creates++
		return id, nil
	}
	// Update: overwrite the stored spec (create it if the test pre-set an id). Preserve the
	// existing loop anchor — the whole point of the §9 start-time fix.
	ch, ok := m.channels[spec.TunarrID]
	if !ok {
		ch = &tunarrChan{startTime: m.nowMs()}
		m.channels[spec.TunarrID] = ch
	}
	ch.spec = spec
	m.Updates++
	return spec.TunarrID, nil
}

// ListChannels reports every channel this Tunarr holds — including ones Loomarr didn't create, so
// a test can seed a foreign occupant on a number and prove Loomarr moves around it (§9 V54).
func (m *Tunarr) ListChannels(_ context.Context) ([]tunarr.ActualChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]tunarr.ActualChannel, 0, len(m.channels))
	for id, ch := range m.channels {
		out = append(out, tunarr.ActualChannel{
			TunarrID: id, Number: ch.spec.Number, Name: ch.spec.Name,
			Group: ch.spec.Group, Logo: ch.spec.Logo, StartTime: ch.startTime,
		})
	}
	// Sorted so a test's assertions don't depend on Go's map iteration order.
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

// SeedForeignChannel plants a channel Loomarr did NOT create, on a given number — the state a
// reset database or an earlier install leaves behind, and the one that made a create fail forever.
func (m *Tunarr) SeedForeignChannel(number int, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	id := fmt.Sprintf("foreign-%d", m.seq)
	m.channels[id] = &tunarrChan{
		spec:      tunarr.ChannelSpec{TunarrID: id, Number: number, Name: name},
		startTime: m.nowMs(),
	}
}

func (m *Tunarr) GetChannel(_ context.Context, tunarrID string) (tunarr.ActualChannel, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch, ok := m.channels[tunarrID]
	if !ok {
		return tunarr.ActualChannel{}, false, nil
	}
	pc := 0
	for _, s := range ch.lineup {
		if s.Kind == schedule.SlotProgram {
			pc++
		}
	}
	return tunarr.ActualChannel{
		TunarrID:     tunarrID,
		Number:       ch.spec.Number,
		Name:         ch.spec.Name,
		Group:        ch.spec.Group,
		Logo:         ch.spec.Logo,
		ProgramCount: pc,
		StartTime:    ch.startTime,
	}, true, nil
}

func (m *Tunarr) SetLineup(_ context.Context, tunarrID string, slots []schedule.Slot) error {
	if m.BeforeSetLineup != nil {
		m.BeforeSetLineup(tunarrID, slots)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.SetLineupErr != nil {
		return m.SetLineupErr
	}
	if err := m.SetLineupErrByChannel[tunarrID]; err != nil {
		return err
	}
	ch, ok := m.channels[tunarrID]
	if !ok {
		return fmt.Errorf("testkit tunarr: set lineup on unknown channel %s", tunarrID)
	}
	// Store the pushed shape as Tunarr would read it back (content items keep
	// their library id; everything else becomes flex) so GetLineup round-trips
	// what a real Tunarr returns — this is what makes the idempotency diff honest.
	rt := make([]schedule.Slot, len(slots))
	for i, s := range slots {
		rt[i] = readback(s)
	}
	ch.lineup = rt
	ch.set = true
	m.Pushes++
	return nil
}

func (m *Tunarr) GetLineup(_ context.Context, tunarrID string) ([]schedule.Slot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.GetLineupErr != nil {
		return nil, m.GetLineupErr
	}
	ch, ok := m.channels[tunarrID]
	if !ok || !ch.set {
		return []schedule.Slot{}, nil // mimics Tunarr's 400-on-unprogrammed → empty
	}
	out := make([]schedule.Slot, len(ch.lineup))
	copy(out, ch.lineup)
	return out, nil
}

func (m *Tunarr) DeleteChannel(_ context.Context, tunarrID string) error {
	if m.BeforeDeleteChannel != nil {
		m.BeforeDeleteChannel(tunarrID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.channels, tunarrID)
	m.Deletes++
	return nil
}

// EnsureFillerList models the real adapter's build+attach with internal
// idempotency (§10): it records the attached program-id set per channel and only
// counts a FillerWrite when that set CHANGES — matching the real adapter, which
// compares the desired set against the list's ACTUAL contents (not just count), so
// a re-tagged equal-sized pool still triggers a write. A "second reconcile makes no
// writes" assertion (§9) holds for an unchanged pool. An empty pool detaches.
func (m *Tunarr) EnsureFillerList(_ context.Context, tunarrID string, programIDs []string, _ tunarr.FillerListPolicy) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := append([]string(nil), programIDs...)
	if sameIDs(m.fillerLists[tunarrID], ids) {
		return nil // unchanged → no write (idempotent)
	}
	if len(ids) == 0 {
		delete(m.fillerLists, tunarrID)
	} else {
		m.fillerLists[tunarrID] = ids
	}
	m.FillerWrites++
	return nil
}

// FillerListFor returns the program ids currently attached to a channel (test
// introspection).
func (m *Tunarr) FillerListFor(tunarrID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.fillerLists[tunarrID]))
	copy(out, m.fillerLists[tunarrID])
	return out
}

// FillerListPrograms models the real adapter's read of these channels' lists, together.
func (m *Tunarr) FillerListPrograms(_ context.Context, tunarrIDs []string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.FillerListsErr != nil {
		return nil, m.FillerListsErr
	}
	var out []string
	for _, id := range tunarrIDs {
		out = append(out, m.fillerLists[id]...)
	}
	return out, nil
}

func sameIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// readback mirrors what the real client's GetLineup returns for a pushed slot. Only a
// program is content, and it keeps its media-server id: the real client posts Tunarr's
// program uuid and translates it back on read (lineup.go GetLineup). Everything else
// — including filler, which post-§10-redesign lives in a Tunarr filler-list, never
// inline — is flex (loses id/key), at the length it was pushed with (Tunarr's floor
// applied). Deliberately lossy: it forces the reconcile diff to compare on the
// *pushable* shape, not the domain slot, so idempotency holds against a real Tunarr too.
func readback(s schedule.Slot) schedule.Slot {
	if s.Kind == schedule.SlotProgram {
		return schedule.Slot{Kind: schedule.SlotProgram, LibraryItemID: s.LibraryItemID, DurationMs: s.DurationMs}
	}
	return schedule.Slot{Kind: schedule.SlotFlex, DurationMs: tunarr.PushedFlexMs(s.DurationMs)}
}

// Guide satisfies the Adapter's guide-read surface with an empty schedule. Nothing in the
// current test suites exercises it through the double: production guide reads always build
// their own concrete client (buildoperations.go's buildGuide), never ov.Programmer. It exists
// only so the shared double can be typed tunarr.Adapter for Overrides.Programmer.
func (m *Tunarr) Guide(context.Context, time.Time, time.Time) (map[string][]tunarr.GuideEntry, error) {
	return map[string][]tunarr.GuideEntry{}, nil
}

// LiveTVURLs satisfies the Adapter's Live TV URL surface with the zero value. Like Guide, it is
// unreached by current tests: the Live TV URL wiring always reads the concrete, non-overridden
// adapter built alongside this double (see app.liveTVURLsFor), never ov.Programmer.
func (m *Tunarr) LiveTVURLs() tunarr.LiveTVURLs {
	return tunarr.LiveTVURLs{}
}

var _ tunarr.Adapter = (*Tunarr)(nil)
