//go:build ffmpeg

package playout

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// discSource is a short programme stored at 720 wide with pixels of the given shape, as a DVD is.
func discSource(t *testing.T, bin, picture, sar string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "disc.mkv")
	if b, err := exec.Command(bin, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", picture+",setsar="+sar, "-f", "lavfi", "-i", "sine=sample_rate=48000:duration=1",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", path).CombinedOutput(); err != nil {
		t.Fatalf("source %s: %v %s", sar, err, b)
	}
	return path
}

func discFacts(height int, sar media.Ratio) media.MediaFormat {
	return media.MediaFormat{VideoCodec: "h264", Width: 720, Height: height, SampleAspect: sar, FrameRate: 25,
		PixelFormat: "yuv420p", AudioCodec: "aac", AudioChannels: 1, AudioSampleRate: 48000, Container: "matroska,webm"}
}

// A DVD PICTURE AIRS IN THE SHAPE IT IS SHOWN (#4567). A widescreen disc stores 720 pixels a line
// that are wider than tall, so its picture fills a 16:9 output with no bars, and a 4:3 one is 1440
// wide. Runs each family this host can encode with.
func TestLive_ADiscsPictureKeepsItsShape(t *testing.T) {
	bin := ffmpegBin(t)
	ctx := context.Background()
	for _, enc := range []encode.Encoder{encode.EncoderSoftware, encode.EncoderNVENC, encode.EncoderVAAPI} {
		if enc != encode.EncoderSoftware {
			if c := trialEncodeObserved(ctx, bin, enc, DefaultProfile(), 1, nil); !c.Works {
				t.Logf("%s: not usable on this host, skipped", enc)
				continue
			}
		}
		host := encode.HostFor(enc, TonemapperFor(bin)(), GPUFiltersFor(bin)())
		out, _ := FormatOutput(ffargs.FormatBaseline, DefaultProfile())
		out.Width, out.Height = checkWidth, checkHeight
		for _, c := range []struct {
			name, size string
			height     int
			sar        media.Ratio
			bar        int // columns of black on each side
		}{
			{"NTSC 16:9", "720x480", 480, media.Ratio{Num: 32, Den: 27}, 0},
			{"NTSC 4:3", "720x480", 480, media.Ratio{Num: 8, Den: 9}, 240},
			{"PAL 16:9", "720x576", 576, media.Ratio{Num: 64, Den: 45}, 0},
		} {
			t.Run(string(enc)+" "+c.name, func(t *testing.T) {
				src := discSource(t, bin, "color=white:size="+c.size+":rate=25:duration=1", fmt.Sprintf("%d/%d", c.sar.Num, c.sar.Den))
				pipe, err := ffargs.Build(host, discFacts(c.height, c.sar), out)
				if err != nil {
					t.Fatal(err)
				}
				dst := filepath.Join(t.TempDir(), "o.ts")
				if errText := encodeTo(t, bin, replaceOutput(pipe.ItemArgs(src, 0, 20, 25, 0), dst)); errText != "" {
					t.Fatalf("encode: %s", errText)
				}
				y, err := decodeLuma(ctx, bin, dst, 5)
				if err != nil {
					t.Fatal(err)
				}
				// 16 columns each side of the edge, clear of the encoder's ringing.
				if in := regionMean(y, media.Rect{X: c.bar + 4, Y: 100, W: 16, H: 800}); in < 225 {
					t.Errorf("the picture doesn't reach column %d: luma %.0f, want white", c.bar, in)
				}
				if c.bar > 0 {
					if beside := regionMean(y, media.Rect{X: c.bar - 20, Y: 100, W: 16, H: 800}); beside > 30 {
						t.Errorf("the picture is wider than its shape: luma %.0f before column %d, want black", beside, c.bar)
					}
				}
			})
		}
	}
}

