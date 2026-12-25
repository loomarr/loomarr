package capability

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
	"github.com/loomarr/loomarr/internal/playout/admission"
	"github.com/loomarr/loomarr/internal/playout/classprobe"
	"github.com/loomarr/loomarr/internal/playout/media"
)

var (
	sdr1080 = admission.CostKey{Class: media.ClassSDR, Height: 1080}
	hdr1080 = admission.HDRKey(media.ClassHDR4K, 1080, media.DefaultToneCurve)
)

// probePass is what one scripted class-probe pass measures.
type probePass struct {
	sdr, hdr      float64 // realtime speed at 1080p; 0 = could not be measured
	sessions      int     // 0 = the session probe opened nothing
	tonemapBroken bool
	hdrUntimed    bool // the tone-map works, too slowly to time
}

// probeHost is a VAAPI host whose class probe measures boot, then settled. beforeSettled runs
// between the two passes; cancelling the probe's context there ends it, as a shutdown does.
func probeHost(root string, boot, settled probePass, beforeSettled func(*Host)) *Host {
	h := New(Config{
		Encoder:        func() string { return string(encode.EncoderVAAPI) },
		FFmpegPath:     func() string { return "/nonexistent/ffmpeg" },
		CapabilityRoot: func() string { return root },
	})
	pass := boot
	h.probe = capacityProbes{
		fingerprint: func(context.Context, string, string) (string, error) { return "fp", nil },
		costs: func(_ context.Context, cfg classprobe.ClassProbeConfig) classprobe.ClassProbeResult {
			res := classprobe.ClassProbeResult{Costs: map[admission.CostKey]admission.ClassCost{}}
			if len(cfg.Classes) == 0 && pass.sdr > 0 {
				res.Costs[sdr1080] = admission.ClassCost{Speed: pass.sdr, CPUCores: 0.08}
			}
			res.Tonemap = classprobe.TonemapCheck{Ran: true, OK: !pass.tonemapBroken}
			if !pass.tonemapBroken && !pass.hdrUntimed {
				res.Costs[hdr1080] = admission.ClassCost{Speed: pass.hdr, CPUCores: 0.1}
			}
			return res
		},
		sessions: func(context.Context, classprobe.SessionProbeConfig) (int, error) {
			if pass.sessions == 0 {
				return 0, errors.New("no session opened")
			}
			return pass.sessions, nil
		},
		settle: func(ctx context.Context) error {
			if beforeSettled != nil {
				beforeSettled(h)
			}
			pass = settled
			return ctx.Err()
		},
	}
	return h
}

func storedCosts(root string) (classprobe.MeasuredCosts, bool) {
	return classprobe.LoadClassCosts(root, "fp", encode.EncoderVAAPI, time.Now())
}

// A host that is still starting its other services reads many times too slow. That reading prices
// the first tunes, but only the settled one is kept for the week.
func TestProbeCapacity_BootReadingIsProvisional(t *testing.T) {
	root := t.TempDir()
	h := probeHost(root, probePass{sdr: 1.94, hdr: 0.08, sessions: 2}, probePass{sdr: 16.77, hdr: 8.1, sessions: 14},
		func(h *Host) {
			if got := h.CostsFor(encode.EncoderVAAPI); got == nil || got.Costs[sdr1080].Speed != 1.94 {
				t.Errorf("boot reading not published: %+v", got)
			}
			if got, ok := storedCosts(root); ok {
				t.Errorf("boot reading was stored: %+v", got)
			}
		})
	h.ProbeCapacity(t.Context(), nil)

	stored, ok := storedCosts(root)
	if !ok {
		t.Fatal("settled reading was not stored")
	}
	for name, got := range map[string]classprobe.MeasuredCosts{"published": *h.CostsFor(encode.EncoderVAAPI), "stored": stored} {
		if got.Costs[sdr1080].Speed != 16.77 || got.Costs[hdr1080].Speed != 8.1 || got.SessionLimit != 14 {
			t.Errorf("%s = %+v, want the settled reading", name, got)
		}
	}
}

// Competing work only ever slows a reading down, so a busy moment at the settled pass does not
// replace a faster boot reading.
func TestProbeCapacity_KeepsTheFasterReading(t *testing.T) {
	root := t.TempDir()
	probeHost(root, probePass{sdr: 16.77, hdr: 8.1, sessions: 14}, probePass{sdr: 3, hdr: 1, sessions: 3}, nil).
		ProbeCapacity(t.Context(), nil)
	got, ok := storedCosts(root)
	if !ok || got.Costs[sdr1080].Speed != 16.77 || got.Costs[hdr1080].Speed != 8.1 || got.SessionLimit != 14 {
		t.Fatalf("stored = %+v, %v; want the boot reading", got, ok)
	}
}

