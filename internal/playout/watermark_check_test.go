package playout

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// frame is a flat luma frame with an optional square painted in.
func frame(bg byte, sq media.Rect, v byte) []byte {
	y := make([]byte, checkWidth*checkHeight)
	for i := range y {
		x, r := i%checkWidth, i/checkWidth
		if x >= sq.X && x < sq.X+sq.W && r >= sq.Y && r < sq.Y+sq.H {
			y[i] = v
		} else {
			y[i] = bg
		}
	}
	return y
}

// A drawn, correct bug is still a failure when the overlay cannot keep pace (#1595): on the
// household Arc, overlay_vaapi made every 1 s fragment take ~800 ms instead of ~40 (1.25x realtime),
// so a cold tune's first fragment took ~1 s and its first manifest ~3.4 s. NVENC's overlay_cuda adds
// nothing measurable. The verdict is the overlay's added cost per frame over the bug-off graph.
func TestOverlaySpeed_DisablesAnOverlayThatCannotKeepPace(t *testing.T) {
	for _, tc := range []struct {
		name    string
		off, on time.Duration
		ok      bool
	}{
		// The Arc's measured rates, bug-off and bug-on (40 and ~800 ms per 24 frames), plus start-up.
		{"Arc overlay_vaapi", 150*time.Millisecond + checkFrames*40*time.Millisecond/24, 150*time.Millisecond + checkFrames*800*time.Millisecond/24, false},
		{"NVENC overlay_cuda, HDR (measured)", 883 * time.Millisecond, 1175 * time.Millisecond, true},
		{"on the budget", time.Second, time.Second + checkFrames*overlayFrameBudget, true},
		{"just over it", time.Second, time.Second + checkFrames*overlayFrameBudget + time.Millisecond, false},
	} {
		err := overlaySpeed(tc.off, tc.on, checkFrames)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok %v", tc.name, err, tc.ok)
		}
	}
}

// The n8.1.2 overlay_cuda failure (#1532 finding 4): the bug is drawn, the programme is gone (all
// green: Y 0), exit 0. The gate's measurement must see the lost picture, not the drawn bug.
func TestCompareBug_SeesTheLostProgramme(t *testing.T) {
	bug := media.Rect{X: 1680, Y: 54, W: 64, H: 64}
	want := byte(math.Round(checkAlpha*235 + (1-checkAlpha)*120))
	good := compareBug(frame(120, media.Rect{}, 0), frame(120, bug, want), checkWidth, bug)
	if good.pictureDiff > pictureTolerance || math.Abs(good.bugLuma-good.bugWant) > bugTolerance {
		t.Fatalf("a correct overlay fails the measurement: %+v", good)
	}
	green := compareBug(frame(120, media.Rect{}, 0), frame(0, bug, want), checkWidth, bug)
	if green.pictureDiff <= pictureTolerance {
		t.Errorf("all-green programme passes: ΔY %.1f", green.pictureDiff)
	}
	// A straight bug through a premultiplied blend (or the reverse) misses the expected luma.
	// So does a full-range white (#1541): 255 where limited-range white is 235, off by 0.651×20 ≈ 13.
	for _, wrong := range []byte{235, byte(math.Round(checkAlpha*checkAlpha*235 + (1-checkAlpha)*120)),
		byte(math.Round(checkAlpha*255 + (1-checkAlpha)*120))} {
		m := compareBug(frame(120, media.Rect{}, 0), frame(120, bug, wrong), checkWidth, bug)
		if math.Abs(m.bugLuma-m.bugWant) <= bugTolerance {
			t.Errorf("bug luma %d passes against %.1f", wrong, m.bugWant)
		}
	}
	// No bug at the placed position.
	if m := compareBug(frame(120, media.Rect{}, 0), frame(120, media.Rect{}, 0), checkWidth, bug); math.Abs(m.bugLuma-m.bugWant) <= bugTolerance {
		t.Error("a missing bug passes")
	}
}

// yuvFrame is a yuv420p check frame: a flat background with the square sq in another colour.
func yuvFrame(bg, in [3]byte, sq media.Rect) []byte {
	f := frame(bg[0], sq, in[0])
	for _, n := range []int{1, 2} {
		for r := 0; r < checkHeight/2; r++ {
			for x := 0; x < checkWidth/2; x++ {
				c := bg[n]
				if 2*x >= sq.X && 2*x < sq.X+sq.W && 2*r >= sq.Y && 2*r < sq.Y+sq.H {
					c = in[n]
				}
				f = append(f, c)
			}
		}
	}
	return f
}

