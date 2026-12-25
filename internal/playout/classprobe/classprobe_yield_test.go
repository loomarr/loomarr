//go:build linux

package classprobe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/admission"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
	"github.com/loomarr/loomarr/internal/testkit"
)

// fakeProbeFFmpeg writes an executable that stands in for ffmpeg: it records its pid and reports
// progress until killed, as a measurement run does.
func fakeProbeFFmpeg(t *testing.T, dir, pids string) string {
	t.Helper()
	path := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\necho $$ >> '" + pids + "'\ni=0\nwhile :; do i=$((i+100000)); echo out_time_us=$i; echo progress=continue; sleep 0.05; done\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func readPids(t *testing.T, path string) []int {
	t.Helper()
	raw, _ := os.ReadFile(path)
	var out []int
	for _, f := range strings.Fields(string(raw)) {
		if n, err := strconv.Atoi(f); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// niceOf reads a process's nice value from /proc/<pid>/stat (field 19).
func niceOf(t *testing.T, pid int) int {
	t.Helper()
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(raw[strings.LastIndexByte(string(raw), ')')+1:]))
	n, err := strconv.Atoi(fields[16])
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// nvencFacts is a measured NVENC host.
func nvencFacts() admission.BudgetFacts {
	return admission.BudgetFacts{
		Hardware: true, SessionLimit: 12, CPUAllowance: 1,
		Rungs: []int{1080, 1080, 720, 720},
		Costs: map[admission.CostKey]admission.ClassCost{
			{Class: media.ClassSDR, Height: 1080}:   {Speed: 19, CPUCores: 0.034},
			{Class: media.ClassSDR, Height: 720}:    {Speed: 30, CPUCores: 0.025},
			{Class: media.ClassHDR4K, Height: 1080}: {Speed: 2.4, CPUCores: 0.12},
			{Class: media.ClassHDR4K, Height: 720}:  {Speed: 3.6, CPUCores: 0.1},
		},
	}
}

// watchedForeground reports each time the probe asks to wait for idle playback, and each time that
// wait lets it go on.
type watchedForeground struct {
	Foreground
	waits, resumes chan struct{}
}

func (f *watchedForeground) WaitIdle(ctx context.Context) error {
	f.waits <- struct{}{}
	err := f.Foreground.WaitIdle(ctx)
	f.resumes <- struct{}{}
	return err
}

// The first-boot probe is low-priority background work (#1512): it runs niced, and a viewer who tunes
// in mid-measurement neither waits on it nor shares the encoder with it. The measurement is killed
// the moment the live transcode is admitted, nothing restarts while the viewer watches, and the probe
// finishes its table once playback is idle again.
func TestProbeClassCosts_YieldsImmediatelyToALiveTune(t *testing.T) {
	dir := t.TempDir()
	pids := filepath.Join(dir, "pids")
	clip := probeClips[0]
	if err := os.WriteFile(filepath.Join(dir, clip.fileName()), []byte("clip"), 0o600); err != nil {
		t.Fatal(err)
	}
	budget := admission.NewResourceBudget(nvencFacts)
	out := playout.Profile{Width: 1280, Height: 720, Framerate: 25, VideoBitrate: 3000, AudioBitrate: 128, Encoder: encode.EncoderSoftware}
	fg := &watchedForeground{Foreground: budget, waits: make(chan struct{}, 16), resumes: make(chan struct{}, 16)}
	cfg := ClassProbeConfig{
		FFmpeg: fakeProbeFFmpeg(t, dir, pids), ClipDir: dir, Encoder: encode.EncoderSoftware,
		Outputs: []playout.Profile{out}, Classes: []media.StreamClass{clip.class}, Foreground: fg,
	}
	done := make(chan ClassProbeResult, 1)
	go func() { done <- ProbeClassCosts(t.Context(), cfg) }()

	testkit.Eventually(t, 2*time.Second, "the probe's measurement to start", func() bool { return len(readPids(t, pids)) == 1 })
	probe := readPids(t, pids)[0]
	if n := niceOf(t, probe); n != probeNice {
		t.Errorf("probe encoder runs at nice %d, want %d (background priority)", n, probeNice)
	}

	// Forget the waits that led to this measurement: the next one is the yielded probe's.
	for len(fg.waits) > 0 {
		<-fg.waits
	}
	for len(fg.resumes) > 0 {
		<-fg.resumes
	}
	// Both guards end before the measurement window does, so neither a tune that waits the probe out
	// nor an encoder that only dies at its deadline can pass.
	const yieldGuard = probeWindow - 500*time.Millisecond
	type tune struct {
		lease *admission.Lease
		err   error
	}
	tuned := make(chan tune, 1)
	go func() {
		lease, err := budget.Reserve(admission.AdmitRequest{Class: media.ClassSDR})
		tuned <- tune{lease, err}
	}()
	var live *admission.Lease
	select {
	case got := <-tuned:
		if got.err != nil {
			t.Fatalf("the tune was refused during the probe: %v", got.err)
		}
		live = got.lease
	case <-time.After(yieldGuard):
		t.Fatal("the tune blocked on the probe")
	}
	testkit.Eventually(t, yieldGuard, "the probe's encoder to be killed", func() bool {
		return errors.Is(syscall.Kill(probe, 0), syscall.ESRCH)
	})
	select {
	case <-fg.waits: // the probe is back at the gate, waiting out the viewer
	case <-time.After(5 * time.Second):
		t.Fatal("the yielded probe never went back to wait for idle playback")
	}
	// The probe starts no encoder until its wait returns, so watch for that return. A slow machine
	// cannot fail this window; it only has to be long enough for a wrong return to show.
	select {
	case <-fg.resumes:
		t.Fatal("the probe resumed while a viewer was watching")
	case <-time.After(400 * time.Millisecond):
	}
	if n := len(readPids(t, pids)); n != 1 {
		t.Fatalf("the probe started %d more encoders while a viewer was watching", n-1)
	}

	live.Release()
	select {
	case res := <-done:
		if _, ok := res.Costs[admission.CostKey{Class: clip.class, Height: out.Height}]; !ok {
			t.Fatalf("the probe did not finish its measurement after playback went idle: %+v", res)
		}
	case <-time.After(probeWindow + 3*time.Second):
		t.Fatal("the probe never resumed after playback went idle")
	}
	if n := len(readPids(t, pids)); n != 2 {
		t.Errorf("measurement runs = %d, want 2 (the yielded one, then the retry)", n)
	}
}

// fakeStalledFFmpeg stands in for an encoder too slow to report even two progress samples before
// probeWindow kills it: exactly what hevc10_1080p did in software on a CPU-only release runner
// (#1800). It sleeps past probeWindow, so CommandContext kills it with no output at all.
func fakeStalledFFmpeg(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\nexec sleep 30\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// A class a software host is too slow to clear inside the probe's own window must be recorded as
// unmeasured-with-reason (probeDeadlineReason), not dropped silently or mistaken for a real encode
// failure (#1800). This reproduces the CI kill deterministically, without needing an actual
// CPU-starved host: a fake ffmpeg that never reports progress stands in for one too slow to.
func TestProbeClassCosts_SoftwareDeadlineKillIsUnmeasuredWithReason(t *testing.T) {
	dir := t.TempDir()
	clip := probeClips[1] // hevc10_1080p, the class #1800 killed
	if err := os.WriteFile(filepath.Join(dir, clip.fileName()), []byte("clip"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := playout.Profile{Width: 1920, Height: 1080, Framerate: 25, VideoBitrate: 3000, AudioBitrate: 128, Encoder: encode.EncoderSoftware}
	cfg := ClassProbeConfig{
		FFmpeg: fakeStalledFFmpeg(t, dir), ClipDir: dir, Encoder: encode.EncoderSoftware,
		Outputs: []playout.Profile{out}, Classes: []media.StreamClass{clip.class},
	}

	start := time.Now()
	res := ProbeClassCosts(t.Context(), cfg)
	if took := time.Since(start); took > probeWindow+2*time.Second {
		t.Fatalf("probe ran %v, want it bounded by its own %v window", took, probeWindow)
	}
	if _, ok := res.Costs[admission.CostKey{Class: clip.class, Height: out.Height}]; ok {
		t.Fatalf("a stalled encoder must not leave a measured cost: %+v", res.Costs)
	}
	if !deadlineKilled(res.Failures, clip.class) {
		t.Fatalf("failures = %v, want %s recorded with %q", res.Failures, clip.class, probeDeadlineReason)
	}
}

// fakeSessionFFmpeg stands in for an encoder with a hard session cap: each run takes a free slot
// file and encodes, or fails like a GeForce past its NVENC limit.
//
// A slot is claimed by the shell's own noclobber create (O_CREAT|O_EXCL), never by `mkdir`: the
// probe opens sessions concurrently, and uutils mkdir (Ubuntu 26.04's, so GitHub's ubuntu-latest)
// lets two racing runs both succeed on the same directory, which handed out more slots than exist.
// The subshell matters: a failed redirection on the special builtin `:` exits a POSIX shell.
func fakeSessionFFmpeg(t *testing.T, dir, slots string, capacity int) string {
	t.Helper()
	path := filepath.Join(dir, "ffmpeg")
	var ids strings.Builder
	for i := range capacity {
		ids.WriteString(" " + strconv.Itoa(i+1))
	}
	script := "#!/bin/sh\nset -C\nfor i in" + ids.String() + "; do if (: > '" + slots + "'/slot_$i) 2>/dev/null; then echo frame=1; exec sleep 30; fi; done\n" +
		"echo 'OpenEncodeSessionEx failed: out of memory (10)' >&2\nexit 1\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// The recorded session limit is the encoder's capacity, not what happened to be free (#1512): the
// probe settles until sessions released by the class measurements are gone, then counts the ones
// still in use (another app's encode) alongside the ones it opened. On the dev GeForce the unsettled
// ramp read 11 or 12 from run to run.
func TestProbeSessionLimit_SettlesAndCountsSessionsInUse(t *testing.T) {
	dir := t.TempDir()
	slots := filepath.Join(dir, "slots")
	if err := os.MkdirAll(slots, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slots, "slot_1"), nil, 0o600); err != nil { // another app's session
		t.Fatal(err)
	}
	// The driver still lists a just-finished class measurement on the first read.
	readings := []int{2, 1, 1}
	var reads atomic.Int32
	inUse := func(context.Context) (int, bool) {
		i := int(reads.Add(1)) - 1
		return readings[min(i, len(readings)-1)], true
	}
	limit, err := ProbeSessionLimit(t.Context(), SessionProbeConfig{
		FFmpeg: fakeSessionFFmpeg(t, dir, slots, 4), Encoder: encode.EncoderNVENC, Bound: SessionProbeBound, InUse: inUse,
	})
	if err != nil {
		t.Fatal(err)
	}
	if limit != 4 {
		t.Fatalf("session limit = %d, want the encoder's capacity 4 (3 opened + 1 already in use)", limit)
	}
	if reads.Load() < 3 {
		t.Errorf("probed after %d in-use readings; it must wait for the count to settle", reads.Load())
	}
}

// fakeTonemapFFmpeg measures like a healthy encoder at full speed, writes the sample file it is
// asked for, and reports every sampled frame with the given luma, as signalstats would.
func fakeTonemapFFmpeg(t *testing.T, dir string, ymax int, yavg float64) string {
	t.Helper()
	path := filepath.Join(dir, "ffmpeg")
	frame := "echo lavfi.signalstats.YAVG=" + strconv.FormatFloat(yavg, 'f', 1, 64) + "; echo lavfi.signalstats.YMAX=" + strconv.Itoa(ymax)
	script := "#!/bin/sh\ncase \"$*\" in\n" +
		"*signalstats*) for i in 1 2 3; do echo frame:$i; " + frame + "; done ;;\n" +
		"*-progress*) i=0; while :; do i=$((i+200000)); echo out_time_us=$i; echo progress=continue; sleep 0.05; done ;;\n" +
		"*) eval out=\\${$#}; : > \"$out\" ;;\nesac\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// #1516: tonemap_vaapi on an Arc exited cleanly at normal speed while every frame was black. The
// self-check reads the tone-mapped picture, so a black result fails it (a red Diagnostics error)
// however fast and clean the encode was.
func TestProbeClassCosts_TonemapSelfCheckRejectsABlackPicture(t *testing.T) {
	var clip probeClip
	for _, c := range probeClips {
		if c.class == media.ClassHDR4K {
			clip = c
		}
	}
	for _, tc := range []struct {
		name   string
		ymax   int
		yavg   float64
		wantOK bool
	}{
		{"black at full speed", 16, 16.0, false},
		{"a real picture", 235, 118.4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, clip.fileName()), []byte("clip"), 0o600); err != nil {
				t.Fatal(err)
			}
			res := ProbeClassCosts(t.Context(), ClassProbeConfig{
				FFmpeg: fakeTonemapFFmpeg(t, dir, tc.ymax, tc.yavg), ClipDir: dir, Encoder: encode.EncoderSoftware, CPUTonemap: true,
				Outputs: []playout.Profile{{Width: 1280, Height: 720, Framerate: 25, VideoBitrate: 3000, AudioBitrate: 128, Encoder: encode.EncoderSoftware}},
				Classes: []media.StreamClass{media.ClassHDR4K},
			})
			check := res.Tonemap
			if !check.Ran || check.OK != tc.wantOK {
				t.Fatalf("tone-map self-check = %+v, want ran and OK=%v", check, tc.wantOK)
			}
			if !tc.wantOK && !strings.Contains(check.Detail, "black") {
				t.Errorf("a black picture's detail must say so: %q", check.Detail)
			}
		})
	}
}

// fakeSlowTonemapFFmpeg is fakeTonemapFFmpeg on a host too slow to report progress inside
// probeWindow: its measurement is killed with no sample, and its short picture check still finishes.
func fakeSlowTonemapFFmpeg(t *testing.T, dir string, ymax int, yavg float64) string {
	t.Helper()
	quick := fakeTonemapFFmpeg(t, t.TempDir(), ymax, yavg)
	path := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\ncase \"$*\" in\n*-progress*) exec sleep 30 ;;\n*) exec " + quick + " \"$@\" ;;\nesac\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// A host too slow to time HDR is not a host whose tone-map is broken: the picture decides that, so a
// good one passes with a note that it is slow and a black one still fails. Neither leaves a cost, and
// both name the unmeasured class.
func TestProbeClassCosts_TonemapSelfCheckOnAHostTooSlowToTime(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ymax       int
		yavg       float64
		wantOK     bool
		wantDetail string
	}{
		{"a real picture", 235, 118.4, true, "too slow"},
		{"a black picture", 16, 16.0, false, "black"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, c := range probeClips {
				if err := os.WriteFile(filepath.Join(dir, c.fileName()), []byte("clip"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			res := ProbeClassCosts(t.Context(), ClassProbeConfig{
				FFmpeg: fakeSlowTonemapFFmpeg(t, dir, tc.ymax, tc.yavg), ClipDir: dir, Encoder: encode.EncoderSoftware, CPUTonemap: true,
				Outputs: []playout.Profile{{Width: 1280, Height: 720, Framerate: 25, VideoBitrate: 3000, AudioBitrate: 128, Encoder: encode.EncoderSoftware}},
				Classes: []media.StreamClass{media.ClassHDR4K},
			})
			check := res.Tonemap
			if !check.Ran || check.OK != tc.wantOK || check.Stage == "" || !strings.Contains(check.Detail, tc.wantDetail) {
				t.Errorf("tone-map self-check = %+v, want ran, OK=%v and a detail with %q", check, tc.wantOK, tc.wantDetail)
			}
			if len(res.Costs) != 0 {
				t.Errorf("costs = %+v, want none: nothing was timed", res.Costs)
			}
			if !deadlineKilled(res.Failures, media.ClassHDR4K) {
				t.Errorf("failures = %v, want the HDR class recorded with %q", res.Failures, probeDeadlineReason)
			}
		})
	}
}

// The picture read on a timed-out GPU host is the one viewers get: the live ladder demotes a
// tone-mapper on errors, not on slowness, so the check stays on the tone-mapper that ran out of time.
func TestProbeClassCosts_ATimeoutDoesNotDemoteTheTonemapper(t *testing.T) {
	dir := t.TempDir()
	for _, c := range probeClips {
		if err := os.WriteFile(filepath.Join(dir, c.fileName()), []byte("clip"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res := ProbeClassCosts(t.Context(), ClassProbeConfig{
		FFmpeg: fakeSlowTonemapFFmpeg(t, dir, 16, 16.0), ClipDir: dir, Encoder: encode.EncoderVAAPI,
		CPUTonemap: true, GPU: encode.GPUFilters{TonemapOpenCL: true},
		Outputs: []playout.Profile{{Width: 1280, Height: 720, Framerate: 25, VideoBitrate: 3000, AudioBitrate: 128, Encoder: encode.EncoderVAAPI}},
		Classes: []media.StreamClass{media.ClassHDR4K},
	})
	if check := res.Tonemap; check.OK || check.Stage != ffargs.TonemapperOpenCL || !strings.Contains(check.Detail, "black") {
		t.Errorf("tone-map self-check = %+v, want OpenCL's black picture failed", check)
	}
}

// A picture check that runs out of time as well says nothing about the tone-mapper, so it fails as too
// slow on the one that ran.
func TestProbeClassCosts_AStalledPictureCheckDoesNotDemoteTheTonemapper(t *testing.T) {
	dir := t.TempDir()
	for _, c := range probeClips {
		if err := os.WriteFile(filepath.Join(dir, c.fileName()), []byte("clip"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ffmpeg := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\ncase \"$*\" in\n*opencl*) exec sleep 30 ;;\n" +
		"*) exec " + fakeTonemapFFmpeg(t, t.TempDir(), 235, 118.4) + " \"$@\" ;;\nesac\n"
	if err := os.WriteFile(ffmpeg, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	res := ProbeClassCosts(t.Context(), ClassProbeConfig{
		FFmpeg: ffmpeg, ClipDir: dir, Encoder: encode.EncoderVAAPI, tonemapBound: 200 * time.Millisecond,
		CPUTonemap: true, GPU: encode.GPUFilters{TonemapOpenCL: true},
		Outputs: []playout.Profile{{Width: 1280, Height: 720, Framerate: 25, VideoBitrate: 3000, AudioBitrate: 128, Encoder: encode.EncoderVAAPI}},
		Classes: []media.StreamClass{media.ClassHDR4K},
	})
	if check := res.Tonemap; check.OK || check.Stage != ffargs.TonemapperOpenCL || !strings.Contains(check.Detail, "too slow") {
		t.Errorf("tone-map self-check = %+v, want OpenCL failed as too slow", check)
	}
	if len(res.Costs) != 0 {
		t.Errorf("costs = %+v, want none: nothing was timed", res.Costs)
	}
}

// A tone-mapper whose error arrives after the window (a missing runtime on a host still starting up)
// is demoted like one that fails at once, as the live ladder would.
func TestProbeClassCosts_ASlowErrorDemotesTheTonemapper(t *testing.T) {
	dir, quick := t.TempDir(), t.TempDir()
	for _, c := range probeClips {
		if err := os.WriteFile(filepath.Join(dir, c.fileName()), []byte("clip"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ffmpeg := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\ncase \"$*\" in\n*opencl*-progress*|*-progress*opencl*) exec sleep 30 ;;\n" +
		"*opencl*) echo 'no OpenCL platform' >&2; exit 1 ;;\n" +
		"*) exec " + fakeTonemapFFmpeg(t, quick, 235, 118.4) + " \"$@\" ;;\nesac\n"
	if err := os.WriteFile(ffmpeg, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	res := ProbeClassCosts(t.Context(), ClassProbeConfig{
		FFmpeg: ffmpeg, ClipDir: dir, Encoder: encode.EncoderVAAPI,
		CPUTonemap: true, GPU: encode.GPUFilters{TonemapOpenCL: true},
		Outputs: []playout.Profile{{Width: 1280, Height: 720, Framerate: 25, VideoBitrate: 3000, AudioBitrate: 128, Encoder: encode.EncoderVAAPI}},
		Classes: []media.StreamClass{media.ClassHDR4K},
	})
	if check := res.Tonemap; !check.OK || check.Stage == ffargs.TonemapperOpenCL || len(res.Costs) != 1 {
		t.Errorf("tone-map self-check = %+v with costs %+v, want the next tone-mapper timed and its picture passed", check, res.Costs)
	}
}

func TestJudgeTonemapPicture(t *testing.T) {
	frame := func(ymax int, yavg float64) string {
		return "frame:0\nlavfi.signalstats.YAVG=" + strconv.FormatFloat(yavg, 'f', 1, 64) + "\nlavfi.signalstats.YMAX=" + strconv.Itoa(ymax) + "\n"
	}
	for _, tc := range []struct {
		name, metadata string
		ok             bool
	}{
		{"healthy", frame(235, 110) + frame(230, 112), true},
		{"all black (Arc tonemap_vaapi)", frame(16, 16) + frame(16, 16), false},
		{"one black frame among good ones", frame(235, 110) + frame(16, 16), false},
		{"crushed near-black", frame(90, 18), false},
		{"blown out", frame(235, 232), false},
		{"no frames", "", false},
	} {
		if _, err := judgeTonemapPicture(tc.metadata); (err == nil) != tc.ok {
			t.Errorf("%s: judge = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

// The probe measures HDR on the live curve's graph and keys the cell by that curve (#1516), so the
// ledger admits HDR against the cost of the curve the operator chose.
func TestProbeClassCosts_KeysHDRByTheLiveToneCurve(t *testing.T) {
	var clip probeClip
	for _, c := range probeClips {
		if c.class == media.ClassHDR4K {
			clip = c
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, clip.fileName()), []byte("clip"), 0o600); err != nil {
		t.Fatal(err)
	}
	const curve media.ToneCurve = "bt2390"
	res := ProbeClassCosts(t.Context(), ClassProbeConfig{
		FFmpeg: fakeTonemapFFmpeg(t, dir, 235, 118.4), ClipDir: dir, Encoder: encode.EncoderSoftware, CPUTonemap: true,
		Outputs: []playout.Profile{{Width: 1280, Height: 720, Framerate: 25, VideoBitrate: 3000, AudioBitrate: 128, Encoder: encode.EncoderSoftware}},
		Classes: []media.StreamClass{media.ClassHDR4K}, Curve: curve,
	})
	if _, ok := res.Costs[admission.HDRKey(media.ClassHDR4K, 720, curve)]; !ok {
		t.Fatalf("HDR cost not keyed by the live curve %q: %+v", curve, res.Costs)
	}
	if _, ok := res.Costs[admission.HDRKey(media.ClassHDR4K, 720, media.DefaultToneCurve)]; ok {
		t.Errorf("a %s measurement was stored as Hable's", curve)
	}
}
