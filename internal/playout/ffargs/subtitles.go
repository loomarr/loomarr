package ffargs

import (
	"fmt"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// SubtitleLead starts every subtitle list a second before the item's first frame, and the graph
// shifts it back (setpts): program_opencl drops main frames earlier than a side input's first
// frame, and a seek can start the main a few frames below zero.
const SubtitleLead = time.Second

// SubtitleBurn is one encoder's subtitle overlay: the list written for its seek, the track's
// canvas, and the VAAPI family's blend kernel.
type SubtitleBurn struct {
	List          string
	Width, Height int
	Kernel        string
}

// burning reports whether this item burns in its subtitles on this host, declaring why not when it
// was asked to. The caller passes a burn only when the host's GPU overlay passed its self-check
// (WatermarkCheck), as it does a bug.
func (b *builder) burning() bool {
	if b.burn == nil {
		return false
	}
	why := ""
	switch {
	case b.host.Family != encode.FamilyNVENC && b.host.Family != encode.FamilyVAAPI:
		why = "no GPU blend in the " + string(b.host.Family) + " family; never drawn on the CPU"
	case b.out.HDR:
		why = "no 10-bit GPU overlay for an HDR10 output yet"
	case !b.host.Overlay:
		why = "the GPU overlay failed this host's self-check"
	case b.burn.Width <= 0 || b.burn.Height <= 0:
		why = fmt.Sprintf("bad canvas %dx%d", b.burn.Width, b.burn.Height)
	case !SafeGraphPath(b.burn.List):
		why = "the list's path would need escaping in the filter graph"
	case b.host.Family == encode.FamilyVAAPI && (b.burn.Kernel == "" || !SafeGraphPath(b.burn.Kernel)):
		why = "no usable blend kernel file for the VAAPI overlay"
	}
	if why != "" {
		b.fallback("subtitles", "dropped: "+why)
		return false
	}
	return true
}

// dvdWidth is a DVD frame's widest. A canvas no wider is taken as the DVD's own frame, whose pixels
// have the shape of the video's; a wider one is a Blu-ray's, whose pixels are square whatever the
// video's are. A video re-encoded to square pixels no longer says what shape its disc had, so a DVD
// canvas over one is fitted as square too, which is narrower than the disc drew it.
const dvdWidth = 720

// subtitleSource is the stills: the list from the item's seek, shifted back by its lead, and the
// track's canvas fitted into the output as its own frame and centred. The canvas is the disc's
// frame, so a cropped encode's subtitles land in the letterbox, where the disc shows them, instead
// of off the picture. This chain (movie, scale, pad, and the VAAPI kernel's alphaextract) runs on
// the CPU once per still change, never per video frame: each still is one frame the overlay holds
// on the GPU until the next.
func (b *builder) subtitleSource() string {
	s := fmt.Sprintf("movie=filename=%s:format_name=concat:format_opts=safe=0,setpts=PTS-%s/TB", b.burn.List, Seconds(SubtitleLead))
	var pixels media.Ratio
	if b.burn.Width <= dvdWidth {
		pixels = b.src.SampleAspect
	}
	w, h, _ := fitSize(b.burn.Width, b.burn.Height, pixels, b.out.Width, b.out.Height)
	if w != b.burn.Width || h != b.burn.Height {
		s += fmt.Sprintf(",scale=w=%d:h=%d", w, h)
	}
	if w != b.out.Width || h != b.out.Height {
		s += fmt.Sprintf(",pad=w=%d:h=%d:x=%d:y=%d:color=black@0", b.out.Width, b.out.Height, even((b.out.Width-w)/2), even((b.out.Height-h)/2))
	}
	return s + "," + conformColour
}

// kernelSubtitles is the VAAPI kernel's subtitle inputs, built like kernelBug's from each still:
// [sw] its colour in NV12 and [sa] its alpha NV12-shaped, each uploaded to OpenCL once per change.
func (b *builder) kernelSubtitles() string {
	upload := conformColour + ",hwupload=derive_device=opencl,settb=AVTB"
	return b.subtitleSource() + ",split[ssc][ssa];[ssc]format=nv12," + upload + "[sw];" +
		"[ssa]alphaextract,format=gray,split[ssay][ssah];[ssah]scale=w=iw/2:h=ih/2:flags=area,split[ssau][ssav];" +
		"[ssay][ssau][ssav]mergeplanes=map0s=0:map0p=0:map1s=1:map1p=0:map2s=2:map2p=0:format=yuv420p,format=nv12," + upload + "[sa]"
}
