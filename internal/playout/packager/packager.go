// Package packager is the channel packager (#1512 phase 2): one long-lived, in-process stitcher per
// (channel, output format) that turns a sequence of per-item fMP4 encodes into one gapless channel
// timeline. It forwards each encoder fragment, patching mfhd/tfdt onto its own counters, trims the
// encoder's over-production at each slot end, fills a slot with a pre-encoded slate when the item
// is not producing in time, applies run-ahead back-pressure against the wall clock, and serves a
// live HLS window with a listing gate.
//
// The packager knows nothing about schedules, media servers or ffmpeg arguments: the caller supplies
// a Schedule (what airs at an instant, and how to open its encoder) and a SlateSource.
package packager

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Item is what airs from an instant: Duration is the time left in that airing, Open starts its
// encoder for the given slot and returns the encoder's fMP4 stream. Open's context is cancelled
// when the packager no longer wants the item (slot filled, deadline missed, shutdown).
type Item struct {
	Label    string
	Duration time.Duration
	Open     func(ctx context.Context, slot Slot) (io.ReadCloser, error)
	// Delivered, if set, receives the video frames the item put on the channel timeline, before its
	// reader is closed. It is not called for an item that never produced, or whose channel stopped
	// mid-item. An encoder's cost is its CPU over this media, not over its slot.
	Delivered func(frames int64)
	// Faulted, if set, receives why the item's encoder produced nothing: it could not be opened, or
	// it ended without a frame. It is called once per airing and never for an item that is merely
	// late, whose decoder configuration differs from the channel's, or whose channel stopped, since
	// those say nothing about the item's own bytes. It runs on the packager's goroutine, so it
	// must be quick.
	Faulted func(err error)
	// Served, if set, is called once when a viewer first receives a segment of this item
	// (SegmentServed, WaitSegment). An item that is encoded but never fetched, such as a neighbour
	// warm's, never calls it. It runs on the fetching goroutine, so it must be quick.
	Served func()
	// Wait, if set, is the least time the item gets to produce its first fragment: an item resumed
	// on a new rung after its encoder ran the timeline's lead down would otherwise miss a deadline
	// already past and slate, where a short hold keeps the picture.
	Wait time.Duration
}

// SourceEnd is implemented by an item stream that can tell a source that ran out (its encoder read
// the input to its end and exited cleanly) from one that was stopped or failed. A source that ran
// out before its slot filled has nothing more to give: asking the schedule again would reopen the
// same airing at its last frame, start an encoder that produces nothing, and slate anyway. The
// packager slates the rest of the slot instead, at most SlateRetry, so a file that ended long
// before its runtime (ffmpeg also exits 0 on a truncated or unreadable input) still rejoins as a
// failure would. Any other early end rejoins through the schedule at once.
type SourceEnd interface {
	// SourceEnded reports a clean end of input. It is asked once, after the stream's last
	// fragment and before the item's context is cancelled.
	SourceEnded() bool
}

// Slot is one item's place on the channel timeline, fixed before its encoder starts.
type Slot struct {
	// AirAt is the wall-clock instant the slot's first frame airs.
	AirAt time.Time
	// Offset is the slot's channel media time: the encoder's -output_ts_offset.
	Offset time.Duration
	// Frames and AudioFrames are exact; the encoder should over-ask and the packager trims.
	Frames, AudioFrames int64
}

// Schedule resolves what airs at an instant. An error or a non-positive Duration fills
// Config.SlateRetry of slate before the packager asks again.
type Schedule func(ctx context.Context, at time.Time) (Item, error)

// DefaultRunAhead is Config.RunAhead's default: how far the encoded timeline may lead the clock.
const DefaultRunAhead = 12 * time.Second

