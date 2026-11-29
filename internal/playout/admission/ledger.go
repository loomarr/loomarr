// Package admission decides what a host can encode at once: the resource budget and its leases,
// the measured and host-derived capacity limits, and the speed monitor that steps a heavy item down
// the software ladder. It imports only the media vocabulary, so a package can use the ledger without
// importing the engine.
package admission

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/loomarr/loomarr/internal/playout/media"
)

// ResourceBudget is playout's one admission ledger (#1512 G5, #1505): a session attach and a
// programme start consult the same leases, so "does another encode fit" has one answer. Capacity is
// min(GPU throughput at 1.2x per stream, CPU allowance over measured CPU per stream, encoder
// sessions), evaluated per stream class and rung. A copy costs no encoder and is always admitted,
// so a channel watched at two plans (baseline transcode + HEVC copy) costs one stream.
//
// Refusing is deliberate. Admitting an N+1th transcode that makes all N stutter is worse than
// declining it; and a watched session is never evicted to make room (the bound viewra lacked).
// Idle work is: a viewer's tune on a full host first stops neighbour warms, sessions lingering in
// their grace and unfetched premium variants (PackagerHLS.admit, #1780), and only then is refused.
//
// The ledger is the only count. A hardware transcode also passes the host-memory gate (memory),
// but no second, rung-0 slot count sits behind the ledger: it could refuse what the ledger
// admitted at a dropped rung (#1562, the #1505 class).
type ResourceBudget struct {
	facts  func() BudgetFacts
	memory *hostMemory

	mu     sync.Mutex
	leases map[*Lease]struct{}

	log *slog.Logger
	// refined holds live corrections of measured CPU costs (ObserveCPU), under its own lock so a
	// facts read never nests inside mu.
	rmu     sync.Mutex
	refined map[CostKey]refinement

	// background is the work to interrupt when a live transcode is admitted (BackgroundContext),
	// under mu.
	background map[*byte]context.CancelCauseFunc
	// media is filler media work (MediaWorkContext): interrupted only when an admission leaves
	// playout tight.
	media map[*byte]context.CancelCauseFunc
}

// ErrYielded is the cause of a background context that ended because live playback started.
var ErrYielded = errors.New("playout: background work yielded to live playback")

// idlePoll is how often WaitIdle rechecks the ledger. Resuming background work is not urgent.
const idlePoll = 100 * time.Millisecond

// BackgroundContext derives a context for low-priority work (the boot capacity probe) that ends with
// cause ErrYielded the moment a live transcode is reserved, inside Reserve, so the tune never waits
// on it. While a live transcode already runs, the context is born yielded.
func (b *ResourceBudget) BackgroundContext(ctx context.Context) (context.Context, context.CancelFunc) {
	bctx, cancel := context.WithCancelCause(ctx)
	key := new(byte)
	b.mu.Lock()
	if b.transcodingLocked() {
		b.mu.Unlock()
		cancel(ErrYielded)
		return bctx, func() {}
	}
	if b.background == nil {
		b.background = map[*byte]context.CancelCauseFunc{}
	}
	b.background[key] = cancel
	b.mu.Unlock()
	return bctx, func() {
		b.mu.Lock()
		delete(b.background, key)
		b.mu.Unlock()
		cancel(context.Canceled)
	}
}

// WaitIdle blocks until no live transcode holds a lease, or ctx ends.
func (b *ResourceBudget) WaitIdle(ctx context.Context) error {
	tick := time.NewTicker(idlePoll)
	defer tick.Stop()
	for b.PlaybackNeedsHeadroom() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	return nil
}

// yieldLocked interrupts all background work: a live transcode was just admitted.
func (b *ResourceBudget) yieldLocked() {
	for key, cancel := range b.background {
		cancel(ErrYielded)
		delete(b.background, key)
	}
}

func (b *ResourceBudget) transcodingLocked() bool {
	for l := range b.leases {
		if l.class != media.ClassCopy {
			return true
		}
	}
	return false
}

// WithLog logs live cost refinements. Call before the budget is shared.
func (b *ResourceBudget) WithLog(log *slog.Logger) *ResourceBudget {
	b.log = log
	return b
}

// NewResourceBudget creates the ledger. facts is called on every decision and must be cheap.
func NewResourceBudget(facts func() BudgetFacts) *ResourceBudget {
	if facts == nil {
		facts = func() BudgetFacts { return BudgetFacts{} }
	}
	return &ResourceBudget{facts: facts, leases: map[*Lease]struct{}{}}
}

