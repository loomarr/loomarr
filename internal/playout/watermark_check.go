package playout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// The watermark self-check (#1512): does THIS host's GPU overlay draw the bug AND keep
// the programme?
//
// A speed or exit-code gate is worthless here. On ffmpeg n8.1.2 (the image build #1549 replaced), overlay_cuda after
// NVDEC airs an all-green picture with only the bug drawn, at full speed, exit 0, with a correct SPS
// (spike #1532, finding 4) — the same class as tonemap_vaapi's black picture (#1516). So the check
// runs the production graph (BuildItem, the family's real decode, filters and encoder) on a
// hardware-decodable clip and asserts the PICTURE of the encoded output:
//
//   - the programme survives: outside the bug, the bug-on frame matches the bug-off frame;
//   - the bug is present, where placement says, at the expected blend: 65% white over the measured
//     background, which also proves the host blends the bug as straight alpha (a premultiplied
//     reading lands far from the expected luma);
//   - the bug's colour is right: a white bug's U and V blend toward neutral 128 (bugChroma), since a
//     blend can get luma exact and still tint the bug, as stock overlay_opencl did over NV12 (#1595);
//   - the bug-on SPS and PPS are byte-identical to the bug-off ones, because breaks air bug-off in
//     the same channel stream and a parameter-set change there resets decoders;
//   - and, only once the picture is right, the overlay keeps pace (overlaySpeed): on the household
//     Arc, overlay_vaapi drew a correct bug at 1.25x realtime, which made a cold tune's first
//     manifest ~3.4 s (#1595). Speed is a gate here, never the only one.
//
// Any failure disables the watermark on the host (HostProfile.Overlay false), including a VAAPI host
// whose GPU has no OpenCL runtime: the kernel graph fails at the device derivation. It is never
// moved to the CPU. A failure on speed alone is measured again first (WatermarkCheckResult.Slow).

// WatermarkCheckResult is the self-check's verdict and what it measured.
type WatermarkCheckResult struct {
	Works bool
	// Colour is whether a coloured bug blends right too (#1659): the same assertions against a
	// coloured test bug's BT.709 Y, U and V. Without it, coloured looks air in white.
	Colour bool
	// Detail is why the check failed, or the measurements when it passed.
	Detail string
	// ColourDetail is why the coloured check failed.
	ColourDetail string
	// Slow is whether Works or Colour is false only because the overlay missed its speed budget. The
	// picture was right, and a GPU busy with viewers reads the same as one too weak for the overlay,
	// so the caller measures again before it keeps the verdict.
	Slow bool
}

// errOverlaySlow marks a check that failed on speed alone (WatermarkCheckResult.Slow).
var errOverlaySlow = errors.New("the overlay is too slow to air")

const (
	checkWidth, checkHeight, checkFPS = 1920, 1080, 25
	// checkFrames is how many frames each check encode runs: enough that the overlay's per-frame
	// cost, not process start-up, dominates the timing (overlaySpeed).
	checkFrames      = 100
	checkClipSeconds = float64(checkFrames)/checkFPS + 0.2 // a few frames over: -frames:v must be reachable
	checkBug         = 64                                  // the test bug: a white square
	// checkAlpha is the test square's, not a channel's: the blend is linear in alpha, so the check
	// proves the convention and range at any opacity, and 0.65 keeps a full-range white's miss (13)
	// well clear of bugTolerance. The channel default (0.40, #1617) would leave it at 8.
	checkAlpha = 166.0 / 255
	// checkFrame is the decoded frame compared; past the first so the overlay has settled.
	checkFrame = 12
	// pictureTolerance is the mean absolute luma difference allowed outside the bug: two encodes
	// of the same picture differ by rate control, not by picture.
	pictureTolerance = 3.0
	// bugTolerance is the allowed distance from the expected blend, in coded luma. A wrong alpha
	// convention misses by 50+ levels and a full-range white by 0.651×20 ≈ 13 (#1541); a correct
	// blend measured within 1 (NVENC, SDR and tone-mapped HDR, scripts/watermark-overlay-matrix.sh).
	bugTolerance = 6.0
	// overlayFrameBudget is the most the overlay may add per frame over the bug-off graph (#1595):
	// NVENC's overlay_cuda measured 2.2-2.9 ms, the household Arc's overlay_vaapi ~32 ms. At 24 fps
	// the budget bounds the overlay's share of a cold tune's 4 s first-manifest burst to ~1 s.
	overlayFrameBudget = 10 * time.Millisecond
)