type Config struct {
	// FPS is the output frame rate; 90000 must divide by it (24, 25, 30, 50, 60).
	FPS int
	// Dir holds segment files. It must not be tmpfs: ~8 Mbit/s × the DVR window per channel.
	Dir string
	// URIPrefix is prepended to the playlist's URIs (EXT-X-MAP and segments), so the packagers of a
	// channel's formats share one flat asset namespace. Files in Dir keep their bare names.
	URIPrefix string
	// RunAhead bounds how far the encoded timeline may lead the wall clock (default 12 s).
	RunAhead time.Duration
	// ListAhead is the listing gate and HOLD-BACK: segments are listed only up to now + ListAhead
	// (default 6 s).
	ListAhead time.Duration
	// FirstManifest holds the first playlist until this much media is listable (default 4 s).
	FirstManifest time.Duration
	// DVR is the playlist window (default 15 min).
	DVR time.Duration
	// SlateLead is how long before air time an item must be producing (default 2 s).
	SlateLead time.Duration
	// FirstItemWait is the tune-in item's deadline, which has no run-ahead to spend (default 10 s).
	// The first manifest waits for a real item anyway (the slate never defines the init), so a
	// tune-in slate would only add a retry, a second resolution and a second encoder start.
	FirstItemWait time.Duration
	// SlateRetry is how much slate fills a failed schedule lookup (default 10 s).
	SlateRetry time.Duration
	// InitLookAhead is how far past a tune-in card the packager looks for the first item, whose init
	// the stream needs before its first manifest (default 5 min, longer than any break; #3960).
	InitLookAhead time.Duration
	// StartDeadline bounds the first manifest's wait from Run's start: past it, AwaitPlaylist fails
	// the start with ErrNoStart (default FirstItemWait + SlateRetry + FirstManifest: a tune-in item
	// that fails once still rejoins after its slate). An airing that never produces (a source that
	// can't be read) would otherwise hold every viewer's master until its request gave up (#1938).
	StartDeadline time.Duration
	// HDR10 is set for a premium HDR10 format: the served init and every segment carry its static
	// metadata. Nil for SDR formats.
	HDR10 *HDR10
	Log   *slog.Logger
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

func (c *Config) defaults() error {
	if c.FPS <= 0 || videoRate%c.FPS != 0 {
		return fmt.Errorf("packager: unsupported frame rate %d", c.FPS)
	}
	if c.Dir == "" {
		return errors.New("packager: no segment directory")
	}
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&c.RunAhead, DefaultRunAhead)
	def(&c.ListAhead, 6*time.Second)
	def(&c.FirstManifest, 4*time.Second)
	def(&c.DVR, 15*time.Minute)
	def(&c.SlateLead, 2*time.Second)
	def(&c.FirstItemWait, 10*time.Second)
	def(&c.SlateRetry, 10*time.Second)
	def(&c.InitLookAhead, 5*time.Minute)
	def(&c.StartDeadline, c.FirstItemWait+c.SlateRetry+c.FirstManifest)
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return nil
}

// Packager is one channel timeline at one output format.
type Packager struct {
	cfg      Config
	schedule Schedule
	slateSrc SlateSource
	slate    *Slate // owned by Run: loaded on the first slot that needs it
	frameDur int64

	// Timeline counters, owned by Run: the next video tick (90 kHz) and audio sample (48 kHz).
	v, a int64
	seq  uint32
	// airing is the item whose fragments are being appended, nil while the slate is. Owned by Run.
	airing *servedOnce

	mu       sync.Mutex
	epoch    time.Time // wall instant of media time 0
	init     []byte    // the channel init segment: the first producing encoder's ftyp+moov
	served   []byte    // init as served: with the HDR10 boxes for an HDR10 format, else init
	window   window
	changed  chan struct{} // closed and replaced on every change; the condition-wait primitive
	done     bool
	err      error
	lastFail error // the last airing that did not produce: why the start failed, if it does
	stats    Stats
	listSkew time.Duration // test seam: none in production

	readyOnce sync.Once // logs the first manifest's readiness (the end of G2)
	readyAt   time.Time // when the first manifest was ready; zero before
}

// Stats counts what the packager did, for logs and tests.
type Stats struct {
	Items, Slates, DecoderMismatch, ZeroFrame, Late, Trimmed int
}

func New(cfg Config, schedule Schedule, slate SlateSource) (*Packager, error) {
	if err := cfg.defaults(); err != nil {
		return nil, err
	}
	if schedule == nil || slate == nil {
		return nil, errors.New("packager: schedule and slate are required")
	}
	return &Packager{
		cfg: cfg, schedule: schedule, slateSrc: slate, frameDur: int64(videoRate / cfg.FPS),
		changed: make(chan struct{}),
	}, nil
}