// WithMemoryGate bounds hardware transcode admission by host memory. Call before the budget is
// shared.
func (b *ResourceBudget) WithMemoryGate(gate MemoryGate) *ResourceBudget {
	b.memory = &hostMemory{gate: gate}
	return b
}

// AdmitRequest asks for one stream.
type AdmitRequest struct {
	Class media.StreamClass
	// NoRungDrop admits only at the first rung. Real demand sets it while idle warm work is still
	// reclaimable: a viewer beats a speculative pre-warm before it gives up picture quality.
	NoRungDrop bool
}

// Capacity is how many 1080p SDR streams fit an idle host at the top rung (0 = unmeasured).
func (b *ResourceBudget) Capacity() int {
	f := b.currentFacts()
	return f.capacity(media.ClassSDR, f.rungHeight(0))
}

// Admit admits one stream at the best rung that fits, or returns ErrAtCapacity. It is Reserve then
// Hold; callers that must reserve under their own lock call the two separately.
func (b *ResourceBudget) Admit(ctx context.Context, req AdmitRequest) (*Lease, error) {
	l, err := b.Reserve(req)
	if err != nil {
		return nil, err
	}
	if !l.Hold(ctx) {
		l.Release()
		return nil, ErrAtCapacity
	}
	return l, nil
}

// Reserve books one stream in the ledger at the best rung that fits (a new session drops a rung
// before it is refused), or returns ErrAtCapacity. It never blocks.
func (b *ResourceBudget) Reserve(req AdmitRequest) (*Lease, error) {
	facts := b.currentFacts()
	b.mu.Lock()
	defer b.mu.Unlock()
	rung, d, sw, ok := b.placeLocked(facts, req)
	if !ok {
		return nil, ErrAtCapacity
	}
	l := &Lease{b: b, rung: rung, software: sw, class: req.Class, demand: d}
	b.leases[l] = struct{}{}
	if req.Class != media.ClassCopy {
		b.yieldLocked()
		b.yieldMediaLocked(facts)
	}
	return l, nil
}

// Fits reports whether req would be admitted now, without booking it or pausing background work.
func (b *ResourceBudget) Fits(req AdmitRequest) bool {
	facts := b.currentFacts()
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _, _, ok := b.placeLocked(facts, req)
	return ok
}

// placeLocked is the best output rung and software rung at which req fits the ledger.
func (b *ResourceBudget) placeLocked(facts BudgetFacts, req AdmitRequest) (int, demand, SoftwareRung, bool) {
	first := min(max(facts.FirstRung, 0), max(len(facts.Rungs)-1, 0))
	last := max(len(facts.Rungs), 1)
	if req.NoRungDrop {
		last = first + 1
	}
	for rung := first; rung < last; rung++ {
		if d, sw, ok := b.pickLocked(facts, req.Class, rung, nil, req.NoRungDrop); ok {
			return rung, d, sw, true
		}
	}
	return 0, demand{}, RungFull, false
}

// PlaybackNeedsHeadroom reports whether any live transcode is running, so capped background work
// (filler, preparation) yields to playback (filler.PlaybackHeadroom, #1514).
func (b *ResourceBudget) PlaybackNeedsHeadroom() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.transcodingLocked()
}

// Sessions is how many playout sessions hold a lease, copies included. It reads only the ledger,
// so a caller may ask before every unit of background work.
func (b *ResourceBudget) Sessions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.useLocked(nil).Sessions
}

// PlaybackBusy is filler.PlaybackHeadroom (#1514): background media work waits while live playout
// is near its measured capacity. A copy holds no encoder and costs almost no CPU, so it does not
// count. See tightLocked for what "near" means.
func (b *ResourceBudget) PlaybackBusy() (bool, string) {
	facts := b.currentFacts()
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tightLocked(facts)
}

