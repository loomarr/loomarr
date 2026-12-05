//go:build ffmpeg

package playout

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// AN HDR PROGRAM MUST COME OUT AS A PICTURE on every tone-mapper the host can run (#1516).
//
// tonemap_vaapi on the household Arc exits 0 at normal speed with every frame at Y=16: black. Speed,
// start time and exit status all passed on it, twice. So this test asserts the PICTURE: signalstats
// luma of the encoded output, on a real PQ source, for each family this host has and each tone-mapper
// the packager's retry ladder would try on it.
//
// A tone-mapper whose runtime is missing (no OpenCL ICD, no Vulkan device) fails to start, which the
// live chain answers by demoting; the test logs it and moves down the ladder. Set
// PLAYOUT_TEST_TONEMAPPERS (e.g. "vaapi/opencl,nvenc/opencl,nvenc/libplacebo") on a GPU host to make
// the named ones mandatory, so a missing runtime cannot turn the run into a vacuous green.
func TestLive_HDRTonemapProducesAPicture(t *testing.T) {
	bin := ffmpegBin(t)
	if !TonemapperFor(bin)() {
		t.Skip("this ffmpeg build has no zscale/tonemap")
	}
	src := makePQSource(t, bin)
	facts := media.MediaFormat{VideoCodec: "hevc", Width: 1280, Height: 720, FrameRate: 25, PixelFormat: "yuv420p10le",
		ColorTransfer: "smpte2084", Container: "mpegts"}
	ran := map[string]bool{}

	// Software: the CPU chain, which is also every GPU family's last resort after the GPU downscale.
	t.Run("software/cpu", func(t *testing.T) {
		out := ffargs.OutputProfile{Width: 1280, Height: 720, FPS: 25, Quality: 22, TargetKbps: 3600, MaxKbps: 5300, GOPSeconds: 1, AudioKbps: 128}
		pipe, err := ffargs.Build(encode.HostProfile{Family: encode.FamilySoftware, CPUTonemap: true}, facts, out)
		if err != nil {
			t.Fatal(err)
		}
		o := t.TempDir() + "/o.ts"
		if errText := encodeTo(t, bin, replaceOutput(pipe.ItemArgs(src, 0, 50, 25, 0), o)); errText != "" {
			t.Fatalf("software tone-map failed: %s", errText)
		}
		assertPicture(t, bin, o)
		ran["software/cpu"] = !t.Failed()
	})

	for _, enc := range []encode.Encoder{encode.EncoderVAAPI, encode.EncoderNVENC} {
		if c := trialEncodeObserved(context.Background(), bin, enc, DefaultProfile(), 1, nil); !c.Works {
			t.Logf("%s: not usable on this host, skipped (%s)", enc, FirstLine(c.Err))
			continue
		}
		host := encode.HostFor(enc, true, GPUFiltersFor(bin)())
		for _, curve := range media.ToneCurves {
			out := ffargs.OutputProfile{Width: 1280, Height: 720, FPS: 25, Quality: 22, TargetKbps: 3600, MaxKbps: 5300, GOPSeconds: 1, AudioKbps: 128, ToneCurve: curve}
			// The packager's retry ladder: a tone-mapper that fails before any output is dropped for
			// this source and the next attempt takes the next one for the curve.
			next := host
			for {
				pipe, err := ffargs.Build(next, facts, out)
				if err != nil {
					t.Fatalf("%s: %v", enc, err)
				}
				name := string(pipe.Family) + "/" + pipe.Tonemapper
				t.Run(string(curve)+"/"+name, func(t *testing.T) {
					o := t.TempDir() + "/o.ts"
					if errText := encodeTo(t, bin, replaceOutput(pipe.ItemArgs(src, 0, 50, 25, 0), o)); errText != "" {
						// The packager demotes on this (no output); a missing runtime is not a picture defect.
						t.Logf("%s did not start (the ladder demotes): %s", name, errText)
						return
					}
					assertPicture(t, bin, o)
					ran[name] = ran[name] || !t.Failed()
				})
				if !demote(&next, pipe.Tonemapper, false) {
					break
				}
			}
		}
	}

	for _, want := range strings.FieldsFunc(os.Getenv("PLAYOUT_TEST_TONEMAPPERS"), func(r rune) bool { return r == ',' }) {
		if !ran[strings.TrimSpace(want)] {
			t.Errorf("PLAYOUT_TEST_TONEMAPPERS requires %s, which did not produce output here (ran: %v)", want, keys(ran))
		}
	}
	t.Logf("tone-mappers that produced a picture: %v", keys(ran))
}

