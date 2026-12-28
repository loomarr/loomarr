// Package ffargs assembles the ffmpeg arguments and filter graphs for one playout item: pure
// functions from host capabilities, source facts and the channel's uniform output to argv. It starts
// no process and reads no file, so every hardware family is testable on any machine; the playout
// root and the packager spawn what it builds.
//
// The entry points are Build, BuildItem and BuildItemBurning (the Pipeline for one item), the
// Pipeline's ItemArgs and FragmentArgs (the complete command), the channel's output formats
// (FormatClass, OutputProfile) and the software degradation ladder's rung options. The package
// imports only the encoder vocabulary (internal/media/encode), the admission rungs and the media
// facts, so the playout root and its subpackages can all depend on it.
package ffargs

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout/admission"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// The transcode pipeline builder (#1512).
//
// Build is a PURE function from three pieces of data to the ffmpeg arguments for one item:
//
//   - HostProfile: what this host's hardware and ffmpeg build can do. Data, never a probe, so every
//     family is testable on any machine. The composition root fills it from the chosen encoder and
//     the build's filter list (HostFor).
//   - MediaFormat: the source's stream facts, from Loomarr's inventory measurement.
//   - OutputProfile: the channel's one uniform output.
//
// Each hardware family keeps frames on the GPU from decode to encode. A stage leaves the GPU only
// through a DECLARED fallback, recorded in Pipeline.Fallbacks so the caller can log it:
//
//   - decode: the GPU cannot decode this codec/pixel format, or it faulted on this source
//     (IsHardwareDecodeFault). The CPU decodes, and the frames are uploaded once, before the scale.
//   - tonemap: the GPU has no usable tone-mapper. The picture is scaled on the GPU first, then
//     tone-mapped on the CPU at output size, then uploaded again.
//
// Measured on the household Arc (spike #1513): the full-GPU H.264 1080p graph runs at ~0.04 cores
// per stream and 21x, against ~0.16 cores and 11x for a CPU-filter chain.
//
// The host vocabulary (encode.HostProfile, encode.Family, HostFor) and each family's encoder flags
// (encode.VideoArgs) live in internal/media/encode, shared with the filler pipeline (#2121). The graphs
// below are playout's own: every one fits the item to the channel's uniform output.

// OutputProfile is the channel's uniform output (maintainer decisions, #1512).
type OutputProfile struct {
	Width, Height, FPS int
	// HEVC is the premium format's codec (formats.go); the baseline format is H.264.
	HEVC bool
	// HDR is an HDR10 output: HEVC Main10, BT.2020 PQ. PQ sources pass through; SDR and HLG sources
	// are converted (sdrToHDR10). Per-item HDR metadata is stripped; the channel's static HDR10 SEI
	// (hdr10.go) is the only one the stream carries.
	HDR bool
	// Quality is the QVBR quality target; TargetKbps and MaxKbps its average and cap. Each family maps
	// them to its closest equivalent (see videoEncoder).
	Quality, TargetKbps, MaxKbps int
	// GOPSeconds is the closed-GOP length, equal to the segment length: an IDR at every segment cut.
	GOPSeconds int
	AudioKbps  int
	// ToneCurve is the HDR→SDR curve (`playout.tone_curve`, pinned per stream); empty is the default.
	ToneCurve media.ToneCurve
	// SoftwareRung is the software family's degradation rung for this item (softwareladder.go). It
	// changes how the item is decoded, never the output; GPU families ignore it.
	SoftwareRung admission.SoftwareRung
}

// Maintainer's output picture setting (#1512). The target and cap are the 1080p budget;
// lower rungs scale them by pixel count (outputRate).
const (
	outputQuality    = 22
	outputTargetKbps = 8000
	outputMaxKbps    = 12000
	outputGOPSeconds = 1
	// The floor keeps a small rung's cap above what q22 needs on busy motion.
	outputFloorTargetKbps = 1000
	outputFloorMaxKbps    = 1500
)

// Baseline is the uniform output for a channel's geometry, cadence and audio bitrate, with the
// maintainer's rate control. hevc selects the HEVC codec; the profile's rung bitrate does not drive
// video.
func Baseline(width, height, fps, audioKbps int, hevc bool) OutputProfile {
	return OutputProfile{
		Width: width, Height: height, FPS: fps,
		HEVC:       hevc,
		Quality:    outputQuality,
		TargetKbps: outputRate(outputTargetKbps, outputFloorTargetKbps, width, height),
		MaxKbps:    outputRate(outputMaxKbps, outputFloorMaxKbps, width, height),
		GOPSeconds: outputGOPSeconds, AudioKbps: audioKbps,
	}
}

// Budget is the output at the 1080p rate-control budget whatever its geometry: the rung scaling of
// Baseline does not apply. The self-checks encode their small frames at the production rates.
func Budget(width, height, fps, audioKbps int) OutputProfile {
	return OutputProfile{
		Width: width, Height: height, FPS: fps,
		Quality: outputQuality, TargetKbps: outputTargetKbps, MaxKbps: outputMaxKbps,
		GOPSeconds: outputGOPSeconds, AudioKbps: audioKbps,
	}
}

// outputRate scales a 1080p budget by the rung's share of 1080p's pixels, to the nearest
// 100 kbit/s and never below floor or above the 1080p budget (720p: 8000 -> 3600).
func outputRate(at1080p, floor, width, height int) int {
	share := min(float64(width*height)/(1920*1080), 1)
	return max(int(math.Round(float64(at1080p)*share/100))*100, floor)
}