// tightLocked reports whether live playout leaves too little room for background media work: room
// for two more streams like the ones running, one for the media work itself and one for the next
// viewer to tune in. Waiting while ANY stream ran starved filler for weeks on a household that
// watches all day (one had 16 clips queued for over two weeks). An install whose capacity was
// never measured has nothing to judge room by, so it keeps that rule: busy while anything transcodes.
func (b *ResourceBudget) tightLocked(f BudgetFacts) (bool, string) {
	use := b.useLocked(nil)
	if use.Transcodes == 0 {
		return false, ""
	}
	n := float64(use.Transcodes)
	measured := false
	limit := f.SessionLimit
	if f.OperatorCap > 0 && (limit == 0 || f.OperatorCap < limit) {
		limit = f.OperatorCap
	}
	if limit > 0 {
		measured = true
		if use.Transcodes+2 > limit {
			return true, fmt.Sprintf("live playout uses %d of %d encoders", use.Transcodes, limit)
		}
	}
	if use.GPUShare > 0 {
		measured = true
		if use.GPUShare*(n+2)/n > 1+capacityEpsilon {
			return true, fmt.Sprintf("live playout uses %.0f%% of the GPU", use.GPUShare*100)
		}
	}
	if f.CPUAllowance > 0 && use.CPUCores > 0 {
		measured = true
		if use.CPUCores*(n+2)/n > f.CPUAllowance+capacityEpsilon {
			return true, fmt.Sprintf("live playout uses %.1f of %.1f CPU cores", use.CPUCores, f.CPUAllowance)
		}
	}
	if !measured {
		return true, fmt.Sprintf("live playout is transcoding %d stream(s) and its capacity is unmeasured", use.Transcodes)
	}
	return false, ""
}

// MediaWorkContext derives the context filler media work runs under (filler.PlaybackHeadroom,
// #2121). Unlike BackgroundContext it ends only when a live transcode is admitted AND playout is
// then tight, so a second viewer on a roomy GPU does not cut a short filler encode. It is born
// ended while playout is already tight, unless the work is overdue: work held back past its bound
// starts anyway, and still yields to the next admission that leaves no room.
func (b *ResourceBudget) MediaWorkContext(ctx context.Context, overdue bool) (context.Context, context.CancelFunc) {
	facts := b.currentFacts()
	bctx, cancel := context.WithCancelCause(ctx)
	key := new(byte)
	b.mu.Lock()
	if tight, _ := b.tightLocked(facts); tight && !overdue {
		b.mu.Unlock()
		cancel(ErrYielded)
		return bctx, func() {}
	}
	if b.media == nil {
		b.media = map[*byte]context.CancelCauseFunc{}
	}
	b.media[key] = cancel
	b.mu.Unlock()
	return bctx, func() {
		b.mu.Lock()
		delete(b.media, key)
		b.mu.Unlock()
		cancel(context.Canceled)
	}
}

// yieldMediaLocked interrupts filler media work when a live transcode was just admitted and
// playout is now tight.
func (b *ResourceBudget) yieldMediaLocked(f BudgetFacts) {
	if tight, _ := b.tightLocked(f); !tight {
		return
	}
	for key, cancel := range b.media {
		cancel(ErrYielded)
		delete(b.media, key)
	}
}

func (b *ResourceBudget) fitsLocked(facts BudgetFacts, d demand, except *Lease) bool {
	if !d.session {
		return true // a copy costs no encoder
	}
	use := b.useLocked(except)
	if facts.OperatorCap > 0 && use.Transcodes+1 > facts.OperatorCap {
		return false
	}
	if facts.SessionLimit > 0 && use.Transcodes+1 > facts.SessionLimit {
		return false
	}
	if facts.Costs == nil {
		// Legacy whole-stream units: d.gpu is 1/MeasuredCapacity (0 when unmeasured).
		return use.GPUShare+d.gpu <= 1+capacityEpsilon
	}
	if facts.Hardware && use.GPUShare+d.gpu > 1+capacityEpsilon {
		return false
	}
	return facts.CPUAllowance <= 0 || use.CPUCores+d.cpu <= facts.CPUAllowance+capacityEpsilon
}

// BudgetUsage is what the live leases hold against the host's limits, as admission logs report it.
type BudgetUsage struct {
	Use          BudgetUse
	CPUAllowance float64 // 0 = none
	EncoderLimit int     // the tighter of the session limit and the operator cap; 0 = none
}

// Usage reports the ledger's use against its limits.
func (b *ResourceBudget) Usage() BudgetUsage {
	f := b.currentFacts()
	b.mu.Lock()
	use := b.useLocked(nil)
	b.mu.Unlock()
	limit := f.SessionLimit
	if f.OperatorCap > 0 && (limit == 0 || f.OperatorCap < limit) {
		limit = f.OperatorCap
	}
	return BudgetUsage{Use: use, CPUAllowance: f.CPUAllowance, EncoderLimit: limit}
}