// overlaySpeed fails an overlay that adds more than overlayFrameBudget per frame to the bug-off
// graph's encode of the same frames.
func overlaySpeed(off, on time.Duration, frames int) error {
	if added := (on - off) / time.Duration(frames); added > overlayFrameBudget {
		return fmt.Errorf("%w: +%.1f ms per frame over the bug-off graph (budget %v; %d frames in %v with the bug, %v without)",
			errOverlaySlow, float64(added.Microseconds())/1000, overlayFrameBudget, frames, on.Round(time.Millisecond), off.Round(time.Millisecond))
	}
	return nil
}

// WatermarkCheck runs the self-check for host's family in dir (scratch space it may fill).
func WatermarkCheck(ctx context.Context, ffmpeg string, host encode.HostProfile, dir string) WatermarkCheckResult {
	if host.Family != encode.FamilyVAAPI && host.Family != encode.FamilyNVENC {
		return WatermarkCheckResult{Detail: "no GPU overlay in the " + string(host.Family) + " family"}
	}
	fail := func(format string, a ...any) WatermarkCheckResult {
		return WatermarkCheckResult{Detail: fmt.Sprintf(format, a...)}
	}
	// The test sources are written here before the test bug is, so the scratch dir is made first:
	// the caller passes a fresh path and removes it afterwards.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fail("scratch dir: %v", err)
	}
	host.Overlay = true
	var details, colourDetails []string
	colour, slow := true, false
	for _, class := range checkClasses(host) {
		src, err := class.make(ctx, ffmpeg, dir)
		if err != nil {
			if class.optional {
				details = append(details, class.name+": not checked ("+FirstLine(err.Error())+")")
				continue
			}
			return fail("%s source: %v", class.name, err)
		}
		for _, target := range []checkTarget{checkWhite, checkColour} {
			if target == checkColour && !colour {
				continue
			}
			wm, err := writeCheckBugOf(dir, target)
			if err != nil {
				return fail("write test bug: %v", err)
			}
			d, err := checkClass(ctx, ffmpeg, host, class.facts, src, wm, target, filepath.Join(dir, class.name+"-"+target.name))
			switch {
			case err != nil && target == checkWhite:
				r := fail("%s: %v", class.name, err)
				r.Slow = errors.Is(err, errOverlaySlow)
				return r
			case err != nil:
				// A coloured miss keeps the bug, in white (#1659 Q2): the programme still carries a logo.
				colour, slow = false, errors.Is(err, errOverlaySlow)
				colourDetails = append(colourDetails, class.name+": "+err.Error())
			case target == checkWhite:
				details = append(details, class.name+": "+d)
			}
		}
	}
	r := WatermarkCheckResult{Works: true, Colour: colour, Slow: slow, Detail: strings.Join(details, "; ")}
	if !colour {
		r.ColourDetail = strings.Join(colourDetails, "; ")
	}
	return r
}

type checkSource struct {
	name     string
	facts    media.MediaFormat
	optional bool
	make     func(ctx context.Context, ffmpeg, dir string) (string, error)
}