func (o OutputProfile) GOP() int {
	s := o.GOPSeconds
	if s <= 0 {
		s = outputGOPSeconds
	}
	return o.FPS * s
}

// ErrRefused means the host cannot produce this source in real time; the caller shows the slate.
var ErrRefused = errors.New("playout: host cannot transcode this source in real time")

// Pipeline is the built command for one item, in the pieces the live chain splices around its own
// input, seek, map and output options.
type Pipeline struct {
	Family encode.Family
	// PreInput is hardware device setup, hardware decode and probing: global/input options that
	// must precede -i.
	PreInput []string
	// VideoFilter is the -vf graph.
	VideoFilter string
	// VideoEncode is the encoder and its rate control and GOP.
	VideoEncode []string
	// AudioFilter is the -af graph: a filler clip's static loudness gain (WithGain), else empty.
	AudioFilter string
	// AudioEncode is AAC-LC stereo 48 kHz.
	AudioEncode []string
	// Fallbacks names each stage that left the GPU and why ("decode: …", "tonemap: …").
	Fallbacks []string
	// MissingFacts lists the stream facts Loomarr did not supply; non-empty means ffmpeg probes the
	// source itself (today's behaviour) instead of the minimal probe.
	MissingFacts []string
	// Tonemapper is the tone-mapper an HDR graph uses (TonemapperOpenCL, TonemapperLibplacebo or
	// TonemapperCPU); empty for SDR. The live ladder demotes exactly this one (DemoteTonemap).
	Tonemapper string
	// CostClass is what the resource budget charges for this item: the output's format class, or
	// CostHDRConvert for an SDR/HLG item converted into an HDR10 output.
	CostClass FormatClass
	// Watermark: the graph burns in the channel's bug (BuildItem).
	Watermark bool
	// Subtitles: the graph burns in an image subtitle track (BuildItemBurning).
	Subtitles bool
}

const (
	TonemapperOpenCL     = "opencl"
	TonemapperLibplacebo = "libplacebo"
	TonemapperCPU        = "cpu"
)

// minimalProbe is the spike's cold-start win (p95 448 → 348 ms), valid only when Loomarr supplies
// the stream facts ffmpeg would otherwise probe for.
var minimalProbe = []string{"-analyzeduration", "0", "-probesize", "32768", "-fpsprobesize", "0"}

// conformColour labels every output frame BT.709 limited-range, left-sited, in the graph. Without it
// the SPS VUI mirrors each source's colour description and the SPS differs between items. Output
// -color_* flags must not be used instead: on ffmpeg 8 they join format negotiation and insert a
// software auto_scale that fails the VAAPI HDR graph (spike #1513).
// conformSAR squares the pixel aspect ratio. A scaler told a size keeps the source's display aspect
// by setting a SAR (854x480 to 640x360 gives 1281:1280); it lands in the SPS VUI, and a different SPS
// is a decoder re-init at the item boundary.
const conformSAR = "setsar=1"

const conformColour = "setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709:range=tv:chroma_location=left"

// conformHDR10 is conformColour for an HDR10 output: BT.2020 non-constant luminance, PQ.
const conformHDR10 = "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc:range=tv:chroma_location=left"

// stripSideData deletes every frame's side data before an HEVC encode. The encoders copy a frame's
// mastering display and light level into per-item SEI (and DV/HDR10+ metadata where they can), so
// items would differ at every seam; the channel's static HDR10 SEI replaces them (hdr10.go).
const stripSideData = "sidedata=mode=delete"

// sdrToHDR10 converts an SDR (or HLG) frame to HDR10 at its own size. libplacebo maps SDR reference
// white to BT.2408's 203 nits (10-bit PQ code 573, spike 0b). No inverse tone-map: it expands
// highlights, and commercials would glare. The Intel VPP conversion (scale_vaapi to PQ) puts white
// at ~2,600 nits and is never used.
const sdrToHDR10 = "libplacebo=format=p010le:colorspace=bt2020nc:color_primaries=bt2020:color_trc=smpte2084:range=tv"

// conformHDRMetadata drops an HDR source's static metadata after the baseline's tone-map. It rides
// the frames as side data through every family's graph, and the mp4 muxer writes it into the sample
// entry (mdcv/clli), so a tone-mapped film's stsd would differ from every SDR item's and the slate's.
// HEVC outputs strip all side data instead (stripSideData).
const conformHDRMetadata = "sidedata=mode=delete:type=MASTERING_DISPLAY_METADATA,sidedata=mode=delete:type=CONTENT_LIGHT_LEVEL"

// Build returns the pipeline for one source on one host, or ErrRefused. It never draws a watermark:
// breaks are built with it.
func Build(host encode.HostProfile, src media.MediaFormat, out OutputProfile) (Pipeline, error) {
	return BuildItem(host, src, out, nil)
}

// BuildItem is Build for a programme item that carries the channel's bug when wm is non-nil. A host
// that cannot draw it on the GPU gets the bug-free pipeline with the reason in Fallbacks; the bug
// never refuses a programme.
func BuildItem(host encode.HostProfile, src media.MediaFormat, out OutputProfile, wm *Watermark) (Pipeline, error) {
	return BuildItemBurning(host, src, out, wm, nil)
}