// The luma assertion cannot see a colour cast: stock overlay_opencl over NV12 blended the bug's
// luma exactly and pulled V toward 0, a green bug (#1595). A white bug's chroma is neutral, so the
// blend's U and V are 128·a + background·(1-a), and the check asserts them too.
func TestBugChroma_SeesAColourCast(t *testing.T) {
	bug := media.Rect{X: 1680, Y: 54, W: 64, H: 64}
	bg := [3]byte{120, 90, 170}
	blend := func(c byte, white float64) byte {
		return byte(math.Round(checkAlpha*white + (1-checkAlpha)*float64(c)))
	}
	good := [3]byte{blend(bg[0], 235), blend(bg[1], 128), blend(bg[2], 128)}
	off := yuvFrame(bg, bg, media.Rect{})
	if err := bugChroma(off, yuvFrame(bg, good, bug), bug); err != nil {
		t.Fatalf("a correct blend fails: %v", err)
	}
	for name, wrong := range map[string][3]byte{
		"V pulled to 0 (stock overlay_opencl)": {good[0], good[1], blend(bg[2], 0)},
		"no chroma blend":                      {good[0], bg[1], bg[2]},
	} {
		if err := bugChroma(off, yuvFrame(bg, wrong, bug), bug); err == nil {
			t.Errorf("%s passes", name)
		}
	}
}

// The coloured target (#1659 Q2): a bug converted with BT.709 passes, the same bug converted with
// ffmpeg's unstated BT.601 default (the CUDA path before its explicit step) fails on luma or chroma,
// and so does a white bug where a coloured one was expected.
func TestColourTarget_SeesTheWrongMatrix(t *testing.T) {
	if checkWhite.y != 235 || checkWhite.u != 128 || checkWhite.v != 128 {
		t.Fatalf("white target %+v, want 235/128/128", checkWhite)
	}
	bug := media.Rect{X: 1680, Y: 54, W: 64, H: 64}
	bg := [3]byte{120, 128, 128}
	blend := func(c byte, v float64) byte { return byte(math.Round(checkAlpha*v + (1-checkAlpha)*float64(c))) }
	r, g, b := float64(checkColour.rgb.R)/255, float64(checkColour.rgb.G)/255, float64(checkColour.rgb.B)/255
	y601 := 0.299*r + 0.587*g + 0.114*b
	bt601 := [3]float64{16 + 219*y601, 128 + 224*(b-y601)/1.772, 128 + 224*(r-y601)/1.402}
	off := yuvFrame(bg, bg, media.Rect{})
	passes := func(t3 [3]float64) bool {
		in := [3]byte{blend(bg[0], t3[0]), blend(bg[1], t3[1]), blend(bg[2], t3[2])}
		on := yuvFrame(bg, in, bug)
		m := compareBugTo(off[:checkWidth*checkHeight], on[:checkWidth*checkHeight], checkWidth, bug, checkColour.y)
		return math.Abs(m.bugLuma-m.bugWant) <= bugTolerance && bugChromaOf(off, on, bug, checkColour) == nil
	}
	if !passes([3]float64{checkColour.y, checkColour.u, checkColour.v}) {
		t.Fatal("a correct BT.709 coloured blend fails")
	}
	if passes(bt601) {
		t.Error("a BT.601-converted coloured bug passes")
	}
	if passes([3]float64{235, 128, 128}) {
		t.Error("a white bug passes the coloured target")
	}
}

func TestSameParameterSets(t *testing.T) {
	sps := []byte{0x67, 0x64, 0x00, 0x28, 0xac, 0xd9, 0x40, 0x78, 0x02, 0x27, 0xe5, 0x80}
	sps1088 := []byte{0x67, 0x64, 0x00, 0x28, 0xac, 0xd9, 0x40, 0x78, 0x04, 0x4f, 0xcb, 0x80}
	pps := []byte{0x68, 0xeb, 0xe3, 0xcb, 0x22, 0xc0}
	stream := func(s []byte) []byte {
		out := append([]byte{0, 0, 0, 1}, s...)
		out = append(append(out, 0, 0, 0, 1), pps...)
		return append(append(out, 0, 0, 1, 0x65), 0x88, 0x84)
	}
	if err := sameParameterSets(stream(sps), stream(sps)); err != nil {
		t.Errorf("identical streams: %v", err)
	}
	if err := sameParameterSets(stream(sps), stream(sps1088)); err == nil {
		t.Error("a 1088-line SPS passes as identical")
	}
	if err := sameParameterSets(stream(sps), []byte{0, 0, 1, 0x65, 0x88}); err == nil {
		t.Error("a stream without parameter sets passes")
	}
}

