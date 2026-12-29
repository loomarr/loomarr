// Package channels is the channel reconcile engine (design §9/§18): the conductor
// that turns a channelstore.Channel's approved lineup + live availability into durable
// desired state for whichever playout backend owns it. Tunarr-backed channels then
// project that state through Programmer with a minimal desired-vs-actual diff;
// internal-playout channels stop at the durable local result. The periodic sweep
// (Runner) re-derives every channel from the store so availability events are a
// latency optimization, never load-bearing (§9) — the sweep is what makes backfill
// crash-safe and multi-replica correct.
package channels

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/platform/store/channeldatastore"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/proposalstore"
	"github.com/loomarr/loomarr/internal/playout/tunarr"
)

// GuidePoker nudges the media server after a channel-affecting reconcile so
// changes appear promptly (§9). Two operations (they are NOT interchangeable —
// see §9): PokeGuideRefresh updates EPG for KNOWN channels (an existing channel's
// lineup changed); RescanTuner re-reads the M3U channel LIST to discover a
// newly-created or removed channel. Best-effort: a failure degrades freshness,
// never the reconcile. Nil disables poking (e.g. Live TV not wired yet).
type GuidePoker interface {
	PokeGuideRefresh(ctx context.Context) error
	RescanTuner(ctx context.Context) error
}

// EngineStore is the durable state the reconcile engine consumes. Keeping this
// interface with the consumer makes new persistence dependencies an explicit
// channels-package decision instead of inheriting the aggregate store surface.
type EngineStore interface {
	ListChannels(ctx context.Context) ([]channelstore.Channel, error)
	GetChannel(ctx context.Context, id string) (channelstore.Channel, error)
	AttachTunarrChannel(ctx context.Context, id, expectedTunarrID, newTunarrID string, expectedNumber, newNumber int) (int64, error)
	DeleteChannel(ctx context.Context, id string, expectedRevision int64) error
	GetJob(ctx context.Context, id string) (proposalstore.Job, error)
	SaveChannel(ctx context.Context, ch channelstore.Channel) (channelstore.Channel, error)
	GetTitle(ctx context.Context, key provision.Key) (provision.Record, error)
	LastAiredByChannel(ctx context.Context, channelID string, before time.Time) (map[string]time.Time, error)
	RecordScheduledAirings(ctx context.Context, channelID string, airings []channeldatastore.ScheduledAiring, recordedAt time.Time) error
	LastScheduledByChannel(ctx context.Context, channelID string, before time.Time) (map[string]time.Time, error)
}

// PodFiller answers the backend-specific views of a channel's matched filler
// pool (§10). Implemented by the filler package; nil = flex-only (no pods).
// Internal playout needs the playable duration because it resolves local clip paths per gap.
// Tunarr projection additionally needs BuildFillerList's program uuids to attach a
// remote filler-list. Both are seed-deterministic (§10/§19).
type PodFiller interface {
	// BuildFillerList returns the Tunarr program uuids of the matched clip pool for a
	// channel, given a deterministic seed and the channel's per-channel filler
	// Selection (§10 — era/audience/category/roles + pinned/excluded). ok=false → no
	// pool (empty catalog / only the fallback card): the engine skips the attach and
	// the channel's flex falls back to the bumper card (never dead air).
	BuildFillerList(ctx context.Context, channelID string, seed int64, sel pod.Selection) (programIDs []string, ok bool)
	// TunarrFillerIDs is BuildFillerList's answer without its §17 pod metric: the forecast asks
	// it on every guide poll, and only the reconcile that attaches a list counts as assembling one.
	TunarrFillerIDs(ctx context.Context, channelID string, seed int64, sel pod.Selection) []string
	// PlayableDurationMs reports how much real media the deterministic pod contains: an
	// internal channel's answer to "should breaks be interleaved at all?". It asks no Tunarr
	// uuid, because internal playout airs local files. It excludes the generated fallback
	// card, which has no bytes to air.
	PlayableDurationMs(ctx context.Context, channelID string, seed int64, sel pod.Selection) int64
}