// Run packages until ctx ends. The timeline's media time 0 airs at the instant Run starts.
func (p *Packager) Run(ctx context.Context) error {
	p.mu.Lock()
	p.epoch = p.cfg.Now()
	p.broadcastLocked() // a waiter's start deadline counts from here
	p.mu.Unlock()
	err := p.run(ctx)
	if ctx.Err() != nil {
		err = nil
	}
	p.mu.Lock()
	p.done, p.err = true, err
	p.broadcastLocked()
	p.mu.Unlock()
	return err
}

func (p *Packager) run(ctx context.Context) error {
	var lookAt time.Time // set when the last lookup's airing had no whole frame left
	tuneIn := true       // until the first slot airs: an item then gets FirstItemWait, not a lead
	probed := false      // probeInit runs at most once
	for ctx.Err() == nil {
		airAt := p.airAt(p.v)
		at := airAt
		if lookAt.After(at) {
			at = lookAt
		}
		lookAt = time.Time{}
		item, err := p.schedule(ctx, at)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil || item.Duration <= 0 {
			// A failed lookup slates for SlateRetry, then the schedule is asked again.
			p.cfg.Log.Warn("packager: nothing to air; slate", "at", airAt, "err", err)
			if err != nil {
				p.failed(err)
			}
			tuneIn = false
			if err := p.fillSlate(ctx, p.slotFor(airAt, p.cfg.SlateRetry)); err != nil {
				return err
			}
			continue
		}
		// The slot runs from the timeline to the airing's own end, so it takes in a remainder the last
		// lookup skipped. Measured from the lookup instead, two boundaries that each round down
		// leave more than half a frame between them, and the item reopens at its own end.
		left := at.Add(item.Duration).Sub(airAt)
		slot := p.slotFor(airAt, left)
		if slot.Frames <= 0 {
			// Less than half a frame of this airing is left: the previous slot's rounding already
			// covered it. Ask what airs at its end, on the same timeline position (a frame of slate
			// here was a black frame at every boundary whose rounding fell short). ⚠ A card slot too:
			// its slate would round to no frames, the timeline would not move, and the same instant
			// would be asked for forever (a break whose clips ran out, frozen on its last commercial).
			lookAt = at.Add(item.Duration)
			continue
		}
		if item.Open == nil {
			// Nothing playable (an empty lineup, a card slot) slates for that slot's length, at most
			// SlateRetry, so the schedule is asked again at most that late.
			tuneIn = false
			if !probed && p.encoderInit() == nil {
				probed = true
				p.probeInit(ctx, at.Add(item.Duration))
			}
			if err := p.fillSlate(ctx, p.slotFor(airAt, min(left, p.cfg.SlateRetry))); err != nil {
				return err
			}
			continue
		}
		// An item must be producing SlateLead before it airs. When the timeline leads by less than
		// that (a short first airing at tune-in), it may still use the time until it airs; at
		// tune-in, which has no lead at all, it gets FirstItemWait.
		now := p.cfg.Now()
		deadline := airAt.Add(-p.cfg.SlateLead)
		if tuneIn {
			deadline = now.Add(p.cfg.FirstItemWait)
		} else if deadline.Before(now) {
			deadline = airAt
		}
		if least := now.Add(item.Wait); deadline.Before(least) {
			deadline = least
		}
		tuneIn = false
		if err := p.airItem(ctx, item, slot, deadline); err != nil {
			return err
		}
	}
	return nil
}

