// Package media is the vocabulary of what a source is and what it costs to air: the probed
// MediaFormat, its stream class, the picture rectangle and the HDR tone curve. It is a leaf, so
// every playout package can share these types without importing the streaming engine.
package media

import (
	"context"
	"strconv"
	"strings"
)

// MediaFormat is everything a probe tells us about a source that playout might use — the class
// each item airs as (playout's formats.go) needs the codecs; the rest (dimensions, framerate, HDR,
// bit depth, duration, bitrate, container) is captured in the SAME probe so consumers
// (framerate-aware transcode, HDR tone-mapping, quality display) need no second ffprobe. Probe
// once, keep it all. It is probed from the actual media (playout's probe.go), never the media
// server's metadata.
type MediaFormat struct {
	// Video.
	VideoCodec    string // e.g. "h264", "hevc", "mpeg2video" — lowercased; empty when no video
	Width         int
	Height        int
	SampleAspect  Ratio   // a stored pixel's width to its height, e.g. 32:27 on a widescreen DVD
	FrameRate     float64 // frames/sec, from avg_frame_rate; 0 when unknown
	PixelFormat   string  // e.g. "yuv420p", "yuv420p10le" — the 10le suffix signals 10-bit
	ColorTransfer string  // e.g. "smpte2084" (HDR10/PQ), "arib-std-b67" (HLG); "" for SDR
	// VideoPreroll means the container hides a negative-timestamp video packet behind a discard
	// edit. MPEG-TS cannot carry that edit safely, so live playout must decode from the true start
	// instead of copying the hidden preceding GOP into the channel.
	VideoPreroll bool
	// Interlaced is the inventory measurement's field-order fact; the transcode deinterlaces it.
	Interlaced bool
	// Active is the measured picture area inside the coded frame (letterbox and pillarbox bars
	// excluded), in source pixels; zero means the whole frame. The watermark anchors to it.
	Active Rect

	// Audio (the first/primary track — track SELECTION is a separate concern, see playout's audio.go).
	AudioCodec      string // e.g. "aac", "eac3", "ac3" — lowercased; empty when no audio
	AudioChannels   int    // 2 = stereo, 6 = 5.1, …; 0 when unknown
	AudioSampleRate int    // Hz; the live copy format is fixed at 48000

	// Container + overall.
	Container string  // format_name, e.g. "matroska,webm", "mov,mp4,…"; "" when unknown
	Duration  float64 // seconds; 0 when unknown
	Bitrate   int64   // overall bit/s; 0 when unknown
}

// Ratio is Num to Den. The zero Ratio is unknown, which a pixel's shape reads as square.
type Ratio struct{ Num, Den int }

// ParseRatio reads ffprobe's "32:27". Anything that is not two positive numbers, such as the "0:1"
// and "N/A" it prints for unknown, is the zero Ratio.
func ParseRatio(s string) Ratio {
	n, d, _ := strings.Cut(strings.TrimSpace(s), ":")
	num, errN := strconv.Atoi(n)
	den, errD := strconv.Atoi(d)
	if errN != nil || errD != nil || num <= 0 || den <= 0 {
		return Ratio{}
	}
	return Ratio{Num: num, Den: den}
}

// IsHEVCCodec reports whether a codec-name string names HEVC/H.265. ffprobe emits "hevc" but
// some sources/containers label the same codec "h265", so both count — the single place that
// equivalence lives (used by the channel-codec measurement).
func IsHEVCCodec(codec string) bool {
	c := strings.ToLower(codec)
	return c == "hevc" || c == "h265"
}

// TenBit reports whether the video is 10-bit (or deeper) — the `…10le`/`…12le` pixel-format
// suffix. Relevant because some encoders (e.g. h264_nvenc) only do 8-bit, so a 10-bit source
// forces a pixel-format conversion on transcode (a trap recorded in PROGRESS.md).
func (f MediaFormat) TenBit() bool {
	return strings.Contains(f.PixelFormat, "10le") || strings.Contains(f.PixelFormat, "12le")
}

// HDR reports whether the video carries an HDR transfer function (PQ/HLG) — SDR clients need
// tone-mapping on transcode.
func (f MediaFormat) HDR() bool {
	t := strings.ToLower(f.ColorTransfer)
	return t == "smpte2084" || t == "arib-std-b67"
}

// PQ reports whether the video is HDR10-style PQ (SMPTE ST 2084), including Dolby Vision's HDR10
// base layer. An HDR10 output passes it through; HLG is converted like SDR.
func (f MediaFormat) PQ() bool {
	return strings.ToLower(f.ColorTransfer) == "smpte2084"
}

// FormatProber reports a source's MediaFormat. An interface so callers are testable without exec,
// mirroring playout's TrackProber. The concrete prober (FFprobeFormatNextTo) lives in playout.
type FormatProber func(ctx context.Context, input string) (MediaFormat, error)
