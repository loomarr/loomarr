package hls

import (
	"bytes"
	"context"

	"errors"
	"fmt"
	"io"
	"log/slog"

	"os"

	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/admission"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
	"github.com/loomarr/loomarr/internal/playout/packager"
)

// PackagerItem is what airs on a channel from an instant, resolved by the application: the source,
// how far into it, how long the airing has left, and the stream facts the builder needs. An empty
// Input is a card slot (nothing playable): the packager slates it.
type PackagerItem struct {
	Label string
	Input string
	Seek  time.Duration
	// Keyframe is the source's last keyframe at or before Seek, from the keyframe index Loomarr
	// measured for the file's current bytes; KeyframeIndexed is false without one (a stream URL, an
	// unmeasured file). A tune-in seeks from it (tuneInSeek).
	Keyframe        time.Duration
	KeyframeIndexed bool
	Remaining       time.Duration
	AudioTrack      int
	Format          media.MediaFormat
	// GainDB is a filler clip's static loudness gain (FillerGain); 0 for a library title.
	GainDB float64
	// Watermark is set only for a PROGRAMME airing (never filler, bumpers or IDs): the channel's bug
	// sized for the packager's output, resolved per item because one item airs in every format.
	Watermark WatermarkFor
	// RecordAiringServed, if set, records that the item aired: it is called once when a viewer first
	// receives a segment of it, never by the lookup that resolved it, so a neighbour warm's encode
	// or a read of the schedule airs nothing. The packager resolves an airing again after an encoder
	// restart, so the recorder is idempotent per airing.
	RecordAiringServed func(ctx context.Context)
	// Faulted, if set, receives why the item's encoder produced nothing (packager.Item.Faulted);
	// Healthy, if set, is called when the item put frames on the channel. Together they let a
	// filler clip that keeps failing be fed back to the catalog.
	Faulted func(err error)
	Healthy func()
	// Subtitles is a programme's image subtitle track to burn in (burnin.go), resolved per item at
	// this packager's encoder like the bug; nil when the channel burns none in.
	Subtitles SubtitlesFor
}

// SubtitlesFor returns a programme's prepared track to burn in on an encoder, or nil when it is not
// prepared yet or the encoder's GPU overlay failed its self-check (the item airs without it).
type SubtitlesFor func(enc encode.Encoder) *ItemSubtitles

// ItemSubtitles is a prepared track and the VAAPI family's blend kernel (WriteBlendKernel).
type ItemSubtitles struct {
	Track  *playout.BurnIn
	Kernel string
}

// WatermarkFor returns the channel's rendered bug for an encoder and output size, or nil when the
// channel turned it off or this host's GPU overlay failed its self-check (WatermarkCheck); the item
// then airs bug-free.
type WatermarkFor func(ctx context.Context, enc encode.Encoder, width, height int) *ffargs.Watermark

// PackagerSource is the application's side of the channel packager (#1512): the schedule,
// and the host and output one of a channel's formats encodes with at an output ladder rung (the
// lease's).
type PackagerSource interface {
	ItemAt(ctx context.Context, channelID string, at time.Time) (PackagerItem, error)
	Output(ctx context.Context, channelID string, class ffargs.FormatClass, rung int) (encode.HostProfile, ffargs.OutputProfile)
	// Premium is the premium format the channel airs on this host (its lineup's, after
	// ChannelFormats.OnHost); empty when none. Every tune asks, so it answers from memory: it may
	// take as long as reading the lineup does only until that has succeeded once. Two asks can
	// differ, when a lineup changes between them.
	Premium(ctx context.Context, channelID string) ffargs.FormatClass
}

// packagedKey is one packager: a channel at one output format. Every client and plan reads the
// baseline (H.264 1080p SDR); a channel adds at most one premium format (G10), read only by a
// client that opts in to it.
type packagedKey struct {
	channel string
	format  ffargs.FormatClass
}