// EVERY ITEM OF A 4K HDR CHANNEL IS 3840x2160 (#4567). One of another size is another decoder
// configuration, which the packager replaces with the slate. The two widescreen shapes don't divide
// into the output evenly; the 4:3 one is boxed, so its padding sets the size. Runs under the GPU
// lock, on the encoder premiumHost picks.
func TestLive_ADiscFillsAnHDR10Channel(t *testing.T) {
	bin, probe := ffmpegBin(t), ffprobeBin(t)
	host := premiumHost(t, bin)
	out, _ := ffargs.PremiumOutput(ffargs.Format4KHDR, ffargs.OutputProfile{FPS: 25, Quality: 22, GOPSeconds: 1, AudioKbps: 192})
	for _, c := range []struct {
		width int
		sar   media.Ratio
	}{{720, media.Ratio{Num: 32, Den: 27}}, {704, media.Ratio{Num: 40, Den: 33}}, {720, media.Ratio{Num: 8, Den: 9}}} {
		size := fmt.Sprintf("%dx480", c.width)
		facts := discFacts(480, c.sar)
		facts.Width = c.width
		item := premiumItem{size, discSource(t, bin, "color=white:size="+size+":rate=25:duration=1",
			fmt.Sprintf("%d/%d", c.sar.Num, c.sar.Den)), facts}
		path, _ := encodeItem(t, bin, host, item, out, 1)
		got, err := exec.Command(probe, "-v", "error", "-select_streams", "v:0", "-show_entries",
			"stream=width,height,sample_aspect_ratio", "-of", "csv=p=0", path).Output()
		if err != nil {
			t.Fatalf("ffprobe: %v", err)
		}
		// An MPEG-TS repeats its program map, so ffprobe can print the stream more than once.
		if first, _, _ := strings.Cut(string(got), "\n"); strings.TrimRight(first, ",\r") != "3840,2160,1:1" {
			t.Errorf("%s with pixels %d:%d: encoded %s, want 3840x2160 in square pixels", size, c.sar.Num, c.sar.Den, first)
		}
	}
}

// discDecoder gives one white box on a DVD's 720x480 canvas, shown throughout.
type discDecoder struct{ box image.Rectangle }

func (d discDecoder) Decode(_ context.Context, track SubtitleTrack) (SubtitleStills, error) {
	img := image.NewNRGBA(image.Rect(0, 0, 720, 480))
	draw.Draw(img, d.box, image.NewUniform(color.White), image.Point{}, draw.Src)
	path := filepath.Join(track.Dir, "box.png")
	f, err := os.Create(path)
	if err != nil {
		return SubtitleStills{}, err
	}
	err = png.Encode(f, img)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return SubtitleStills{Width: 720, Height: 480, States: []SubtitleState{{StartMs: 0, EndMs: 1000, PNG: path}}}, err
}

// A DISC'S SUBTITLES LAND WHERE THE DISC DRAWS THEM (#4567). The programme has a black box where the
// subtitle's white one goes, so any black left says the two were fitted differently. Runs on NVENC
// under the GPU lock; it skips where NVENC cannot encode.
func TestLive_ADiscsSubtitlesSitOnItsPicture(t *testing.T) {
	p := newLivePackager(t)
	box := image.Rect(200, 380, 520, 420)
	track, err := FFmpegBurnInWith(p.bin, nil, discDecoder{box})(p.ctx, writeSubbedSource(t, p.ctx, p.bin, t.TempDir()), 1,
		"hdmv_pgs_subtitle", filepath.Join(p.dir, "disc-track"))
	if err != nil {
		t.Fatal(err)
	}
	list, remove, err := track.WriteList(0)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	src := discSource(t, p.bin, "color=gray:size=720x480:rate=25:duration=1,drawbox=x=200:y=380:w=320:h=40:color=black:t=fill", "32/27")
	host := p.host
	host.Overlay = true
	pl, err := ffargs.BuildItemBurning(host, discFacts(480, media.Ratio{Num: 32, Den: 27}), p.out, nil,
		&ffargs.SubtitleBurn{List: list, Width: track.Width, Height: track.Height})
	if err != nil || !pl.Subtitles {
		t.Fatalf("no subtitles: %v %v", err, pl.Fallbacks)
	}
	args := pl.FragmentArgs(src, 0, 0, 20, 47, p.out.FPS, 0)
	dst := filepath.Join(p.dir, "disc.mp4")
	args[len(args)-1] = dst
	if b, err := exec.CommandContext(p.ctx, p.bin, append([]string{"-y"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("encode: %v: %s", err, b)
	}
	y, err := decodeLuma(p.ctx, p.bin, dst, 10)
	if err != nil {
		t.Fatal(err)
	}
	// The box on the 1920x1080 output, whose edges are at x=533 and x=1387.
	for name, r := range map[string]media.Rect{
		"left end": {X: 541, Y: 865, W: 40, H: 70}, "right end": {X: 1339, Y: 865, W: 40, H: 70},
	} {
		if got := regionMean(y, r); got < 225 {
			t.Errorf("%s of the box: luma %.0f, want the subtitle's white over all of the picture's black", name, got)
		}
	}
	if beside := regionMean(y, media.Rect{X: 480, Y: 865, W: 40, H: 70}); beside < 100 || beside > 150 {
		t.Errorf("beside the box: luma %.0f, want the picture's gray", beside)
	}
}