func TestProbeCapacity_ShutdownBeforeTheHostSettlesStoresNothing(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	probeHost(root, probePass{sdr: 1.94, hdr: 0.08, sessions: 2}, probePass{sdr: 16.77, hdr: 8.1, sessions: 14},
		func(*Host) { cancel() }).ProbeCapacity(ctx, nil)
	if got, ok := storedCosts(root); ok {
		t.Fatalf("stored %+v from a probe that never reached its settled pass", got)
	}
}

// A settled pass that cannot measure something leaves the boot reading as the only price for it.
// That still admits viewers now, but it is not kept for the week.
func TestProbeCapacity_IncompleteSettledPassIsNotStored(t *testing.T) {
	boot := probePass{sdr: 1.94, hdr: 0.08, sessions: 2}
	for name, settled := range map[string]probePass{
		"nothing measured":  {tonemapBroken: true},
		"one class failed":  {hdr: 8.1, sessions: 14},
		"no session opened": {sdr: 16.77, hdr: 8.1},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			h := probeHost(root, boot, settled, nil)
			h.ProbeCapacity(t.Context(), nil)
			if got, ok := storedCosts(root); ok {
				t.Errorf("stored a table that carries a boot reading: %+v", got)
			}
			if got := h.CostsFor(encode.EncoderVAAPI); got == nil || got.Costs[sdr1080].Speed == 0 {
				t.Errorf("SDR has no price left: %+v", got)
			}
		})
	}
}

// The host's identity check is time-bounded, so a busy boot can fail it. The settled reading is
// stored all the same.
func TestProbeCapacity_IdentifiesTheHostAgainOnceSettled(t *testing.T) {
	root := t.TempDir()
	reading := probePass{sdr: 16.77, hdr: 8.1, sessions: 14}
	h := probeHost(root, reading, reading, nil)
	calls := 0
	h.probe.fingerprint = func(context.Context, string, string) (string, error) {
		if calls++; calls == 1 {
			return "", errors.New("signal: killed")
		}
		return "fp", nil
	}
	h.ProbeCapacity(t.Context(), nil)
	if got, ok := storedCosts(root); !ok || got.Costs[sdr1080].Speed != 16.77 {
		t.Fatalf("stored = %+v, %v", got, ok)
	}
}

// A restart that reuses the stored table re-measures HDR only, and by the same rule: the boot
// reading neither reaches the stored table nor replaces its faster price, and the table keeps its
// age.
func TestProbeCapacity_ReusedTableTakesTheSettledHDRReading(t *testing.T) {
	root := t.TempDir()
	observed := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	if err := classprobe.StoreClassCosts(root, "fp", classprobe.MeasuredCosts{
		Encoder: encode.EncoderVAAPI, SessionLimit: 14, ObservedAt: observed,
		Costs: map[admission.CostKey]admission.ClassCost{sdr1080: {Speed: 16.77}, hdr1080: {Speed: 8.1}},
	}); err != nil {
		t.Fatal(err)
	}
	probeHost(root, probePass{hdr: 0.08}, probePass{hdr: 7.5}, func(h *Host) {
		if got, _ := storedCosts(root); got.Costs[hdr1080].Speed != 8.1 {
			t.Errorf("boot HDR reading reached the stored table: %+v", got)
		}
		if got := h.CostsFor(encode.EncoderVAAPI); got.Costs[hdr1080].Speed != 8.1 {
			t.Errorf("boot HDR reading replaced the faster stored price: %+v", got)
		}
	}).ProbeCapacity(t.Context(), nil)

	got, ok := storedCosts(root)
	if !ok || got.Costs[sdr1080].Speed != 16.77 || got.Costs[hdr1080].Speed != 7.5 || got.SessionLimit != 14 {
		t.Fatalf("stored = %+v, %v", got, ok)
	}
	if !got.ObservedAt.Equal(observed) {
		t.Errorf("table age reset to %s, want %s", got.ObservedAt, observed)
	}
}