// PackagerHLS serves in-app HLS from one channel packager per (channel, format): one encoder per
// scheduled item at a time, stitched in-process, no continuous transcode and no remux. It is an
// hlsOrigin, which is how Origin serves it: master.m3u8 is a master playlist
// naming each format's media playlist, and every asset is flat, named `<format>-<file>`.
type PackagerHLS struct {
	ffmpeg, root string
	unlock       func() // drops root's owner lock
	grace        time.Duration
	source       PackagerSource
	log          *slog.Logger
	// budget is the one admission ledger (#1520): one lease per running (channel, format) packager.
	// Nil admits everything (tests, builds without internal playout).
	budget *admission.ResourceBudget
	// ladderCfg tunes each airing's RungMonitor; zero is the defaults (a test seam for its dwell times).
	ladderCfg admission.RungMonitorConfig
	// onSlateEncode, when set, is told each time a slate encode starts (a test seam).
	onSlateEncode func()
	// onPackagerLaunch, when set, is told synchronously before a channel packager's goroutine, the
	// only launcher of item encoders, is started (a test seam).
	onPackagerLaunch func()
	// premiumLookup bounds how long a master waits for its premium lookup; zero is
	// premiumLookupTimeout (a test seam).
	premiumLookup time.Duration
	// startDeadline is each packager's Config.StartDeadline; zero is its default (a test seam).
	startDeadline time.Duration

	// life bounds background work that outlives a viewer (the slate encodes); Stop ends it.
	life    context.Context
	endLife context.CancelFunc

	slateMu sync.Mutex
	slates  map[string]*slateEncode // keyed by the encode (host, output)

	mu       sync.Mutex
	channels map[packagedKey]*packagedChannel
	// premiumTakers is when each viewer (WithViewer) last requested a premium playlist (#1037).
	premiumTakers map[string]time.Time
	// premiumOffers is the premium each channel's master last named (offered).
	premiumOffers map[string]premiumOffer

	// speeds holds each running packager's latest item-encoder speed (a *atomic.Uint64 of float64
	// bits, keyed by packagedKey), for SessionStat.Speed; removeLocked drops a stopped packager's.
	speeds sync.Map

	// observer and onChange see packagers start and stop. Both are fixed at construction.
	observer SessionObserver
	onChange func()
}

type packagedChannel struct {
	p       *packager.Packager
	host    encode.HostProfile
	out     ffargs.OutputProfile
	started time.Time
	dir     string
	cancel  context.CancelFunc
	done    chan struct{}
	viewers int
	idle    *time.Timer
	// lease is the packager's admission (#1520); nil without a budget.
	lease *admission.Lease
	// speculative marks a packager a neighbour warm started that no viewer has joined yet (#1780).
	speculative bool
	// idleSince is when the last viewer left; zero while one is fetching (#1780).
	idleSince time.Time
	// warmHeld is set while the last acquire was a neighbour warm's, not a viewer's: the packager is
	// adjacent to where a viewer is. A premium keeps the baseline's grace while it is (#1037).
	warmHeld bool
}

// DefaultGrace is how long a channel packager survives its last viewer.
//
// Long enough to absorb channel surfing and a client reconnecting after a network blip, both
// common on a TV, which would otherwise pay a cold start again. Short enough that a genuinely
// abandoned channel stops burning an encoder promptly.
const DefaultGrace = 30 * time.Second

func NewPackagerHLS(
	source PackagerSource, ffmpeg, root string, grace time.Duration, log *slog.Logger, opts ...Option,
) (*PackagerHLS, error) {
	// The scratch rule (playout.hls_dir): a private, locked per-process root, removed by Stop
	// (scratch.go).
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	root, unlock, err := playout.NewScratchRoot(root, "loomarr-packager-", log)
	if err != nil {
		return nil, fmt.Errorf("packager hls: scratch root: %w", err)
	}
	life, endLife := context.WithCancel(context.Background())
	m := &PackagerHLS{ffmpeg: ffmpeg, root: root, unlock: unlock, grace: grace, source: source, log: log,
		life: life, endLife: endLife,
		slates: map[string]*slateEncode{}, channels: map[packagedKey]*packagedChannel{}}
	for _, opt := range opts {
		opt(m)
	}
	return m, nil
}

// Option is an optional input of NewPackagerHLS.
type Option func(*PackagerHLS)

// WithBudget admits every channel packager through the ResourceBudget. Without it every packager
// starts unadmitted.
func WithBudget(budget *admission.ResourceBudget) Option {
	return func(m *PackagerHLS) { m.budget = budget }
}

// WithObserver reports packagers starting, running and failing to the metrics.
func WithObserver(observer SessionObserver) Option {
	return func(m *PackagerHLS) { m.observer = observer }
}

// WithOnChange is a hook fired whenever a packager starts or stops (the dashboard's SSE frame).
// It runs on its own goroutine, never under the packager lock.
func WithOnChange(fn func()) Option {
	return func(m *PackagerHLS) { m.onChange = fn }
}