// Engine reconciles every channel's local desired state and, only when that channel's
// effective backend is Tunarr, projects it through Programmer. One per process; the
// per-channel mutex map serializes reconciles of the *same* channel (§18) while
// allowing different channels to reconcile concurrently.
type Engine struct {
	store EngineStore
	prog  tunarr.Programmer
	avail Availability
	guide GuidePoker
	pods  PodFiller // §10 pod assembly; nil = flex-only (Phase-10 default)
	// ratings heals an approved lineup entry that reached the scheduler UNRATED
	// (an acquisition that hadn't landed at proposal time — §389). Optional: nil ⇒ no heal (the entry stays unrated and a
	// fail-closed audience gate drops it). Bounded to unrated entries, so a
	// normally-stamped channel never calls it.
	ratings RatingResolver
	// franchises heals a movie entry's TMDB collection id (§5 franchise ordering) so a
	// franchise's films stay together, in release order. Optional (nil ⇒ no grouping).
	franchises FranchiseResolver
	// boxSets stamps a title's household collection membership (§2.2) so scope.collections
	// enforces with no library I/O. Optional (nil ⇒ membership never resolves and the filter
	// admits everything, rather than emptying a lineup).
	boxSets BoxSetResolver
	// networks stamps a series' broadcast networks, which a channel's network is derived from
	// (#4432). Optional (nil ⇒ no network is known, and the channel airs no network's own pieces).
	networks NetworkResolver
	// notify publishes a UI-facing `channel` SSE frame after a reconcile changes a
	// channel, so the Channels/detail pages update live without a manual refresh
	// (§9 self-maintaining; the "no rebuild button" model). Optional: nil ⇒ no emit
	// (unit tests, no-events path). A local interface so this package needn't import
	// internal/platform/events — same accept-interfaces style as GuidePoker/RatingResolver.
	notify ChannelNotifier
	// playout holds internal playout's collaborators. Internal playout is built from this
	// engine, so they exist only after New returns: BindPlayout stores them once, and an
	// atomic pointer makes that store safe against a reconcile already running. nil until bound.
	playout atomic.Pointer[PlayoutHooks]
	// acts records operator-facing facts that must outlive a log line (§9 V54) — currently the
	// automatic renumber when Tunarr already occupies a channel's number. Optional/nil-safe.
	acts    ActivityRecorder
	metrics MetricsObserver
	quality SchedulingQuality
	log     *slog.Logger

	policy            schedule.PendingPolicy
	reconcileTTLFor   func() time.Duration                              // live minimum delay before the next sweep eligibility
	breaksPerHourFor  func() int                                        // live §10 commercial-break default
	breakDurationFor  func() time.Duration                              // live §10 commercial-break length default
	defaultWindowFor  func() time.Duration                              // live §6.5 rolling-window default
	calendarFor       func() schedule.Calendar                          // window grid's wall clock (#1675) and holidays (#2030)
	playoutBackendFor func(context.Context) (string, error)             // durable §9.1 transition target
	naturalBreaks     func(context.Context) schedule.NaturalBreakSource // §10 mid-roll candidates; nil = none
	premeasure        func(context.Context, []string)                   // #1518 measure-ahead; nil = none
	now               func() time.Time

	mu    sync.Mutex
	locks map[string]*sync.Mutex // per-channel-id mutex (§18)
}

// MetricsObserver receives bounded reconcile facts without Channel identity.
type MetricsObserver interface {
	ChannelReconciled(duration time.Duration, success bool)
	ChannelSlotSubstitutions(count int)
}

// SchedulingQuality receives only the Proposal Job identity and bounded attempt
// facts. Implementations own opaque keys, privacy, and best-effort persistence.
type SchedulingQuality interface {
	ProposalSchedulingFailed(context.Context, string, time.Time, time.Duration)
	ProposalScheduled(context.Context, string, time.Time, time.Duration)
}