// HDR too slow to time in both passes is slower than the price a stored table has for it, so that
// price goes. One pass that timed it keeps HDR priced: the other was a busy moment.
func TestProbeCapacity_HDRTooSlowToTimeDropsTheStoredPrice(t *testing.T) {
	for _, tc := range []struct {
		name          string
		boot, settled probePass
		wantHDR       float64 // published once settled; 0 = no price
	}{
		{"in both passes", probePass{hdrUntimed: true}, probePass{hdrUntimed: true}, 0},
		{"only at boot", probePass{hdrUntimed: true}, probePass{hdr: 7.5}, 7.5},
		{"only once settled", probePass{hdr: 7.5}, probePass{hdrUntimed: true}, 7.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := classprobe.StoreClassCosts(root, "fp", classprobe.MeasuredCosts{
				Encoder: encode.EncoderVAAPI, SessionLimit: 14, ObservedAt: time.Now(),
				Costs: map[admission.CostKey]admission.ClassCost{sdr1080: {Speed: 16.77}, hdr1080: {Speed: 8.1}},
			}); err != nil {
				t.Fatal(err)
			}
			h := probeHost(root, tc.boot, tc.settled, func(h *Host) {
				if got := h.CostsFor(encode.EncoderVAAPI).Costs[hdr1080].Speed; got != 8.1 {
					t.Errorf("HDR price after the boot pass = %v, want the stored 8.1", got)
				}
			})
			h.ProbeCapacity(t.Context(), nil)
			got := h.CostsFor(encode.EncoderVAAPI).Costs
			if got[hdr1080].Speed != tc.wantHDR || got[sdr1080].Speed != 16.77 {
				t.Errorf("published = %+v, want HDR at %v and SDR untouched", got, tc.wantHDR)
			}
			if stored, ok := storedCosts(root); tc.wantHDR == 0 && (!ok || stored.Costs[hdr1080].Speed != 0) {
				t.Errorf("stored = %+v, %v; want the table kept without its HDR price", stored, ok)
			}
		})
	}
}

// A tone-mapper that fails once the host has settled is broken, whatever it measured at boot.
func TestProbeCapacity_SettledTonemapFailureDropsHDR(t *testing.T) {
	root := t.TempDir()
	h := probeHost(root, probePass{sdr: 16.77, hdr: 8.1, sessions: 14},
		probePass{sdr: 16.77, sessions: 14, tonemapBroken: true}, nil)
	h.ProbeCapacity(t.Context(), nil)
	got, ok := storedCosts(root)
	if _, hdr := got.Costs[hdr1080]; !ok || hdr {
		t.Fatalf("stored = %+v, %v; want no HDR cost", got, ok)
	}
	if _, hdr := h.CostsFor(encode.EncoderVAAPI).Costs[hdr1080]; hdr {
		t.Fatal("HDR is still admitted on the boot reading")
	}
}

// G11: a tone-map that fails is a red, immediate Current Health error, never silent; one that works
// too slowly for a live channel warns; a working one passes and names its stage.
func TestTonemapObservation_FailureIsRedAndImmediate(t *testing.T) {
	startup := diagnostics.NewStartup(time.Now(), 1, "v1", []diagnostics.StartupCheck{
		{Key: diagnostics.StartupCheckPlayoutTonemap, Label: "HDR tone mapping", Mode: diagnostics.HealthCheckContinuous},
	}, time.Now)
	startup.Complete(diagnostics.StartupCheckPlayoutTonemap, diagnostics.StartupSkipped, "pending probe", "", "")

	cases := []struct {
		check classprobe.TonemapCheck
		want  diagnostics.HealthCheckStatus
	}{
		{classprobe.TonemapCheck{Ran: true, Detail: "tonemap_opencl: no OpenCL platform"}, diagnostics.HealthFailed},
		{classprobe.TonemapCheck{Ran: true, OK: true, Stage: "cpu", Detail: "runs at 0.90x"}, diagnostics.HealthWarning},
		{classprobe.TonemapCheck{Ran: true, OK: true, Stage: "tonemap_vaapi"}, diagnostics.HealthPassed},
	}
	for _, tc := range cases {
		obs, ok := TonemapObservation(tc.check)
		if !ok {
			t.Fatalf("%+v produced no observation", tc.check)
		}
		startup.Observe(diagnostics.StartupCheckPlayoutTonemap, obs)
		got := startup.Health().Checks[0]
		if got.Status != tc.want {
			t.Errorf("%+v: health %s, want %s (%s)", tc.check, got.Status, tc.want, got.Detail)
		}
	}
	if _, ok := TonemapObservation(classprobe.TonemapCheck{}); ok {
		t.Error("a check that never ran reported health")
	}
}
