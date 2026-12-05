package playout

import (
	"strconv"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/media/measure"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/timeline"
)

// ffmpeg argument construction for internal playout (§9.1).
//
// Args are built as a []string, never a shelled-out command line — a filter graph
// contains commas, colons and quotes, and handing that to a shell is how you get an
// injection or an unexplainable parse error.
//
// Shape borrowed from Tunarr/ErsatzTV (prior-art notes are in git history; see #1572):
// options are appended in POSITIONAL buckets, because ffmpeg is order-sensitive in ways
// that are easy to get wrong — an input option after `-i` applies to the *next* input,
// and a filter before its input is a parse error.
//
//	global → per-input (opts then -i) → filter → per-output → output target
//
// The encoder vocabulary (encode.Encoder, its engines and HEVC siblings) lives in internal/media/encode,
// shared with the filler pipeline (#2121).

// Profile is the operator-facing output target: a ladder rung's size, frame rate and bitrates on
// one encoder. ChannelOutput turns it into the OutputProfile the live pipeline (Build) encodes to.
type Profile struct {
	Width     int
	Height    int
	Framerate int
	// VideoBitrate in kbit/s. 0 = let the encoder choose (CRF-ish for software).
	VideoBitrate int
	Encoder      encode.Encoder
	// AudioBitrate in kbit/s; audio is always AAC stereo 48kHz. Fixed deliberately:
	// a varying audio layout across programs breaks `-c copy` exactly like video does,
	// and ErsatzTV's comment about ac3 downmix reinit failures is the warning
	// (prior-art §5).
	AudioBitrate int
}

// DefaultProfile is a conservative 720p/25 H.264 target. Chosen for compatibility over
// quality: this is what a media server will remux to whatever the client wants, so the
// job here is to be universally decodable, not to look best.
func DefaultProfile() Profile {
	return Profile{
		Width: 1280, Height: 720, Framerate: 25,
		VideoBitrate: 4000, Encoder: encode.EncoderSoftware, AudioBitrate: 128,
	}
}

// FillerGain is the static loudness gain an airing gets (#1512 G6): FILLER ONLY, from the loudness
// and true peak measured at ingest against the live `filler.target_lufs`, by the one correction
// rule in `loudness` (#2032). Files are never levelled on disk, so this is the whole correction.
// A library title is never adjusted
// (advert loudness would flatten a film's dynamic range) and gets 0 dB with no note. A filler clip
// that cannot be corrected airs at 0 dB, and note says why, for the caller to log.
//
// ⚠ `a.Source` is the discriminator: set for a resolved filler clip, empty for a library title.
// An empty target means no gain.
func FillerGain(a timeline.Airing, targetLUFS string) (gainDB float64, note string) {
	if a.Source == "" || targetLUFS == "" {
		return 0, ""
	}
	target, err := strconv.ParseFloat(targetLUFS, 64)
	switch {
	case err != nil:
		return 0, "filler.target_lufs is not a number"
	case a.MeasuredLUFS == nil:
		return 0, "filler clip has no ingest loudness measurement"
	}
	gain, _ := measure.LoudnessCorrection(target, *a.MeasuredLUFS, a.MeasuredTruePeak)
	return gain, ""
}

// ChannelOutput is the uniform output for a channel profile: its geometry, cadence and audio
// bitrate, with the maintainer's rate control. The profile's rung bitrate does not drive video.
func ChannelOutput(p Profile) ffargs.OutputProfile {
	return ffargs.Baseline(p.Width, p.Height, p.Framerate, p.AudioBitrate, encode.EngineOf(p.Encoder) != p.Encoder)
}

// FormatOutput is what a channel's packager for class encodes (#1512). The baseline is H.264
// at the profile's geometry for every client and plan, even on a channel whose profile encoder is
// HEVC (ChannelOutput follows the encoder); a premium class is ffargs.PremiumOutput over that
// baseline. ok is false for an unknown class.
func FormatOutput(class ffargs.FormatClass, p Profile) (ffargs.OutputProfile, bool) {
	base := ChannelOutput(p)
	base.HEVC = false
	if class == ffargs.FormatBaseline {
		return base, true
	}
	return ffargs.PremiumOutput(class, base)
}