// checkClasses are the programme classes the host airs: SDR H.264 always; HDR10 HEVC when the host
// tone-maps (its graph differs: 10-bit decode, tone-map, then the overlay). The HDR fixture needs
// libx265; a build without it checks SDR only and says so.
func checkClasses(host encode.HostProfile) []checkSource {
	classes := []checkSource{{
		name: "sdr",
		facts: media.MediaFormat{VideoCodec: "h264", Width: checkWidth, Height: checkHeight, FrameRate: checkFPS,
			PixelFormat: "yuv420p", Container: "matroska,webm"},
		make: func(ctx context.Context, ffmpeg, dir string) (string, error) {
			return synthWatermarkClip(ctx, ffmpeg, filepath.Join(dir, "sdr.mkv"),
				"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=%d:duration=%.1f", checkWidth, checkHeight, checkFPS, checkClipSeconds),
				"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "25")
		},
	}}
	if host.TonemapOpenCL || host.Libplacebo || host.CPUTonemap {
		classes = append(classes, checkSource{
			name: "hdr", optional: true,
			facts: media.MediaFormat{VideoCodec: "hevc", Width: checkWidth, Height: checkHeight, FrameRate: checkFPS,
				PixelFormat: "yuv420p10le", ColorTransfer: "smpte2084", Container: "matroska,webm"},
			make: func(ctx context.Context, ffmpeg, dir string) (string, error) {
				return synthWatermarkClip(ctx, ffmpeg, filepath.Join(dir, "hdr.mkv"),
					"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=%d:duration=%.1f", checkWidth, checkHeight, checkFPS, checkClipSeconds),
					"-vf", "zscale=tin=bt709:min=bt709:pin=bt709:rin=tv:t=smpte2084:p=bt2020:m=bt2020nc:r=tv:npl=203,format=yuv420p10le",
					"-c:v", "libx265", "-preset", "ultrafast",
					"-x265-params", "log-level=error:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc",
					"-color_primaries", "bt2020", "-color_trc", "smpte2084", "-colorspace", "bt2020nc")
			},
		})
	}
	return classes
}

func synthWatermarkClip(ctx context.Context, ffmpeg, out string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	full := append([]string{"-hide_banner", "-nostdin", "-loglevel", "error", "-y"}, args...)
	if b, err := exec.CommandContext(ctx, ffmpeg, append(full, out)...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%w: %s", err, bytes.TrimSpace(b))
	}
	return out, nil
}

// checkClass encodes src bug-off and bug-on through the production graph and compares them.
func checkClass(ctx context.Context, ffmpeg string, host encode.HostProfile, facts media.MediaFormat, src string, wm *ffargs.Watermark, target checkTarget, prefix string) (string, error) {
	out := ffargs.Budget(checkWidth, checkHeight, checkFPS, 128)
	// encode runs the graph over checkFrames and returns its wall time, which overlaySpeed compares.
	encode := func(bug *ffargs.Watermark, path string) (time.Duration, error) {
		p, err := ffargs.BuildItem(host, facts, out, bug)
		if err != nil {
			return 0, err
		}
		if bug != nil && !p.Watermark {
			return 0, fmt.Errorf("the graph has no overlay: %s", strings.Join(p.Fallbacks, "; "))
		}
		args := append([]string{"-hide_banner", "-nostdin", "-loglevel", "error", "-y"}, p.PreInput...)
		args = append(args, "-i", src, "-map", "0:v:0", "-frames:v", strconv.Itoa(checkFrames), "-vf", p.VideoFilter)
		args = append(append(args, p.VideoEncode...), "-f", "h264", path)
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		start := time.Now()
		if b, err := exec.CommandContext(ctx, ffmpeg, args...).CombinedOutput(); err != nil {
			return 0, fmt.Errorf("encode: %w: %s", err, FirstLine(string(bytes.TrimSpace(b))))
		}
		return time.Since(start), nil
	}
	off, on := prefix+"-off.h264", prefix+"-on.h264"
	offTook, err := encode(nil, off)
	if err != nil {
		return "", fmt.Errorf("bug off: %w", err)
	}
	onTook, err := encode(wm, on)
	if err != nil {
		return "", fmt.Errorf("bug on: %w", err)
	}
	offRaw, err := os.ReadFile(off)
	if err != nil {
		return "", err
	}
	onRaw, err := os.ReadFile(on)
	if err != nil {
		return "", err
	}
	if err := sameParameterSets(offRaw, onRaw); err != nil {
		return "", err
	}
	offYUV, err := decodeFrame(ctx, ffmpeg, off, checkFrame)
	if err != nil {
		return "", err
	}
	onYUV, err := decodeFrame(ctx, ffmpeg, on, checkFrame)
	if err != nil {
		return "", err
	}
	x, y := wm.Position(facts, out)
	bug := media.Rect{X: x, Y: y, W: wm.Width, H: wm.Height}
	luma := checkWidth * checkHeight
	m := compareBugTo(offYUV[:luma], onYUV[:luma], checkWidth, bug, target.y)
	switch {
	case m.pictureMean < 16.5:
		return "", fmt.Errorf("the bug-off picture is black (YAVG %.1f): the fixture or the graph is broken", m.pictureMean)
	case m.pictureDiff > pictureTolerance:
		return "", fmt.Errorf("the overlay lost the programme picture: outside the bug, mean |ΔY| %.1f vs bug-off (YAVG on %.1f, off %.1f)",
			m.pictureDiff, m.onMean, m.pictureMean)
	case math.Abs(m.bugLuma-m.bugWant) > bugTolerance:
		return "", fmt.Errorf("the bug is wrong: luma %.1f where a 65%% %s blend is %.1f (background %.1f)", m.bugLuma, target.name, m.bugWant, m.bugBackground)
	}
	if err := bugChromaOf(offYUV, onYUV, bug, target); err != nil {
		return "", err
	}
	if err := overlaySpeed(offTook, onTook, checkFrames); err != nil {
		return "", err
	}
	return fmt.Sprintf("picture ΔY %.2f, bug luma %.1f (want %.1f over %.1f), SPS/PPS identical, %d frames in %v with the bug, %v without",
		m.pictureDiff, m.bugLuma, m.bugWant, m.bugBackground, checkFrames, onTook.Round(time.Millisecond), offTook.Round(time.Millisecond)), nil
}

