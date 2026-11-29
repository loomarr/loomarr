package admission

import (
	"context"

	"github.com/loomarr/loomarr/internal/playout/media"
)

// Lease is one admitted stream. Its rung is fixed at admission.
type Lease struct {
	b        *ResourceBudget
	rung     int
	software SoftwareRung // the software ladder rung (#1517) the current item encodes at
	class    media.StreamClass
	demand   demand
	release  func() // the host-memory admission of a hardware transcode, nil otherwise
	released bool
}

// Rung is the ladder index the stream was admitted at.
func (l *Lease) Rung() int { return l.rung }

// SoftwareRung is the software ladder rung (#1517) the lease's current class was admitted at: on a
// measured software host the best rung whose CPU cost fits, else the unmeasured start rung. A GPU
// encoder ignores it; a software fallback inherits it. Nil-safe.
func (l *Lease) SoftwareRung() SoftwareRung {
	if l == nil {
		return RungFull
	}
	l.b.mu.Lock()
	defer l.b.mu.Unlock()
	return l.software
}

// StepSoftware re-prices the lease for a live ladder step (RungMonitorConfig.Reprice): a step down
// always applies and releases the CPU it no longer needs; a step up applies only if the rung's
// demand fits the ledger beside the other leases, else the lease and the encoder stay.
func (l *Lease) StepSoftware(to SoftwareRung) bool {
	b := l.b
	facts := b.currentFacts()
	b.mu.Lock()
	defer b.mu.Unlock()
	if l.released || l.class == media.ClassCopy {
		return false
	}
	d, ok := facts.demandAt(l.class, facts.rungHeight(l.rung), to)
	if !ok || (to < l.software && !b.fitsLocked(facts, d, l)) {
		return false
	}
	l.software, l.demand = to, d
	return true
}

// NewRungMonitor is the live ladder monitor for this lease's current item, bound to the lease: it
// starts on the admitted rung, with the class's rung costs, and every step re-prices the lease.
func (l *Lease) NewRungMonitor(cfg RungMonitorConfig) *RungMonitor {
	if cfg.Costs[RungFull] == 0 {
		cfg.Costs = rungCostsOf(l.Class())
	}
	if cfg.CPUAllowance == 0 {
		cfg.CPUAllowance = l.b.currentFacts().CPUAllowance // the ledger vetoes what others hold
	}
	cfg.Reprice = l.StepSoftware
	return NewRungMonitor(l.SoftwareRung(), cfg)
}

// Class is the lease's current stream class; a nil lease is a copy.
func (l *Lease) Class() media.StreamClass {
	if l == nil {
		return media.ClassCopy
	}
	l.b.mu.Lock()
	defer l.b.mu.Unlock()
	return l.class
}

// Transcoding reports whether the lease currently holds an encoder.
func (l *Lease) Transcoding() bool { return l.Class() != media.ClassCopy }

// Hold applies the host-memory gate to a reserved hardware transcode. False means the host has no
// memory for another encode; the caller releases the lease. It never blocks.
func (l *Lease) Hold(context.Context) bool { return l.holdMemory(l.b.currentFacts()) }

// Reclass moves a lease to another class at its pinned rung (a programme boundary). Starting to
// transcode must fit, like a new session. A lease that already transcodes always moves: refusing it
// would stop a watched channel mid-lineup, and the overcommit shows in the next admission instead.
func (l *Lease) Reclass(_ context.Context, class media.StreamClass) bool {
	return l.reclass(class, false)
}

// ReclassItem is Reclass at an item boundary: the software rung is re-picked for the ledger as it is
// now even when the class is unchanged, so an item starts on the best rung that fits today.
func (l *Lease) ReclassItem(_ context.Context, class media.StreamClass) bool {
	return l.reclass(class, true)
}

func (l *Lease) reclass(class media.StreamClass, repick bool) bool {
	b := l.b
	facts := b.currentFacts()
	b.mu.Lock()
	if l.released {
		b.mu.Unlock()
		return false
	}
	if l.class == class && !repick {
		b.mu.Unlock()
		return true
	}
	d, sw, ok := b.pickLocked(facts, class, l.rung, l, false)
	starting := l.class == media.ClassCopy && class != media.ClassCopy
	if !ok {
		if starting {
			b.mu.Unlock()
			return false
		}
		// Already transcoding: it moves anyway, on the cheapest rung.
		rungs := facts.softwareRungs(class, false)
		sw = rungs[len(rungs)-1]
		d, _ = facts.demandAt(class, facts.rungHeight(l.rung), sw)
	}
	if l.class == class {
		l.demand, l.software = d, sw
		b.mu.Unlock()
		return true
	}
	l.class, l.demand, l.software = class, d, sw
	if starting {
		b.yieldLocked()
		b.yieldMediaLocked(facts)
	}
	release := l.release
	if class == media.ClassCopy {
		l.release = nil
	}
	b.mu.Unlock()
	if class == media.ClassCopy && release != nil {
		release()
	}
	if starting && !l.holdMemory(facts) {
		b.mu.Lock()
		l.class, l.demand = media.ClassCopy, demand{}
		b.mu.Unlock()
		return false
	}
	return true
}

// holdMemory admits a hardware transcode past the host-memory gate and keeps the admission's
// release on the lease. A copy or a software encode holds no hardware encoder.
func (l *Lease) holdMemory(facts BudgetFacts) bool {
	if l.b.memory == nil || !facts.Hardware || l.class == media.ClassCopy {
		return true
	}
	release, ok := l.b.memory.admit()
	if !ok {
		return false
	}
	l.b.mu.Lock()
	l.release = release
	l.b.mu.Unlock()
	return true
}

// Release returns the lease's capacity. Idempotent and nil-safe.
func (l *Lease) Release() {
	if l == nil {
		return
	}
	b := l.b
	b.mu.Lock()
	if l.released {
		b.mu.Unlock()
		return
	}
	l.released = true
	delete(b.leases, l)
	release := l.release
	l.release = nil
	b.mu.Unlock()
	if release != nil {
		release()
	}
}
