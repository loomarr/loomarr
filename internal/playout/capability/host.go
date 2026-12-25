// Package capability measures what this host can encode: which video encoder actually works, how
// many encodes it sustains, what each stream class costs and how HDR tone-maps. It owns the
// memoised encoder detection, the persisted evidence behind it and the class probe's published
// table, and answers the encode profile at a quality-ladder rung.
//
// It reads no store, channel or media server. The playout resolver consumes it through a narrow
// interface; only the composition root (internal/app) builds it.
package capability

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/classprobe"
)

// Config is what New wires a Host from.
type Config struct {
	// Tier, Encoder and ToneCurve read playout.quality_tier, playout.encoder and
	// playout.tone_curve live. Profile calls Tier and Encoder unguarded (MissingLadderInputs);
	// a nil ToneCurve is the default curve.
	Tier, Encoder, ToneCurve func() string
	// FFmpegPath is the binary the capability probe executes.
	FFmpegPath func() string
	// CapabilityRoot is the persistent root that carries bounded, regenerable host capability
	// evidence across restarts. Nil or empty keeps ordinary full detection.
	CapabilityRoot func() string
	// GPUName reports the primary GPU's name so the probe can prefer that vendor's native encoder.
	// Nil or "" means unknown, which keeps the cross-vendor default order.
	GPUName func() string
	// GoDetect starts the background encoder detection as work its owner joins at shutdown, on a
	// context the owner cancels then; it reports false, and starts nothing, once the owner is
	// closing. Nil runs it unowned on the requesting context, detached from its cancellation.
	GoDetect func(run func(context.Context)) bool
	// ProcessDiagnostics tracks the processes the probes start.
	ProcessDiagnostics *diagnostics.ProcessManager
	// Log is the structured logger; nil logs nothing.
	Log *slog.Logger
	// OnTonemap receives the capacity probe's tone-map self-check.
	OnTonemap func(classprobe.TonemapCheck)
	// InitialMaxChannels and InitialMeasuredCosts publish a capacity before any encoder trial or
	// class probe runs. A test sets them to have a capacity without ffmpeg.
	InitialMaxChannels   int
	InitialMeasuredCosts *classprobe.MeasuredCosts
}

// Host is the measured encode capability of this machine. Build one with New.
type Host struct {
	// tier / encoder are read live so an operator's Settings change applies to the NEXT program
	// rather than requiring a restart. Each programme item is its own encoder, so "the next
	// program" is at most one program away — which makes hot-apply cheap.
	tier    func() string
	encoder func() string
	// toneCurve is playout.tone_curve: the budget prices HDR by it and the probe measures it.
	toneCurve          func() string
	ffmpegPath         func() string
	capabilityRoot     func() string
	gpuName            func() string
	goDetect           func(func(context.Context)) bool
	processDiagnostics *diagnostics.ProcessManager
	log                *slog.Logger
	onTonemap          func(classprobe.TonemapCheck)

	// detectOnce / detected cache the measured encoder choice (detectedEncoder). The first live
	// demand synchronously checks only the persisted evidence fingerprint, then detectStart validates
	// a match (or performs the full benchmark on a miss) without making playback wait.
	//
	// Process-cached because Detect trial-encodes every candidate at ~5s apiece — fine once, far
	// too slow on the per-program path. A verified hardware result can also survive restart through
	// capabilityRoot when its cheap host fingerprint still matches; a bounded real validation then
	// runs asynchronously.
	detectOnce     sync.Once
	detectStart    sync.Once
	detectEvidence sync.Once
	inputsOnce     sync.Once
	detectReady    atomic.Bool
	detectedMu     sync.RWMutex
	detected       encode.Encoder
	maxChannels    atomic.Int64
	// encodeHostBytes is the capability probe's measured per-encode host memory (0 = unmeasured).
	encodeHostBytes atomic.Int64
	capabilityBin   string
	capabilityGPU   string
	capabilityPath  string
	// Test seam for the cheap persisted-evidence identity check. Nil fingerprints the real
	// FFmpeg/GPU/profile and reads the evidence; it starts no encoder trial or full benchmark.
	loadCapabilityEvidence func(context.Context) (playout.Capacity, bool)
	// measuredCosts is the class probe's published cost table (ProbeCapacity).
	measuredCosts atomic.Pointer[classprobe.MeasuredCosts]
	// probe is what ProbeCapacity measures with; New sets the real one.
	probe capacityProbes
}

// New returns a Host wired from cfg. It starts no probe.
func New(cfg Config) *Host {
	h := &Host{
		tier:               cfg.Tier,
		encoder:            cfg.Encoder,
		toneCurve:          cfg.ToneCurve,
		ffmpegPath:         cfg.FFmpegPath,
		capabilityRoot:     cfg.CapabilityRoot,
		gpuName:            cfg.GPUName,
		goDetect:           cfg.GoDetect,
		processDiagnostics: cfg.ProcessDiagnostics,
		log:                cfg.Log,
		onTonemap:          cfg.OnTonemap,
		probe:              hostProbes(),
	}
	h.maxChannels.Store(int64(cfg.InitialMaxChannels))
	h.measuredCosts.Store(cfg.InitialMeasuredCosts)
	return h
}

// MaxChannels is the concurrent-encode capacity the encoder detection measured, 0 until it has.
func (h *Host) MaxChannels() int { return int(h.maxChannels.Load()) }

// DetectReady reports whether encoder detection has published its result.
func (h *Host) DetectReady() bool { return h.detectReady.Load() }

// MissingLadderInputs names the settings readers the output ladder calls unguarded that this
// Host was built without; a viewer tuning in would panic on any of them.
func (h *Host) MissingLadderInputs() []string {
	var missing []string
	if h.tier == nil {
		missing = append(missing, "tier")
	}
	if h.encoder == nil {
		missing = append(missing, "encoder")
	}
	return missing
}