// BuildItemBurning is BuildItem that also burns in an image subtitle track when burn is non-nil
// (burnin.go). Like the bug, a host that cannot blend it on the GPU drops it, with the reason in
// Fallbacks; it never refuses a programme.
func BuildItemBurning(host encode.HostProfile, src media.MediaFormat, out OutputProfile, wm *Watermark, burn *SubtitleBurn) (Pipeline, error) {
	b := builder{host: host, src: src, out: out, tonemap: src.HDR() && !out.HDR, convert: out.HDR && !src.PQ(), wm: wm, burn: burn}
	b.p.Family = host.Family
	if out.Premium() {
		switch {
		case host.Family == encode.FamilySoftware || host.Family == encode.FamilyGeneric:
			return Pipeline{}, fmt.Errorf("%w: a premium format needs a GPU family (%s)", ErrRefused, host.Family)
		case b.tonemap:
			// Derivation never pairs a 4K SDR premium with an HDR item; tone-mapping at 4K runs 0.69x
			// on NVIDIA (spike 0b). Seeing one means the channel's formats are stale.
			return Pipeline{}, fmt.Errorf("%w: an SDR premium never carries an HDR item (re-derive the channel's formats)", ErrRefused)
		}
	}
	b.p.AudioEncode = []string{"-c:a", "aac", "-profile:a", "aac_low", "-b:a", strconv.Itoa(out.AudioKbps) + "k", "-ac", "2", "-ar", "48000"}
	if host.Family != encode.FamilyVAAPI && host.Family != encode.FamilyNVENC {
		b.overlay() // no GPU overlay graph: declares the disabled bug
		b.burning() // and the dropped subtitles
	}
	var err error
	switch host.Family {
	case encode.FamilyVAAPI:
		err = b.vaapi()
	case encode.FamilyNVENC:
		err = b.nvenc()
	case encode.FamilyVideoToolbox:
		err = b.videotoolbox()
	case encode.FamilySoftware:
		err = b.software()
	default:
		err = b.generic()
	}
	if err != nil {
		return Pipeline{}, err
	}
	b.p.MissingFacts = missingFacts(src)
	if len(b.p.MissingFacts) == 0 {
		b.p.PreInput = append(b.p.PreInput, minimalProbe...)
	}
	b.p.VideoEncode = videoEncoder(host, out)
	b.p.CostClass = costClass(out, b.convert)
	return b.p, nil
}

// ItemArgs is the complete standalone command for one item: seek, the exact frame count over-asked
// by a tenth of a second (ffmpeg's -frames is not exact; the consumer trims), first video plus the
// chosen audio track, MPEG-TS to stdout.
func (p Pipeline) ItemArgs(input string, seek time.Duration, frames, fps, audioTrack int) []string {
	args := p.itemInput(input, seek, audioTrack)
	if frames > 0 {
		args = append(args, "-frames:v", strconv.Itoa(frames+(fps+9)/10))
	}
	args = p.itemEncode(args)
	return append(args, "-f", "mpegts", "-muxdelay", "0", "-muxpreload", "0", "pipe:1")
}

// FragmentArgs is the channel packager's command for one slot: fragmented MP4 to stdout, one
// fragment per closed GOP (one segment), video on a 90 kHz timescale, the slot's channel offset
// applied. Frames and audio frames are over-asked (ffmpeg's -frames is not exact, spike #1513);
// the packager trims each track to the slot.
func (p Pipeline) FragmentArgs(input string, seek, offset time.Duration, frames, audioFrames int64, fps, audioTrack int) []string {
	args := p.itemInput(input, seek, audioTrack)
	args = append(args,
		"-frames:v", strconv.FormatInt(frames+int64((fps+9)/10), 10),
		"-frames:a", strconv.FormatInt(audioFrames+4, 10))
	args = p.itemEncode(args)
	return append(args, "-video_track_timescale", "90000", "-output_ts_offset", Seconds(offset),
		"-f", "mp4", "-movflags", "empty_moov+default_base_moof+frag_keyframe", "pipe:1")
}

func (p Pipeline) itemInput(input string, seek time.Duration, audioTrack int) []string {
	args := []string{"-hide_banner", "-nostdin", "-nostats", "-loglevel", "error"}
	args = append(args, p.PreInput...)
	if seek > 0 {
		args = append(args, "-ss", Seconds(seek))
	}
	// No chapters: the mp4 muxer writes a film's chapters as a text track, a third track no other
	// item (or the slate) has. No metadata: the first item's would stay in the channel init for good, and a
	// stream title is a udta box the init parsers (the TS writer, CODECS) reject.
	return append(args, "-i", input, "-map", "0:v:0", "-map", "0:a:"+strconv.Itoa(audioTrack), "-map_chapters", "-1", "-map_metadata", "-1")
}

func (p Pipeline) itemEncode(args []string) []string {
	args = append(args, "-vf", p.VideoFilter)
	args = append(args, p.VideoEncode...)
	if p.AudioFilter != "" {
		args = append(args, "-af", p.AudioFilter)
	}
	return append(args, p.AudioEncode...)
}

// WithGain applies a filler clip's static loudness gain (FillerGain) in the audio stage; 0 dB adds
// no filter, which is what a library title gets.
func (p Pipeline) WithGain(gainDB float64) Pipeline {
	p.AudioFilter = ""
	if gainDB != 0 {
		p.AudioFilter = gainFilter(gainDB)
	}
	return p
}