// checkTarget is a test bug's colour: its sRGB value and the coded BT.709 limited-range Y, U and V a
// correct overlay blends toward.
type checkTarget struct {
	name    string
	rgb     color.NRGBA
	y, u, v float64
}

// bt709Target is the target for an sRGB colour (Rec. ITU-R BT.709 luma, limited range).
func bt709Target(name string, c color.NRGBA) checkTarget {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	y := 0.2126*r + 0.7152*g + 0.0722*b
	return checkTarget{name: name, rgb: c, y: 16 + 219*y, u: 128 + 224*(b-y)/1.8556, v: 128 + 224*(r-y)/1.5748}
}

var (
	checkWhite = bt709Target("white", color.NRGBA{255, 255, 255, 255})
	// checkColour is the coloured target (#1659): the token green (lock, #3DD68C), whose BT.601 and
	// BT.709 luma differ by ~16 full-range levels (~9 coded at the check alpha, past bugTolerance),
	// so a bug converted with an unstated matrix fails it.
	checkColour = bt709Target("green", color.NRGBA{0x3D, 0xD6, 0x8C, 255})
)

// writeCheckBugOf writes a test bug of the target's colour.
func writeCheckBugOf(dir string, target checkTarget) (*ffargs.Watermark, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	c := target.rgb
	c.A = uint8(math.Round(checkAlpha * 255))
	img := image.NewNRGBA(image.Rect(0, 0, checkBug, checkBug))
	for y := 0; y < checkBug; y++ {
		for x := 0; x < checkBug; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	name := "bug.png"
	if target != checkWhite {
		name = "bug-" + target.name + ".png"
	}
	wm := &ffargs.Watermark{Straight: filepath.Join(dir, name),
		Width: checkBug, Height: checkBug, Corner: ffargs.CornerTopRight, MarginX: 96, MarginY: 54}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	if err := os.WriteFile(wm.Straight, buf.Bytes(), 0o644); err != nil {
		return nil, err
	}
	kernel, err := WriteBlendKernel(dir)
	if err != nil {
		return nil, err
	}
	wm.Kernel = kernel
	if !ffargs.SafeGraphPath(wm.Straight) {
		return nil, errors.New("scratch directory path needs escaping: " + dir)
	}
	return wm, nil
}

// decodeFrame decodes frame n of an H.264 elementary stream to its coded yuv420p planes.
func decodeFrame(ctx context.Context, ffmpeg, path string, n int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-i", path,
		"-vf", "select=eq(n\\,"+strconv.Itoa(n)+")", "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1")
	cmd.Stderr = &stderr
	yuv, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w: %s", filepath.Base(path), err, FirstLine(stderr.String()))
	}
	if len(yuv) != checkWidth*checkHeight*3/2 {
		return nil, fmt.Errorf("decode %s: %d yuv420p bytes, want %dx%d", filepath.Base(path), len(yuv), checkWidth, checkHeight)
	}
	return yuv, nil
}

type bugMeasure struct {
	pictureMean, onMean, pictureDiff float64
	bugLuma, bugWant, bugBackground  float64
}