// Config parameterizes the engine (from §15).
type Config struct {
	// Policy is the pending-slot policy (§9); default pod-fill if empty.
	Policy schedule.PendingPolicy
	// ReconcileTTL is how far ahead each reconcile schedules the channel's next
	// sweep (CHANNEL_RECONCILE_EVERY-aligned). The Runner ticks at that cadence;
	// this is the per-row lease horizon so ClaimDueChannels re-offers the channel.
	ReconcileTTL time.Duration
	// ResolveReconcileTTL reads a live settings value when provided. Tests and callers with
	// immutable configuration can leave it nil and use ReconcileTTL.
	ResolveReconcileTTL func() time.Duration
	// BreaksPerHour is the commercial-break density (§10, FILLER_BREAKS_PER_HOUR)
	// applied to every channel at reconcile time. 0 = no breaks.
	BreaksPerHour        int
	ResolveBreaksPerHour func() int
	BreakDuration        time.Duration
	ResolveBreakDuration func() time.Duration
	// DefaultWindow is the global rolling-window horizon (§6.5, sched.window_hours,
	// default 24h) — how far ahead each channel materializes before it rolls forward.
	// A per-channel/-rule Window overrides it; 0 = schedule the whole run.
	DefaultWindow        time.Duration
	ResolveDefaultWindow func() time.Duration
	// ResolveCalendar is the household's calendar: the wall clock the rolling-window grid is laid
	// on (guide.timezone, else the container's zone), so a daily window turns at local midnight
	// (#1675), and the holidays its country keeps (filler.home_country, #2030). Nil = the zero
	// Calendar: UTC, the US, the shipped definitions.
	ResolveCalendar func() schedule.Calendar
	// ResolvePlayoutBackendContext reads the durable transition checkpoint once per reconcile
	// attempt so Postgres replicas observe Prepared. Nil fails closed through the empty backend.
	ResolvePlayoutBackendContext func(context.Context) (string, error)
	// NaturalBreaks returns the measured scene-fade source mid-roll placement reads (§10), bound
	// to one reconcile or preview pass. Nil = no mid-roll anywhere (between-programme breaks only).
	NaturalBreaks func(context.Context) schedule.NaturalBreakSource
	// Premeasure queues the library items an internal channel airs within PremeasureHorizon for
	// the one low-priority measure worker (#1518). It must not block. Nil = measure at first play.
	Premeasure func(ctx context.Context, libraryItemIDs []string)

	// Pods assembles ad pods for filler gaps (§10). Nil leaves filler slots as flex.
	Pods PodFiller
	// Ratings heals an approved entry that reached the scheduler unrated (§389). Nil: no heal.
	Ratings RatingResolver
	// Franchises heals a movie entry's franchise CollectionID (§5). Nil: no franchise grouping.
	Franchises FranchiseResolver
	// BoxSets stamps a title's household collection membership (§2.2). Nil: membership never
	// resolves, so scope.collections admits everything (boxSetOK's fail-open rule).
	BoxSets BoxSetResolver
	// Networks stamps a series' broadcast networks (#4432). Nil: the channel has no network, so it
	// airs no network's own pieces.
	Networks NetworkResolver
	// Notifier emits the `channel` SSE frame after a reconcile changes a channel (§9). Nil: no emit.
	Notifier ChannelNotifier
	// Activity is the durable operator feed (§9 V54). Nil: the log line is the only record.
	Activity ActivityRecorder
	// Metrics receives one application generation's bounded reconcile facts. Nil: none.
	Metrics MetricsObserver
	// Quality records the first-live Proposal scheduling journey. Nil: none.
	Quality SchedulingQuality
}

// New builds an Engine. guide may be nil (no guide poke). now defaults to
// time.Now.
func New(st EngineStore, prog tunarr.Programmer, avail Availability, guide GuidePoker, cfg Config, now func() time.Time, log *slog.Logger) *Engine {
	if cfg.Policy == "" {
		cfg.Policy = schedule.PodFill
	}
	if cfg.ReconcileTTL <= 0 {
		cfg.ReconcileTTL = 10 * time.Minute
	}
	if cfg.ResolveReconcileTTL == nil {
		cfg.ResolveReconcileTTL = func() time.Duration { return cfg.ReconcileTTL }
	}
	if cfg.ResolveBreaksPerHour == nil {
		cfg.ResolveBreaksPerHour = func() int { return cfg.BreaksPerHour }
	}
	if cfg.ResolveBreakDuration == nil {
		cfg.ResolveBreakDuration = func() time.Duration { return cfg.BreakDuration }
	}
	if cfg.ResolveDefaultWindow == nil {
		cfg.ResolveDefaultWindow = func() time.Duration { return cfg.DefaultWindow }
	}
	if cfg.ResolveCalendar == nil {
		cfg.ResolveCalendar = func() schedule.Calendar { return schedule.Calendar{} }
	}
	if cfg.ResolvePlayoutBackendContext == nil {
		cfg.ResolvePlayoutBackendContext = func(context.Context) (string, error) { return "", nil }
	}
	if now == nil {
		now = time.Now
	}
	return &Engine{
		store:             st,
		prog:              prog,
		avail:             avail,
		guide:             guide,
		log:               log,
		policy:            cfg.Policy,
		reconcileTTLFor:   cfg.ResolveReconcileTTL,
		breaksPerHourFor:  cfg.ResolveBreaksPerHour,
		breakDurationFor:  cfg.ResolveBreakDuration,
		defaultWindowFor:  cfg.ResolveDefaultWindow,
		calendarFor:       cfg.ResolveCalendar,
		playoutBackendFor: cfg.ResolvePlayoutBackendContext,
		naturalBreaks:     cfg.NaturalBreaks,
		premeasure:        cfg.Premeasure,
		pods:              cfg.Pods,
		ratings:           cfg.Ratings,
		franchises:        cfg.Franchises,
		boxSets:           cfg.BoxSets,
		networks:          cfg.Networks,
		notify:            cfg.Notifier,
		acts:              cfg.Activity,
		metrics:           cfg.Metrics,
		quality:           cfg.Quality,
		now:               now,
		locks:             map[string]*sync.Mutex{},
	}
}