type builder struct {
	host encode.HostProfile
	src  media.MediaFormat
	out  OutputProfile
	// tonemap: an HDR source into an SDR output. convert: an SDR or HLG source into an HDR10 output.
	tonemap, convert bool
	wm               *Watermark
	burn             *SubtitleBurn
	p                Pipeline
}

func (b *builder) fallback(stage, why string) { b.p.Fallbacks = append(b.p.Fallbacks, stage+": "+why) }

// hardwareDecodes reports whether the GPU decodes this source, recording the decode fallback when
// not (encode.HostProfile.DecodeRefusal).
func (b *builder) hardwareDecodes() bool {
	if why := b.host.DecodeRefusal(b.src.VideoCodec, b.src.PixelFormat, b.src.TenBit()); why != "" {
		b.fallback("decode", why)
		return false
	}
	return true
}

// cpuPixelFormat is what a CPU-decoded frame is converted to before it is uploaded: 10-bit stays
// 10-bit for an HDR source so the tone-map sees the full range, and for an HDR10 output.
func (b *builder) cpuPixelFormat() string {
	if b.tonemap || b.out.HDR {
		return "p010le"
	}
	return "nv12"
}

// decodedPixelFormat is the software format of a GPU-decoded frame, for hwdownload.
func (b *builder) decodedPixelFormat() string {
	if b.src.TenBit() {
		return "p010le"
	}
	return "nv12"
}

// scaleFormat is the GPU scaler's output format: 10-bit for HDR10, else 8-bit.
func (b *builder) scaleFormat(p010 string) string {
	if b.out.HDR {
		return p010
	}
	return "nv12"
}

// hdr10Convert is the declared SDR→HDR10 stage: libplacebo on its own Vulkan device, so the frame
// passes through system memory at SOURCE size; the GPU upscales it afterwards (spike 0b: 3.9-4.5x
// on the Arc against 2.2x converting at 4K).
func (b *builder) hdr10Convert() (string, error) {
	if !b.host.Libplacebo {
		return "", fmt.Errorf("%w: an SDR item on an HDR10 channel needs libplacebo", ErrRefused)
	}
	b.fallback("hdr", "libplacebo converts SDR to HDR10 through system memory")
	return sdrToHDR10, nil
}

// fit is the scaler options that fit the picture into the output. An HDR10 picture that fills the
// output gets no pad (pad_cuda takes 8-bit frames only), so its size is stated: from pixels that
// aren't square the scaler's own rounding can stop short of it (720x480 at 32:27 fits 3838x2160),
// and one item of another size than the channel's is a different decoder configuration.
func (b *builder) fit() string {
	if b.out.HDR && b.exactFit() {
		return fmt.Sprintf("w=%d:h=%d", b.out.Width, b.out.Height)
	}
	return fitInto(b.out.Width, b.out.Height)
}

// fitInto is the scaler options that fit the picture as it is displayed into w×h, in square pixels.
// force_original_aspect_ratio alone keeps the shape of the STORED frame, so a 720x480 DVD picture
// whose pixels are 32:27 airs at 3:2 with bars instead of at 16:9 (#4567); reset_sar counts the
// pixels' shape in.
func fitInto(w, h int) string {
	return fmt.Sprintf("w=%d:h=%d:force_original_aspect_ratio=decrease:force_divisible_by=2:reset_sar=1", w, h)
}

// tail is every family's last hardware-agnostic step: square pixels, the channel cadence and the
// BT.709 labels. setsar=1 is load-bearing (#1528): the encoder writes the frame's SAR into the SPS,
// and an item must not differ from the next one there. fitInto's reset_sar leaves 1:1, but a scale to
// a stated size, scale_vt and libplacebo's box keep the source's display aspect in the SAR instead.
// setsar only relabels, so it passes GPU frames through.
func (b *builder) tail() string {
	colour := conformColour
	if b.out.HDR {
		colour = conformHDR10
	}
	if b.out.HEVC {
		colour = stripSideData + "," + colour
	} else {
		colour += "," + conformHDRMetadata
	}
	return fmt.Sprintf("fps=%d,%s,%s", b.out.FPS, conformSAR, colour)
}

func (b *builder) curve() media.ToneCurve { return media.ParseToneCurve(string(b.out.ToneCurve)) }

// gpuTonemapper is the GPU tone-mapper for the curve on this host: the curve's preferred one, then
// the other one that has the curve, or "" when neither does (the CPU tone-map follows). The live
// ladder demotes a tone-mapper that fails to start, so each retry lands on the next.
func (b *builder) gpuTonemapper() string {
	c := b.curve()
	opencl := b.host.TonemapOpenCL && c.OpenCL() != ""
	switch {
	case c.PlaceboFirst() && b.host.Libplacebo:
		return TonemapperLibplacebo
	case opencl:
		return TonemapperOpenCL
	case b.host.Libplacebo:
		return TonemapperLibplacebo
	}
	return ""
}

// openCLTonemap is tonemap_opencl to 8-bit BT.709 limited range on the curve.
func (b *builder) openCLTonemap() string {
	b.p.Tonemapper = TonemapperOpenCL
	return "tonemap_opencl=tonemap=" + b.curve().OpenCL() + ":desat=0:t=bt709:m=bt709:p=bt709:r=tv:format=nv12"
}

