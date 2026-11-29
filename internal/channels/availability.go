package channels

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/library/provision"
)

// Availability resolves a provisioning Key to (libraryItemID, available). The
// engine backs it with the store's title records (a title is available iff its
// Record is in state `available`, carrying LibraryID). It satisfies
// schedule.Availability so the pure domain can consume it directly.
type Availability interface {
	schedule.Availability
	// Bind returns a view bound to ctx that remembers the first read that failed. The
	// scheduler's seam can only say "available" or "not", so reconcile reads through a run and
	// refuses to commit a lineup computed while a read was failing. A reconcile reads only
	// through the run, so a decorator that observes reads wraps the run as well as Resolve.
	Bind(ctx context.Context) AvailabilityRun
}

// AvailabilityRun is one reconcile's view of an Availability.
type AvailabilityRun interface {
	schedule.Availability
	// Err is the first read that failed during the run, or nil when every answer is known.
	Err() error
}

// AvailabilityStore is the title store used to resolve scheduled content. It is separate from
// EngineStore because availability is independently replaceable in tests and at composition time.
type AvailabilityStore interface {
	GetTitle(ctx context.Context, key provision.Key) (provision.Record, error)
}

// storeAvailability adapts the store's title records to schedule.Availability: a
// key is available iff its Record is in state `available`, and its LibraryID is
// the item to play. This is the concrete Availability the engine uses in
// production; tests can substitute a map.
type storeAvailability struct {
	store    AvailabilityStore
	ctx      context.Context
	duration DurationResolver // optional; nil ⇒ duration unknown (0), caller falls back
	// durations is the BULK form of `duration`, used to prewarm durMemo before a layout so the
	// per-key Resolve calls all hit the memo instead of issuing one HTTP request each. Optional:
	// nil ⇒ no prewarm; every key takes the per-item path.
	durations DurationsResolver
	episodes  EpisodeResolver // optional; nil ⇒ series resolve to a pending slot

	// Memo over the three lookups a cycle layout repeats. ComputeDesiredAt walks the lineup
	// several times while laying out a cycle, and without the memo each miss is a fresh
	// round-trip to the media server (one guide request issued 72 library calls).
	//
	// ⚠ LIFETIME. The composition root builds ONE of these at boot with the process-lifetime
	// `rootCtx` (app.go), so this memo lives for the life of the process — it is NOT
	// request-scoped, whatever the call sites look like. That is why every entry carries an
	// expiry: without one, a title that finished acquiring would read `pending` forever, and a
	// re-encoded item would keep its old duration until a restart.
	//
	// The TTL is deliberately SHORT. It exists to collapse the repeats inside one operation
	// (the thing that cost 72 calls), not to serve as a real cache — the durable answer
	// for episode enumeration is the Library's own tables. Set it longer and this quietly
	// becomes a cache with no invalidation signal.
	//
	// Guarded by a mutex: the guide resolves channels concurrently, and a map is not safe
	// under that on its own.
	mu        sync.Mutex
	titleMemo map[provision.Key]titleLookup
	durMemo   map[string]memoEntry[int64]
	epsMemo   map[string]memoEntry[episodeLookup]
	now       func() time.Time
}

// memoTTL bounds every memoized answer. Long enough to collapse the repeated resolves within
// one cycle layout (milliseconds apart), short enough that no stale answer survives a reconcile
// interval — availability changes as acquisitions land, and the scheduler must see that.
const memoTTL = 5 * time.Second

// memoEntry is a memoized value with its expiry. Generic so the duration and episode caches
// share one expiry rule rather than each inventing its own.
type memoEntry[T any] struct {
	val T
	exp time.Time
}

// titleLookup memoizes one GetTitle result, including the MISS — re-asking the store for a key
// that was absent a millisecond ago costs the same as asking for one that was present.
// `exp` bounds it: see the lifetime note on storeAvailability.
type titleLookup struct {
	exp time.Time
	rec provision.Record
	err error
}

// DurationResolver returns a library item's runtime in ms (§9/§10, from the media
// server's RunTimeTicks). Injected so the scheduler stays decoupled from the
// library client and unit tests need no live server.
type DurationResolver func(ctx context.Context, libraryItemID string) (int64, error)