// RatingResolver returns the content rating for an approved lineup entry, looked up
// by its Key against the library. ok=false when the title isn't present yet (so
// there's nothing to heal — it stays unrated until it lands). Implemented by a
// composition-root adapter over library.Client.LookupDetail.
type RatingResolver interface {
	Rating(ctx context.Context, key provision.Key) (rating string, ok bool, err error)
}

// FranchiseResolver returns the TMDB collection (franchise) id a MOVIE belongs to (§5
// franchise ordering), so the scheduler can keep a franchise's films together in release
// order. id 0 = standalone (no collection) — a legitimate resolved answer, distinct from
// "not yet resolved". ok=false ⇒ couldn't resolve (no TMDB / not a movie) — leave it to try
// next pass. Implemented by a composition-root adapter over the tmdb.Client.
type FranchiseResolver interface {
	Collection(ctx context.Context, key provision.Key) (collectionID int, ok bool, err error)
}

// BoxSetResolver returns the household collections (library_collections) a title belongs to,
// backing scope.collections (programming-design §2.2). Every reconcile asks it for every entry,
// so it must answer from memory. An empty slice with ok=true is a real answer, "belongs to no
// collection"; ok=false means it could not be resolved, and the entry keeps its last stamp.
//
// ⚠ Nothing to do with FranchiseResolver above, which resolves the TMDB franchise id.
// Same word, different namespaces (programming-design §2.2).
type BoxSetResolver interface {
	BoxSets(ctx context.Context, key provision.Key) (boxSetIDs []string, ok bool, err error)
}

// NetworkResolver returns a series' broadcast networks, the one it premiered on first. Every
// reconcile asks it for every series, so it must answer from memory. None means the Library names
// none, and the entry keeps its last stamp: a series' details can arrive after its files do.
type NetworkResolver interface {
	Networks(ctx context.Context, key provision.Key) ([]string, error)
}

// ChannelNotifier publishes a UI-facing "channel changed" signal (an SSE `channel`
// frame). A local interface so the channels package needn't import internal/platform/events;
// the composition root adapts the event bus. The status pair lets downstream product
// notifications distinguish a real transition from an ordinary reconciliation while
// UI subscribers still receive every committed change.
type ChannelNotifier interface {
	ChannelChanged(channelID, previousStatus, status string)
}

// ScheduleInvalidator retires an internal-playout session whose durable cycle
// changed. The next viewer request starts a session from the committed cycle.
type ScheduleInvalidator interface {
	StopChannel(channelID string)
}

// PlayoutHooks are internal playout's collaborators of the engine. Each is optional.
type PlayoutHooks struct {
	// Invalidator is internal playout's process-local session manager. It cuts over after a
	// newly committed Desired cycle differs from the one an active encoder may be using.
	// Postgres durable invalidations perform the same cutover on peer replicas.
	Invalidator ScheduleInvalidator
	// Upcoming stores each committed internal-playout channel's next two days (#4476).
	Upcoming UpcomingIndexer
}

// BindPlayout stores internal playout's collaborators. Internal playout is built from the
// engine, so the composition root binds them after New; the store is atomic, and a reconcile
// sees either no hooks or all of them.
func (e *Engine) BindPlayout(hooks PlayoutHooks) {
	e.playout.Store(&hooks)
}