// placeboTonemap is libplacebo (its own Vulkan device, CPU frames in and out) to 8-bit BT.709
// limited range on the curve. Declared: the frame crosses system memory both ways.
func (b *builder) placeboTonemap(size string) string {
	b.p.Tonemapper = TonemapperLibplacebo
	b.fallback("tonemap", "libplacebo: the "+size+" frame is copied through system memory")
	return "libplacebo=format=nv12:colorspace=bt709:color_primaries=bt709:color_trc=bt709:range=tv:tonemapping=" + b.curve().Placebo()
}

// cpuChain is the CPU tone-map on the curve, or on its closest CPU curve (declared) when the CPU
// tone-mapper lacks it.
func (b *builder) cpuChain() string {
	b.p.Tonemapper = TonemapperCPU
	c, exact := b.curve().CPU()
	if !exact {
		b.fallback("tonemap", "the CPU tone-mapper has no "+string(b.curve())+"; "+string(c)+" instead")
	}
	return HDRToSDR(c)
}

// cpuTonemap is the declared tone-map fallback for a GPU family: download the already-downscaled
// 10-bit frame, tone-map it on the CPU, convert to 8-bit. The caller re-uploads.
func (b *builder) cpuTonemap() (string, error) {
	why := "no GPU tone-mapper runs " + string(b.curve()) + " on this host"
	if !b.host.CPUTonemap {
		return "", fmt.Errorf("%w: HDR source and no tone-mapper (%s)", ErrRefused, why)
	}
	b.fallback("tonemap", why)
	return "hwdownload,format=p010le," + b.cpuChain() + ",format=nv12", nil
}

func (b *builder) vaapi() error {
	node := b.host.RenderNode
	if node == "" {
		node = encode.RenderNode()
	}
	b.p.PreInput = []string{"-init_hw_device", "vaapi=va:" + node, "-filter_hw_device", "va"}
	var f []string
	hw := b.hardwareDecodes()
	fitted := b.exactFit()
	if hw {
		b.p.PreInput = append(b.p.PreInput, "-hwaccel", "vaapi", "-hwaccel_device", "va", "-hwaccel_output_format", "vaapi")
		if b.src.Interlaced {
			f = append(f, "deinterlace_vaapi")
		}
	} else {
		if b.src.Interlaced {
			f = append(f, "bwdif=mode=send_frame")
		}
		if !b.convert {
			f = append(f, "format="+b.cpuPixelFormat(), "hwupload")
		}
	}
	switch {
	case b.convert:
		if hw {
			f = append(f, "hwdownload", "format="+b.decodedPixelFormat())
		}
		conv, err := b.hdr10Convert()
		if err != nil {
			return err
		}
		if box, ok := b.outputBox(); ok {
			// Letterboxed at the output size in the conversion, so the 10-bit picture needs no pad.
			f, fitted = append(f, conv+box, "hwupload"), true
		} else {
			f = append(f, conv, "hwupload", "scale_vaapi="+b.fit()+":format=p010")
		}
	case !b.tonemap:
		f = append(f, "scale_vaapi="+b.fit()+":format="+b.scaleFormat("p010"))
	default:
		// Scale BEFORE the tone-map: 4K tone-mapping is several times slower.
		f = append(f, "scale_vaapi="+b.fit()+":format=p010")
		switch b.gpuTonemapper() {
		case TonemapperOpenCL:
			// Map the VAAPI surface into OpenCL and back: zero-copy with Intel's compute-runtime
			// ICD. Measured on the household Arc (spike 0b): 8.6x at 1080p, 0.11 cores. With no ICD
			// for this GPU the device derivation fails before any output and the ladder demotes.
			f = append(f, "hwmap=derive_device=opencl", b.openCLTonemap(), "hwmap=derive_device=vaapi:reverse=1")
		case TonemapperLibplacebo:
			// No zero-copy path (ANV cannot import P010 surfaces, spike 0b): 3.4x, 0.23 cores.
			f = append(f, "hwdownload", "format=p010le", b.placeboTonemap("scaled"), "hwupload")
		default:
			tm, err := b.cpuTonemap()
			if err != nil {
				return err
			}
			f = append(f, tm, "hwupload")
		}
	}
	switch {
	case !b.out.HDR:
		// pad_vaapi places the picture at x=0:y=0 unless told to centre it.
		f = append(f, fmt.Sprintf("pad_vaapi=w=%d:h=%d:x=(ow-iw)/2:y=(oh-ih)/2", b.out.Width, b.out.Height))
	case fitted:
		// A 10-bit picture that fills the frame has no letterbox to add.
	case !b.host.TonemapOpenCL:
		return fmt.Errorf("%w: a letterboxed 10-bit picture on VAAPI is padded in OpenCL, which this host cannot map to (#1673)", ErrRefused)
	default:
		// pad_vaapi writes Y=U=V=0 into a P010 frame's bars whatever colour it is given, which
		// shows as green (#1673, measured on the household Arc; its NV12 bars are black). pad_opencl
		// on the surface mapped from VAAPI, like the tone-map, writes 10-bit black at the same speed.
		f = append(f, "hwmap=derive_device=opencl",
			fmt.Sprintf("pad_opencl=w=%d:h=%d:x=(ow-iw)/2:y=(oh-ih)/2:color=black", b.out.Width, b.out.Height),
			"hwmap=derive_device=vaapi:reverse=1")
	}
	if bug, subs := b.overlay(), b.burning(); bug || subs {
		// The shipped OpenCL kernel on the surface mapped from VAAPI, zero-copy both ways
		// (watermark.go, #1613), once for the subtitles and once for the bug above them. Every
		// kernel input carries the output's labels and time base.
		f = append(f, conformColour, "settb=AVTB", "hwmap=derive_device=opencl")
		g, in := strings.Join(f, ",")+"[main]", "main"
		if subs {
			b.p.Subtitles = true
			g += ";" + b.kernelSubtitles() + ";[main][sw][sa]program_opencl=source=" + b.burn.Kernel + ":kernel=blend_bug:inputs=3"
			in = "sub"
		}
		if bug {
			b.p.Watermark = true
			if subs {
				g += "[sub]"
			}
			g += ";" + b.kernelBug() + ";[" + in + "][wm][wa]program_opencl=source=" + b.wm.Kernel + ":kernel=blend_bug:inputs=3"
		}
		b.p.VideoFilter = g + ",hwmap=derive_device=vaapi:reverse=1,format=vaapi," + b.tail()
		return nil
	}
	b.p.VideoFilter = strings.Join(append(f, b.tail()), ",")
	return nil
}