// acquirePlaylist serves the channel's master playlist. Every client gets the baseline variant: a
// browser on a channel whose profile is HEVC still gets H.264 (#1512). Beside
// it the master names the channel's premium format when it airs one here and the ledger has room
// (#1512 G10). The premium is described from its output alone: only a client that plays it starts
// its packager. Its lineup lookup runs beside the baseline's cold start, off the tune path. A
// speculative tune (a neighbour warm) starts the packager only into spare room (#1780), and for a
// viewer whose client takes the premium it warms the channel's premium too, once the baseline is
// admitted, so the premium never takes the baseline's room (#1037).
func (m *PackagerHLS) acquirePlaylist(channelID string, speculative bool, viewer string) (hlsPlaylistLease, error) {
	// The lookup's answer, read once found closes.
	var class ffargs.FormatClass
	premium, found := new(*hlsVariant), make(chan struct{})
	warmPremium := speculative && m.takesPremium(viewer)
	admitted := make(chan bool, 1) // the baseline's admission, read only by a premium warm
	lookup := m.premiumLookupBound()
	deadline := time.Now().Add(lookup)
	go func() {
		defer close(found)
		ctx, cancel := context.WithDeadline(m.life, deadline)
		defer cancel()
		class = m.source.Premium(ctx, channelID)
		if warmPremium && class != "" && <-admitted {
			m.warmPremium(channelID, class)
		}
		*premium = m.premiumVariant(ctx, channelID, class)
	}()
	c, release, err := m.acquire(channelID, ffargs.FormatBaseline, speculative)
	admitted <- err == nil
	if err != nil {
		return hlsPlaylistLease{}, err
	}
	return hlsPlaylistLease{
		path:    filepath.Join(c.dir, "master.m3u8"),
		release: release,
		await:   c.p.AwaitPlaylist,
		snapshot: func(ctx context.Context) ([]byte, error) {
			vs := []hlsVariant{c.variant(ffargs.FormatBaseline)}
			// ⚠ The deadline is the master's own, not only the lookup's context. A channel's first
			// lookup walks its whole cycle, and a step that outruns its context would hold every master
			// behind it: at ~30 s, players give up at ~10 s and the channel does not play. Past the
			// deadline the master lists the baseline alone, as a failed lookup does.
			wait := time.NewTimer(time.Until(deadline))
			defer wait.Stop()
			select {
			case <-found:
				if *premium != nil {
					vs = append(vs, **premium)
					m.offerPremium(channelID, class)
				}
			case <-wait.C:
				m.log.Warn("packager hls: premium lookup overran; offering the baseline only",
					"channel", channelID, "after", lookup)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return masterPlaylist(vs), nil
		},
	}, nil
}

// premiumLookupTimeout bounds a request's premium lookup (the lineup's formats). A master whose
// lookup fails or times out lists the baseline alone; a premium play is not found.
const premiumLookupTimeout = 5 * time.Second

func (m *PackagerHLS) premiumLookupBound() time.Duration {
	if m.premiumLookup > 0 {
		return m.premiumLookup
	}
	return premiumLookupTimeout
}

// premiumOffer is a premium a master named, and when.
type premiumOffer struct {
	class ffargs.FormatClass
	at    time.Time
}

// premiumOfferLife is how long a client may take up the premium its master named. A player asks for
// the media playlist as soon as it has read the master.
const premiumOfferLife = time.Minute

// offerPremium records that a master names class as the channel's premium.
func (m *PackagerHLS) offerPremium(channelID string, class ffargs.FormatClass) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.premiumOffers == nil {
		m.premiumOffers = map[string]premiumOffer{}
	}
	m.premiumOffers[channelID] = premiumOffer{class: class, at: time.Now()}
}

// airsPremium reports whether a client may start the channel's premium class: a master named it
// within premiumOfferLife, or it is the channel's premium now. The offer stands even when the lineup
// has changed since, because the player holds a master that says so.
func (m *PackagerHLS) airsPremium(ctx context.Context, channelID string, class ffargs.FormatClass) bool {
	m.mu.Lock()
	offer := m.premiumOffers[channelID]
	m.mu.Unlock()
	if offer.class == class && time.Since(offer.at) < premiumOfferLife {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, m.premiumLookupBound())
	defer cancel()
	return m.source.Premium(ctx, channelID) == class
}

// firstItemLookupTimeout bounds start's admission-pricing lookup of the item airing now.
const firstItemLookupTimeout = 5 * time.Second

// premiumTakerMemory is how long a viewer counts as taking the premium after its last premium
// playlist request. Whether a client plays the premium is its device's capability, so the memory
// spans the 1080p channels a surf passes between two premium ones; a viewer that stopped taking it
// costs at most spare-room warms until it lapses.
const premiumTakerMemory = 15 * time.Minute