// probeInit reads the channel init from the first item after a tune-in card, starting its encoder
// only until its first fragment (#3960). The first manifest needs a real item's init and the slate
// never defines it, while the card's slate may lead the clock by only RunAhead: a card with more left
// than RunAhead + StartDeadline failed the start. With the init read here, the card's slate makes the
// first manifest and airs as the card. The item opens again when it airs, and its init is checked
// like any item's. Further cards are passed over up to InitLookAhead; a probe that finds no item or
// gets no fragment by FirstItemWait leaves the start as it was.
func (p *Packager) probeInit(ctx context.Context, at time.Time) {
	for end := at.Add(p.cfg.InitLookAhead); at.Before(end); {
		item, err := p.schedule(ctx, at)
		if err != nil || item.Duration <= 0 || ctx.Err() != nil {
			return
		}
		if item.Open == nil {
			at = at.Add(item.Duration)
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, p.cfg.FirstItemWait)
		started := p.cfg.Now()
		rc, err := item.Open(pctx, p.slotFor(at, item.Duration))
		if err != nil {
			cancel()
			return
		}
		stream := readStream(pctx.Done(), rc)
		select {
		case _, ok := <-stream.frags:
			if ok && p.acceptInit(stream.init) {
				p.cfg.Log.Info("packager: init read from the item after a tune-in card", "item", item.Label,
					"airs_in_ms", at.Sub(started).Milliseconds(), "probe_ms", p.cfg.Now().Sub(started).Milliseconds())
			}
		case <-pctx.Done():
		}
		cancel() // before Close: the encoder was ended by the packager, not a failure
		_ = rc.Close()
		return
	}
}

func (p *Packager) airAt(v int64) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.epoch.Add(ticks(v))
}

func ticks(v int64) time.Duration { return time.Duration(v) * time.Second / videoRate }

// slotFor fixes a slot at the current counters. Audio frames are owed by the video end, rounded to
// the nearest AAC frame against what the timeline already holds, so every boundary stays within
// ±512 samples and audio never gaps.
func (p *Packager) slotFor(airAt time.Time, d time.Duration) Slot {
	n := int64(math.Round(d.Seconds() * float64(p.cfg.FPS)))
	return Slot{AirAt: airAt, Offset: ticks(p.v), Frames: n, AudioFrames: p.audioOwed(p.v + n*p.frameDur)}
}

// audioOwed is the AAC frames still owed when the video timeline reaches vEnd.
func (p *Packager) audioOwed(vEnd int64) int64 {
	return max((vEnd*audioRate/videoRate+aacFrame/2-p.a)/aacFrame, 0)
}

type encoderStream struct {
	init  []byte
	frags chan []byte
	err   error // valid once frags is closed
}

// readStream splits an encoder's fMP4 output into its init segment and moof+mdat fragments. The
// reader ends when rc does or when done closes: a consumer that stops reading (a bad fragment, a
// full slot) closes done, so the reader never parks on a full fragment channel.
func readStream(done <-chan struct{}, rc io.Reader) *encoderStream {
	s := &encoderStream{frags: make(chan []byte, 2)}
	go func() {
		defer close(s.frags)
		r := bufio.NewReaderSize(rc, 1<<16)
		var moof []byte
		for {
			typ, b, err := readBox(r)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					s.err = err
				}
				return
			}
			switch typ {
			case "ftyp", "moov":
				s.init = append(s.init, b...)
			case "moof":
				moof = b
			case "mdat":
				if moof == nil {
					s.err = fmt.Errorf("%w: mdat without moof", errBadBox)
					return
				}
				select {
				case s.frags <- append(moof, b...):
				case <-done:
					return
				}
				moof = nil
			}
		}
	}()
	return s
}