// TestLive_HDRTonemapRealFiles runs the same production ladder on real films: set
// PLAYOUT_TEST_HDR_LIST to a file with one source path per line (HDR10, Dolby Vision profile 7/8).
// For each GPU family on this host it airs 30 s from 20 minutes in through the first tone-mapper
// that produces output, and reports luma, speed and CPU per stream. Films are dark, so only black
// (every frame at YMAX 16) fails. PLAYOUT_TEST_FRAME_DIR, if set, receives one PNG per title (never
// commit them).
func TestLive_HDRTonemapRealFiles(t *testing.T) {
	list := os.Getenv("PLAYOUT_TEST_HDR_LIST")
	if list == "" {
		t.Skip("set PLAYOUT_TEST_HDR_LIST to a file of real HDR source paths to run this")
	}
	bin := ffmpegBin(t)
	raw, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	probe := FFprobeFormatNextTo(bin)
	curves := []media.ToneCurve{media.DefaultToneCurve}
	if s := os.Getenv("PLAYOUT_TEST_TONE_CURVES"); s != "" {
		curves = nil
		for _, c := range strings.Split(s, ",") {
			curves = append(curves, media.ToneCurve(strings.TrimSpace(c)))
		}
	}
	for i, path := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		facts, err := probe(context.Background(), path)
		if err != nil || !facts.HDR() {
			t.Errorf("%d: not a probed HDR source (%v, %q)", i, err, facts.ColorTransfer)
			continue
		}
		for _, enc := range []encode.Encoder{encode.EncoderVAAPI, encode.EncoderNVENC} {
			if c := trialEncodeObserved(context.Background(), bin, enc, DefaultProfile(), 1, nil); !c.Works {
				continue
			}
			host := encode.HostFor(enc, true, GPUFiltersFor(bin)())
			for _, curve := range curves {
				out := ChannelOutput(Profile{Width: 1920, Height: 1080, Framerate: 25, Encoder: enc})
				out.ToneCurve = curve
				airRealFile(t, bin, i, host, facts, out, path)
			}
		}
	}
}

// airRealFile airs one real title through the ladder: the first tone-mapper that produces output,
// its luma, speed and CPU per stream, and one PNG into PLAYOUT_TEST_FRAME_DIR when set.
func airRealFile(t *testing.T, bin string, title int, host encode.HostProfile, facts media.MediaFormat, profile ffargs.OutputProfile, input string) {
	t.Helper()
	for {
		pipe, err := ffargs.Build(host, facts, profile)
		if err != nil {
			t.Fatalf("title %d: %v", title, err)
		}
		what := string(profile.ToneCurve) + " " + string(pipe.Family) + "/" + pipe.Tonemapper
		out := t.TempDir() + "/o.ts"
		cmd := exec.Command(bin, replaceOutput(pipe.ItemArgs(input, 20*time.Minute, 30*profile.FPS, profile.FPS, 0), out)...)
		start := time.Now()
		b, err := cmd.CombinedOutput()
		wall := time.Since(start).Seconds()
		if err == nil {
			cpu := (cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()).Seconds()
			avg, ymax := lumaStats(t, bin, out)
			t.Logf("title %d %s/%s %s: YAVG %.1f, lowest YMAX %d, speed %.2fx, %.3f cores per stream at 1x, fallbacks %q",
				title, facts.VideoCodec, facts.PixelFormat, what, avg, ymax, 30/wall, cpu/30, pipe.Fallbacks)
			if ymax <= 16 {
				t.Errorf("title %d: black picture through %s", title, what)
			}
			if dir := os.Getenv("PLAYOUT_TEST_FRAME_DIR"); dir != "" {
				png := dir + "/title" + strconv.Itoa(title) + "_" + strings.ReplaceAll(what, "/", "_") + ".png"
				_ = exec.Command(bin, "-v", "error", "-y", "-ss", "15", "-i", out, "-frames:v", "1", strings.ReplaceAll(png, " ", "_")).Run()
			}
			return
		}
		t.Logf("title %d %s did not start (demoting): %s", title, what, FirstLine(string(b)))
		if !demote(&host, pipe.Tonemapper, encode.IsHardwareDecodeFault(string(b))) {
			t.Errorf("title %d: no tone-mapper produced output for %s", title, what)
			return
		}
	}
}

// demote moves host one step down the packager's retry ladder after an encode that produced nothing:
// the decode leaves the GPU on a decode fault, otherwise the tone-mapper used is dropped. It reports
// false when nothing is left to demote.
func demote(host *encode.HostProfile, used string, decodeFault bool) bool {
	if decodeFault && host.DecodeCodecs != nil {
		host.DecodeCodecs = nil
		return true
	}
	g := encode.GPUFilters{TonemapOpenCL: host.TonemapOpenCL, Libplacebo: host.Libplacebo}
	ok := DemoteTonemapper(&g, used)
	host.TonemapOpenCL, host.Libplacebo = g.TonemapOpenCL, g.Libplacebo
	return ok
}

