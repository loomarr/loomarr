package playout

import (
	"bytes"
	"context"
	"os/exec"
	"sync"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
)

// What filters THIS ffmpeg build carries (§9.1).
//
// ⚠ **Filter availability is a per-BUILD fact, not a per-machine one**, and getting that wrong
// kills channels rather than degrading them. A filter ffmpeg does not have is rejected at
// GRAPH-INIT with "Filter not found" — the encode exits before a single frame, so the failure
// lands on every program that needs it, forever, with a message that never mentions the build.
//
// `drawtext` is the example: it is a compile-time option (libfreetype, plus libharfbuzz on
// ffmpeg 8), Homebrew's bottle ships without it, and because macOS HAS a font file a font check
// alone passes and every card using it dies anyway. The answer is to ask the binary;
// this file does that for every optional filter.
//
// Both probes here follow the same three rules:
//
//  1. Ask the BINARY (`-filters`), never a version number or a platform assumption. An operator
//     can point `playout.ffmpeg_path` at anything, and the image's pinned build is not the only
//     build that runs this code.
//  2. Memoise per process. The exec is cheap but it is on the path to starting a channel.
//  3. A probe that cannot RUN resolves to "no", never to an assumed yes. The failure being
//     prevented is a dead channel; degrading the picture is the safe direction.

// filterProbeTimeout bounds the `-filters` exec. Generous — it is a local process listing static
// data — but bounded, because this runs on the path to starting a channel and a hung binary must
// not hang the request.
const filterProbeTimeout = 10 * time.Second

// hasFilter reports whether an ffmpeg build carries a named filter.
//
// Not memoised itself: callers wrap it (TonemapperFor, GPUFiltersFor) because each caches a
// DECISION, not the raw answer, and those decisions combine more than one probe.
func hasFilter(ffmpegPath, name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), filterProbeTimeout)
	defer cancel()

	raw, err := exec.CommandContext(ctx, ffmpegPath, "-hide_banner", "-filters").Output()
	if err != nil {
		return false
	}
	return parseHasFilter(raw, name)
}

// parseHasFilter is the pure half of hasFilter, split out so the column matching can be tested
// without a binary to exec.
//
// Matched against the FILTER-NAME COLUMN rather than the whole line: `-filters` output carries a
// description per row, so a substring search would also match a filter that merely MENTIONS the
// name in its prose. `tonemap` is the case that makes this concrete — `tonemap_opencl`,
// `tonemap_vaapi` and the plain `tonemap` are three different filters, and only exact
// column-matching tells them apart.
func parseHasFilter(raw []byte, name string) bool {
	want := []byte(name)
	for _, line := range bytes.Split(raw, []byte("\n")) {
		// Rows look like " TS. drawtext  V->V  Draw text on top of video frames."
		// — flags, name, signature, description.
		if f := bytes.Fields(line); len(f) >= 2 && bytes.Equal(f[1], want) {
			return true
		}
	}
	return false
}

// TonemapperFor reports whether this ffmpeg build can tone-map HDR to SDR, memoised for the
// process. Bound to an ffmpeg path, so a different binary gets its own answer.
//
// BOTH filters are required and neither is universal:
//
//   - `zscale` is libzimg, a compile-time dependency. It does the colour-space and transfer
//     conversions either side of the tone-map.
//   - `tonemap` performs the actual dynamic-range compression, and it operates on LINEAR light —
//     which is why it cannot be used without zscale to get there and back.
//
// ⚠ **Do not go looking for a CUDA tone-map filter; there isn't one.** An NVIDIA HDR graph
// (pipeline.go) downloads the decoded frame to system memory, tone-maps it with tonemap_opencl,
// libplacebo or the CPU chain below (the last in the order), and uploads it again with
// `hwupload_cuda`. A CPU tone-map is therefore available on every encoder family, including
// nvenc, at no plumbing cost.
func TonemapperFor(ffmpegPath string) func() bool {
	var (
		once sync.Once
		ok   bool
	)
	return func() bool {
		once.Do(func() {
			ok = hasFilter(ffmpegPath, "zscale") && hasFilter(ffmpegPath, "tonemap")
		})
		return ok
	}
}

// GPUFiltersFor reports which optional GPU filters this ffmpeg build carries, memoised like
// TonemapperFor. The pipeline builder picks between them per family (pipeline.go).
func GPUFiltersFor(ffmpegPath string) func() encode.GPUFilters {
	var (
		once sync.Once
		f    encode.GPUFilters
	)
	return func() encode.GPUFilters {
		once.Do(func() {
			f = encode.GPUFilters{
				TonemapOpenCL:           hasFilter(ffmpegPath, "tonemap_opencl"),
				Libplacebo:              hasFilter(ffmpegPath, "libplacebo"),
				VideoToolboxDeinterlace: hasFilter(ffmpegPath, "yadif_videotoolbox"),
			}
		})
		return f
	}
}
