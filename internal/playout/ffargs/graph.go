package ffargs

import (
	"strconv"
	"time"

	"github.com/loomarr/loomarr/internal/playout/media"
)

// Seconds formats a duration for ffmpeg's -ss / -t, keeping millisecond precision.
//
// Not strconv on a float: %g would emit exponent notation for small values ("1e-06") which
// ffmpeg parses as a filename-ish token, and %f would pad to six decimals. Milliseconds are
// as fine as a seek is meaningfully accurate.
func Seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 3, 64)
}

// ConformColour and BugPTS are the colour label and the time offset the graphs give every kernel
// input, for tests that rebuild a reference graph from the same stages.
const (
	ConformColour = conformColour
	BugPTS        = bugPTS
)

// gainFilter is the constant-gain audio filter for a filler clip.
//
// ⚠ **A static `volume`, never `loudnorm`.** Single-pass `loudnorm` re-estimates its gain from the
// first samples of every clip, so each break opened with an audible swell (#1512 G6) and the
// filter cost a real-time analysis on the live path. The clip was already measured at ingest
// (`DerivativeQC.Loudness`); the correction is one number, applied identically from the first
// sample. It never rewrites the file on disk.
func gainFilter(gainDB float64) string {
	return "volume=" + strconv.FormatFloat(gainDB, 'f', -1, 64) + "dB"
}

// HDRToSDR is the CPU HDR→SDR filter chain on one curve (a CPU curve: see media.ToneCurve.CPU).
//
// The three steps are not interchangeable and the order is the whole trick:
//
//  1. `zscale=t=linear:npl=100` — decode the source's transfer curve (PQ or HLG; zscale reads
//     which from the stream tags, so one chain covers both) into LINEAR light. Tone-mapping any
//     other representation compresses the wrong quantity. `npl` is the peak luminance the result
//     is normalised against; 100 nits is the SDR reference white this output is headed for.
//  2. `tonemap=tonemap=hable:desat=0` — the actual range compression (curve: ToneCurve). `hable` is the filmic curve:
//     it rolls highlights off gradually instead of clipping them, which matters most on exactly
//     the content that ships as HDR (specular highlights, skies, practical lights). `desat=0`
//     because ffmpeg's default desaturation visibly washes skin tones out.
//  3. `zscale=p=bt709:t=bt709:m=bt709:r=tv` — re-encode into the SDR space the Profile actually
//     targets. Without this the data would be linear-light, which nothing downstream expects.
//
// Step 3 is also what FIXES THE LABELS. Without a tone-map (8-bit SDR pixels from an HDR source)
// the picture is truncated, and worse, ffmpeg carries the source's colour metadata to the output
// when nothing changes it:
//
//	yuv420p,bt2020nc,smpte2084,bt2020
//
// — SDR-range data still announcing itself as PQ/BT.2020. A player that believes the tags applies
// an HDR transfer to SDR pixels, which is worse than doing nothing.
//
// ⚠ **No `-colorspace`/`-color_trc`/`-color_primaries`/`-color_range` output flags are needed, and
// adding them would be cargo.** Measured against a real HDR10 source: this chain alone
// yields `yuv420p,tv,bt709,bt709,bt709`, byte-identical to the same run with all four flags set.
// zscale rewrites the frames' colour properties and ffmpeg propagates them to the stream. A flag
// that asserts what the pixels already prove does nothing.
//
// The corollary matters too: on a build with no zscale, the output keeps the SOURCE's HDR tags,
// and that is CORRECT. The pixels really are still (truncated) BT.2020/PQ data, so tagging them
// bt709 there would replace one lie with another.
//
// It emits no pixel FORMAT either: zscale preserves bit depth, so a 10-bit source is still 10-bit
// here. The existing `format=yuv420p` / `format=nv12,hwupload` step that follows is what takes it
// to 8 bits, which is why this must be inserted BEFORE that step and not after.
func HDRToSDR(curve media.ToneCurve) string {
	return "zscale=t=linear:npl=100," +
		"tonemap=tonemap=" + string(curve) + ":desat=0," +
		"zscale=p=bt709:t=bt709:m=bt709:r=tv"
}