func (b *builder) nvenc() error {
	b.p.PreInput = []string{"-init_hw_device", "cuda=cu:0"}
	filterDevice := "cu"
	hw := b.hardwareDecodes()
	// overlay_cuda blends alpha only onto a yuv420p main (watermark.go).
	bug, subs := b.overlay(), b.burning()
	blend := bug || subs
	mainFormat := "nv12"
	if blend {
		mainFormat = "yuv420p"
	}
	var f []string
	if hw {
		if b.src.Interlaced {
			f = append(f, "bwdif_cuda=mode=send_frame")
		}
	} else {
		if b.src.Interlaced {
			f = append(f, "bwdif=mode=send_frame")
		}
		if !b.convert {
			f = append(f, "format="+b.cpuPixelFormat(), "hwupload_cuda")
		}
	}
	// pad_cuda (like overlay_cuda) takes 8-bit frames only, so an HDR10 frame must reach the encoder
	// already at the output geometry: exactly fitted, boxed by libplacebo, or padded on the CPU.
	fitted := b.exactFit()
	switch {
	case b.convert:
		if hw {
			f = append(f, "hwdownload", "format="+b.decodedPixelFormat())
		}
		conv, err := b.hdr10Convert()
		if err != nil {
			return err
		}
		if box, ok := b.outputBox(); ok {
			// Letterboxed at the output size in the conversion: pad_cuda takes 8-bit frames only.
			f, fitted = append(f, conv+box, "hwupload_cuda"), true
		} else {
			f = append(f, conv, "hwupload_cuda", "scale_cuda="+b.fit()+":format=p010le")
		}
	case !b.tonemap && blend:
		f = append(f, "scale_cuda="+b.fit()+":format="+mainFormat)
	case !b.tonemap:
		f = append(f, "scale_cuda="+b.fit()+":format="+b.scaleFormat("p010le"))
	default:
		// Every HDR path scales in CUDA first and tone-maps the 1080p 10-bit frame.
		f = append(f, "scale_cuda="+b.fit()+":format=p010le")
		switch b.gpuTonemapper() {
		case TonemapperOpenCL:
			// ffmpeg cannot map CUDA frames to OpenCL, so the downscaled frame hops through system
			// memory both ways, which is why this is a declared fallback.
			b.fallback("tonemap", "tonemap_opencl: the scaled frame is copied through system memory")
			filterDevice = "ocl"
			b.p.PreInput = append(b.p.PreInput, "-init_hw_device", "opencl=ocl")
			f = append(f, "hwdownload", "format=p010le", "hwupload", b.openCLTonemap(),
				"hwdownload", "format=nv12", "hwupload_cuda")
		case TonemapperLibplacebo:
			// libplacebo on its own Vulkan device: ffmpeg's Vulkan hwaccel device fails to init
			// with it on the dev GeForce, and the per-spawn device costs ~2 s of start (spike §7).
			f = append(f, "hwdownload", "format=p010le", b.placeboTonemap("scaled"), "hwupload_cuda")
		default:
			tm, err := b.cpuTonemap()
			if err != nil {
				return err
			}
			f = append(f, tm, "hwupload_cuda")
		}
	}
	b.p.PreInput = append(b.p.PreInput, "-filter_hw_device", filterDevice)
	if hw {
		b.p.PreInput = append(b.p.PreInput, "-hwaccel", "cuda", "-hwaccel_device", "cu", "-hwaccel_output_format", "cuda")
	}
	if blend && b.tonemap {
		f = append(f, "scale_cuda=format="+mainFormat)
	}
	switch {
	case !b.out.HDR:
		f = append(f, fmt.Sprintf("pad_cuda=w=%d:h=%d:x=-1:y=-1", b.out.Width, b.out.Height))
	case !fitted:
		b.fallback("pad", "pad_cuda takes 8-bit frames only: the 10-bit letterbox is added on the CPU at output size")
		f = append(f, "hwdownload", "format=p010le", fmt.Sprintf("pad=%d:%d:-1:-1", b.out.Width, b.out.Height), "hwupload_cuda")
	}
	if blend {
		// overlay_cuda outputs the aligned surface (1088 lines at 1080p); passthrough=0 makes the
		// scale a real pass that restores the output geometry and a bug-off-identical SPS. The bug's
		// RGB→YUV matrix is stated, as on the VAAPI path: ffmpeg's unstated default is BT.601, which
		// white survives but a coloured bug does not (#1659); the main is BT.709 limited range.
		// overlay_cuda negotiates one colourspace and range for both inputs, and an untagged main
		// cannot meet the tagged bug once both are CUDA frames, so the main takes the output's own
		// declaration (conformColour, metadata only: tail() declares the same) before the blend.
		g, in := strings.Join(append(f, conformColour), ","), "main"
		if subs {
			// ⚠ The full-frame subtitle canvas reaches the aligned rows, and scaling 1088 lines back
			// to 1080 squeezes them into a green stripe along the bottom: crop them away first.
			b.p.Subtitles = true
			g += "[main];" + b.subtitleSource() + ",hwupload_cuda[sb];[main][sb]overlay_cuda=eof_action=repeat," +
				fmt.Sprintf("crop=w=%d:h=%d:x=0:y=0", b.out.Width, b.out.Height)
			in = "sub"
		}
		if bug {
			b.p.Watermark = true
			g += "[" + in + "];movie=filename=" + b.wm.Straight + ",format=rgba,scale=out_color_matrix=bt709:out_range=tv,format=yuva420p,hwupload_cuda[wm];" +
				"[" + in + "][wm]overlay_cuda=" + b.bugPosition()
		}
		b.p.VideoFilter = g + fmt.Sprintf(",scale_cuda=w=%d:h=%d:format=yuv420p:passthrough=0,", b.out.Width, b.out.Height) + b.tail()
		return nil
	}
	b.p.VideoFilter = strings.Join(append(f, b.tail()), ",")
	return nil
}

