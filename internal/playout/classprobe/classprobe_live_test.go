//go:build ffmpeg

package classprobe

import (
	"os"
	"testing"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/admission"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// probeEncoder is the encoder the live class probe runs on: software by default (every CI host),
// LOOMARR_PROBE_ENCODER=h264_nvenc or h264_vaapi on a GPU host.
func probeEncoder() encode.Encoder {
	if e := os.Getenv("LOOMARR_PROBE_ENCODER"); e != "" {
		return encode.Encoder(e)
	}
	return encode.EncoderSoftware
}

// The probe must MEASURE: a class it reports has a real speed and real CPU, and the HDR clip ran
// through a tone-mapper. A vacuous probe (an encode that never ran) cannot fake either number.
func TestLive_ClassProbeMeasuresEveryClassAndSelfChecksTonemap(t *testing.T) {
	bin := ffmpegBin(t)
	enc := probeEncoder()
	cfg := ClassProbeConfig{
		FFmpeg: bin, ClipDir: t.TempDir(), Encoder: enc,
		CPUTonemap: playout.TonemapperFor(bin)(),
		GPU:        playout.GPUFiltersFor(bin)(),
		Outputs:    []playout.Profile{playout.Resolve(playout.DefaultTier, enc, 0)},
	}
	res := ProbeClassCosts(t.Context(), cfg)
	for key, cost := range res.Costs {
		t.Logf("%s @%dp: speed %.2fx, %.3f cores per stream at 1x", key.Class, key.Height, cost.Speed, cost.CPUCores)
	}
	t.Logf("tone-map self-check: %+v; failures: %v", res.Tonemap, res.Failures)

	top := cfg.Outputs[0].Height
	for _, class := range media.TranscodeClasses {
		c, ok := res.Costs[admission.HDRKey(class, top, media.ToneCurveHable)]
		if !ok {
			// A software host can be too slow to clear a heavy class inside the probe's own
			// measurement window (#1800: hevc10_1080p killed on a CPU-only release runner). That is
			// provable without the class actually keeping up: the probe must have recorded why, via
			// probeDeadlineReason, not swallowed the failure or blamed something else. A GPU host
			// clears every class well inside the window, so this stays strict there.
			if encode.IsSoftware(enc) && deadlineKilled(res.Failures, class) {
				t.Logf("%s not measured: its own probe deadline killed it on this software host (acceptable): %v", class, res.Failures)
				continue
			}
			t.Errorf("%s was not measured: %v", class, res.Failures)
			continue
		}
		if c.Speed <= 0 || c.CPUCores <= 0 {
			t.Errorf("%s measured speed %.2f and %.3f cores: a real encode has both", class, c.Speed, c.CPUCores)
		}
	}
	if !res.Tonemap.Ran || !res.Tonemap.OK || res.Tonemap.Stage == "" {
		t.Errorf("tone-map self-check = %+v, want a tone-mapper that ran", res.Tonemap)
	}
}

// Premium is admitted only on its own measurement (#1520, #1512 G10): on a GPU host the probe
// measures the premium class at 2160p through the packager's own item builder, with a real speed and
// real CPU. A software host never airs a premium, so it measures none.
func TestLive_ClassProbeMeasuresThePremium(t *testing.T) {
	bin := ffmpegBin(t)
	enc := probeEncoder()
	cfg := ClassProbeConfig{
		FFmpeg: bin, ClipDir: t.TempDir(), Encoder: enc,
		CPUTonemap: playout.TonemapperFor(bin)(), GPU: playout.GPUFiltersFor(bin)(),
		Outputs: []playout.Profile{playout.Resolve(playout.DefaultTier, enc, 0)},
		Classes: []media.StreamClass{media.ClassPremium4K},
	}
	res := ProbeClassCosts(t.Context(), cfg)
	c, ok := res.Costs[admission.CostKey{Class: media.ClassPremium4K, Height: ffargs.PremiumHeight}]
	t.Logf("premium: %+v (measured %v); failures: %v", c, ok, res.Failures)
	if encode.IsSoftware(enc) {
		if ok {
			t.Fatalf("a software host measured a premium it never airs: %+v", c)
		}
		return
	}
	if !ok || c.Speed <= 0 || c.CPUCores <= 0 {
		t.Fatalf("premium cost = %+v (measured %v), want a real speed and CPU: %v", c, ok, res.Failures)
	}
	for k := range res.Costs {
		if k.Class != media.ClassPremium4K {
			t.Errorf("a premium-only run measured %s", k.Class)
		}
	}
}

func TestLive_SessionLimitProbe(t *testing.T) {
	bin := ffmpegBin(t)
	enc := probeEncoder()
	if encode.IsSoftware(enc) {
		n, err := ProbeSessionLimit(t.Context(), SessionProbeConfig{FFmpeg: bin, Encoder: enc, Bound: SessionProbeBound, InUse: EncoderSessionsInUse(enc)})
		if n != 0 || err != nil {
			t.Fatalf("software host session limit = %d, %v; want 0 (no limit), no probe", n, err)
		}
		return
	}
	n, err := ProbeSessionLimit(t.Context(), SessionProbeConfig{FFmpeg: bin, Encoder: enc, Bound: SessionProbeBound, InUse: EncoderSessionsInUse(enc)})
	if err != nil || n < 1 {
		t.Fatalf("session probe on %s: %d, %v", enc, n, err)
	}
	t.Logf("%s opened %d of %d concurrent sessions", enc, n, SessionProbeBound)
}
