package ffargs

import (
	"strings"
	"testing"

	"github.com/loomarr/loomarr/internal/playout/media"
)

// hdrToSDRChain is the CPU HDR→SDR chain on the default curve, as the pipeline builder emits it for
// an operator who never picked a curve.
var hdrToSDRChain = HDRToSDR(media.DefaultToneCurve)

// THE TONE-MAP CHAIN'S SHAPE, asserted so a future edit cannot quietly break the colour pipeline.
//
// The three steps are order-dependent in a way that produces no error if they are wrong — just a
// worse picture — so nothing but an assertion protects it.
func TestHDRToSDRChain_ConvertsThroughLinearAndBackToBT709(t *testing.T) {
	iLinear := strings.Index(hdrToSDRChain, "zscale=t=linear")
	iTonemap := strings.Index(hdrToSDRChain, "tonemap=tonemap=")
	iBT709 := strings.Index(hdrToSDRChain, "zscale=p=bt709")

	if iLinear < 0 || iTonemap < 0 || iBT709 < 0 {
		t.Fatalf("chain is missing one of its three steps: %q", hdrToSDRChain)
	}
	if iLinear >= iTonemap || iTonemap >= iBT709 {
		t.Errorf("steps out of order (linear=%d tonemap=%d bt709=%d): tone-mapping anything but "+
			"linear light compresses the wrong quantity, and not converting back leaves the "+
			"encoder linear data: %q", iLinear, iTonemap, iBT709, hdrToSDRChain)
	}
	// desat=0 is deliberate: ffmpeg's default desaturation washes skin tones out, and a flat
	// picture is the complaint this whole change exists to fix.
	if !strings.Contains(hdrToSDRChain, "desat=0") {
		t.Errorf("lost desat=0 — the default desaturates and undoes the point: %q", hdrToSDRChain)
	}
	// No pixel format here: the chain must leave bit-depth reduction to the format/upload step
	// that follows, or a 10-bit source is truncated BEFORE it is tone-mapped.
	if strings.Contains(hdrToSDRChain, "format=") {
		t.Errorf("chain pins a pixel format; that belongs to the step after it: %q", hdrToSDRChain)
	}
}

// The chain's LAST step is what relabels the output, so it must name all three colour axes plus
// the range.
//
// ⚠ This replaced an assertion on four `-colorspace`/`-color_trc`/… OUTPUT flags that an earlier
// draft emitted. Measured against a real HDR10 source, this chain alone yields
// `yuv420p,tv,bt709,bt709,bt709` — identical to the same run with all four flags — so the flags
// were doing nothing, and the live test passed with them sabotaged out. They were removed rather
// than kept "for clarity": a redundant assertion about the pixels is exactly the write-only code
// this change exists to delete.
func TestHDRToSDRChain_LastStepRelabelsEveryColorAxis(t *testing.T) {
	last := hdrToSDRChain[strings.LastIndex(hdrToSDRChain, "zscale="):]
	for _, want := range []string{"p=bt709", "t=bt709", "m=bt709", "r=tv"} {
		if !strings.Contains(last, want) {
			t.Errorf("final zscale is missing %q — the output would keep the source's HDR tags "+
				"even though the pixels are SDR: %q", want, last)
		}
	}
}
