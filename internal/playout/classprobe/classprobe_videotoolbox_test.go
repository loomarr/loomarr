//go:build !windows

package classprobe

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/admission"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
	"github.com/loomarr/loomarr/internal/testkit/execfixture"
)

func TestVideoToolboxFallbackProbe_NormalizesEncoderOverride(t *testing.T) {
	clip, ok := fallbackProbeClip(ClassProbeConfig{Encoder: encode.EncoderVTHEVC}, probeClips[0])
	if !ok || !clip.source().Interlaced {
		t.Fatal("HEVC VideoToolbox override omitted the CPU-deinterlace measurement")
	}
	pipe, err := ffargs.Build(encode.HostFor(encode.EncoderVTHEVC, true, encode.GPUFilters{}), clip.source(), testOutput)
	if err != nil || !strings.HasPrefix(pipe.VideoFilter, "bwdif=mode=send_frame,scale=") {
		t.Fatalf("override probe does not exercise the live CPU-deinterlace graph: %+v %v", pipe, err)
	}
}

// The fixture's speeds come from the probe's clock, not its sleeps: each progress sample is 50 ms of
// the test's clock, so the progressive pass runs at 20x and the CPU-deinterlace fallback at 2x however
// loaded the machine is. Timed by the wall clock, a loaded machine stretched the sleeps until the
// first reservation was refused (#2052); the 0.2 s sleep here stands in for that load.
func TestProbeClassCosts_VideoToolboxFallbackPricesAdmission(t *testing.T) {
	bin := execfixture.POSIX(t, "ffmpeg", `
step=1000000
case "$*" in *bwdif*) step=100000 ;; esac
i=0
while :; do
  i=$((i+step))
  echo out_time_us=$i
  echo progress=continue
  sleep 0.2
done`)
	res := probeVideoToolboxSDR(t, bin)
	key := admission.CostKey{Class: media.ClassSDR, Height: 1080}
	cost, ok := res.Costs[key]
	if !ok || cost.Speed >= 3 || !cost.ConservativeCPU {
		t.Fatalf("fallback was not measured in the class envelope: %+v", res)
	}
	facts := admission.BudgetFacts{Hardware: true, CPUAllowance: 1, Rungs: []int{1080}, Costs: res.Costs}
	budget := admission.NewResourceBudget(func() admission.BudgetFacts { return facts })
	lease, err := budget.Reserve(admission.AdmitRequest{Class: media.ClassSDR})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	if _, err := budget.Reserve(admission.AdmitRequest{Class: media.ClassSDR}); !errors.Is(err, admission.ErrAtCapacity) {
		t.Fatalf("second stream borrowed progressive-only throughput: %v", err)
	}
}

func TestProbeClassCosts_VideoToolboxFallbackFailureLeavesNoCheapCell(t *testing.T) {
	bin := execfixture.POSIX(t, "ffmpeg", `
case "$*" in *bwdif*) echo 'fallback failed' >&2; exit 1 ;; esac
i=0
while :; do
  i=$((i+1000000))
  echo out_time_us=$i
  echo progress=continue
  sleep 0.05
done`)
	res := probeVideoToolboxSDR(t, bin)
	if len(res.Costs) != 0 || !strings.Contains(strings.Join(res.Failures, ";"), "interlaced fallback: fallback failed") {
		t.Fatalf("failed fallback retained cheap progressive measurements: %+v", res)
	}
}

func probeVideoToolboxSDR(t *testing.T, bin string) ClassProbeResult {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, probeClips[0].fileName()), []byte("owned fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	return ProbeClassCosts(t.Context(), ClassProbeConfig{
		FFmpeg: bin, ClipDir: dir, Encoder: encode.EncoderVideoToolbox,
		Outputs: []playout.Profile{{Width: 1920, Height: 1080, Framerate: 25}},
		Classes: []media.StreamClass{media.ClassSDR},
		now:     steppingClock(50 * time.Millisecond),
	})
}

// steppingClock moves step on every reading: a probe reads it once at start and once per progress
// sample, so every sample is step of probe time apart.
var testOutput = ffargs.OutputProfile{Width: 1920, Height: 1080, FPS: 25, Quality: 22, TargetKbps: 8000, MaxKbps: 12000, GOPSeconds: 1, AudioKbps: 160}

func steppingClock(step time.Duration) func() time.Time {
	t0 := time.Unix(0, 0)
	var n atomic.Int64
	return func() time.Time { return t0.Add(time.Duration(n.Add(1)) * step) }
}
