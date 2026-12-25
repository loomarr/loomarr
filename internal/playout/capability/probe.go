package capability

import (
	"context"
	"maps"
	"path/filepath"
	"strconv"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/admission"
	"github.com/loomarr/loomarr/internal/playout/classprobe"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// bootSettle is how long after start the capacity probe measures again. Loomarr usually starts with
// its host, beside every other service on it: on a media server with an Arc A380 the one-minute load
// was 11 at boot, 9.5 after five minutes and back to its usual 3 after fifteen, and a GPU that
// encodes 1080p at 20x read 1.94x.
const bootSettle = 15 * time.Minute

// capacityProbes are the measurements ProbeCapacity runs and its wait between them.
type capacityProbes struct {
	fingerprint func(ctx context.Context, ffmpegPath, gpu string) (string, error)
	costs       func(context.Context, classprobe.ClassProbeConfig) classprobe.ClassProbeResult
	sessions    func(context.Context, classprobe.SessionProbeConfig) (int, error)
	// settle waits until the host's own start-up is over, or returns ctx's error.
	settle func(context.Context) error
}

// hostProbes measures the real host.
func hostProbes() capacityProbes {
	return capacityProbes{
		fingerprint: classprobe.HostFingerprint,
		costs:       classprobe.ProbeClassCosts,
		sessions:    classprobe.ProbeSessionLimit,
		settle: func(ctx context.Context) error {
			timer := time.NewTimer(bootSettle)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		},
	}
}

// ProbeCapacity measures this host's per-class stream costs and encoder session limit (#1512 G5)
// and runs the tone-map self-check (G11). A stored table for the same FFmpeg, GPU and encoder is
// reused, but the HDR class is measured at every start: the self-check is a startup check, and a
// driver update can break a tone-mapper without changing the fingerprint.
//
// It measures twice. The boot pass is published at once, so the first tunes are priced, and is never
// stored: a host still starting its other services reads many times too slow. The settled pass
// follows bootSettle later, keeps the faster of the two readings, and is what gets stored.
func (h *Host) ProbeCapacity(ctx context.Context, foreground classprobe.Foreground) {
	enc := encode.Encoder(h.encoder())
	if enc == "" {
		enc = h.detectedEncoder(ctx)
	}
	bin, gpu, root := h.capabilityInputs()
	var stored *classprobe.MeasuredCosts
	fingerprint, fpErr := h.probe.fingerprint(ctx, bin, gpu)
	if fpErr == nil {
		if m, ok := classprobe.LoadClassCosts(root, fingerprint, enc, time.Now()); ok {
			stored = &m
			h.measuredCosts.Store(stored)
		}
	}
	boot, ok := h.measureCapacity(ctx, enc, foreground, stored, nil)
	if !ok || h.probe.settle(ctx) != nil {
		return
	}
	settled, ok := h.measureCapacity(ctx, enc, foreground, stored, boot)
	if !ok || !settled.complete || len(settled.table.Costs) == 0 {
		return
	}
	if fpErr != nil { // the identity check is time-bounded, so a busy boot can fail it
		if fingerprint, fpErr = h.probe.fingerprint(ctx, bin, gpu); fpErr != nil {
			return
		}
	}
	if err := classprobe.StoreClassCosts(root, fingerprint, *settled.table); err != nil && h.log != nil {
		h.log.Warn("playout: could not store the measured stream costs", "err", err)
	}
}

// capacityPass is one run of the class probe.
type capacityPass struct {
	// table is what the pass published.
	table *classprobe.MeasuredCosts
	// measured holds the readings this process took itself, without the stored table's.
	measured map[admission.CostKey]admission.ClassCost
	// complete is false when the pass could not measure something the boot pass did. Its table then
	// still prices that with the boot reading, so it must not be stored.
	complete bool
}

// measureCapacity runs one pass of the class probe and publishes its table. A stored table limits
// the pass to the HDR class and supplies the rest. boot is the earlier pass of the same process, nil
// on the first: competing work only ever slows a reading down, so the faster one stands. For the
// same reason the boot pass keeps a stored HDR reading that beats its own. ok is false when ctx
// ended first, and then nothing is published.
func (h *Host) measureCapacity(
	ctx context.Context, enc encode.Encoder, foreground classprobe.Foreground, stored *classprobe.MeasuredCosts, boot *capacityPass,
) (pass *capacityPass, ok bool) {
	bin, _, root := h.capabilityInputs()
	started := time.Now()
	reused := stored != nil
	cfg := classprobe.ClassProbeConfig{
		FFmpeg: bin, ClipDir: filepath.Join(root, "probe-clips"), Encoder: enc,
		CPUTonemap: playout.TonemapperFor(bin)(), GPU: playout.GPUFiltersFor(bin)(),
		Outputs: playout.ProbeOutputs(enc), Manager: h.processDiagnostics, Foreground: foreground,
		Curve: h.ToneCurve(),
	}
	if reused {
		cfg.Classes, cfg.Outputs = []media.StreamClass{media.ClassHDR4K}, cfg.Outputs[:1]
		// A table stored before the probe measured premium (#1512 G10) measures it now, not in a week.
		premium := false
		for k := range stored.Costs {
			premium = premium || k.Class == media.ClassPremium4K
		}
		if !premium {
			cfg.Classes = append(cfg.Classes, media.ClassPremium4K)
		}
	}
	res := h.probe.costs(ctx, cfg)
	if ctx.Err() != nil {
		return nil, false
	}
	if h.onTonemap != nil {
		h.onTonemap(res.Tonemap)
	}

	// A tone-map that fails now must not be admitted on an older measurement: HDR shows the card.
	// Nor on one this host cannot repeat: HDR too slow to time in either pass is slower than any price
	// a stored table has for it. The boot pass alone does not say so, since start-up slows it too.
	dropHDR := res.Tonemap.Ran && !res.Tonemap.OK
	if boot != nil && res.Tonemap.Ran && !timedHDR(res.Costs) && !timedHDR(boot.measured) {
		dropHDR = true
	}
	refused := func(k admission.CostKey, _ admission.ClassCost) bool {
		return dropHDR && k.Class == media.ClassHDR4K
	}
	pass = &capacityPass{measured: maps.Clone(res.Costs), complete: true}
	if boot != nil {
		for k, c := range boot.measured {
			settled, measured := res.Costs[k]
			pass.complete = pass.complete && (measured || refused(k, c))
			if settled.Speed < c.Speed {
				pass.measured[k] = c
			}
		}
	}
	m := &classprobe.MeasuredCosts{Encoder: enc, Costs: map[admission.CostKey]admission.ClassCost{}, ObservedAt: started}
	pass.table = m
	if reused {
		m.SessionLimit, m.ObservedAt = stored.SessionLimit, stored.ObservedAt // the full table re-measures weekly
		maps.Copy(m.Costs, stored.Costs)
	}
	for k, c := range pass.measured {
		if boot == nil && m.Costs[k].Speed > c.Speed {
			continue
		}
		m.Costs[k] = c
	}
	maps.DeleteFunc(m.Costs, refused)
	if !reused {
		bound := classprobe.SessionProbeBound
		if sdr, ok := m.Costs[admission.CostKey{Class: media.ClassSDR, Height: cfg.Outputs[0].Height}]; ok {
			bound = min(bound, max(1, int(sdr.Speed/1.2)+1)) // one past the throughput ceiling
		}
		limit, err := h.probe.sessions(ctx, classprobe.SessionProbeConfig{
			FFmpeg: bin, Encoder: enc, Bound: bound, Manager: h.processDiagnostics,
			InUse: classprobe.EncoderSessionsInUse(enc), Foreground: foreground,
		})
		m.SessionLimit = limit
		if boot != nil {
			m.SessionLimit = max(limit, boot.table.SessionLimit)
			pass.complete = pass.complete && (err == nil || boot.table.SessionLimit == 0)
		}
		if err != nil && h.log != nil {
			h.log.Warn("playout: encoder session probe opened nothing", "encoder", enc, "session_limit", m.SessionLimit, "err", err)
		}
	}
	if ctx.Err() != nil {
		return nil, false
	}
	h.measuredCosts.Store(m)
	if h.log != nil {
		h.log.Info("playout: stream costs measured", "encoder", enc, "settled", boot != nil, "reused_stored_table", reused,
			"costs", costsForLog(m.Costs), "session_limit", m.SessionLimit, "tonemap", res.Tonemap,
			"failures", res.Failures, "took", time.Since(started).Round(time.Millisecond))
	}
	return pass, true
}

// timedHDR reports whether costs holds a reading of the HDR class.
func timedHDR(costs map[admission.CostKey]admission.ClassCost) bool {
	for k := range costs {
		if k.Class == media.ClassHDR4K {
			return true
		}
	}
	return false
}

// CostsFor is the measured cost table for enc, nil until the probe has published one for it.
func (h *Host) CostsFor(enc encode.Encoder) *classprobe.MeasuredCosts {
	m := h.measuredCosts.Load()
	if m == nil || m.Encoder != enc {
		return nil
	}
	return m
}

// ToneCurve is the curve the live chain maps HDR with (playout.ToneCurveSource): the probe keys its
// HDR measurement by it and the budget picks the HDR cells by it. It is the live playout.tone_curve
// setting, the same one the spawner maps with. Nil-safe.
func (h *Host) ToneCurve() media.ToneCurve {
	if h == nil || h.toneCurve == nil {
		return media.DefaultToneCurve
	}
	return media.ParseToneCurve(h.toneCurve())
}

func costsForLog(costs map[admission.CostKey]admission.ClassCost) map[string]admission.ClassCost {
	out := make(map[string]admission.ClassCost, len(costs))
	for k, c := range costs {
		out[string(k.Class)+"@"+strconv.Itoa(k.Height)] = c
	}
	return out
}

// TonemapObservation is the Diagnostics health of the tone-map self-check: a failure is red and
// immediate (G11: never silent); a tone-map too slow for a live channel is a warning.
func TonemapObservation(check classprobe.TonemapCheck) (diagnostics.HealthObservation, bool) {
	const route = "/settings/system/playback"
	switch {
	case !check.Ran:
		return diagnostics.HealthObservation{}, false
	case !check.OK:
		return diagnostics.HealthObservation{Status: diagnostics.HealthFailed, Immediate: true, RemediationRoute: route,
			Detail: "HDR programmes can't be converted for SDR screens on this server: " + check.Detail}, true
	case check.Detail != "":
		return diagnostics.HealthObservation{Status: diagnostics.HealthWarning, RemediationRoute: route,
			Detail: "4K HDR programmes will show a card instead: " + check.Detail}, true
	default:
		return diagnostics.HealthObservation{Status: diagnostics.HealthPassed,
			Detail: "HDR is converted for SDR screens (" + check.Stage + ")"}, true
	}
}
