package ffargs

import (
	"strings"
	"testing"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout/media"
)

func testBurn() *SubtitleBurn {
	return &SubtitleBurn{List: "/data/subtitle-burn/abc/list-1.ffconcat", Width: 1920, Height: 1080, Kernel: "/data/watermarks/blend-bug-0123abcd.cl"}
}

// Both GPU families blend the subtitles where the bug is blended, under it, from the list shifted
// back by its lead. NVENC crops overlay_cuda's aligned rows before the passthrough scale.
func TestBuildItemBurning_IsAGPUOverlay(t *testing.T) {
	src := testSources()["h264-1080p-sdr-25"]
	for hostName, host := range testHosts() {
		if host.Family != encode.FamilyVAAPI && host.Family != encode.FamilyNVENC {
			continue
		}
		for _, bug := range []*Watermark{nil, testBug()} {
			name := hostName
			if bug != nil {
				name += "+bug"
			}
			p, err := BuildItemBurning(overlayHost(host), src, testOutput, bug, testBurn())
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if !p.Subtitles || p.Watermark != (bug != nil) {
				t.Errorf("%s: subtitles %v watermark %v; fallbacks %v", name, p.Subtitles, p.Watermark, p.Fallbacks)
				continue
			}
			g := p.VideoFilter
			source := "movie=filename=/data/subtitle-burn/abc/list-1.ffconcat:format_name=concat:format_opts=safe=0,setpts=PTS-1.000/TB," + conformColour
			switch host.Family {
			case encode.FamilyNVENC:
				wantAll(t, name, g, source+",hwupload_cuda[sb];[main][sb]overlay_cuda=eof_action=repeat,crop=w=1920:h=1080:x=0:y=0",
					",scale_cuda=w=1920:h=1080:format=yuv420p:passthrough=0,fps=25,")
				if bug != nil {
					wantAll(t, name, g, "[sub][wm]overlay_cuda=")
				}
			case encode.FamilyVAAPI:
				wantAll(t, name, g, source+",split[ssc][ssa];[ssc]format=nv12,",
					"[main][sw][sa]program_opencl=source=/data/watermarks/blend-bug-0123abcd.cl:kernel=blend_bug:inputs=3",
					",hwmap=derive_device=vaapi:reverse=1,format=vaapi,fps=25,")
				if bug != nil {
					wantAll(t, name, g, "inputs=3[sub];", "[sub][wm][wa]program_opencl=")
				}
			}
		}
	}
}

// The canvas is fitted into the output as its own frame: a 1080p track on a 720p output is scaled,
// and a 4:3 canvas on 16:9 is pillarboxed with transparent bars.
func TestBuildItemBurning_FitsTheCanvas(t *testing.T) {
	nv := overlayHost(testHosts()["nvenc-opencl"])
	src := testSources()["h264-1080p-sdr-25"]
	out := testOutput
	out.Width, out.Height = 1280, 720
	p, err := BuildItemBurning(nv, src, out, nil, testBurn())
	if err != nil || !strings.Contains(p.VideoFilter, "setpts=PTS-1.000/TB,scale=w=1280:h=720,"+conformColour) {
		t.Errorf("720p output: %v\n%s", err, p.VideoFilter)
	}
	burn := testBurn()
	burn.Width, burn.Height = 720, 576
	p, err = BuildItemBurning(nv, src, testOutput, nil, burn)
	if err != nil || !strings.Contains(p.VideoFilter, "scale=w=1350:h=1080,pad=w=1920:h=1080:x=284:y=0:color=black@0,") {
		t.Errorf("4:3 canvas: %v\n%s", err, p.VideoFilter)
	}
	// A DVD canvas has the video's pixels, so it fills a widescreen output as the picture does. A
	// Blu-ray canvas has square ones, whatever the video beside it was stored with.
	src.Width, src.Height, src.SampleAspect = 720, 576, media.Ratio{Num: 64, Den: 45}
	p, err = BuildItemBurning(nv, src, testOutput, nil, burn)
	if err != nil || !strings.Contains(p.VideoFilter, ",scale=w=1920:h=1080,"+conformColour) {
		t.Errorf("widescreen DVD canvas: %v\n%s", err, p.VideoFilter)
	}
	src.Width, src.Height, src.SampleAspect = 1440, 1080, media.Ratio{Num: 4, Den: 3}
	p, err = BuildItemBurning(nv, src, testOutput, nil, testBurn())
	if err != nil || !strings.Contains(p.VideoFilter, "setpts=PTS-1.000/TB,"+conformColour) {
		t.Errorf("Blu-ray canvas on a 1440x1080 video: %v\n%s", err, p.VideoFilter)
	}
}

// A host that cannot blend drops the track and says why; it never refuses the programme.
func TestBuildItemBurning_DropsWhereTheGPUCannot(t *testing.T) {
	src := testSources()["h264-1080p-sdr-25"]
	hdr := testOutput
	hdr.HDR, hdr.HEVC = true, true
	noKernel := testBurn()
	noKernel.Kernel = ""
	for _, c := range []struct {
		name string
		host encode.HostProfile
		out  OutputProfile
		burn *SubtitleBurn
	}{
		{"software", overlayHost(testHosts()["software"]), testOutput, testBurn()},
		{"videotoolbox", overlayHost(testHosts()["videotoolbox"]), testOutput, testBurn()},
		{"self-check failed", testHosts()["nvenc-opencl"], testOutput, testBurn()},
		{"vaapi without a kernel", overlayHost(testHosts()["vaapi-intel"]), testOutput, noKernel},
		{"hdr10 output", overlayHost(testHosts()["nvenc-opencl"]), hdr, testBurn()},
	} {
		p, err := BuildItemBurning(c.host, src, c.out, nil, c.burn)
		if err != nil {
			t.Fatalf("%s: refused: %v", c.name, err)
		}
		if p.Subtitles || strings.Contains(p.VideoFilter, "movie=") || !hasFallback(p, "subtitles") {
			t.Errorf("%s: subtitles %v, fallbacks %v\n%s", c.name, p.Subtitles, p.Fallbacks, p.VideoFilter)
		}
	}
}