// LogValue renders each term as used/total, "-" for a term with no limit. The GPU term is a share
// of the measured whole.
func (u BudgetUsage) LogValue() slog.Value {
	encoders, cpu := "-", "-"
	if u.EncoderLimit > 0 {
		encoders = fmt.Sprint(u.EncoderLimit)
	}
	if u.CPUAllowance > 0 {
		cpu = fmt.Sprintf("%.2f", u.CPUAllowance)
	}
	return slog.GroupValue(
		slog.String("encoders", fmt.Sprintf("%d/%s", u.Use.Transcodes, encoders)),
		slog.String("gpu", fmt.Sprintf("%.2f/1", u.Use.GPUShare)),
		slog.String("cpu", fmt.Sprintf("%.2f/%s", u.Use.CPUCores, cpu)),
	)
}

// BudgetUse is what the live leases hold.
type BudgetUse struct {
	Sessions   int     `json:"sessions" doc:"Admitted sessions, copies included"`
	Transcodes int     `json:"transcodes" doc:"Sessions holding an encoder"`
	GPUShare   float64 `json:"gpuShare" doc:"Fraction of measured GPU throughput in use (1 = full)"`
	CPUCores   float64 `json:"cpuCores" doc:"Measured CPU cores the admitted streams use"`
}

func (b *ResourceBudget) useLocked(except *Lease) BudgetUse {
	var u BudgetUse
	for l := range b.leases {
		if l == except {
			continue
		}
		u.Sessions++
		if l.demand.session {
			u.Transcodes++
		}
		u.GPUShare += l.demand.gpu
		u.CPUCores += l.demand.cpu
	}
	return u
}

// pickLocked is the best software rung at output rung whose demand fits the ledger (except the
// lease being moved). On a software host only keyframes-only not fitting refuses.
func (b *ResourceBudget) pickLocked(
	facts BudgetFacts, class media.StreamClass, rung int, except *Lease, noDrop bool,
) (demand, SoftwareRung, bool) {
	for _, sw := range facts.softwareRungs(class, noDrop) {
		if d, ok := facts.demandAt(class, facts.rungHeight(rung), sw); ok && b.fitsLocked(facts, d, except) {
			return d, sw, true
		}
	}
	return demand{}, RungFull, false
}

// ClassBudget is one class's measured cost and capacity at the top rung.
type ClassBudget struct {
	Measured bool    `json:"measured" doc:"Whether this host measured the class"`
	Speed    float64 `json:"speed" doc:"Measured realtime multiple of one stream alone"`
	CPUCores float64 `json:"cpuCores" doc:"Measured CPU cores one stream uses at 1x"`
	Units    float64 `json:"units" doc:"Cost relative to one 1080p SDR stream"`
	Capacity int     `json:"capacity" doc:"Streams of this class that fit an idle host (0 = none or unbounded)"`
}

// BudgetSnapshot is the ledger as GET /v1/playout/status reports it.
type BudgetSnapshot struct {
	Hardware     bool                              `json:"hardware"`
	CPUAllowance float64                           `json:"cpuAllowance" doc:"Cores playout may use"`
	CPUSource    string                            `json:"cpuSource,omitempty" doc:"cgroup-v2 | cgroup-v1 | cpu-count"`
	SessionLimit int                               `json:"sessionLimit" doc:"Encoder session limit (0 = none known)"`
	OperatorCap  int                               `json:"operatorCap" doc:"playout.max_channels (0 = none)"`
	Classes      map[media.StreamClass]ClassBudget `json:"classes"`
	InUse        BudgetUse                         `json:"inUse"`
}

// Snapshot reports the capacity terms, per-class costs and what is in use.
func (b *ResourceBudget) Snapshot() BudgetSnapshot {
	f := b.currentFacts()
	b.mu.Lock()
	use := b.useLocked(nil)
	b.mu.Unlock()
	s := BudgetSnapshot{
		Hardware: f.Hardware, CPUAllowance: f.CPUAllowance, CPUSource: f.CPUSource,
		SessionLimit: f.SessionLimit, OperatorCap: f.OperatorCap,
		Classes: map[media.StreamClass]ClassBudget{}, InUse: use,
	}
	top := f.rungHeight(0)
	base := float64(f.capacity(media.ClassSDR, top))
	for _, class := range append(media.TranscodeClasses, media.ClassPremium4K) {
		c, measured := f.cost(class, top)
		cb := ClassBudget{Measured: measured, Speed: c.Speed, CPUCores: c.CPUCores, Capacity: f.capacity(class, top)}
		if cb.Capacity > 0 && base > 0 {
			cb.Units = math.Round(base/float64(cb.Capacity)*100) / 100
		}
		s.Classes[class] = cb
	}
	return s
}