// airItem runs one item's encoder into its slot, or fills the slot with slate when the encoder is
// not producing by the deadline, ends without a frame, or disagrees with the channel's decoder
// configuration.
func (p *Packager) airItem(ctx context.Context, item Item, slot Slot, deadline time.Time) error {
	ictx, cancel := context.WithCancel(ctx)
	defer cancel()
	openAt := p.cfg.Now()
	rc, err := item.Open(ictx, slot)
	openedAt := p.cfg.Now()
	if err != nil {
		p.cfg.Log.Warn("packager: item did not open; slate", "item", item.Label, "err", err)
		p.failed(fmt.Errorf("%s did not open: %w", item.Label, err))
		if item.Faulted != nil && ctx.Err() == nil {
			item.Faulted(err)
		}
		return p.notReady(ctx, nil, slot)
	}
	defer func() { _ = rc.Close() }()
	stream := readStream(ictx.Done(), rc)

	timer := time.NewTimer(max(deadline.Sub(p.cfg.Now()), 0))
	defer timer.Stop()
	var frag []byte
	select {
	case <-ctx.Done():
		return nil
	case <-timer.C:
		select {
		case f, ok := <-stream.frags: // a fragment that arrived with the deadline still counts
			if ok {
				frag = f
				break
			}
			p.count(func(s *Stats) { s.ZeroFrame++ })
			p.failed(noFrame(item.Label, stream.err))
			if item.Faulted != nil && ctx.Err() == nil {
				item.Faulted(noFrame(item.Label, stream.err))
			}
			return p.notReady(ctx, rc, slot)
		default:
		}
		if frag != nil {
			break
		}
		p.count(func(s *Stats) { s.Late++ })
		p.cfg.Log.Warn("packager: item not producing by its deadline; slate", "item", item.Label)
		p.failed(fmt.Errorf("%s not producing by its deadline", item.Label))
		cancel()
		return p.notReady(ctx, rc, slot)
	case f, ok := <-stream.frags:
		if !ok {
			// A zero-frame EOF (a seek at or past the end, an encoder that exits 0 without a
			// frame) is "not ready", never an empty slot.
			p.count(func(s *Stats) { s.ZeroFrame++ })
			p.cfg.Log.Warn("packager: item ended without a frame; slate", "item", item.Label, "err", stream.err)
			p.failed(noFrame(item.Label, stream.err))
			if item.Faulted != nil && ctx.Err() == nil {
				item.Faulted(noFrame(item.Label, stream.err))
			}
			return p.notReady(ctx, rc, slot)
		}
		frag = f
	}
	if !p.acceptInit(stream.init) {
		p.count(func(s *Stats) { s.DecoderMismatch++ })
		p.cfg.Log.Error("packager: item's decoder configuration differs from the channel's; slate", "item", item.Label,
			"channel_stsd", fmt.Sprintf("%x", SampleDescriptions(p.encoderInit())), "item_stsd", fmt.Sprintf("%x", SampleDescriptions(stream.init)))
		p.failed(fmt.Errorf("%s's decoder configuration differs from the channel's", item.Label))
		cancel()
		return p.notReady(ctx, rc, slot)
	}
	if p.Stats().Items == 0 {
		// The tune-in (G2) split's encoder half, from Run's start: resolving the item (the
		// schedule), starting its encoder, and its first fragment.
		epoch := p.airAt(0)
		p.cfg.Log.Info("packager: first item producing", "item", item.Label,
			"resolve_ms", openAt.Sub(epoch).Milliseconds(), "spawn_ms", openedAt.Sub(openAt).Milliseconds(),
			"first_fragment_ms", p.cfg.Now().Sub(openedAt).Milliseconds())
	}
	p.count(func(s *Stats) { s.Items++ })
	if item.Served != nil {
		p.airing = &servedOnce{fn: item.Served}
	}

	var nv, na int64
	first := true
	drained := false // the stream closed on its own: its reader is done, so its end and stream.err can be read
	for ; frag != nil; first = false {
		keep := map[uint32]int64{videoTrack: slot.Frames - nv, audioTrack: slot.AudioFrames - na}
		c, err := p.forward(ctx, frag, first, keep)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			p.cfg.Log.Error("packager: bad fragment; ending item", "item", item.Label, "err", err)
			break
		}
		nv += c[videoTrack]
		na += c[audioTrack]
		if nv >= slot.Frames {
			break // slot full: stop the encoder's margin and start the next item now
		}
		f, ok := <-stream.frags
		if !ok {
			drained = true
			break
		}
		frag = f
	}
	p.airing = nil // whatever slates the rest of the slot is not this item
	if item.Delivered != nil && ctx.Err() == nil {
		item.Delivered(nv) // before the encoder is stopped and reaped
	}
	// A source shorter than its slot (a commercial whose audio runs past its picture, a file
	// shorter than its listed runtime) ends with the slot unfilled. Asked before cancel, which
	// would stop an encoder still finishing.
	ranOut := false
	if end, ok := rc.(SourceEnd); ok && drained && nv < slot.Frames && stream.err == nil && ctx.Err() == nil {
		ranOut = end.SourceEnded()
	}
	cancel()
	if drained && nv < slot.Frames && stream.err != nil && ctx.Err() == nil {
		p.cfg.Log.Warn("packager: item ended early", "item", item.Label, "frames", nv, "want", slot.Frames, "err", stream.err)
	}
	if ranOut {
		left := min(time.Duration(slot.Frames-nv)*time.Second/time.Duration(p.cfg.FPS), p.cfg.SlateRetry)
		p.cfg.Log.Info("packager: item's source ended before its slot; slate", "item", item.Label, "frames", nv,
			"want", slot.Frames, "slate_ms", left.Milliseconds())
		return p.fillSlate(ctx, p.slotFor(p.airAt(p.v), left))
	}
	return nil
}