// DurationsResolver is DurationResolver in BULK: many item ids, one round trip.
//
// It exists because the per-item resolver is an N+1 the scheduler cannot batch on its own.
// ComputeDesiredAt asks Resolve(key) one key at a time as it lays out the cycle, so with only
// the single-item resolver a 25-movie channel issues 25 sequential HTTP calls to the media
// server. Measured against the dev Emby (behind Cloudflare, ~15ms per round trip): 25 calls ≈
// 375ms, which was the whole of GET /v1/guide's cold latency — the arrangement itself is
// microseconds.
//
// The media server answers this in one call: library.ItemMetadataByID requests RunTimeTicks and
// returns RuntimeMs for a comma-separated id list ("120 episodes returned in 24ms").
//
// Missing ids may be absent from the result — the caller treats an absent id as an unknown
// duration (0) exactly as a failed single lookup does.
type DurationsResolver func(ctx context.Context, libraryItemIDs []string) (map[string]int64, error)

// EpisodeResolver enumerates a series' episodes as playable programs (§9 series
// expansion), given the show's library item id. Injected (from the library
// adapter) so the scheduler stays decoupled and tests need no live server.
type EpisodeResolver func(ctx context.Context, showItemID string) ([]schedule.ResolvedProgram, error)

// NewStoreAvailability builds an Availability over the store's title records.
// The ctx bounds the lookups made through the Availability itself (the guide and the
// previews); a reconcile reads through its own view, under its own context. dur/eps may
// be nil (e.g. tests): a nil dur ⇒ movies resolve with duration 0 (caller falls
// back to the entry's); a nil eps ⇒ series resolve to a pending slot.
func NewStoreAvailability(ctx context.Context, st AvailabilityStore, dur DurationResolver, eps EpisodeResolver) Availability {
	return &storeAvailability{
		store: st, ctx: ctx, duration: dur, episodes: eps,
		titleMemo: map[provision.Key]titleLookup{},
		durMemo:   map[string]memoEntry[int64]{},
		epsMemo:   map[string]memoEntry[episodeLookup]{},
		now:       time.Now,
	}
}

// WithBulkDurations attaches the bulk duration resolver used to prewarm the duration memo
// (see DurationsResolver / PrewarmDurations), and returns the same Availability for chaining.
//
// A SETTER rather than a NewStoreAvailability parameter on purpose: callers that do not use the
// capability need not pass a `nil`, and an install that never calls this simply skips the prewarm.
//
// Takes an Availability (not the unexported concrete type) so the composition root can call it
// without reaching inside this package; a non-storeAvailability implementation is returned
// untouched, which is the correct no-op for the test doubles that substitute plain maps.
func WithBulkDurations(a Availability, d DurationsResolver) Availability {
	if sa, ok := a.(*storeAvailability); ok {
		sa.durations = d
	}
	return a
}

// clock reads the injected time source. A field rather than a direct time.Now call so the memo's
// expiry is testable without sleeping.
func (s *storeAvailability) clock() time.Time {
	if s.now == nil {
		return time.Now()
	}
	return s.now()
}

// title reads a title record, memoized for memoTTL. Short-lived on purpose: a title's State
// changes as an acquisition lands, and a permanent memo would leave a channel reading `pending`
// long after the title became available.
func (s *storeAvailability) title(ctx context.Context, key provision.Key) (provision.Record, error) {
	now := s.clock()
	s.mu.Lock()
	if hit, ok := s.titleMemo[key]; ok && now.Before(hit.exp) {
		s.mu.Unlock()
		return hit.rec, hit.err
	}
	s.mu.Unlock()

	// Deliberately OUTSIDE the lock: a store read can block, and holding the mutex across it
	// would serialize every channel the guide resolves concurrently — trading one bottleneck
	// for another. A duplicate read on a race is cheap and harmless; both writers store the
	// same answer.
	rec, err := s.store.GetTitle(ctx, key)

	s.mu.Lock()
	s.titleMemo[key] = titleLookup{rec: rec, err: err, exp: now.Add(memoTTL)}
	s.mu.Unlock()
	return rec, err
}

