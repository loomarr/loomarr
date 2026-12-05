package playout

import "testing"

// `-filters` output, shaped exactly as ffmpeg prints it: flags, name, signature, description.
//
// The three tonemap rows are the reason this fixture exists. `tonemap`, `tonemap_opencl` and
// `tonemap_vaapi` are three DIFFERENT filters with different requirements, and only the plain one
// works in the CPU chain playout builds. A substring match would accept a build that has just the
// OpenCL variant and then fail at graph-init — the exact "filter not found kills the channel"
// class this probe exists to prevent.
const filtersListing = `Filters:
  T.. adrawgraph         A->V       Draw a graph using input audio metadata.
  ... anullsrc           |->A       Null audio source, return empty audio frames.
  TS. drawtext           V->V       Draw text on top of video frames.
  ... hwupload           V->V       Upload a normal frame to a hardware frame.
  ..C tonemap_opencl     V->V       Perform HDR to SDR conversion with tonemapping (OpenCL).
  ... tonemap_vaapi      V->V       VAAPI VPP for tone-mapping.
  .S. tonemap            V->V       Conversion to/from different dynamic ranges.
  .S. zscale             V->V       Apply resizing, colorspace and bit depth conversion.
`

func TestParseHasFilter_MatchesTheNameColumnExactly(t *testing.T) {
	raw := []byte(filtersListing)

	for _, name := range []string{"drawtext", "tonemap", "zscale", "hwupload", "anullsrc"} {
		if !parseHasFilter(raw, name) {
			t.Errorf("%s is in the listing but was not found", name)
		}
	}

	// Present in the listing only as a DESCRIPTION word or as part of a longer filter name.
	for _, name := range []string{"tonemapping", "HDR", "graph", "upload", "scale"} {
		if parseHasFilter(raw, name) {
			t.Errorf("%q is not a filter name in the listing but matched — a substring search "+
				"would accept a build that cannot run the chain", name)
		}
	}
}

// A build with ONLY the vendor tone-map variants must read as "cannot tone-map".
//
// This is the asymmetry that makes exact matching load-bearing rather than tidy: `tonemap_vaapi`
// needs VAAPI hardware frames, and playout's chain runs on CPU frames (capability.go refuses
// -hwaccel_output_format), so accepting it would emit a filter that cannot take the input it is
// given.
func TestParseHasFilter_VendorVariantsAreNotThePlainFilter(t *testing.T) {
	vendorOnly := []byte(`Filters:
  ..C tonemap_opencl     V->V       Perform HDR to SDR conversion with tonemapping (OpenCL).
  ... tonemap_vaapi      V->V       VAAPI VPP for tone-mapping.
`)
	if parseHasFilter(vendorOnly, "tonemap") {
		t.Error("a build with only tonemap_opencl/tonemap_vaapi reported the plain tonemap filter")
	}
}

// An empty or garbage listing must read as "no filters", never as an assumed yes — the probe's
// failure direction is what keeps a channel alive on a build we could not interrogate.
func TestParseHasFilter_UnreadableListingIsNo(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte(""), []byte("\n\n"), []byte("not filter output at all")} {
		if parseHasFilter(raw, "zscale") {
			t.Errorf("unreadable listing %q reported a filter as present", raw)
		}
	}
}