// failed records why an airing did not produce, for a start that fails (ErrNoStart).
func (p *Packager) failed(err error) {
	p.mu.Lock()
	p.lastFail = err
	p.mu.Unlock()
}

func noFrame(label string, err error) error {
	if err == nil {
		return fmt.Errorf("%s ended without a frame", label)
	}
	return fmt.Errorf("%s ended without a frame: %w", label, err)
}

// notReady handles an item that is not producing: it reaps the encoder (so its failure is logged
// and no process lingers) and slates the item's slot, but for at most SlateRetry. The schedule is
// then asked again, so a programme whose encoder was slow or failed once rejoins in progress at
// the right offset instead of losing its whole slot; a commercial no longer than SlateRetry is
// slated whole.
func (p *Packager) notReady(ctx context.Context, rc io.Closer, slot Slot) error {
	if rc != nil {
		_ = rc.Close()
	}
	d := min(time.Duration(slot.Frames)*time.Second/time.Duration(p.cfg.FPS), p.cfg.SlateRetry)
	return p.fillSlate(ctx, p.slotFor(slot.AirAt, d))
}

// acceptInit makes the first producing item's init the channel's, and admits a later item only if
// its sample descriptions match byte for byte. Only an item defines the init, never the slate: the
// slate is encoded by the channel's own pipeline, so it matches (a tune-in slate already in the
// window is checked here).
func (p *Packager) acceptInit(init []byte) bool {
	p.mu.Lock()
	if p.init != nil {
		defer p.mu.Unlock()
		return SameDecoderConfig(p.init, init)
	}
	if len(SampleDescriptions(init)) == 0 {
		p.mu.Unlock()
		return false
	}
	// An HDR10 format serves the static boxes; decoder comparisons keep reading the encoder's own
	// init, which every later item's matches.
	served := init
	if p.cfg.HDR10 != nil {
		var err error
		if served, err = p.cfg.HDR10.init(init); err != nil {
			p.mu.Unlock()
			p.cfg.Log.Error("packager: HDR10 init", "err", err)
			return false
		}
	}
	p.init, p.served = init, served
	slated := p.stats.Slates > 0
	p.mu.Unlock()
	if err := os.WriteFile(filepath.Join(p.cfg.Dir, InitName), served, 0o600); err != nil {
		p.cfg.Log.Error("packager: write init", "err", err)
	}
	if slated && !SameDecoderConfig(init, p.slate.init) {
		p.slateMismatch()
	}
	return true
}

// slateMismatch reports a slate the channel's decoders cannot play: a defect in how the slate was
// encoded, since it runs through the channel's own pipeline.
func (p *Packager) slateMismatch() {
	p.count(func(s *Stats) { s.DecoderMismatch++ })
	p.cfg.Log.Error("packager: slate's decoder configuration differs from the channel's",
		"channel_stsd", fmt.Sprintf("%x", SampleDescriptions(p.encoderInit())), "slate_stsd", fmt.Sprintf("%x", SampleDescriptions(p.slate.init)))
}

// encoderInit is the channel init as the first item's encoder wrote it: what every later item's and
// the slate's decoder configuration is compared against.
func (p *Packager) encoderInit() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.init
}

