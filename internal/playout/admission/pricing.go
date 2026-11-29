package admission

import (
	"math"
	"time"

	"github.com/loomarr/loomarr/internal/playout/media"
)

// MinStreamSpeed is the realtime multiple every admitted stream must keep (phase 0: 1.2x). A stream
// class measured at speed S alone therefore uses 1.2/S of the GPU's throughput.
const MinStreamSpeed = 1.2

// capacityEpsilon absorbs float error when a whole number of streams exactly fills a limit.
const capacityEpsilon = 1e-9

// CostKey is one measured cell: a stream class encoded at one output height (a ladder rung).
type CostKey struct {
	Class  media.StreamClass
	Height int
	// Curve is the tone curve an HDR cell was measured with; empty for SDR classes, and Hable for
	// an HDR cell stored before curves were keyed.
	Curve media.ToneCurve
}

// HDR cost depends on the tone curve (playout.tone_curve, #1516): on Intel the libplacebo curves
// (bt2390, bt2446a, spline) take a CPU hop of ~0.25 cores per stream that the OpenCL ones (hable,
// mobius, reinhard, ~0.1) do not, so HDR costs are keyed by curve and capacity follows the
// operator's choice. An HDR cell stored without a curve was measured with Hable.

// ToneCurveSource reports the curve the live chain maps with right now.
type ToneCurveSource interface{ ToneCurve() media.ToneCurve }

// curve is the tone curve of an HDR cell ("" for other classes).
func (k CostKey) curve() media.ToneCurve {
	switch {
	case k.Class != media.ClassHDR4K:
		return ""
	case k.Curve == "":
		return media.ToneCurveHable
	default:
		return k.Curve
	}
}

// HDRKey is the cost key of class at height when HDR maps with curve.
func HDRKey(class media.StreamClass, height int, curve media.ToneCurve) CostKey {
	k := CostKey{Class: class, Height: height}
	if class == media.ClassHDR4K {
		k.Curve = curve
	}
	return k
}

// ClassCost is what one stream of a class costs, measured alone on this host.
type ClassCost struct {
	// Speed is the realtime multiple one stream reaches alone (ffmpeg speed=).
	Speed float64 `json:"speed"`
	// CPUCores is the host CPU one stream uses at 1x: process CPU time over media time.
	CPUCores float64 `json:"cpuCores"`
	// ConservativeCPU means CPUCores covers multiple item graphs. Live refinement may raise it,
	// but a run of cheaper items cannot lower admission below the measured envelope.
	ConservativeCPU bool `json:"conservativeCPU,omitempty"`
}

// BudgetFacts are the inputs of one admission decision, re-read every time so settings, cgroup
// changes and a re-measurement apply without a restart.
type BudgetFacts struct {
	// Hardware is true when the encoder runs on a GPU; a software host has no GPU term.
	Hardware bool
	// SessionLimit is the encoder's concurrent-session limit (NVENC GeForce: 12); 0 = none known.
	SessionLimit int
	// CPUAllowance is the cores playout may use (see PlayoutCPUAllowance); 0 = no CPU term.
	CPUAllowance float64
	// CPUSource says where the host CPU total came from: cgroup-v2, cgroup-v1 or cpu-count.
	CPUSource string
	// OperatorCap is playout.max_channels: a positive value caps concurrent transcodes.
	OperatorCap int
	// Rungs are the output heights of the quality ladder, best first. A new session takes the first
	// rung that fits (dropping a rung before being refused) and keeps it for its lifetime.
	Rungs []int
	// FirstRung is the best rung a new session may take. A host with no measurement starts at the
	// bottom rung: an unmeasured box must not be treated as unlimited.
	FirstRung int
	// Costs are the probe's measurements. Nil means the probe has not completed and falls back
	// to MeasuredCapacity. A non-nil empty table means no class succeeded, so none is admitted.
	Costs map[CostKey]ClassCost
	// MeasuredCapacity is the whole-stream budget used while no per-class costs exist: each
	// transcode costs one of it, whatever its class. 0 means unmeasured, which never blocks playout.
	MeasuredCapacity int
	// ToneCurve is the curve HDR maps with now; it picks the HDR cells. Empty = Hable.
	ToneCurve media.ToneCurve
}