// notePremiumTaker records that viewer's client requested a premium playlist.
func (m *PackagerHLS) notePremiumTaker(viewer string) {
	if viewer == "" {
		return
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.premiumTakers == nil {
		m.premiumTakers = map[string]time.Time{}
	}
	for v, at := range m.premiumTakers {
		if now.Sub(at) >= premiumTakerMemory {
			delete(m.premiumTakers, v)
		}
	}
	m.premiumTakers[viewer] = now
}

// takesPremium reports whether viewer's client requested a premium playlist within
// premiumTakerMemory.
func (m *PackagerHLS) takesPremium(viewer string) bool {
	if viewer == "" {
		return false
	}
	m.mu.Lock()
	at, ok := m.premiumTakers[viewer]
	m.mu.Unlock()
	return ok && time.Since(at) < premiumTakerMemory
}

// warmPremium warms a neighbour's premium for a viewer whose client takes it (#1037), under the
// warm's own admission: into spare room only, evicting nothing. Its warm hold gives it the
// baseline's grace, renewed by every warm while the channel stays adjacent to the viewer.
func (m *PackagerHLS) warmPremium(channelID string, class ffargs.FormatClass) {
	_, release, err := m.acquire(channelID, class, true)
	if err != nil {
		if !errors.Is(err, admission.ErrAtCapacity) { // a refusal is logged by admit
			m.log.Warn("packager hls: premium warm failed", "channel", channelID, "format", string(class), "err", err)
		}
		return
	}
	release()
}

// premiumVariant is the master's entry for the channel's premium format class, or nil when it airs
// none on this host ("") or the ledger has no room for another one now (#1520: premium is admitted
// only on its own measured cost). A running premium is described from its own init.
func (m *PackagerHLS) premiumVariant(ctx context.Context, channelID string, class ffargs.FormatClass) *hlsVariant {
	if class == "" {
		return nil
	}
	m.mu.Lock()
	c := m.channels[packagedKey{channel: channelID, format: class}]
	m.mu.Unlock()
	if c != nil {
		v := c.variant(class)
		return &v
	}
	if m.budget != nil && !m.budget.Fits(premiumAdmission) {
		m.log.Info("packager hls: premium not offered: no measured room for it", "channel", channelID, "format", string(class))
		return nil
	}
	_, out := m.source.Output(ctx, channelID, class, 0)
	v := variantOf(class, out, nil)
	return &v
}

// premiumAdmission is a premium packager's lease: the premium class at its measured cost for the
// channel's life, whatever each item's source is, and never a lower output rung (a premium's
// geometry is fixed).
var premiumAdmission = admission.AdmitRequest{Class: media.ClassPremium4K, NoRungDrop: true}

// MediaPlaylist serves a format's live media playlist (`<format>.m3u8`, named by the master). A
// player polls it, not the master, so each poll counts as a viewer and keeps the packager past its
// grace. A premium playlist is the client's opt-in (#1512 G10): it starts the channel's premium
// packager, and only for the premium the channel airs on this host (airsPremium).
func (m *PackagerHLS) MediaPlaylist(ctx context.Context, channelID string, rel string, speculative bool) ([]byte, bool, error) {
	lease, ok, err := m.acquireMediaPlaylist(ctx, channelID, rel, speculative)
	if err != nil || !ok {
		return nil, false, err
	}
	body, release, err := lease.readManifest(ctx)
	if err != nil {
		return nil, false, err
	}
	defer release()
	return body, true, nil
}

func (m *PackagerHLS) acquireMediaPlaylist(ctx context.Context, channelID string, rel string, speculative bool) (hlsPlaylistLease, bool, error) {
	class := ffargs.FormatClass(strings.TrimSuffix(rel, ".m3u8"))
	if filepath.Base(rel) != rel || !strings.HasSuffix(rel, ".m3u8") {
		return hlsPlaylistLease{}, false, nil
	}
	switch class {
	case ffargs.FormatBaseline, ffargs.Format4KSDR, ffargs.Format4KHDR:
	default:
		return hlsPlaylistLease{}, false, nil
	}
	if speculative {
		return m.acquireWarmMediaPlaylist(ctx, channelID, class)
	}
	if class != ffargs.FormatBaseline {
		m.mu.Lock()
		running := m.channels[packagedKey{channel: channelID, format: class}] != nil
		m.mu.Unlock()
		if !running && !m.airsPremium(ctx, channelID, class) {
			return hlsPlaylistLease{}, false, nil
		}
		m.notePremiumTaker(ViewerFrom(ctx))
	}
	c, release, err := m.acquire(channelID, class, false)
	if err != nil {
		return hlsPlaylistLease{}, false, err
	}
	return mediaPlaylistLease(c, release), true, nil
}

// acquireWarmMediaPlaylist retains only work the warm master already admitted. In particular, an
// advertised premium is not permission to start it, choose it for the viewer, or evict another
// channel. Hold the reference across readiness so expiry cannot retire it during this fetch.
func (m *PackagerHLS) acquireWarmMediaPlaylist(ctx context.Context, channelID string, class ffargs.FormatClass) (hlsPlaylistLease, bool, error) {
	if class != ffargs.FormatBaseline && !m.takesPremium(ViewerFrom(ctx)) {
		return hlsPlaylistLease{}, false, nil
	}
	key := packagedKey{channel: channelID, format: class}
	m.mu.Lock()
	c := m.channels[key]
	if c == nil {
		m.mu.Unlock()
		return hlsPlaylistLease{}, false, nil
	}
	select {
	case <-c.done:
		m.mu.Unlock()
		return hlsPlaylistLease{}, false, nil
	default:
	}
	c.viewers++
	c.idleSince = time.Time{}
	c.warmHeld = true
	if c.idle != nil {
		c.idle.Stop()
		c.idle = nil
	}
	m.mu.Unlock()
	return mediaPlaylistLease(c, onceRelease(func() { m.release(key, c) })), true, nil
}

func mediaPlaylistLease(c *packagedChannel, release func()) hlsPlaylistLease {
	return hlsPlaylistLease{
		release:  release,
		await:    c.p.AwaitPlaylist,
		snapshot: func(context.Context) ([]byte, error) { return c.p.Playlist(), nil },
	}
}

// acquire counts a viewer (browser or tuner) on a channel format's packager, starting it if needed.
// A speculative acquire (a neighbour warm) never evicts anything, and the packager it starts stays
// speculative until a real viewer joins it (#1780).
func (m *PackagerHLS) acquire(channelID string, class ffargs.FormatClass, speculative bool) (*packagedChannel, func(), error) {
	key := packagedKey{channel: channelID, format: class}
	m.mu.Lock()
	c := m.channels[key]
	if c != nil {
		select {
		case <-c.done: // the packager stopped (failed): start afresh
			m.removeLocked(key, c)
			c = nil
		default:
		}
	}
	m.mu.Unlock()
	fresh := c == nil
	if fresh {
		// Admission is the ledger's (#1520): start books the packager's lease, and a full host
		// refuses it with ErrAtCapacity once no idle work is left to evict (#1780). Viewers of a
		// running packager never count against it.
		var err error
		if c, err = m.start(key, speculative); err != nil {
			result := "spawn_error"
			if errors.Is(err, admission.ErrAtCapacity) {
				result = "capacity"
			}
			m.observe(func(o SessionObserver) { o.PlayoutSessionStarted(result) })
			return nil, nil, err
		}
	}
	m.mu.Lock()
	if cur := m.channels[key]; cur != c {
		switch {
		case cur != nil: // lost a start race: use the winner
			if fresh {
				c.cancel()
			}
			c = cur
		case fresh:
			m.channels[key] = c
			m.observe(func(o SessionObserver) { o.PlayoutSessionStarted("success"); o.PlayoutSessionActive(1) })
			m.changed()
		default:
			// The running packager was evicted or ended its grace between the two locks, and is
			// already cancelled: start afresh rather than reviving it.
			m.mu.Unlock()
			return m.acquire(channelID, class, speculative)
		}
	}
	c.viewers++
	c.idleSince = time.Time{}
	c.warmHeld = speculative
	if !speculative {
		c.speculative = false
	}
	if c.idle != nil {
		c.idle.Stop()
		c.idle = nil
	}
	m.mu.Unlock()
	return c, onceRelease(func() { m.release(key, c) }), nil
}

func (m *PackagerHLS) start(key packagedKey, speculative bool) (*packagedChannel, error) {
	ctx, cancel := context.WithCancel(context.Background())
	// Admission (#1520) is priced for the item airing now: the first manifest waits for the first
	// real item anyway, so resolving it here costs the tune nothing, and the schedule's first lookup
	// reuses it. A 4K HDR first item on a nearly full host is demoted or refused before any encoder
	// starts; a card slot or a failed lookup books SDR until a real item reclasses the lease.
	// ErrAtCapacity reaches the viewer as 503. The lease is released when the run ends.
	// A premium packager is priced by its own class instead (premiumAdmission).
	// The lookup runs while the Origin holds its lifecycle read lock, so it is bounded: a stuck
	// store would otherwise wedge StopAll and Quiesce, and every tune queued behind them. A
	// timeout is just a failed lookup, which already books SDR.
	resolvedAt := time.Now()
	lookupCtx, cancelLookup := context.WithTimeout(ctx, firstItemLookupTimeout)
	first, ferr := m.source.ItemAt(lookupCtx, key.channel, resolvedAt)
	cancelLookup()
	req := admission.AdmitRequest{Class: media.ClassSDR}
	if key.format.IsPremium() {
		req = premiumAdmission
	} else if ferr == nil && first.Input != "" {
		req.Class = media.ClassOf(first.Format)
	}
	var pre *prefetchedItem
	if ferr == nil {
		pre = &prefetchedItem{at: resolvedAt, item: first}
	}
	lease, err := m.admit(ctx, key, req, speculative)
	if err != nil {
		cancel()
		return nil, err
	}
	rung := 0
	if lease != nil {
		rung = lease.Rung()
	}
	t0 := time.Now()
	host, out := m.source.Output(ctx, key.channel, key.format, rung)
	t1 := time.Now()
	// The tune-in (G2) split before the packager runs: the encode profile. The slate is waited for
	// only by a slot that needs it.
	m.log.Info("packager hls: channel start", "channel", key.channel, "output_ms", t1.Sub(t0).Milliseconds())
	slate := m.slate(host, out)
	dir, err := os.MkdirTemp(m.root, "ch-")
	if err != nil {
		cancel()
		lease.Release()
		return nil, fmt.Errorf("packager hls: channel dir: %w", err)
	}
	log := m.log.With("channel", key.channel, "format", string(key.format))
	cfg := packager.Config{FPS: out.FPS, Dir: dir, DVR: DVRHorizon, URIPrefix: string(key.format) + "-", Log: log,
		StartDeadline: m.startDeadline}
	if out.HDR {
		cfg.HDR10 = playout.ChannelHDR10.Packager() // no encoder writes the channel's fixed metadata (#1527)
	}
	p, err := packager.New(cfg, m.schedule(key, host, out, lease, pre, log), slate)
	if err != nil {
		cancel()
		lease.Release()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	c := &packagedChannel{p: p, host: host, out: out, started: t0, dir: dir, cancel: cancel, done: make(chan struct{}),
		lease: lease, speculative: speculative}
	if m.onPackagerLaunch != nil {
		m.onPackagerLaunch()
	}
	go func() {
		defer close(c.done)
		defer lease.Release() // before done: a restart must not count this run
		if err := p.Run(ctx); err != nil {
			log.Error("packager hls: channel packager stopped", "err", err)
			m.observe(func(o SessionObserver) { o.PlayoutProcessFailure("parent") })
		}
		_ = os.RemoveAll(dir)
	}()
	go func() {
		// Prewarm the slate once the channel is on air, not beside the tune-in item's encoder.
		if p.AwaitPlaylist(ctx) == nil {
			m.slateEncodeFor(host, out)
		}
	}()
	log.Info("packager hls: started", "dir", dir, "output", fmt.Sprintf("%dx%d@%d", out.Width, out.Height, out.FPS))
	return c, nil
}

// schedule adapts the application's items to the packager: each Open builds the item's command
// with the pipeline builder (BuildItem) and starts its encoder. Each item moves the channel's lease to its
// class, and encodes at the software ladder rung the ledger picks for it (#1517, #1520). A lookup
// only reads the schedule: an item airs when a viewer receives its segments (PackagerItem.RecordAiringServed).
func (m *PackagerHLS) schedule(
	key packagedKey, host encode.HostProfile, out ffargs.OutputProfile, lease *admission.Lease, pre *prefetchedItem, log *slog.Logger,
) packager.Schedule {
	faults := &itemFaults{by: map[string]itemFault{}}
	ladder := &itemLadder{speed: m.speedFor(key)}
	tuneIn := true // the packager's first lookup; the schedule runs on one goroutine
	return func(ctx context.Context, at time.Time) (packager.Item, error) {
		it, ok := pre.take(at)
		if !ok {
			var err error
			if it, err = m.source.ItemAt(ctx, key.channel, at); err != nil {
				return packager.Item{}, err
			}
		}
		if tuneIn && it.Input != "" {
			var rewind time.Duration
			it, rewind = tuneInSeek(it)
			// The tune-in (G2) split: whether this join paid ffmpeg's accurate seek.
			log.Info("packager hls: tune-in seek", "item", it.Label, "keyframe_indexed", it.KeyframeIndexed,
				"rewind_ms", rewind.Milliseconds())
		}
		tuneIn = false
		item := packager.Item{Label: it.Label, Duration: it.Remaining}
		if it.Input == "" {
			return item, nil
		}
		if record := it.RecordAiringServed; record != nil {
			item.Served = func() { record(ctx) }
		}
		// A CPU too slow for the source degrades the picture instead of refusing it (#1517): the
		// ledger picks the item's software rung (GPU families ignore it); with no ledger, the
		// unmeasured start (full quality up to 1080p SDR, keyframes-only for 4K or HDR).
		//
		// On a software host the rung then follows the item encoder's measured speed (#1517): one
		// RungMonitor per airing, bound to the lease so every step re-prices it. A step ends the
		// encoder at a fragment boundary; the packager asks again at its own clock, which resolves
		// the same airing at the position the channel reached, and it resumes here on the monitor's
		// rung instead of a fresh pick.
		itemOut := out
		// A premium lease keeps its class: it was priced for the channel's whole lineup.
		itemClass := media.ClassOf(it.Format)
		if key.format.IsPremium() {
			itemClass = media.ClassPremium4K
		}
		airing := it.Label + "\x00" + it.Input
		rung, resumed, stepped := ladder.resume(airing)
		switch {
		case resumed:
			itemOut.SoftwareRung = rung
		case lease != nil:
			lease.ReclassItem(ctx, itemClass) // a transcoding lease always moves
			itemOut.SoftwareRung = lease.SoftwareRung()
		default:
			itemOut.SoftwareRung = ffargs.StartRung(it.Format, ffargs.RungCost{})
		}
		var monitor *admission.RungMonitor
		switch {
		case host.Family != encode.FamilySoftware:
			ladder.begin("", nil)
		case resumed:
			monitor = ladder.current()
		case lease != nil:
			monitor = lease.NewRungMonitor(m.ladderCfg)
		default:
			cfg := m.ladderCfg
			cfg.Costs = ffargs.RungCostsFor(it.Format)
			monitor = admission.NewRungMonitor(itemOut.SoftwareRung, cfg)
		}
		if monitor != nil && !resumed {
			ladder.begin(airing, monitor)
		}
		if stepped {
			item.Wait = ladderResumeWait
		}
		// The channel's bug, programmes only (#1512): resolved once per item at this
		// packager's encoder and output size, so a retried Open reuses it.
		var wm *ffargs.Watermark
		if it.Watermark != nil {
			wm = it.Watermark(ctx, host.Encoder, out.Width, out.Height)
		}
		var subs *ItemSubtitles
		if it.Subtitles != nil {
			subs = it.Subtitles(host.Encoder)
		}
		// The frames the packager took from this item (0 until it reports, and never for an item whose
		// channel stopped): the cost sample's media.
		var delivered atomic.Int64
		item.Open = func(ctx context.Context, slot packager.Slot) (io.ReadCloser, error) {
			// A local file the server can't read fails here with its reason, which a failed start
			// names (#1938); ffmpeg would only exit without a frame.
			if filepath.IsAbs(it.Input) {
				f, err := os.Open(it.Input)
				if err != nil {
					return nil, fmt.Errorf("source unreadable: %w", err)
				}
				_ = f.Close()
			}
			// Each encoder reads a subtitle list written for its own seek, removed when it closes.
			burn, removeList := itemBurn(it, subs, log)
			pl, args, err := packagerItemArgs(host, itemOut, it, wm, burn, slot, faults.get(it.Input))
			if err != nil {
				removeList()
				return nil, err
			}
			if len(pl.Fallbacks) > 0 {
				log.Info("packager hls: item leaves the GPU", "item", it.Label, "fallbacks", strings.Join(pl.Fallbacks, "; "))
			}
			rc, err := startFragmentEncoder(ctx, m.ffmpeg, args, log.With("item", it.Label), func(decodeFault bool) {
				before := faults.get(it.Input)
				if faults.record(it.Input, pl, decodeFault) {
					if leftTheGPU(before, faults.get(it.Input), host) {
						m.observe(func(o SessionObserver) { o.PlayoutFallback("hardware_to_software") })
					}
					log.Warn("packager hls: item failed on the GPU; its next attempt demotes the failing stage",
						"item", it.Label, "decode_fault", decodeFault, "tonemapper", pl.Tonemapper)
				}
			}, func(cpu time.Duration) {
				// The ledger learns the class's real CPU cost from delivered items (#1520):
				// CPU over the media the item put on the timeline, not its slot, so an encoder
				// closed early cannot over-count.
				if frames := delivered.Load(); frames > 0 && itemOut.FPS > 0 {
					media := time.Duration(frames) * time.Second / time.Duration(itemOut.FPS)
					lease.ObserveCPU(itemClass, cpu, media)
				}
			}, ladder.watch(monitor, log, it.Label))
			if err != nil {
				removeList()
				return nil, err
			}
			return closeThen{rc, removeList}, nil
		}
		item.Faulted = it.Faulted
		item.Delivered = func(frames int64) {
			delivered.Store(frames)
			if frames > 0 && it.Healthy != nil {
				it.Healthy()
			}
		}
		return item, nil
	}
}

func (m *PackagerHLS) release(key packagedKey, c *packagedChannel) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.viewers--
	if c.viewers > 0 {
		return
	}
	c.idleSince = time.Now()
	if c.idle != nil {
		return
	}
	c.idle = time.AfterFunc(m.graceFor(key, c), func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if c.viewers == 0 && m.channels[key] == c {
			m.removeLocked(key, c)
		}
	})
}