// itemDuration resolves a library item's runtime, memoized for memoTTL.
// A failure memoizes as 0 — the caller falls back to the lineup entry's own duration, and
// retrying a failing lookup once per occurrence is what made this slow in the first place.
func (s *storeAvailability) itemDuration(ctx context.Context, libraryID string) int64 {
	if s.duration == nil {
		return 0
	}
	now := s.clock()
	s.mu.Lock()
	if d, ok := s.durMemo[libraryID]; ok && now.Before(d.exp) {
		s.mu.Unlock()
		return d.val
	}
	s.mu.Unlock()

	var ms int64
	if d, err := s.duration(ctx, libraryID); err == nil {
		ms = d
	}

	s.mu.Lock()
	s.durMemo[libraryID] = memoEntry[int64]{val: ms, exp: now.Add(memoTTL)}
	s.mu.Unlock()
	return ms
}

// PrewarmDurations resolves many item durations in ONE round trip and seeds durMemo, so the
// per-key Resolve calls that follow all hit the memo.
//
// This is the fix for the N+1 described on DurationsResolver: without it a 25-movie channel
// issues 25 sequential media-server calls during a single layout, which measured as ~375ms of
// GET /v1/guide's cold latency.
//
// BEST-EFFORT, and deliberately so. A bulk failure seeds nothing and leaves every key to the
// existing per-item path — slower, but identical in outcome. It must never make a layout fail:
// duration is a refinement (ComputeDesired falls back to the lineup entry's own duration), not a
// precondition.
//
// Ids ALREADY MEMOIZED are not re-requested: a second channel sharing a title with the first
// should not re-fetch it, which is the same reason ItemMetadataByID de-duplicates its input.
// Entries are written with the same memoTTL expiry the per-item path uses, so this changes WHEN
// the answer is fetched, never how long it is trusted — the lifetime warning on storeAvailability
// still holds in full.
func (s *storeAvailability) PrewarmDurations(libraryIDs []string) {
	if s.durations == nil || len(libraryIDs) == 0 {
		return
	}
	now := s.clock()

	// Only ask for what is actually missing or expired.
	s.mu.Lock()
	want := make([]string, 0, len(libraryIDs))
	seen := make(map[string]bool, len(libraryIDs))
	for _, id := range libraryIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if d, ok := s.durMemo[id]; ok && now.Before(d.exp) {
			continue
		}
		want = append(want, id)
	}
	s.mu.Unlock()
	if len(want) == 0 {
		return
	}

	got, err := s.durations(s.ctx, want)
	if err != nil && len(got) == 0 {
		return // nothing usable; the per-item path still covers every key
	}

	// Seed MISSES as 0 too, exactly as itemDuration memoizes a failed lookup. Without this an id
	// the server did not return would fall through to a per-item call for every occurrence —
	// re-introducing the N+1 for precisely the items the bulk call could not answer.
	s.mu.Lock()
	exp := now.Add(memoTTL)
	for _, id := range want {
		s.durMemo[id] = memoEntry[int64]{val: got[id], exp: exp}
	}
	s.mu.Unlock()
}

func (s *storeAvailability) Resolve(key provision.Key) (string, int64, bool) {
	id, durationMs, available, _ := s.resolve(s.ctx, key)
	return id, durationMs, available
}

// resolve is Resolve with the one thing the scheduler's seam cannot carry: whether the answer
// is known. A title with no record is not in the library, which is an answer. Any other failed
// read is returned as an error beside "unavailable", so a caller that is about to write what it
// learns (the reconcile, through availabilityRun) can refuse to.
func (s *storeAvailability) resolve(ctx context.Context, key provision.Key) (string, int64, bool, error) {
	// A series isn't directly playable — it resolves via ResolveEpisodes.
	if key.IsSeries() {
		return "", 0, false, nil
	}
	rec, err := s.title(ctx, key)
	if err != nil {
		return "", 0, false, readFailure(key, err)
	}
	if rec.State != provision.Available || rec.LibraryID == "" {
		return "", 0, false, nil
	}
	// Best-effort: a duration lookup failure shouldn't make an available title vanish.
	// ComputeDesired falls back to the entry's own duration on 0.
	return rec.LibraryID, s.itemDuration(ctx, rec.LibraryID), true, nil
}

// readFailure is nil when the store answered "no such title", and the wrapped error otherwise.
func readFailure(key provision.Key, err error) error {
	if isNotFound(err) {
		return nil
	}
	return fmt.Errorf("read title %s: %w", key, err)
}