// forward stamps one encoder fragment onto the timeline, trimming to keep, and appends it.
func (p *Packager) forward(ctx context.Context, frag []byte, first bool, keep map[uint32]int64) (map[uint32]int64, error) {
	base := map[uint32]uint64{videoTrack: uint64(p.v), audioTrack: uint64(p.a)}
	c, err := patchFragment(frag, p.seq, base)
	if err != nil {
		return nil, err
	}
	primed := int64(0)
	if first {
		primed = 1
	}
	out := frag
	if first || c[videoTrack] > keep[videoTrack] || c[audioTrack]-primed > keep[audioTrack] {
		if !first {
			p.count(func(s *Stats) { s.Trimmed++ })
		}
		if out, c, err = rewriteFragment(frag, p.seq, base, first, uint32(p.frameDur), keep); err != nil {
			return nil, err
		}
	}
	return c, p.appendSegment(ctx, out, c)
}

// appendSegment writes a stamped fragment as the next segment, advances the counters, publishes it
// and then holds the caller while the timeline leads the wall clock by more than RunAhead.
func (p *Packager) appendSegment(ctx context.Context, b []byte, c map[uint32]int64) error {
	if c[videoTrack] <= 0 {
		return nil // an all-trimmed fragment carries nothing to list
	}
	if p.cfg.HDR10 != nil { // item and slate segments alike
		var err error
		if b, err = p.cfg.HDR10.fragment(b); err != nil {
			return fmt.Errorf("packager: HDR10 segment: %w", err)
		}
	}
	name := segmentName(p.seq)
	if err := os.WriteFile(filepath.Join(p.cfg.Dir, name), b, 0o600); err != nil {
		return fmt.Errorf("packager: write segment: %w", err)
	}
	seg := segment{seq: p.seq, name: name, start: p.v, dur: c[videoTrack] * p.frameDur, served: p.airing}
	p.seq++
	p.v += seg.dur
	p.a += c[audioTrack] * aacFrame

	p.mu.Lock()
	for _, gone := range p.window.push(seg, p.v-int64(p.cfg.DVR.Seconds()*videoRate)) {
		_ = os.Remove(filepath.Join(p.cfg.Dir, gone.name))
	}
	p.broadcastLocked()
	p.mu.Unlock()

	lead := p.airAt(p.v).Sub(p.cfg.Now()) - p.cfg.RunAhead
	if lead <= 0 {
		return nil
	}
	t := time.NewTimer(lead)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
	return nil
}

func (p *Packager) count(f func(*Stats)) {
	p.mu.Lock()
	f(&p.stats)
	p.mu.Unlock()
}

func (p *Packager) broadcastLocked() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// Stats returns a snapshot of the counters.
func (p *Packager) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

// ErrStopped means the packager ended before its first playlist was ready.
var ErrStopped = errors.New("packager: stopped")

// ErrNoStart means no item produced a first manifest by Config.StartDeadline. It wraps the last
// item's failure when there was one.
var ErrNoStart = errors.New("packager: nothing on air by the start deadline")

