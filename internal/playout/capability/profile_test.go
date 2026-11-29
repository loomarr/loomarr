package capability

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/classprobe"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// autoHost is a Host with no operator encoder override, so Profile has to measure one.
func autoHost() *Host {
	return New(Config{
		Tier:    func() string { return "balanced" },
		Encoder: func() string { return "" },
	})
}

func TestProfile_UsesMatchingEvidenceBeforeAsyncValidation(t *testing.T) {
	loadCalls := 0
	validationStarted := make(chan struct{})
	validationRelease := make(chan struct{})
	h := autoHost()
	h.loadCapabilityEvidence = func(context.Context) (playout.Capacity, bool) {
		loadCalls++
		return playout.Capacity{Chosen: encode.EncoderNVENC, MaxChannels: 4}, true
	}
	h.ffmpegPath = func() string {
		close(validationStarted)
		<-validationRelease
		return "/nonexistent/ffmpeg"
	}

	before := time.Now()
	profile := h.Profile(t.Context(), 0)
	if elapsed := time.Since(before); elapsed > 100*time.Millisecond {
		t.Fatalf("Profile waited %s for asynchronous capability validation", elapsed)
	}
	if profile.Encoder != encode.EncoderNVENC || loadCalls != 1 || h.MaxChannels() != 4 || !h.DetectReady() {
		t.Fatalf("first Profile = %+v, load calls=%d max=%d ready=%v; want matching NVENC evidence",
			profile, loadCalls, h.MaxChannels(), h.DetectReady())
	}
	select {
	case <-validationStarted:
	case <-time.After(time.Second):
		t.Fatal("Profile did not start evidence validation in the background")
	}
	close(validationRelease)
	_ = h.detectedEncoder(t.Context())
}

// `Profile` reaches `h.tier()` and `h.encoder()` with no nil checks, so either one missing is
// a panic on the LIVE playout path — when a viewer tunes in, which is the worst place to find
// out. (The rung is the session's ResourceBudget lease, passed in; it has no host input.)
func TestProfile_NeedsEveryLadderInput(t *testing.T) {
	full := func() *Host {
		return New(Config{
			Tier:    func() string { return "720p" },
			Encoder: func() string { return "libx264" },
		})
	}

	// The positive case first, so the negatives below are proven to be panics rather than a
	// host that never works.
	if got := full().Profile(context.Background(), 0); got.Encoder == "" {
		t.Fatalf("Profile with every input wired returned %+v, want a usable profile", got)
	}
	if missing := full().MissingLadderInputs(); len(missing) != 0 {
		t.Fatalf("MissingLadderInputs on a fully wired host = %v", missing)
	}

	// ⚠ Each input removed IN TURN must panic rather than silently degrade. A zero value
	// here would be worse than a crash: the ladder would quietly pick the wrong quality and
	// nobody would know which input was missing.
	for _, tc := range []struct {
		name string
		bust func(*Host)
	}{
		{"tier", func(h *Host) { h.tier = nil }},
		{"encoder", func(h *Host) { h.encoder = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := full()
			tc.bust(h)
			if missing := h.MissingLadderInputs(); len(missing) != 1 || missing[0] != tc.name {
				t.Errorf("MissingLadderInputs = %v, want [%s]", missing, tc.name)
			}
			defer func() {
				if recover() == nil {
					t.Errorf("Profile with %s unset did NOT panic — it is called unguarded, "+
						"so an unset input must fail loudly rather than resolve a wrong quality",
						tc.name)
				}
			}()
			_ = h.Profile(context.Background(), 0)
		})
	}
}

// The host fingerprint behind the persisted encoder evidence cost a cold first tune 0.2 s live
// (#1512 G2). Warmed at boot, the first Profile reads the loaded evidence and loads nothing.
func TestWarmProfile_TakesTheEvidenceOffTheFirstTune(t *testing.T) {
	var loadCalls atomic.Int32
	h := autoHost()
	h.goDetect = func(run func(context.Context)) bool { go run(t.Context()); return true }
	h.loadCapabilityEvidence = func(context.Context) (playout.Capacity, bool) {
		loadCalls.Add(1)
		return playout.Capacity{Chosen: encode.EncoderNVENC, MaxChannels: 4}, true
	}
	h.ffmpegPath = func() string { return "/nonexistent/ffmpeg" }
	h.WarmProfile(t.Context())
	if loadCalls.Load() != 1 {
		t.Fatalf("WarmProfile made %d evidence loads, want the load taken at boot", loadCalls.Load())
	}

	profile := h.Profile(t.Context(), 0)
	if loadCalls.Load() != 1 {
		t.Fatalf("first Profile after WarmProfile made %d evidence loads; want no load on the tune", loadCalls.Load())
	}
	if profile.Encoder != encode.EncoderNVENC {
		t.Fatalf("first Profile encoder %q, want the warmed NVENC evidence", profile.Encoder)
	}
	_ = h.detectedEncoder(t.Context())
}