// ResolveEpisodes expands an available series into its episode programs (§9). The
// series' title Record carries the show's library id; the episode resolver
// enumerates the show's episodes from the library. Returns (nil, false) for a
// non-series, an unavailable series, or when no episode resolver is wired — the
// series then falls back to a pending slot upstream.
func (s *storeAvailability) ResolveEpisodes(key provision.Key) schedule.EpisodeResolution {
	resolution, _ := s.resolveEpisodes(s.ctx, key)
	return resolution
}

// resolveEpisodes is ResolveEpisodes with whether the answer is known, as resolve is for
// Resolve: a failed title read or a failed episode read comes back as an error beside the
// empty resolution.
func (s *storeAvailability) resolveEpisodes(ctx context.Context, key provision.Key) (schedule.EpisodeResolution, error) {
	if !key.IsSeries() || s.episodes == nil {
		return schedule.EpisodeResolution{}, nil
	}
	rec, err := s.title(ctx, key)
	if err != nil {
		return schedule.EpisodeResolution{}, readFailure(key, err)
	}
	if rec.State != provision.Available || rec.LibraryID == "" {
		return schedule.EpisodeResolution{}, nil
	}

	// A series in the lineup is re-resolved on every layout pass, so the memo collapses the
	// repeats within one layout. Behind it the Library's tables answer (#2151 step 16): its
	// largest show reads in under 10ms, so no persisted cache sits between them.
	now := s.clock()
	s.mu.Lock()
	if hit, ok := s.epsMemo[rec.LibraryID]; ok && now.Before(hit.exp) {
		s.mu.Unlock()
		return hit.val.resolution, hit.val.err
	}
	s.mu.Unlock()

	var lookup episodeLookup
	eps, err := s.episodes(ctx, rec.LibraryID)
	if err != nil {
		lookup.err = fmt.Errorf("read the episodes of %s: %w", key, err)
	} else {
		lookup.resolution.Programs = eps
	}
	s.memoEpisodes(rec.LibraryID, lookup, now)
	return lookup.resolution, lookup.err
}

// episodeLookup is one episode read as the memo keeps it: the resolution, or the failure that
// left it empty. The failure is kept so a second reader inside the memo's life is told the
// episodes are unknown, not that the series has none.
type episodeLookup struct {
	resolution schedule.EpisodeResolution
	err        error
}

// memoEpisodes records an episode read in the in-process memo. The empty result is memoized
// too — see itemDuration for why remembering a miss matters as much as remembering a hit.
func (s *storeAvailability) memoEpisodes(libraryID string, lookup episodeLookup, now time.Time) {
	s.mu.Lock()
	s.epsMemo[libraryID] = memoEntry[episodeLookup]{val: lookup, exp: now.Add(memoTTL)}
	s.mu.Unlock()
}

// availabilityRun is the availability one reconcile reads. It looks titles up under the
// reconcile's own context and remembers the first read that failed, because the scheduler's
// seam can only say "available" or "not": without this, a failed read reaches the scheduler as
// "not in the library" and the reconcile commits a lineup with that title gone.
type availabilityRun struct {
	from *storeAvailability
	ctx  context.Context

	mu  sync.Mutex
	err error
}

func (r *availabilityRun) Resolve(key provision.Key) (string, int64, bool) {
	id, durationMs, available, err := r.from.resolve(r.ctx, key)
	r.note(err)
	return id, durationMs, available
}

func (r *availabilityRun) ResolveEpisodes(key provision.Key) schedule.EpisodeResolution {
	resolution, err := r.from.resolveEpisodes(r.ctx, key)
	r.note(err)
	return resolution
}

func (r *availabilityRun) note(err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	if r.err == nil {
		r.err = err
	}
	r.mu.Unlock()
}

// Err is the first read that failed during the run, or nil when every answer is known.
func (r *availabilityRun) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// Bind is the store-backed run for one reconcile, reading under ctx.
func (s *storeAvailability) Bind(ctx context.Context) AvailabilityRun {
	return &availabilityRun{from: s, ctx: ctx}
}

// Infallible adapts a fixed set of answers to Availability. Its runs read nothing, so Err is
// always nil. Never wrap an availability that reads (the store-backed one): its failed reads
// would vanish and the reconcile guard with them.
func Infallible(a schedule.Availability) Availability { return infallible{a} }

type infallible struct{ schedule.Availability }

func (i infallible) Bind(context.Context) AvailabilityRun { return infallibleRun(i) }

type infallibleRun struct{ schedule.Availability }

func (infallibleRun) Err() error { return nil }