// playoutHooks returns the bound hooks, or none before BindPlayout.
func (e *Engine) playoutHooks() PlayoutHooks {
	if h := e.playout.Load(); h != nil {
		return *h
	}
	return PlayoutHooks{}
}

// UpcomingIndexer stores what an internal-playout channel airs over [from, to), as the guide
// lists it, so a title's next airing is one indexed read (#4476, scheduling.md "Upcoming
// airings"). ch is the channel as the reconcile committed it; its revision guards the write.
// ClearUpcoming removes the channel's stored airings, for a channel Loomarr does not play.
type UpcomingIndexer interface {
	IndexUpcoming(ctx context.Context, ch channelstore.Channel, from, to time.Time) error
	ClearUpcoming(ctx context.Context, ch channelstore.Channel) error
}

// indexUpcoming stores the channel's programmes for the next PremeasureHorizon. Best-effort: a
// failure is logged and the reconcile stands. A failure also clears the channel's rows at the
// committed revision, because the read cannot tell an earlier revision's rows from fresh ones.
func (e *Engine) indexUpcoming(ctx context.Context, ch channelstore.Channel) {
	upcoming := e.playoutHooks().Upcoming
	if upcoming == nil {
		return
	}
	now := e.now()
	if err := upcoming.IndexUpcoming(ctx, ch, now, now.Add(PremeasureHorizon)); err != nil {
		e.log.Warn("upcoming airings: not stored", "channel", ch.ID, "err", err)
		e.clearUpcoming(ctx, ch)
	}
}

// clearUpcoming removes the channel's stored airings at ch's revision. Best-effort, like
// indexUpcoming.
func (e *Engine) clearUpcoming(ctx context.Context, ch channelstore.Channel) {
	upcoming := e.playoutHooks().Upcoming
	if upcoming == nil {
		return
	}
	if err := upcoming.ClearUpcoming(ctx, ch); err != nil {
		e.log.Warn("upcoming airings: not cleared", "channel", ch.ID, "err", err)
	}
}

// ActivityRecorder is the durable operator-facing feed (§12). A local interface so this package
// needn't import internal/platform/activity — the same accept-interfaces style as ChannelNotifier above.
type ActivityRecorder interface {
	Warn(ctx context.Context, kind, subjectID, text string)
}

// lockFor returns the per-channel mutex, creating it on first use (§18).
func (e *Engine) lockFor(id string) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	m, ok := e.locks[id]
	if !ok {
		m = &sync.Mutex{}
		e.locks[id] = m
	}
	return m
}

// reconcileAvailability is the availability a reconcile computes its lineup from, and a check
// to make once it has: an error means a read failed and the lineup must not be committed. Every
// Availability answers through its Bind, so a wrapper keeps the check as long as it delegates.
func (e *Engine) reconcileAvailability(ctx context.Context) (schedule.Availability, func() error) {
	run := e.avail.Bind(ctx)
	return run, run.Err
}

// RollingWindow is the rolling-window length a channel with this policy resolves to at `at` (rule
// > channel > the live default), and the wall clock its grid is laid on: exactly what reconcile
// resolves. Pure and cheap, so the playout resolver can apply the window turn (#1675) on every
// airing lookup without arranging a cycle.
func (e *Engine) RollingWindow(policy schedule.ChannelPolicy, at time.Time) (time.Duration, *time.Location) {
	cal := e.Calendar()
	ch := schedule.Channel{DefaultWindow: e.defaultWindowFor()}.WithCalendar(cal)
	return schedule.ResolveWindow(ch, policy, at), cal.Zone
}

// Calendar is the household's holiday calendar: its country's holidays on the window grid's wall
// clock, the one every arrangement this engine computes reads (#2030).
func (e *Engine) Calendar() schedule.Calendar { return e.calendarFor() }

// CarriesOver reports whether the channel's rolling window turns with carry-over (#1675), which
// only internal playout can do: it walks the accepted cycle from an anchor reconcile moves.
// Tunarr loops the list it was given from its own clock and cannot be told where a window
// starts (#1691). The backend is resolved as reconcile resolves it, so both agree on which channels turn.
func (e *Engine) CarriesOver(ctx context.Context, policy schedule.ChannelPolicy) (bool, error) {
	backend, err := e.playoutBackendFor(ctx)
	if err != nil {
		return false, fmt.Errorf("resolve playout backend: %w", err)
	}
	return schedule.PlaysInternally(policy, backend), nil
}