// refinement is a live CPU correction of one measured cell. It applies only while the probe's
// measurement is still base; a re-measurement starts over from the new number.
type refinement struct {
	base  ClassCost
	cores float64
}

// Live refinement bounds (#1512): a programme must cover refineMinMedia to count, each moves the
// estimate refineWeight of the way, and the result stays within refineBound of the measurement.
const (
	refineMinMedia = 20 * time.Second
	refineWeight   = 0.25
	refineBound    = 2.0
)

// currentFacts is the facts with live CPU refinements applied.
func (b *ResourceBudget) currentFacts() BudgetFacts {
	f := b.facts()
	b.rmu.Lock()
	defer b.rmu.Unlock()
	if len(b.refined) == 0 || len(f.Costs) == 0 {
		return f
	}
	costs := make(map[CostKey]ClassCost, len(f.Costs))
	for k, c := range f.Costs {
		if r, ok := b.refined[k]; ok && r.base == c {
			c.CPUCores = r.cores
		}
		costs[k] = c
	}
	f.Costs = costs
	return f
}

// ObserveCPU refines the CPU cost of class at this lease's rung from one finished live programme:
// cpu is the encoder's CPU time over encoded, the duration of its output. Speed is not refined: a
// live encode is paced to real time, so its speed says nothing about spare throughput.
func (l *Lease) ObserveCPU(class media.StreamClass, cpu, encoded time.Duration) {
	if l == nil || class == media.ClassCopy || encoded < refineMinMedia || cpu <= 0 {
		return
	}
	b := l.b
	facts := b.facts()
	height := facts.rungHeight(l.rung)
	key, ok := facts.cellKey(class, height)
	base := facts.Costs[key]
	if !ok || key.Height != height || key.curve() != HDRKey(class, height, facts.toneCurve()).curve() || base.CPUCores <= 0 {
		return // only a measured cell is refined; a fallback cell borrows another height's or curve's cost
	}
	perSecond := cpu.Seconds() / encoded.Seconds()
	if !facts.Hardware {
		// The cell is rung 0's cost: a programme on a cheaper software rung counts at its rung-0 worth.
		perSecond /= rungCostsOf(class)[l.SoftwareRung()]
	}
	floor := base.CPUCores / refineBound
	if base.ConservativeCPU {
		floor = base.CPUCores
	}
	observed := min(max(perSecond, floor), base.CPUCores*refineBound)
	b.rmu.Lock()
	if b.refined == nil {
		b.refined = map[CostKey]refinement{}
	}
	r, ok := b.refined[key]
	if !ok || r.base != base {
		r = refinement{base: base, cores: base.CPUCores}
	}
	before := r.cores
	r.cores += refineWeight * (observed - r.cores)
	b.refined[key] = r
	b.rmu.Unlock()
	if b.log != nil {
		b.log.Info("playout: live programme refined a stream class's CPU cost",
			"class", class, "height", key.Height, "measured_cores", base.CPUCores,
			"observed_cores", cpu.Seconds()/encoded.Seconds(), "from", before, "to", r.cores)
	}
}

// demand is what a lease holds of each limit.
type demand struct {
	gpu, cpu float64
	session  bool
}

func (f BudgetFacts) rungHeight(rung int) int {
	if rung < len(f.Rungs) {
		return f.Rungs[rung]
	}
	return 0
}

// cost is a class's measured cost at an output height. An unmeasured height takes the nearest
// measured taller output, which costs at least as much; never a cheaper guess.
func (f BudgetFacts) cost(class media.StreamClass, height int) (ClassCost, bool) {
	k, ok := f.cellKey(class, height)
	return f.Costs[k], ok
}

// cellKey finds the measured cell for class at height: that height, else the nearest taller one.
// An HDR stream takes the cell of the live tone curve; a curve this host has not measured yet
// borrows Hable's until the probe measures it, rather than refusing HDR.
func (f BudgetFacts) cellKey(class media.StreamClass, height int) (CostKey, bool) {
	curves := []media.ToneCurve{""}
	if class == media.ClassHDR4K {
		curves = []media.ToneCurve{f.toneCurve(), media.DefaultToneCurve}
	}
	for _, curve := range curves {
		best, found := CostKey{}, false
		for k := range f.Costs {
			if k.Class != class || k.Height < height || k.curve() != curve {
				continue
			}
			if !found || k.Height < best.Height {
				best, found = k, true
			}
		}
		if found {
			return best, true
		}
	}
	return CostKey{}, false
}