func (m *PackagerHLS) removeLocked(key packagedKey, c *packagedChannel) {
	if m.channels[key] == c {
		delete(m.channels, key)
		m.speeds.Delete(key)
		m.observe(func(o SessionObserver) { o.PlayoutSessionActive(-1) })
		m.changed()
	}
	if c.idle != nil {
		c.idle.Stop()
	}
	c.cancel()
}

// AssetPath resolves `<format>-<file>`, the init segment or a media segment of one of a running
// channel's packagers.
func (m *PackagerHLS) AssetPath(channelID string, rel string) (string, bool) {
	class, file, ok := strings.Cut(rel, "-"+packager.InitName)
	if ok && file == "" {
		file = packager.InitName
	} else if i := strings.LastIndex(rel, "-seg"); i > 0 && strings.HasSuffix(rel, ".m4s") {
		class, file = rel[:i], rel[i+1:]
	} else {
		return "", false
	}
	if filepath.Base(file) != file {
		return "", false
	}
	m.mu.Lock()
	c := m.channels[packagedKey{channel: channelID, format: ffargs.FormatClass(class)}]
	m.mu.Unlock()
	if c == nil {
		return "", false
	}
	if file != packager.InitName {
		c.p.SegmentServed(file) // a viewer is receiving it: the item airs
	}
	return filepath.Join(c.dir, file), true
}