// The check is handed a scratch path that does not exist yet (the app passes `check-<encoder>`
// under its watermarks dir and removes it after), and its first ffmpeg writes a source clip into
// it. A check that left making the dir to a later step failed on every host: the stub ffmpeg here
// refuses an output whose directory is missing, as the real one does.
func TestWatermarkCheck_MakesItsScratchDir(t *testing.T) {
	ffmpeg := filepath.Join(t.TempDir(), "ffmpeg")
	script := "#!/bin/sh\nfor a; do out=$a; done\n" +
		"[ -d \"$(dirname \"$out\")\" ] || { echo 'Error opening output: No such file or directory' >&2; exit 254; }\n" +
		"echo 'stub encoder' >&2; exit 1\n"
	if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "check-h264_nvenc")

	r := WatermarkCheck(t.Context(), ffmpeg, encode.HostProfile{Family: encode.FamilyNVENC}, dir)
	if strings.Contains(r.Detail, "No such file or directory") {
		t.Fatalf("the check wrote into a dir it never made: %s", r.Detail)
	}
	if !strings.Contains(r.Detail, "stub encoder") {
		t.Fatalf("the source clip never reached ffmpeg: %s", r.Detail)
	}
}

// Slow is what lets the caller tell a busy GPU from a broken overlay, so it is set only when the
// picture was right and the speed was not. The stub ffmpeg writes correct streams and frames, and
// takes over the budget for the bug-on encode it is told to be slow for.
func TestWatermarkCheck_MarksASpeedOnlyFailure(t *testing.T) {
	facts := media.MediaFormat{Width: checkWidth, Height: checkHeight, FrameRate: checkFPS}
	wm := &ffargs.Watermark{Width: checkBug, Height: checkBug, Corner: ffargs.CornerTopRight, MarginX: 96, MarginY: 54}
	x, y := wm.Position(facts, ffargs.Budget(checkWidth, checkHeight, checkFPS, 128))
	bug := media.Rect{X: x, Y: y, W: checkBug, H: checkBug}
	bg := [3]byte{120, 128, 128}
	drawn := func(c checkTarget) []byte {
		blend := func(b byte, v float64) byte { return byte(math.Round(checkAlpha*v + (1-checkAlpha)*float64(b))) }
		return yuvFrame(bg, [3]byte{blend(bg[0], c.y), blend(bg[1], c.u), blend(bg[2], c.v)}, bug)
	}
	fixtures := t.TempDir()
	for name, b := range map[string][]byte{
		"off.yuv": yuvFrame(bg, bg, media.Rect{}), "white.yuv": drawn(checkWhite), "green.yuv": drawn(checkColour),
		"stream.h264": {0, 0, 0, 1, 0x67, 0x64, 0x00, 0x28, 0, 0, 0, 1, 0x68, 0xeb, 0xe3, 0, 0, 1, 0x65, 0x88, 0x84},
	} {
		if err := os.WriteFile(filepath.Join(fixtures, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, slow, white   string // the bug-on encode that is slow, and the frame a white bug decodes to
		works, colour, want bool
	}{
		{"fast", "none", "white.yuv", true, true, false},
		{"white slow", "white", "white.yuv", false, false, true},
		{"colour slow", "green", "white.yuv", true, false, true},
		{"white missing and slow", "white", "off.yuv", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ffmpeg := filepath.Join(t.TempDir(), "ffmpeg")
			script := "#!/bin/sh\nfor a; do out=$a; done\ncd '" + fixtures + "' || exit 1\n" +
				"case \"$out\" in\n" +
				"*-" + tc.slow + "-on.h264) sleep 2.5; cp stream.h264 \"$out\" ;;\n" +
				"pipe:1) case \"$*\" in *-white-on.h264*) cat " + tc.white + " ;; *-green-on.h264*) cat green.yuv ;; *) cat off.yuv ;; esac ;;\n" +
				"*) cp stream.h264 \"$out\" ;;\nesac\n"
			if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			r := WatermarkCheck(t.Context(), ffmpeg, encode.HostProfile{Family: encode.FamilyNVENC}, filepath.Join(t.TempDir(), "check"))
			if r.Works != tc.works || r.Colour != tc.colour || r.Slow != tc.want {
				t.Errorf("works %v, colour %v, slow %v, want %v, %v, %v: %s %s",
					r.Works, r.Colour, r.Slow, tc.works, tc.colour, tc.want, r.Detail, r.ColourDetail)
			}
		})
	}
}

func TestWatermarkCheck_NoGPUOverlayFamilies(t *testing.T) {
	for _, f := range []encode.Family{encode.FamilySoftware, encode.FamilyGeneric, encode.FamilyVideoToolbox} {
		if r := WatermarkCheck(t.Context(), "ffmpeg-not-run", encode.HostProfile{Family: f}, t.TempDir()); r.Works {
			t.Errorf("%s: the watermark passed without a GPU overlay", f)
		}
	}
}