func (f BudgetFacts) toneCurve() media.ToneCurve {
	if f.ToneCurve == "" {
		return media.DefaultToneCurve
	}
	return f.ToneCurve
}

// demandOf is what one stream of class at height holds at full quality. ok is false when the class
// cannot be admitted on this host's measurements (never measured, or a GPU measured below realtime).
func (f BudgetFacts) demandOf(class media.StreamClass, height int) (demand, bool) {
	return f.demandAt(class, height, RungFull)
}

// demandAt is demandOf on a software ladder rung. A software host never refuses a class for its
// measured speed (#1517): the probe measured rung 0, and each rung holds its share of that CPU
// (RungCosts), so a class too slow at full quality is admitted further down the ladder.
func (f BudgetFacts) demandAt(class media.StreamClass, height int, sw SoftwareRung) (demand, bool) {
	if class == media.ClassCopy {
		return demand{}, true
	}
	if f.Costs == nil {
		if f.MeasuredCapacity <= 0 {
			return demand{session: true}, true // unmeasured: never block playout
		}
		return demand{gpu: 1 / float64(f.MeasuredCapacity), session: true}, true
	}
	c, ok := f.cost(class, height)
	if !ok {
		return demand{}, false
	}
	if !f.Hardware {
		return demand{cpu: c.CPUCores * rungCostsOf(class)[sw], session: true}, true
	}
	if c.Speed < MinStreamSpeed {
		return demand{}, false
	}
	return demand{gpu: MinStreamSpeed / c.Speed, cpu: c.CPUCores, session: true}, true
}

// softwareRungs are the software ladder rungs admission tries for class, best first. Only a
// measured software host chooses by cost: full, light, then keyframes-only, the rung that always
// fits one stream (rung 2's gain is source-dependent, so it is never promised in advance). Anywhere
// else the rung is StartRung's unmeasured one, which only a software fallback encodes at. noDrop
// keeps full quality, like the output ladder's NoRungDrop.
func (f BudgetFacts) softwareRungs(class media.StreamClass, noDrop bool) []SoftwareRung {
	switch {
	case f.Hardware || f.Costs == nil || class == media.ClassCopy:
		if class == media.ClassHDR4K {
			return []SoftwareRung{RungKeyframes}
		}
		return []SoftwareRung{RungFull}
	case noDrop:
		return []SoftwareRung{RungFull}
	}
	return []SoftwareRung{RungFull, RungLight, RungKeyframes}
}

// rungCostsOf is the rung cost table for a stream class (playout's RungCostsFor by class).
func rungCostsOf(class media.StreamClass) RungCosts {
	if class == media.ClassHDR4K {
		return HeavyRungCosts
	}
	return SDRRungCosts
}

// capacity is how many streams of class at height fit an empty ledger.
func (f BudgetFacts) capacity(class media.StreamClass, height int) int {
	d, ok := f.demandOf(class, height)
	if !ok {
		return 0
	}
	n := math.MaxInt
	if d.gpu > 0 {
		n = min(n, int(1/d.gpu+capacityEpsilon))
	}
	if d.cpu > 0 && f.CPUAllowance > 0 {
		n = min(n, int(f.CPUAllowance/d.cpu+capacityEpsilon))
	}
	if f.SessionLimit > 0 {
		n = min(n, f.SessionLimit)
	}
	if f.OperatorCap > 0 {
		n = min(n, f.OperatorCap)
	}
	if n == math.MaxInt {
		return 0 // unbounded (unmeasured)
	}
	return n
}

// Ceiling is how many top-rung 1080p SDR streams the measured costs admit on an idle host (0 =
// unbounded or unmeasured): the count the operator cap and VRAM shading are applied to.
func (f BudgetFacts) Ceiling() int { return f.capacity(media.ClassSDR, f.rungHeight(0)) }