func (m *PackagerHLS) StopChannel(channelID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, c := range m.channels {
		if key.channel == channelID {
			m.removeLocked(key, c)
		}
	}
}

func (m *PackagerHLS) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, c := range m.channels {
		m.removeLocked(key, c)
	}
}

// mediaPlaylister is an hlsOrigin whose Tune answer is a master playlist: its variant playlists are
// live documents, rendered per request, not files.
type mediaPlaylister interface {
	acquireMediaPlaylist(ctx context.Context, channelID string, rel string, speculative bool) (hlsPlaylistLease, bool, error)
}

// hlsVariant is one EXT-X-STREAM-INF entry of a channel's master playlist.
type hlsVariant struct {
	uri                 string
	bandwidth, average  int // bits/s: the peak and the target, video plus audio
	codecs              string
	width, height, rate int
	videoRange          string // SDR or PQ
}

// variant describes a running format's media playlist from its output and its channel init.
func (c *packagedChannel) variant(class ffargs.FormatClass) hlsVariant {
	return variantOf(class, c.out, c.p.Init())
}

// variantOf describes a format's media playlist from its output and, once it has one, its channel
// init. A premium with no init yet names its predicted CODECS (PremiumCodecs), because a web player
// offers it only when it can decode that exact string.
func variantOf(class ffargs.FormatClass, o ffargs.OutputProfile, init []byte) hlsVariant {
	v := hlsVariant{
		uri:       string(class) + ".m3u8",
		bandwidth: (o.MaxKbps + o.AudioKbps) * 1000, average: (o.TargetKbps + o.AudioKbps) * 1000,
		codecs: packager.CodecsAttr(init),
		width:  o.Width, height: o.Height, rate: o.FPS, videoRange: "SDR",
	}
	if o.HDR {
		v.videoRange = "PQ"
	}
	if v.codecs == "" && o.Premium() {
		v.codecs = o.PremiumCodecs()
	}
	return v
}

// masterPlaylist names each variant's media playlist. CODECS is omitted when the init could not
// name every track, so a player probes instead of trusting a wrong string.
func masterPlaylist(vs []hlsVariant) []byte {
	var b bytes.Buffer
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-INDEPENDENT-SEGMENTS\n")
	for _, v := range vs {
		fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,AVERAGE-BANDWIDTH=%d", v.bandwidth, v.average)
		if v.codecs != "" {
			fmt.Fprintf(&b, ",CODECS=%q", v.codecs)
		}
		fmt.Fprintf(&b, ",RESOLUTION=%dx%d,FRAME-RATE=%.3f", v.width, v.height, float64(v.rate))
		if v.videoRange != "" {
			fmt.Fprintf(&b, ",VIDEO-RANGE=%s", v.videoRange)
		}
		fmt.Fprintf(&b, "\n%s\n", v.uri)
	}
	return b.Bytes()
}

// Stop ends every channel packager and removes the scratch root.
func (m *PackagerHLS) Stop() {
	if m.endLife != nil {
		m.endLife()
	}
	m.StopAll()
	_ = os.RemoveAll(m.root)
	if m.unlock != nil {
		m.unlock()
	}
}