// compareBug measures the programme outside the bug (with a guard band for chroma and coding
// bleed) and the bug's interior against the expected straight-alpha blend of limited-range white.
func compareBug(off, on []byte, width int, bug media.Rect) bugMeasure {
	return compareBugTo(off, on, width, bug, checkWhite.y)
}

// compareBugTo is compareBug for a test bug of coded luma bugY.
func compareBugTo(off, on []byte, width int, bug media.Rect, bugY float64) bugMeasure {
	const guard, inset = 8, 6
	var m bugMeasure
	var nOut, nIn float64
	for i := range off {
		x, y := i%width, i/width
		o, b := float64(off[i]), float64(on[i])
		m.pictureMean += o
		m.onMean += b
		inGuard := x >= bug.X-guard && x < bug.X+bug.W+guard && y >= bug.Y-guard && y < bug.Y+bug.H+guard
		inBug := x >= bug.X+inset && x < bug.X+bug.W-inset && y >= bug.Y+inset && y < bug.Y+bug.H-inset
		switch {
		case inBug:
			m.bugLuma += b
			m.bugBackground += o
			m.bugWant += checkAlpha*bugY + (1-checkAlpha)*o
			nIn++
		case !inGuard:
			m.pictureDiff += math.Abs(o - b)
			nOut++
		}
	}
	total := float64(len(off))
	m.pictureMean /= total
	m.onMean /= total
	m.pictureDiff /= nOut
	m.bugLuma /= nIn
	m.bugWant /= nIn
	m.bugBackground /= nIn
	return m
}

// bugChroma checks the bug's colour in two decoded yuv420p frames: inside the bug, U and V are the
// white bug's neutral 128 blended at the check alpha over the bug-off chroma. The luma assertion
// cannot see a cast: stock overlay_opencl over NV12 got luma exact and pulled V toward 0 (#1595).
func bugChroma(off, on []byte, bug media.Rect) error { return bugChromaOf(off, on, bug, checkWhite) }

// bugChromaOf is bugChroma for the target's U and V.
func bugChromaOf(off, on []byte, bug media.Rect, target checkTarget) error {
	const inset = 4 // chroma samples in from the bug's edge, past the 2x2 alpha blending and coding bleed
	cw, ch := checkWidth/2, checkHeight/2
	for p, name := range []string{"U", "V"} {
		bugC := []float64{target.u, target.v}[p]
		base := checkWidth*checkHeight + p*cw*ch
		var got, want, n float64
		for y := bug.Y/2 + inset; y < (bug.Y+bug.H)/2-inset; y++ {
			for x := bug.X/2 + inset; x < (bug.X+bug.W)/2-inset; x++ {
				got += float64(on[base+y*cw+x])
				want += checkAlpha*bugC + (1-checkAlpha)*float64(off[base+y*cw+x])
				n++
			}
		}
		if got, want = got/n, want/n; math.Abs(got-want) > bugTolerance {
			return fmt.Errorf("the bug's colour is wrong: %s %.1f where a %s blend is %.1f", name, got, target.name, want)
		}
	}
	return nil
}

// sameParameterSets compares the first SPS and PPS of two H.264 elementary streams.
func sameParameterSets(off, on []byte) error {
	for _, kind := range []struct {
		name string
		typ  byte
	}{{"SPS", 7}, {"PPS", 8}} {
		a, b := firstNAL(off, kind.typ), firstNAL(on, kind.typ)
		if a == nil || b == nil {
			return fmt.Errorf("no %s in the encoded stream", kind.name)
		}
		if !bytes.Equal(a, b) {
			return fmt.Errorf("bug-on %s differs from bug-off (%x vs %x): a programme and a break would reset the decoder", kind.name, b, a)
		}
	}
	return nil
}

// firstNAL returns the first Annex B NAL unit of the given type, start code excluded.
func firstNAL(stream []byte, typ byte) []byte {
	for i := 0; i+3 < len(stream); i++ {
		if stream[i] != 0 || stream[i+1] != 0 || stream[i+2] != 1 {
			continue
		}
		start := i + 3
		if start < len(stream) && stream[start]&0x1f == typ {
			end := bytes.Index(stream[start:], []byte{0, 0, 1})
			if end < 0 {
				return stream[start:]
			}
			nal := stream[start : start+end]
			return bytes.TrimRight(nal, "\x00") // a 4-byte start code's leading zero
		}
	}
	return nil
}