// AwaitPlaylist waits until the first manifest condition holds: at least FirstManifest of media is
// listable under the listing gate. It is a condition wait on the packager, not a file poll. Past
// Config.StartDeadline from Run's start it fails with ErrNoStart.
func (p *Packager) AwaitPlaylist(ctx context.Context) error {
	for {
		p.mu.Lock()
		now := p.cfg.Now()
		ready := p.init != nil && p.window.listableTicks(p.listEdgeLocked(now)) >= int64(p.cfg.FirstManifest.Seconds()*videoRate)
		done, err, changed := p.done, p.err, p.changed
		started, lastFail := !p.epoch.IsZero(), p.lastFail
		left := p.epoch.Add(p.cfg.StartDeadline).Sub(now)
		p.mu.Unlock()
		if !ready && !done && started && left <= 0 {
			if lastFail != nil {
				return fmt.Errorf("%w (%s): %w", ErrNoStart, p.cfg.StartDeadline, lastFail)
			}
			return fmt.Errorf("%w (%s)", ErrNoStart, p.cfg.StartDeadline)
		}
		switch {
		case ready:
			p.readyOnce.Do(func() {
				p.mu.Lock()
				p.readyAt = now
				p.mu.Unlock()
				p.cfg.Log.Info("packager: first manifest ready", "since_start_ms", now.Sub(p.airAt(0)).Milliseconds())
			})
			return nil
		case done && err != nil:
			return err
		case done:
			return ErrStopped
		}
		var expire <-chan time.Time // nil until Run starts the deadline's clock
		var timer *time.Timer
		if started {
			timer = time.NewTimer(left)
			expire = timer.C
		}
		select {
		case <-ctx.Done():
		case <-changed:
		case <-expire:
		}
		if timer != nil {
			timer.Stop()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// listEdgeLocked is the listing gate in media ticks: the channel time of now + ListAhead.
func (p *Packager) listEdgeLocked(now time.Time) int64 {
	return int64((now.Sub(p.epoch) + p.cfg.ListAhead + p.listSkew).Seconds() * videoRate)
}

// Playlist renders the live media playlist as of now.
func (p *Packager) Playlist() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.window.render(playlistView{
		edge: p.listEdgeLocked(p.cfg.Now()), epoch: p.epoch, holdBack: p.cfg.ListAhead, prefix: p.cfg.URIPrefix,
	})
}

// ErrSegmentGone means a reader fell behind the DVR window.
var ErrSegmentGone = errors.New("packager: segment left the window")

// LiveSeq is the segment airing at the wall clock now, where a tuner joins (the oldest listed one
// if the timeline is behind). Call it after AwaitPlaylist.
func (p *Packager) LiveSeq() uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := int64(p.cfg.Now().Sub(p.epoch).Seconds() * videoRate)
	segs := p.window.segs
	for _, s := range segs {
		if s.start+s.dur > now {
			return s.seq
		}
	}
	if len(segs) > 0 {
		return segs[len(segs)-1].seq
	}
	return 0
}

// WaitSegment returns segment seq once the listing gate lists it, so a reader that follows the
// sequence is paced as a player is: at most ListAhead ahead of the wall clock.
func (p *Packager) WaitSegment(ctx context.Context, seq uint32) ([]byte, error) {
	for {
		p.mu.Lock()
		listed := p.window.listable(p.listEdgeLocked(p.cfg.Now()))
		var name string
		var served *servedOnce
		switch {
		case len(p.window.segs) > 0 && seq < p.window.segs[0].seq:
			p.mu.Unlock()
			return nil, ErrSegmentGone
		case len(listed) > 0 && seq <= listed[len(listed)-1].seq:
			seg := listed[seq-listed[0].seq]
			name, served = seg.name, seg.served
		}
		done, err, changed := p.done, p.err, p.changed
		p.mu.Unlock()
		if name != "" {
			served.fire()
			return os.ReadFile(filepath.Join(p.cfg.Dir, name))
		}
		if done {
			return nil, errors.Join(ErrStopped, err)
		}
		// The gate moves with the clock as well as with new segments.
		t := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-changed:
		case <-t.C:
		}
		t.Stop()
	}
}

// SegmentServed records that a viewer is receiving the named segment file (an HLS media segment
// fetch): the first fetch of any segment of an item calls the item's Served. A name that is not a
// segment of the window, the init segment and slate segments call nothing.
func (p *Packager) SegmentServed(name string) {
	p.mu.Lock()
	var served *servedOnce
	for _, s := range p.window.segs {
		if s.name == name {
			served = s.served
			break
		}
	}
	p.mu.Unlock()
	served.fire()
}

// Init returns the channel init segment as served, or nil before the first item produced.
func (p *Packager) Init() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.served
}

// Lead is how far the encoded timeline runs ahead of now: the run-ahead, or, negative, how far the
// channel has fallen behind the wall clock. It is zero before the first segment.
func (p *Packager) Lead(now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.window.segs) == 0 {
		return 0
	}
	last := p.window.segs[len(p.window.segs)-1]
	return p.epoch.Add(ticks(last.start + last.dur)).Sub(now)
}

// ReadyAt is when the first manifest became ready (the end of the tune-in), or zero before.
func (p *Packager) ReadyAt() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.readyAt
}

// Newest names the newest listed segment file in Dir and when it airs; ok is false before any.
func (p *Packager) Newest(now time.Time) (name string, at time.Time, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	edge := p.listEdgeLocked(now)
	for i := len(p.window.segs) - 1; i >= 0; i-- {
		if s := p.window.segs[i]; s.start+s.dur <= edge {
			return s.name, p.epoch.Add(ticks(s.start)), true
		}
	}
	return "", time.Time{}, false
}