// makePQSource is a REAL HDR10 signal, not SDR pixels tagged PQ: testsrc2 converted into PQ/BT.2020
// with SDR white at BT.2408's 203 nits (10-bit code ~565), HEVC Main10, with the mastering-display
// and content-light metadata real films carry. Without that metadata tonemap_vaapi writes nothing
// (which the ladder rescues) instead of the black picture #1516 aired. Measured: a correct Hable
// tone-map lands at YAVG 104-152, YMAX >= 155 on every tone-mapper (CPU, OpenCL, libplacebo).
func makePQSource(t *testing.T, bin string) string {
	t.Helper()
	out := t.TempDir() + "/pq.ts"
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=25:duration=2",
		"-f", "lavfi", "-i", "anullsrc=channel_layout=stereo:sample_rate=48000",
		"-vf", "zscale=tin=bt709:min=bt709:pin=bt709:rin=tv:t=smpte2084:p=bt2020:m=bt2020nc:r=tv:npl=203,format=yuv420p10le",
		"-c:v", "libx265", "-x265-params", "log-level=error:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc:"+
			"hdr10=1:master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,50):max-cll=1000,400",
		"-color_primaries", "bt2020", "-color_trc", "smpte2084", "-colorspace", "bt2020nc",
		"-c:a", "aac", "-t", "2", "-f", "mpegts", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot synthesize a PQ source with this build (zscale/libx265?): %v\n%s", err, b)
	}
	// The fixture must really be bright PQ, or a black output could pass the bounds below.
	if avg, ymax := lumaStats(t, bin, out); ymax < 500 {
		t.Fatalf("fixture is not a bright PQ signal (YAVG %.0f, YMAX %d on 10-bit); the test would be vacuous", avg, ymax)
	}
	return out
}

// encodeTo runs one encode to completion; it returns ffmpeg's error, or "" on success.
func encodeTo(t *testing.T, bin string, args []string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if b, err := exec.CommandContext(ctx, bin, args...).CombinedOutput(); err != nil {
		return err.Error() + ": " + FirstLine(string(b))
	}
	return ""
}

// Picture bounds for the 8-bit tone-mapped output. Black is YAVG = YMAX = 16. The measured correct
// range is YAVG 104-152 and a per-frame YMAX of at least 155 (makePQSource), so the bounds sit well
// outside both a black and a blown-out picture without pinning one implementation's curve.
const (
	pictureMinYMAX = 100
	pictureMinYAVG = 60
	pictureMaxYAVG = 200
)

func assertPicture(t *testing.T, bin, path string) {
	t.Helper()
	avg, ymax := lumaStats(t, bin, path)
	t.Logf("YAVG mean %.1f, lowest per-frame YMAX %d", avg, ymax)
	if ymax < pictureMinYMAX || avg < pictureMinYAVG || avg > pictureMaxYAVG {
		t.Errorf("tone-mapped output is not a picture: YAVG mean %.1f (want %d-%d), lowest YMAX %d (want >= %d); "+
			"black is 16/16 (#1516)", avg, pictureMinYAVG, pictureMaxYAVG, ymax, pictureMinYMAX)
	}
}

// lumaStats is signalstats over every video frame: the mean YAVG and the LOWEST per-frame YMAX, so one
// black frame anywhere fails.
func lumaStats(t *testing.T, bin, path string) (float64, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, bin, "-hide_banner", "-nostats", "-i", path, "-map", "0:v:0",
		"-vf", "signalstats,metadata=print:file=-", "-f", "null", "-").Output()
	if err != nil {
		t.Fatalf("signalstats: %v", err)
	}
	var sum float64
	frames, lowest := 0, -1
	for line := range strings.Lines(string(b)) {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		switch {
		case !ok:
		case k == "lavfi.signalstats.YAVG":
			f, _ := strconv.ParseFloat(v, 64)
			sum += f
			frames++
		case k == "lavfi.signalstats.YMAX":
			n, _ := strconv.Atoi(v)
			if lowest < 0 || n < lowest {
				lowest = n
			}
		}
	}
	if frames == 0 {
		t.Fatalf("signalstats measured no frames in %s", path)
	}
	return sum / float64(frames), lowest
}

func keys(m map[string]bool) []string {
	var k []string
	for s := range m {
		k = append(k, s)
	}
	slices.Sort(k)
	return k
}