// exactFit reports whether the source, fitted to the output, fills it: no letterbox to add.
func (b *builder) exactFit() bool {
	w, h, ok := fitSource(b.src, b.out)
	return ok && w == b.out.Width && h == b.out.Height
}

// outputBox is the libplacebo options that render the converted picture at the OUTPUT size,
// fitted and centred on black: the letterbox in the same pass as the one scaling step, so its edge
// is hard. Boxing at source size and upscaling after blended the rows beside the picture into the
// bars (#1673: Y 142 at row 279 on the Arc, 124 on the GeForce). ok is false when the picture fills
// the output (the GPU upscales it after, the faster path) or its geometry is unknown.
func (b *builder) outputBox() (string, bool) {
	w, h, ok := fitSource(b.src, b.out)
	if !ok || (w == b.out.Width && h == b.out.Height) {
		return "", false
	}
	// Even offsets keep the edge on a chroma row boundary.
	return fmt.Sprintf(":w=%d:h=%d:pos_x=%d:pos_y=%d:pos_w=%d:pos_h=%d:fillcolor=black",
		b.out.Width, b.out.Height, even((b.out.Width-w)/2), even((b.out.Height-h)/2), w, h), true
}

// videotoolbox: VT decode and scale_vt on the GPU. VideoToolbox has no pad and no tone-map filter,
// so the scaled frame is downloaded and padded (and, for HDR, tone-mapped) on the CPU at output
// size; h264_videotoolbox uploads it. scale_vt has no aspect-fit option, so the fitted size is
// computed here from the source facts. UNVERIFIED on a real Mac.
func (b *builder) videotoolbox() error {
	fw, fh, sized := fitSource(b.src, b.out)
	var f []string
	hardwareDecode := sized && b.hardwareDecodes()
	if hardwareDecode && b.src.Interlaced && !b.host.VideoToolboxDeinterlace {
		b.fallback("deinterlace", "this build has no yadif_videotoolbox; CPU decode and deinterlace before scaling")
		hardwareDecode = false
	}
	if hardwareDecode {
		b.p.PreInput = []string{"-hwaccel", "videotoolbox", "-hwaccel_output_format", "videotoolbox_vld"}
		if b.src.Interlaced {
			f = append(f, "yadif_videotoolbox=mode=send_frame")
		}
		// scale_vt preserves the decoded surface's pixel format. hwdownload cannot convert
		// P010 to NV12; download P010 first, then convert for the channel's output below.
		f = append(f, fmt.Sprintf("scale_vt=w=%d:h=%d", fw, fh), "hwdownload", "format="+b.decodedPixelFormat())
	} else {
		if !sized {
			b.fallback("decode", "source geometry unknown")
		}
		if b.src.Interlaced {
			f = append(f, "bwdif=mode=send_frame")
		}
		f = append(f, "scale="+b.fit())
	}
	switch {
	case b.convert:
		// At output size: VideoToolbox scales before the download, so there is no source-size stage.
		conv, err := b.hdr10Convert()
		if err != nil {
			return err
		}
		f = append(f, conv)
	case b.tonemap:
		if !b.host.CPUTonemap {
			return fmt.Errorf("%w: HDR source and no tone-mapper", ErrRefused)
		}
		b.fallback("tonemap", "VideoToolbox has no tone-map filter")
		if !hardwareDecode {
			f = append(f, "format=p010le")
		}
		f = append(f, b.cpuChain())
	}
	format := "format=" + b.scaleFormat("p010le")
	if f[len(f)-1] != format {
		f = append(f, format)
	}
	f = append(f, fmt.Sprintf("pad=%d:%d:-1:-1", b.out.Width, b.out.Height), b.tail())
	b.p.VideoFilter = strings.Join(f, ",")
	return nil
}

