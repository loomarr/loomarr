package capability

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout"
)

// Profile is the encode profile at the ladder rung the ResourceBudget admitted a session at,
// resolved against the measured encoder and the operator's quality tier (§9.1: "best picture the
// hardware sustains, then adapt"). A new session takes the best rung that fits and keeps it.
func (h *Host) Profile(ctx context.Context, rung int) playout.Profile {
	enc := encode.Encoder(h.encoder())
	if enc == "" {
		// A matching persisted result is available to this first tune after only its host fingerprint
		// matches. Its real encoder validation runs asynchronously; a miss likewise starts the full
		// benchmark in the background and uses software until a safe result is ready.
		//
		// Falling straight through to libx264 would leave a box with a working GPU silently
		// encoding in software forever. Detect trial-encodes each candidate, so its answer is
		// measured rather than inferred from `ffmpeg -encoders` (which lists encoders the
		// hardware cannot actually run — the exact trap that took a live channel down: the
		// host listed h264_vulkan, the container had no /dev/dri).
		h.reuseEncoderEvidence(ctx)
		enc = encode.EncoderSoftware
		if h.detectReady.Load() {
			enc = h.PublishedEncoder()
		}
		h.warmEncoderDetection(ctx)
	}
	return playout.Resolve(playout.TierFor(h.tier()), enc, rung)
}

// WarmProfile loads the host's persisted encoder evidence ahead of the first tune (#1512 G2: its
// host fingerprint was 0.2 s of a cold first tune). It is cheap (one `ffmpeg -version`); the full
// encoder measurement still starts only on the first demand.
func (h *Host) WarmProfile(ctx context.Context) { h.reuseEncoderEvidence(ctx) }

func (h *Host) reuseEncoderEvidence(ctx context.Context) {
	h.detectEvidence.Do(func() {
		var capacity playout.Capacity
		var ok bool
		if h.loadCapabilityEvidence != nil {
			capacity, ok = h.loadCapabilityEvidence(ctx)
		} else {
			bin, gpu, root := h.capabilityInputs()
			capacity, ok = playout.LoadMatchingObservedCapabilityEvidence(
				ctx, bin, playout.DefaultProfile(), gpu, root, h.log,
			)
		}
		if ok {
			h.publishDetectedCapacity(capacity, true)
		}
	})
}

// warmEncoderDetection starts the expensive host probe once without putting it on a viewer's
// critical path. It runs as the owner's work, not the request's, so one TV disconnecting cannot
// discard the result every later tune needs, and shutdown waits for it.
func (h *Host) warmEncoderDetection(fallback context.Context) {
	h.detectStart.Do(func() {
		detect := func(ctx context.Context) { h.detectedEncoder(ctx) }
		if h.goDetect != nil {
			h.goDetect(detect)
			return
		}
		go detect(context.WithoutCancel(fallback))
	})
}

// detectedEncoder returns the best encoder that actually WORKS here, probing once. Control-plane
// callers may wait for it; Profile deliberately uses warmEncoderDetection + detectReady instead.
//
// Lazily and exactly once per process, which is the only workable timing: a full Detect trials
// every candidate and then measures the winner warm. The first demand starts it asynchronously;
// everything after completion reads the result. A matching persisted hardware result substitutes
// one short real TS encode, while an FFmpeg/GPU/profile mismatch or failed validation performs the
// complete measurement and atomically replaces that evidence.
func (h *Host) detectedEncoder(ctx context.Context) encode.Encoder {
	h.detectOnce.Do(func() {
		bin, gpu, root := h.capabilityInputs()
		cap, reused := playout.DetectObservedWithEvidence(
			ctx, bin, playout.DefaultProfile(), gpu, root, h.processDiagnostics, h.log,
		)
		h.publishDetectedCapacity(cap, reused)
	})
	return h.PublishedEncoder()
}

func (h *Host) capabilityInputs() (bin, gpu, root string) {
	h.inputsOnce.Do(func() {
		if h.ffmpegPath != nil {
			h.capabilityBin = h.ffmpegPath()
		}
		if h.capabilityBin == "" {
			h.capabilityBin = "ffmpeg"
		}
		if h.gpuName != nil {
			h.capabilityGPU = h.gpuName()
		}
		if h.capabilityRoot != nil {
			h.capabilityPath = h.capabilityRoot()
		}
	})
	return h.capabilityBin, h.capabilityGPU, h.capabilityPath
}

func (h *Host) publishDetectedCapacity(cap playout.Capacity, reused bool) {
	h.detectedMu.Lock()
	h.detected = cap.Chosen
	h.detectedMu.Unlock()
	h.maxChannels.Store(int64(cap.MaxChannels))
	if cap.EncodeHostBytes > 0 {
		// Only a real measurement replaces the previous one; a cheap evidence reload carries none.
		h.encodeHostBytes.Store(cap.EncodeHostBytes)
	}
	if h.log != nil {
		skipped := make([]string, 0, len(cap.All))
		for _, c := range cap.All {
			if !c.Works {
				skipped = append(skipped, string(c.Encoder)+": "+c.Err)
			}
		}
		h.log.Info("playout: encoder probed",
			"chosen", cap.Chosen, "measured_max_channels", cap.MaxChannels,
			"reused_verified_evidence", reused, "skipped", skipped)
	}
	h.detectReady.Store(true)
}

// HardwareMissing reports a host whose detection settled on software although it measured a
// working hardware encoder within the last week: a GPU that did not come up this boot. Filler
// upkeep keeps originals while it holds (#3855), so a blip cannot release them all.
func (h *Host) HardwareMissing() bool {
	if !h.detectReady.Load() || !encode.IsSoftware(h.PublishedEncoder()) {
		return false
	}
	_, _, root := h.capabilityInputs()
	return playout.RecentHardwareEvidence(root, time.Now())
}

// PublishedEncoder is the encoder detection published, empty until it has.
func (h *Host) PublishedEncoder() encode.Encoder {
	h.detectedMu.RLock()
	defer h.detectedMu.RUnlock()
	return h.detected
}

// FileEncodeHost is the hardware filler derivatives encode on (#2121), the channels' own: the
// operator's pinned encoder, else the one detection published, and software until detection
// settles. encode.FileFamily then keeps a family without a measured level in software. Nil-safe.
func (h *Host) FileEncodeHost(pinned encode.Encoder) encode.HostProfile {
	enc := pinned
	if enc == "" && h != nil && h.detectReady.Load() {
		enc = h.PublishedEncoder()
	}
	if enc == "" {
		enc = encode.EncoderSoftware
	}
	return encode.HostFor(enc, false, encode.GPUFilters{})
}

// PublishedCapability returns only the encoder result already published by the asynchronous
// capability probe. Dashboard polling must never start or wait for a benchmark.
func (h *Host) PublishedCapability() playout.Capacity {
	if !h.detectReady.Load() {
		return playout.Capacity{}
	}
	return playout.Capacity{Chosen: h.PublishedEncoder(), MaxChannels: int(h.maxChannels.Load())}
}

// EncodeHostBytes is the measured host memory one hardware encode holds, 0 until a trial encode
// has measured it on this host.
func (h *Host) EncodeHostBytes() int64 {
	return h.encodeHostBytes.Load()
}