// An operator override wins outright and must NOT trigger a probe: probing trial-encodes every
// candidate at ~5s apiece, which would be paid for nothing.
func TestProfile_OperatorOverrideSkipsTheProbe(t *testing.T) {
	t.Parallel()
	probed := false
	h := autoHost()
	h.encoder = func() string { return "h264_nvenc" }
	h.ffmpegPath = func() string { probed = true; return "/nonexistent/ffmpeg" }

	p := h.Profile(context.Background(), 0)
	if p.Encoder != "h264_nvenc" {
		t.Errorf("encoder = %q, want the operator's override", p.Encoder)
	}
	if probed {
		t.Error("probed despite an explicit override — that is ~20s of trial encodes for nothing")
	}
}

// With no override, the encoder is MEASURED rather than assumed. Previously this fell straight
// through to libx264 with a comment claiming the wizard had stored a choice — nothing did, so a
// box with a working GPU silently encoded in software forever.
//
// Detect never errors: "no hardware" is the expected outcome on most machines and software is a
// correct answer. So with a bogus ffmpeg path the probe finds nothing and yields libx264 — which
// is exactly the contract worth pinning.
func TestProfile_NoOverrideProbesAndFallsBackSafely(t *testing.T) {
	t.Parallel()
	h := autoHost()
	h.ffmpegPath = func() string { return "/nonexistent/ffmpeg" }

	_ = h.detectedEncoder(context.Background())
	p := h.Profile(context.Background(), 0)
	if p.Encoder != encode.EncoderSoftware {
		t.Errorf("encoder = %q, want the software fallback when nothing probes clean", p.Encoder)
	}
}

// A viewer pays only the persisted-evidence fingerprint check, never an encoder trial or the full
// machine benchmark. With no reusable evidence, software is the immediately-available fallback.
func TestProfile_NoOverrideDoesNotWaitForProbe(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	h := autoHost()
	h.loadCapabilityEvidence = func(context.Context) (playout.Capacity, bool) {
		return playout.Capacity{}, false
	}
	h.ffmpegPath = func() string {
		close(started)
		<-release
		return "/nonexistent/ffmpeg"
	}

	before := time.Now()
	p := h.Profile(context.Background(), 0)
	if elapsed := time.Since(before); elapsed > 100*time.Millisecond {
		t.Errorf("Profile waited %s for capability detection", elapsed)
	}
	if p.Encoder != encode.EncoderSoftware {
		t.Errorf("encoder = %q, want immediate software while capability detection warms", p.Encoder)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("Profile did not start capability detection in the background")
	}
	close(release)
}

// The probe runs ONCE. It is called per program boundary, and trial-encoding every candidate on
// each one would make every program transition take ~20 seconds.
func TestProfile_ProbesOnlyOnce(t *testing.T) {
	t.Parallel()
	calls := 0
	h := autoHost()
	h.ffmpegPath = func() string { calls++; return "/nonexistent/ffmpeg" }

	for i := 0; i < 5; i++ {
		_ = h.detectedEncoder(context.Background())
	}
	if calls != 1 {
		t.Errorf("probed %d times across 5 programs, want 1 — each probe is ~20s", calls)
	}
}

// Tunes that land together share one evidence load and one background detection: the memos are
// the only thing keeping concurrent first tunes from each starting a benchmark.
func TestProfile_ConcurrentFirstTunesShareOneDetection(t *testing.T) {
	var loads, starts atomic.Int32
	var done sync.WaitGroup
	h := autoHost()
	h.loadCapabilityEvidence = func(context.Context) (playout.Capacity, bool) {
		loads.Add(1)
		return playout.Capacity{}, false
	}
	h.goDetect = func(func(context.Context)) bool { starts.Add(1); return true }

	for range 16 {
		done.Add(1)
		go func() {
			defer done.Done()
			_ = h.Profile(t.Context(), 0)
		}()
	}
	done.Wait()
	if loads.Load() != 1 || starts.Load() != 1 {
		t.Fatalf("evidence loads = %d, detections started = %d; want 1 and 1", loads.Load(), starts.Load())
	}
	if got := h.PublishedCapability(); got.Chosen != "" || got.MaxChannels != 0 {
		t.Fatalf("PublishedCapability before detection finished = %+v, want nothing published", got)
	}
}

// A Host can be given a capacity and cost table up front, and answers CostsFor only for the
// encoder the table was measured on. The tone curve follows its live setting.
func TestNew_PublishesTheInitialCapacityAndCosts(t *testing.T) {
	curve := ""
	h := New(Config{
		ToneCurve:            func() string { return curve },
		InitialMaxChannels:   3,
		InitialMeasuredCosts: &classprobe.MeasuredCosts{Encoder: encode.EncoderSoftware},
	})
	if h.MaxChannels() != 3 || h.DetectReady() {
		t.Fatalf("max = %d ready = %v, want the initial 3 before any detection", h.MaxChannels(), h.DetectReady())
	}
	if h.CostsFor(encode.EncoderSoftware) == nil || h.CostsFor(encode.EncoderNVENC) != nil {
		t.Fatal("CostsFor must answer only for the table's own encoder")
	}
	if got := h.ToneCurve(); got != media.DefaultToneCurve {
		t.Fatalf("ToneCurve with an empty setting = %q, want the default", got)
	}
	curve = string(media.ToneCurveBT2390)
	if got := h.ToneCurve(); got != media.ToneCurveBT2390 {
		t.Fatalf("ToneCurve = %q, want the live setting", got)
	}
}