// software: libx264 on the CPU, at the item's degradation rung (softwareladder.go). The rung sets
// the decoder shortcuts and a working size the picture is decoded into; HDR is tone-mapped at that
// size, never above 720 lines (maintainer decision). A CPU too slow for the item steps down the
// ladder instead of refusing; only a build with no tone-mapper at all refuses HDR.
//
// Every rung ends in the same scale to the channel geometry, pad, SAR 1:1 and cadence, so a rung
// restart mid-item never changes the output format.
func (b *builder) software() error {
	rung := b.out.SoftwareRung
	b.p.PreInput = append(b.p.PreInput, rungDecoderOptions(rung)...)
	var f []string
	if b.src.Interlaced {
		f = append(f, "bwdif=mode=send_frame")
	}
	lines := rungWorkingLines(rung, heavySource(b.src))
	if b.tonemap {
		if !b.host.CPUTonemap {
			return fmt.Errorf("%w: HDR source and no tone-mapper", ErrRefused)
		}
		if lines == 0 || lines > softwareTonemapLines {
			lines = softwareTonemapLines
		}
	}
	lines = min(lines, b.out.Height)
	// HDR always scales before the tone-map: tone-mapping a 4K frame costs several times more.
	if lines > 0 && (lines < b.out.Height || b.tonemap) {
		f = append(f, "scale="+fitInto(even(b.out.Width*lines/b.out.Height), lines))
	}
	if b.tonemap {
		f = append(f, b.cpuChain())
	}
	if fill := rungTailFill(rung); fill != "" {
		f = append(f, fill)
	}
	f = append(f, "scale="+b.fit(), "format=yuv420p",
		fmt.Sprintf("pad=%d:%d:-1:-1", b.out.Width, b.out.Height), b.tail())
	b.p.VideoFilter = strings.Join(f, ",")
	return nil
}

const softwareTonemapLines = 720

// generic: the designed fallback for encoders outside the certified matrix. Hardware decode without
// an output format (ffmpeg downloads the frames, and falls back to the CPU on its own for anything the
// GPU cannot decode), CPU filters, then the encoder's own upload step.
func (b *builder) generic() error {
	enc := b.host.Encoder
	b.p.PreInput = encode.DeviceInitArgs(enc)
	if len(b.host.DecodeCodecs) > 0 {
		b.p.PreInput = append(b.p.PreInput, encode.DecodeArgs(enc)...)
	}
	b.fallback("filters", "no GPU graph for "+string(enc))
	var f []string
	if b.src.Interlaced {
		f = append(f, "bwdif=mode=send_frame")
	}
	f = append(f, "scale="+b.fit(), fmt.Sprintf("pad=%d:%d:-1:-1", b.out.Width, b.out.Height))
	if b.tonemap {
		if !b.host.CPUTonemap {
			return fmt.Errorf("%w: HDR source and no tone-mapper", ErrRefused)
		}
		f = append(f, b.cpuChain())
	}
	f = append(f, b.tail())
	if up := encode.UploadFilter(enc); up != "" {
		f = append(f, up)
	} else {
		f = append(f, "format=yuv420p")
	}
	b.p.VideoFilter = strings.Join(f, ",")
	return nil
}

// videoEncoder maps the uniform output onto the family's encoder and rate control
// (encode.VideoArgs): the maintainer's quality target and caps, one closed GOP per segment.
func videoEncoder(host encode.HostProfile, out OutputProfile) []string {
	return encode.VideoArgs(host, encode.Video{
		HEVC: out.HEVC, HDR: out.HDR,
		Quality: out.Quality, TargetKbps: out.TargetKbps, MaxKbps: out.MaxKbps,
		GOPFrames: out.GOP(),
	})
}

// missingFacts lists the stream facts minimal probing depends on that the source does not supply.
// The container must declare its streams in a header (Matroska, MP4/MOV): MPEG-TS, AVI and other
// packet-discovered containers need ffmpeg's probe to find their streams at all.
func missingFacts(f media.MediaFormat) []string {
	var missing []string
	add := func(ok bool, name string) {
		if !ok {
			missing = append(missing, name)
		}
	}
	add(f.VideoCodec != "", "video codec")
	add(f.Width > 0 && f.Height > 0, "geometry")
	add(f.FrameRate > 0, "frame rate")
	add(f.PixelFormat != "", "pixel format")
	add(f.AudioCodec != "", "audio codec")
	add(f.AudioChannels > 0, "audio layout")
	add(f.AudioSampleRate > 0, "audio sample rate")
	add(headerContainer(f.Container), "header-declared container")
	return missing
}

func headerContainer(c string) bool {
	return strings.Contains(c, "matroska") || strings.Contains(c, "mp4") || strings.Contains(c, "mov")
}

// fitSize is fitInto computed in Go, for scalers without the options and for what is placed on the
// fitted picture. sar is the shape of the source's pixels. ok is false when the source geometry is
// unknown.
func fitSize(srcW, srcH int, sar media.Ratio, w, h int) (int, int, bool) {
	if srcW <= 0 || srcH <= 0 {
		return 0, 0, false
	}
	if sar.Num > 0 && sar.Den > 0 {
		srcW, srcH = srcW*sar.Num, srcH*sar.Den
	}
	if srcW*h > srcH*w { // wider than the output: width-bound
		return w, even(srcH * w / srcW), true
	}
	return even(srcW * h / srcH), h, true
}

// fitSource is where fitInto puts the item's picture in the output.
func fitSource(src media.MediaFormat, out OutputProfile) (int, int, bool) {
	return fitSize(src.Width, src.Height, src.SampleAspect, out.Width, out.Height)
}

func even(n int) int { return n &^ 1 }
