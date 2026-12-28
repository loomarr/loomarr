package hls

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/admission"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
	"github.com/loomarr/loomarr/internal/playout/packager"
	"github.com/loomarr/loomarr/internal/playout/timeline"
	"github.com/loomarr/loomarr/internal/testkit/waitfor"
)

type fakeHLSOrigin struct {
	acquired []string
	stopped  int
	assets   map[string]string
}

var errFakeAcquire = errors.New("fake acquire")

func (f *fakeHLSOrigin) acquirePlaylist(ch string, _ bool, _ string) (hlsPlaylistLease, error) {
	f.acquired = append(f.acquired, ch)
	return hlsPlaylistLease{}, errFakeAcquire
}
func (f *fakeHLSOrigin) AssetPath(_ string, rel string) (string, bool) {
	p, ok := f.assets[rel]
	return p, ok
}
func (f *fakeHLSOrigin) StopChannel(string) { f.stopped++ }
func (f *fakeHLSOrigin) StopAll()           { f.stopped++ }

func TestPackagerHLSAssetPathServesOnlyItsOwnFiles(t *testing.T) {
	p, err := packager.New(packager.Config{FPS: 25, Dir: t.TempDir()}, func(ctx context.Context, _ time.Time) (packager.Item, error) {
		return packager.Item{}, ctx.Err()
	}, func(context.Context) (*packager.Slate, error) { return nil, errors.New("no slate") })
	if err != nil {
		t.Fatal(err)
	}
	m := &PackagerHLS{channels: map[packagedKey]*packagedChannel{
		{channel: "ch", format: ffargs.FormatBaseline}: {dir: "/scratch/ch-1", p: p},
	}}
	// A channel's formats share one flat namespace, `<format>-<file>`; the files keep bare names.
	for rel, want := range map[string]string{
		"1080p-h264-sdr-init.mp4": "/scratch/ch-1/init.mp4", "1080p-h264-sdr-seg00000007.m4s": "/scratch/ch-1/seg00000007.m4s",
		"init.mp4": "", "seg00000007.m4s": "", "4k-hevc-sdr-init.mp4": "", "1080p-h264-sdr.m3u8": "",
		"../secret": "", "1080p-h264-sdr-seg/../../x.m4s": "", "1080p-h264-sdr-init.mp4.bak": "", "seg-1.ts": "",
	} {
		if got, ok := m.AssetPath("ch", rel); got != want || ok != (want != "") {
			t.Errorf("AssetPath(%q) = %q, %v, want %q", rel, got, ok, want)
		}
	}
	if _, ok := m.AssetPath("other", "1080p-h264-sdr-init.mp4"); ok {
		t.Error("an asset of a channel with no packager resolved")
	}
}

// Filler on the packager path gets the static gain the old chain applied (#1512 G6), in the
// builder's audio stage; a library title (GainDB 0) gets no audio filter at all.
func TestPackagerItemArgsApplyTheFillerGain(t *testing.T) {
	host := encode.HostFor(encode.EncoderSoftware, true, encode.GPUFilters{})
	out := ffargs.OutputProfile{Width: 1280, Height: 720, FPS: 25, Quality: 23, TargetKbps: 3000, MaxKbps: 4500, GOPSeconds: 1, AudioKbps: 128}
	format := media.MediaFormat{VideoCodec: "h264", Width: 1280, Height: 720, FrameRate: 25, PixelFormat: "yuv420p",
		AudioCodec: "aac", AudioChannels: 2, AudioSampleRate: 48000, Container: "matroska,webm"}
	slot := packager.Slot{Frames: 250, AudioFrames: 469}
	for gain, want := range map[float64]string{-2.5: "volume=-2.5dB", 0: ""} {
		_, args, err := packagerItemArgs(host, out, PackagerItem{Input: "clip.mp4", Format: format, GainDB: gain}, nil, nil, slot, itemFault{})
		if err != nil {
			t.Fatal(err)
		}
		af := slices.Index(args, "-af")
		switch {
		case want == "" && af >= 0:
			t.Errorf("gain 0: unexpected -af %q", args[af+1])
		case want != "" && (af < 0 || args[af+1] != want):
			t.Errorf("gain %v: args %q lack -af %s", gain, args, want)
		case want != "" && af > slices.Index(args, "-c:a"):
			t.Errorf("gain %v: -af after -c:a in %q", gain, args)
		}
	}
}

// A software host degrades a 4K HDR item instead of refusing it (#1517): with no ledger the
// packager's item starts on the unmeasured start rung, as the retired program handler's did, and
// SDR 1080p stays full.
func TestPackagerItemArgsStartOnTheSoftwareRung(t *testing.T) {
	host := encode.HostFor(encode.EncoderSoftware, true, encode.GPUFilters{})
	out := ffargs.OutputProfile{Width: 1920, Height: 1080, FPS: 25, Quality: 23, TargetKbps: 6000, MaxKbps: 9000, GOPSeconds: 1, AudioKbps: 128}
	slot := packager.Slot{Frames: 250, AudioFrames: 469}
	for name, want := range map[string]bool{"hevc-4k-hdr-dv": true, "h264-1080p-sdr-25": false} {
		ffmpeg, runs := failingEncoder(t, "")
		m, err := NewPackagerHLS(stuckSlateSource{}, ffmpeg, t.TempDir(), time.Second, nil)
		if err != nil {
			t.Fatal(err)
		}
		m.source = fixedItemSource{item: PackagerItem{Label: "prog", Remaining: time.Hour, Input: "title.mkv", Format: testSources()[name]}}
		item, err := m.schedule(packagedKey{channel: "ch", format: ffargs.FormatBaseline}, host, out, nil, nil, slog.New(slog.DiscardHandler))(t.Context(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if rc, err := item.Open(t.Context(), slot); err == nil {
			_, _ = io.Copy(io.Discard, rc)
			_ = rc.Close()
		}
		m.Stop()
		args := strings.Fields(runs()[0])
		skip := slices.Index(args, "-skip_frame:v")
		keyframesOnly := skip >= 0 && args[skip+1] == "nokey" && skip < slices.Index(args, "-i")
		if keyframesOnly != want {
			t.Errorf("%s: keyframes-only start = %v, want %v: %q", name, keyframesOnly, want, args)
		}
	}
}

// failingEncoder is an ffmpeg that records its arguments, one run per line, then fails before
// producing output with the given stderr, the way a GPU fault ends an item's encoder.
func failingEncoder(t *testing.T, stderr string) (ffmpeg string, runs func() []string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "runs")
	ffmpeg = filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\necho '" + stderr + "' >&2\nexit 1\n"
	if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return ffmpeg, func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

// openItem runs the channel's schedule for one item n times, as the packager does when an
// item fails: the first encoder fails, the schedule is asked again, the next attempt opens.
// It returns the fallbacks the packager reported to its metrics observer.
func openItem(t *testing.T, ffmpeg string, host encode.HostProfile, it PackagerItem, n int) []string {
	t.Helper()
	obs := &countingObserver{}
	m, err := NewPackagerHLS(stuckSlateSource{}, ffmpeg, t.TempDir(), time.Second, nil, WithObserver(obs))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	m.source = fixedItemSource{item: it}
	out := ffargs.OutputProfile{Width: 1920, Height: 1080, FPS: 25, Quality: 23, TargetKbps: 6000, MaxKbps: 9000, GOPSeconds: 1, AudioKbps: 128}
	sched := m.schedule(packagedKey{channel: "ch", format: ffargs.FormatBaseline}, host, out, nil, nil, slog.New(slog.DiscardHandler))
	for range n {
		item, err := sched(t.Context(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		rc, err := item.Open(t.Context(), packager.Slot{Frames: 250, AudioFrames: 469})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, rc)
		_ = rc.Close()
	}
	return obs.Fallbacks()
}

// recordingSource hands out an hour of a title whose RecordAiringServed counts its calls.
type recordingSource struct {
	stuckSlateSource
	recorded atomic.Int32
}

func (s *recordingSource) ItemAt(context.Context, string, time.Time) (PackagerItem, error) {
	item := progItem(media.MediaFormat{})
	item.RecordAiringServed = func(context.Context) { s.recorded.Add(1) }
	return item, nil
}

// An item airs when a viewer receives its segments (#2017): resolving it, which a neighbour warm's
// packager does to keep a channel switch fast, records nothing, and the packager item carries the
// recorder for the segment serve path to call.
func TestPackagerItemRecordsOnlyWhenServed(t *testing.T) {
	src := &recordingSource{}
	m, err := NewPackagerHLS(src, sleepingFFmpeg(t), t.TempDir(), DefaultGrace, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)

	sched := m.schedule(packagedKey{channel: "ch", format: ffargs.FormatBaseline}, encode.HostProfile{}, ffargs.OutputProfile{FPS: 25},
		nil, nil, slog.New(slog.DiscardHandler))
	item, err := sched(t.Context(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := src.recorded.Load(); got != 0 {
		t.Fatalf("resolving the item recorded %d airings, want none", got)
	}
	if item.Served == nil {
		t.Fatal("the packager item carries no recorder for the serve path")
	}
	item.Served()
	if got := src.recorded.Load(); got != 1 {
		t.Fatalf("serving the item recorded %d airings, want one", got)
	}
}

type fixedItemSource struct {
	stuckSlateSource
	item PackagerItem
}

func (s fixedItemSource) ItemAt(context.Context, string, time.Time) (PackagerItem, error) {
	return s.item, nil
}

// progItem is an hour of a library title with no watermark.
func progItem(format media.MediaFormat) PackagerItem {
	return PackagerItem{Label: "prog", Remaining: time.Hour, Input: "title.mkv", Format: format}
}

// The channel's bug rides a programme item into its encoder, sized for the packager's own encoder
// and output (#1512 phase 1d, which the retired programme route drew). An item without a resolver
// (filler, bumper, ID), one whose resolver declines (the channel turned it off, or this host's
// overlay failed its self-check) and a host with no GPU overlay graph all encode bug-free.
func TestPackagerDrawsTheBugOnProgrammesOnly(t *testing.T) {
	bug := &ffargs.Watermark{Straight: "/wm/bug.png", Width: 120, Height: 60, Corner: ffargs.CornerTopRight, MarginX: 96, MarginY: 54}
	var asked []string
	resolver := func(declines bool) WatermarkFor {
		return func(_ context.Context, enc encode.Encoder, width, height int) *ffargs.Watermark {
			asked = append(asked, fmt.Sprintf("%s %dx%d", enc, width, height))
			if declines {
				return nil
			}
			return bug
		}
	}
	nvenc, software := encode.HostFor(encode.EncoderNVENC, true, encode.GPUFilters{}), encode.HostFor(encode.EncoderSoftware, true, encode.GPUFilters{})
	for _, tc := range []struct {
		name string
		host encode.HostProfile
		wm   WatermarkFor
		want bool
	}{
		{"programme", nvenc, resolver(false), true},
		{"filler, bumper or ID", nvenc, nil, false},
		{"resolver declines", nvenc, resolver(true), false},
		{"software host", software, resolver(false), false},
	} {
		asked = nil
		ffmpeg, runs := failingEncoder(t, "stopped")
		it := progItem(testSources()["h264-1080p-sdr-25"])
		it.Watermark = tc.wm
		openItem(t, ffmpeg, tc.host, it, 1)
		args := runs()[0]
		overlaid := strings.Contains(args, "movie=filename=/wm/bug.png")
		if overlaid != tc.want {
			t.Errorf("%s: bug drawn = %v, want %v: %s", tc.name, overlaid, tc.want, args)
		}
		if tc.wm != nil && !slices.Equal(asked, []string{fmt.Sprintf("%s 1920x1080", tc.host.Encoder)}) {
			t.Errorf("%s: the resolver was asked %q, want once for the packager's encoder and output", tc.name, asked)
		}
		if tc.host.Family == encode.FamilyNVENC && !tc.want && strings.Contains(args, "yuv420p") {
			t.Errorf("%s: a bug-free item keeps the nv12 main: %s", tc.name, args)
		}
	}
}

// A tune-in starts its encoder at the source's indexed keyframe at or before the airing's offset
// (#1595). From the exact offset, ffmpeg's accurate seek decodes and discards everything back to
// that keyframe, up to a whole source GOP (~10 s in common encodes): measured on NVENC, 314-612 ms
// to the first fragment by how far back the keyframe was. The seek aims demuxSeekBackoff past the
// keyframe: at the keyframe itself, ffmpeg's DTS heuristic lands a Matroska source with B-frames on
// the keyframe BEFORE it (a whole GOP again: 637 ms at +112 ms, 303-315 ms at +131 ms). The tune-in
// then airs from up to one GOP earlier and its slot ends that much short of the airing's end. Every
// later lookup (a retry, a resume after a break or a slate) keeps the exact offset, so nothing airs
// twice; a keyframe further back than tuneInRewindMax, or no index, keeps it too.
func TestPackagerTuneInSeeksFromTheIndexedKeyframe(t *testing.T) {
	for _, tc := range []struct {
		name     string
		keyframe time.Duration
		indexed  bool
		want     string
	}{
		{"indexed keyframe 8.5 s back", 91500 * time.Millisecond, true, "91.631"},
		// Starting 131 ms late beats the exact offset, whose DTS heuristic seeks a GOP back.
		{"offset on a keyframe", 100 * time.Second, true, "100.131"},
		{"no index", 91500 * time.Millisecond, false, "100.000"},
		{"keyframe beyond the rewind bound", 100*time.Second - tuneInRewindMax - time.Millisecond, true, "100.000"},
	} {
		ffmpeg, runs := failingEncoder(t, "stopped")
		it := progItem(testSources()["h264-1080p-sdr-25"])
		it.Seek, it.Keyframe, it.KeyframeIndexed = 100*time.Second, tc.keyframe, tc.indexed
		openItem(t, ffmpeg, encode.HostFor(encode.EncoderNVENC, true, encode.GPUFilters{}), it, 2)
		got := runs()
		if len(got) != 2 {
			t.Fatalf("%s: %d encoder runs, want 2", tc.name, len(got))
		}
		if !strings.Contains(got[0], "-ss "+tc.want+" ") {
			t.Errorf("%s: the tune-in seeks %q, want -ss %s", tc.name, got[0], tc.want)
		}
		if !strings.Contains(got[1], "-ss 100.000 ") {
			t.Errorf("%s: a later lookup seeks %q, want the airing's exact offset", tc.name, got[1])
		}
	}
}

// A source the GPU decoder faults on is retried with a CPU decode and the same hardware encoder
// (§9.1 V47, the retired chain's ladder): retrying the same -hwaccel path fails identically.
func TestPackagerRetriesAHardwareDecodeFaultWithACPUDecode(t *testing.T) {
	ffmpeg, runs := failingEncoder(t, "[AVHWFramesContext @ 0x1] Failed to sync surface 0xc: 23 (internal decoding error)")
	fallbacks := openItem(t, ffmpeg, encode.HostFor(encode.EncoderNVENC, true, encode.GPUFilters{}), progItem(testSources()["h264-1080p-sdr-25"]), 2)
	r := runs()
	if len(r) != 2 || !strings.Contains(r[0], "-hwaccel") {
		t.Fatalf("want a GPU-decoded first attempt and a retry, got %q", r)
	}
	if strings.Contains(r[1], "-hwaccel") || !strings.Contains(r[1], "h264_nvenc") {
		t.Errorf("retry after a decode fault: want a CPU decode into the same encoder, got %q", r[1])
	}
	// The demotion is the live hardware→software fallback the metrics count (#1512 phase 4: the
	// retired prepared→live fallback was that counter's only other producer). The second attempt
	// fails too, but already decodes on the CPU, so it demotes nothing more.
	if !slices.Equal(fallbacks, []string{"hardware_to_software"}) {
		t.Errorf("fallbacks reported = %q, want one hardware_to_software", fallbacks)
	}
}

// A GPU tone-mapper that fails the item (no output, not a decode fault) is dropped for that source,
// and the retry takes the next tone-mapper for the curve (DemoteTonemap's order).
func TestPackagerRetriesAFailedGPUTonemapWithTheNextOne(t *testing.T) {
	ffmpeg, runs := failingEncoder(t, "[Parsed_tonemap_opencl_3 @ 0x1] Failed to enqueue kernel: -5.")
	fallbacks := openItem(t, ffmpeg, encode.HostFor(encode.EncoderNVENC, true, encode.GPUFilters{TonemapOpenCL: true, Libplacebo: true}), progItem(testSources()["hevc-4k-hdr-dv"]), 2)
	r := runs()
	if len(r) != 2 || !strings.Contains(r[0], "tonemap_opencl") {
		t.Fatalf("want an OpenCL tone-mapped first attempt and a retry, got %q", r)
	}
	if strings.Contains(r[1], "tonemap_opencl") || !strings.Contains(r[1], "libplacebo") {
		t.Errorf("retry after a tone-map failure: want libplacebo, got %q", r[1])
	}
	// OpenCL → libplacebo stays on the GPU; libplacebo failing too leaves only the CPU tone-map.
	if !slices.Equal(fallbacks, []string{"hardware_to_software"}) {
		t.Errorf("fallbacks reported = %q, want one hardware_to_software (the second failure only)", fallbacks)
	}
}

// The packager admits through the one cost-aware policy (Admit, §9.1 V49): a full budget refuses a
// new channel with ErrAtCapacity, and an unmeasured (zero) budget never blocks playout.
func TestFillerGainIsFillerOnly(t *testing.T) {
	lufs, hot, quiet, peaky := -20.0, -12.2, -27.0, -3.0
	for name, tc := range map[string]struct {
		a      timeline.Airing
		target string
		gain   float64
		noted  bool
	}{
		"filler measured": {timeline.Airing{Source: "/f/clip.mp4", MeasuredLUFS: &lufs}, "-23", -3, false},
		// #2032: the household's most-aired ad, which the old ±6 dB clamp left 4.8 dB hot.
		"hot clip cut fully": {timeline.Airing{Source: "/f/clip.mp4", MeasuredLUFS: &hot}, "-23", -10.8, false},
		// A boost stops where the true peak would pass -1 dBTP.
		"boost capped by peak": {timeline.Airing{Source: "/f/clip.mp4", MeasuredLUFS: &quiet, MeasuredTruePeak: &peaky}, "-23", 2, false},
		"library title":        {timeline.Airing{LibraryItemID: "x", MeasuredLUFS: &lufs}, "-23", 0, false},
		"filler unmeasured":    {timeline.Airing{Source: "/f/clip.mp4"}, "-23", 0, true},
		"target not a number":  {timeline.Airing{Source: "/f/clip.mp4", MeasuredLUFS: &lufs}, "loud", 0, true},
		"no target":            {timeline.Airing{Source: "/f/clip.mp4", MeasuredLUFS: &lufs}, "", 0, false},
	} {
		gain, note := playout.FillerGain(tc.a, tc.target)
		if gain != tc.gain || (note != "") != tc.noted {
			t.Errorf("%s: FillerGain = %v, %q", name, gain, note)
		}
	}
}

// stuckSlateSource airs nothing (a card slot), so the packager wants slate from the first instant.
type stuckSlateSource struct{}

func (stuckSlateSource) ItemAt(context.Context, string, time.Time) (PackagerItem, error) {
	return PackagerItem{Label: "card", Remaining: time.Minute}, nil
}
func (stuckSlateSource) Premium(context.Context, string) ffargs.FormatClass { return "" }

func (stuckSlateSource) Output(context.Context, string, ffargs.FormatClass, int) (encode.HostProfile, ffargs.OutputProfile) {
	return encode.HostProfile{}, ffargs.OutputProfile{Width: 1280, Height: 720, FPS: 25, GOPSeconds: 2}
}

// The slate is not on the tune path (#1512 G2): live, a cold process spent 0.8 s encoding it before
// the channel's first item even resolved, though the first manifest waits for a real item anyway.
// A channel starts at once while the slate encodes in the background, and Stop ends that encode.
func TestChannelStartDoesNotWaitForTheSlate(t *testing.T) {
	stuck := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(stuck, []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := NewPackagerHLS(stuckSlateSource{}, stuck, t.TempDir(), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	started := make(chan error, 1)
	go func() {
		lease, err := m.acquirePlaylist("ch", false, "")
		if err == nil {
			lease.release()
		}
		started <- err
	}()
	select {
	case err := <-started:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the channel start waited on the slate encode")
	}
}

// A channel whose airing's file can't be read fails its start within the start deadline, naming the
// read error, instead of holding the master until the client gives up (#1938). The API answers that
// failure with the shared start-failure problem.
func TestOriginFailsTheStartOfAChannelWhoseSourceIsUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads a mode-000 file")
	}
	src := filepath.Join(t.TempDir(), "movie.mkv")
	if err := os.WriteFile(src, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	m, err := NewPackagerHLS(stuckSlateSource{}, sleepingFFmpeg(t), t.TempDir(), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	m.source = fixedItemSource{item: PackagerItem{Label: "movie", Remaining: time.Hour, Input: src, Format: media.MediaFormat{
		VideoCodec: "h264", Width: 1280, Height: 720, FrameRate: 25, PixelFormat: "yuv420p",
		AudioCodec: "aac", AudioChannels: 2, AudioSampleRate: 48000, Container: "matroska,webm"}}}
	m.startDeadline = 300 * time.Millisecond
	o := newOrigin(nil, m)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err = o.Tune(ctx, TuneRequest{ChannelID: "ch", Delivery: DeliveryHLS})
	if !errors.Is(err, packager.ErrNoStart) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Tune of an unreadable source = %v, want a start failure naming the permission error", err)
	}
	if ctx.Err() != nil {
		t.Fatal("the start failed only when the request gave up")
	}
}

// slowItemSource airs one real item, whose encoder is still starting.
type slowItemSource struct{ stuckSlateSource }

func (slowItemSource) ItemAt(context.Context, string, time.Time) (PackagerItem, error) {
	return PackagerItem{Label: "prog", Remaining: time.Hour, Input: "movie.mkv", Format: media.MediaFormat{
		VideoCodec: "h264", Width: 1280, Height: 720, FrameRate: 25, PixelFormat: "yuv420p",
		AudioCodec: "aac", AudioChannels: 2, AudioSampleRate: 48000, Container: "matroska,webm"}}, nil
}

// Off the tune path means off the tune-in's encoder too (#1512 G2): live, a cold tune's first
// fragment took ~0.25 s longer while the slate encoded beside it. The slate waits until the first
// item is on air, or until a slot needs it.
func TestSlateEncodeWaitsForTheFirstItem(t *testing.T) {
	dir := t.TempDir()
	item := filepath.Join(dir, "item-started")
	ffmpeg := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\ncase \"$*\" in *lavfi*) ;; *movie.mkv*) touch " + item + ";; esac\nexec sleep 5\n"
	if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := NewPackagerHLS(slowItemSource{}, ffmpeg, t.TempDir(), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	slates := make(chan struct{}, 8)
	m.onSlateEncode = func() { slates <- struct{}{} }
	lease, err := m.acquirePlaylist("ch", false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.release()
	waitfor.Eventually(t, 5*time.Second, "the tune-in item's encoder to start", func() bool {
		_, err := os.Stat(item)
		return err == nil
	})
	// The item's encoder is running and never goes on air. A slow machine cannot fail this window;
	// it only has to be long enough for a wrong slate encode to show.
	select {
	case <-slates:
		t.Fatal("the slate encode started beside the tune-in item's encoder")
	case <-time.After(500 * time.Millisecond):
	}
	// The observer does report a slate encode when one starts.
	m.slateEncodeFor(encode.HostProfile{}, ffargs.OutputProfile{Width: 64, Height: 36, FPS: 25})
	select {
	case <-slates:
	default:
		t.Fatal("the observer missed a slate encode")
	}
}

// deadlineSource reports the first ItemAt's deadline: the admission-pricing lookup in start.
type deadlineSource struct {
	slowItemSource
	first chan time.Time
}

func (s deadlineSource) ItemAt(ctx context.Context, ch string, at time.Time) (PackagerItem, error) {
	deadline, _ := ctx.Deadline() // zero when unbounded
	select {
	case s.first <- deadline:
	default:
	}
	return s.slowItemSource.ItemAt(ctx, ch, at)
}

// start's first lookup runs under the Origin's lifecycle read lock: unbounded, a stuck store
// would wedge StopAll and Quiesce, and every tune queued behind them.
func TestStartBoundsTheFirstItemLookup(t *testing.T) {
	dir := t.TempDir()
	ffmpeg := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	source := deadlineSource{first: make(chan time.Time, 1)}
	m, err := NewPackagerHLS(source, ffmpeg, t.TempDir(), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	before := time.Now()
	lease, err := m.acquirePlaylist("ch", false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.release()
	deadline := <-source.first
	if deadline.IsZero() || deadline.After(before.Add(firstItemLookupTimeout+time.Second)) {
		t.Fatalf("first-item lookup deadline = %v, want within %v of the tune", deadline, firstItemLookupTimeout)
	}
}

// hdrItemSource airs one 4K HDR title on a CPU-only host that can tone-map.
type hdrItemSource struct{}

func (hdrItemSource) ItemAt(context.Context, string, time.Time) (PackagerItem, error) {
	return PackagerItem{Label: "hdr", Remaining: time.Hour, Input: "hdr.mkv", Format: media.MediaFormat{
		VideoCodec: "hevc", Width: 3840, Height: 2160, FrameRate: 24, PixelFormat: "yuv420p10le",
		ColorTransfer: "smpte2084", AudioCodec: "aac", AudioChannels: 2, AudioSampleRate: 48000, Container: "matroska,webm"}}, nil
}

func (hdrItemSource) Premium(context.Context, string) ffargs.FormatClass { return "" }

func (hdrItemSource) Output(context.Context, string, ffargs.FormatClass, int) (encode.HostProfile, ffargs.OutputProfile) {
	return encode.HostFor(encode.EncoderSoftware, true, encode.GPUFilters{}), ffargs.OutputProfile{Width: 1280, Height: 720, FPS: 25, GOPSeconds: 2}
}

// The channel packager is admitted by the ResourceBudget (#1520): one lease per running (channel,
// format), its item encoding at the software rung the ledger picked, a second channel that does not fit
// even keyframes-only refused, and the lease returned when the packager stops.
func TestPackagerHLSIsAdmittedByTheResourceBudget(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "item-args")
	ffmpeg := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\ncase \"$*\" in *hdr.mkv*) echo \"$*\" > " + argsFile + ";; esac\nexec sleep 5\n"
	if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	budget := admission.NewResourceBudget(func() admission.BudgetFacts { return softwareHDRFacts(3.5) })
	m, err := NewPackagerHLS(hdrItemSource{}, ffmpeg, t.TempDir(), time.Hour, nil, WithBudget(budget))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)

	lease, err := m.acquirePlaylist("ch1", false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.release()
	var args []byte
	waitfor.Eventually(t, 5*time.Second, "the item encoder to record its arguments", func() bool {
		args, err = os.ReadFile(argsFile)
		return err == nil && len(args) > 0
	})
	// 3.6 cores at full does not fit 3.5; rung 1 (3.42) does.
	if got := string(args); !strings.Contains(got, "-skip_loop_filter:v all") || strings.Contains(got, "-skip_frame:v") {
		t.Fatalf("item did not encode at the ledger's rung 1:\n%s", got)
	}
	if use := budget.Snapshot().InUse; use.Transcodes != 1 || use.CPUCores < 3.4 {
		t.Fatalf("ledger = %+v, want one HDR transcode at rung 1", use)
	}
	// A second channel: even SDR keyframes-only (0.297) does not fit beside 3.42 on 3.5.
	if _, err := m.acquirePlaylist("ch2", false, ""); !errors.Is(err, admission.ErrAtCapacity) {
		t.Fatalf("second channel: err = %v, want ErrAtCapacity", err)
	}
	m.StopChannel("ch1")
	waitfor.Eventually(t, 5*time.Second, "the stopped packager to return its lease", func() bool {
		return budget.Snapshot().InUse.Sessions == 0
	})
}

// countingHDRSource is hdrItemSource counting its lookups.
type countingHDRSource struct {
	hdrItemSource
	calls atomic.Int32
}

func (s *countingHDRSource) ItemAt(ctx context.Context, ch string, at time.Time) (PackagerItem, error) {
	s.calls.Add(1)
	return s.hdrItemSource.ItemAt(ctx, ch, at)
}

// Admission is priced for the first item, resolved before any encoder starts (#1520 follow-up). On
// 0.8 cores with 0.432 held, SDR keyframes-only (0.297) would fit but the 4K HDR item airing now
// (0.432) does not: the channel is refused and no ffmpeg ever runs. With room, the lease holds the
// HDR price from the start, and the schedule reuses the resolved item instead of looking it up again.
func TestPackagerHLSAdmitsForTheFirstItemBeforeAnyEncoder(t *testing.T) {
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	ffmpeg := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\ntouch "+ran+"\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	allowance := 0.8
	budget := admission.NewResourceBudget(func() admission.BudgetFacts { return softwareHDRFacts(allowance) })
	held, err := budget.Admit(context.Background(), admission.AdmitRequest{Class: media.ClassHDR4K})
	if err != nil {
		t.Fatal(err)
	}
	source := &countingHDRSource{}
	m, err := NewPackagerHLS(source, ffmpeg, t.TempDir(), time.Hour, nil, WithBudget(budget))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	var launches, slates atomic.Int32
	m.onPackagerLaunch = func() { launches.Add(1) }
	m.onSlateEncode = func() { slates.Add(1) }

	if _, err := m.acquirePlaylist("ch", false, ""); !errors.Is(err, admission.ErrAtCapacity) {
		t.Fatalf("4K HDR first item on a nearly full host: err = %v, want ErrAtCapacity", err)
	}
	// Every encoder is started by a launched packager or a slate encode, and both are announced
	// before acquirePlaylist returns.
	if _, err := os.Stat(ran); err == nil || launches.Load() != 0 || slates.Load() != 0 {
		t.Fatalf("an encoder started for a refused channel (ran %v, packagers %d, slates %d)",
			err == nil, launches.Load(), slates.Load())
	}

	held.Release()
	allowance = 3.5
	lease, err := m.acquirePlaylist("ch", false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.release()
	if n := launches.Load(); n != 1 {
		t.Fatalf("admitted channel announced %d packager launches, want 1", n)
	}
	if use := budget.Snapshot().InUse; use.CPUCores < 3.42-1e-9 || use.CPUCores > 3.42+1e-9 {
		t.Fatalf("ledger at admission = %+v, want the HDR item's rung-1 price (3.42) before it encodes", use)
	}
	waitfor.Eventually(t, 5*time.Second, "the admitted channel to start its item encoder", func() bool {
		_, err := os.Stat(ran)
		return err == nil
	})
	if n := source.calls.Load(); n != 2 { // one per start; the schedule reused the second
		t.Errorf("item lookups = %d, want 2 (the schedule must reuse the admission's lookup)", n)
	}
}

// The ledger learns a class's real CPU cost from live encodes (#1520). The retired chain reported it
// from each finished programme; the packager reports each item encoder's CPU over the media it
// DELIVERED (packager.Item.Delivered), never over its slot, so an encoder closed early cannot
// over-count; an item whose channel stopped reports nothing. Each item follows airItem's order:
// Delivered, then the item context is cancelled, then the reader is closed.
func TestPackagerItemEncoderTeachesTheLedgerItsCPUCost(t *testing.T) {
	dir := t.TempDir()
	ffmpeg := filepath.Join(dir, "ffmpeg")
	// Enough CPU for the kernel's tick-granular accounting to see, then output, then wait to be killed.
	script := "#!/bin/sh\ni=0\nwhile [ $i -lt 300000 ]; do i=$((i+1)); done\nprintf fragment\nexec sleep 30\n"
	if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := NewPackagerHLS(slowItemSource{}, ffmpeg, t.TempDir(), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	budget := admission.NewResourceBudget(nvencFacts)
	lease, err := budget.Admit(t.Context(), admission.AdmitRequest{Class: media.ClassSDR})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	cost := func() float64 { return budget.Snapshot().Classes[media.ClassSDR].CPUCores }
	base := cost()
	_, out := slowItemSource{}.Output(t.Context(), "ch", ffargs.FormatBaseline, 0)
	sched := m.schedule(packagedKey{channel: "ch", format: ffargs.FormatBaseline},
		encode.HostFor(encode.EncoderSoftware, true, encode.GPUFilters{}), out, lease, nil, slog.New(slog.DiscardHandler))
	// encodeItem airs one item into a 60 s slot as airItem does; delivered < 0 is a channel that
	// stopped mid-item (airItem reports nothing).
	encodeItem := func(delivered int64) {
		ictx, cancel := context.WithCancel(t.Context())
		item, err := sched(ictx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		rc, err := item.Open(ictx, packager.Slot{Frames: int64(60 * out.FPS)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(rc, make([]byte, len("fragment"))); err != nil {
			t.Fatal(err)
		}
		if delivered >= 0 && item.Delivered != nil {
			item.Delivered(delivered)
		}
		cancel()
		_ = rc.Close()
	}

	encodeItem(-1)
	if got := cost(); got != base {
		t.Fatalf("an encoder whose channel stopped taught the ledger: %v → %v", base, got)
	}
	// 10 s delivered of a 60 s slot is under the ledger's 20 s sample floor; counted over its slot
	// it would have taught the ledger.
	encodeItem(int64(10 * out.FPS))
	if got := cost(); got != base {
		t.Fatalf("an encoder closed after 10 s of a 60 s slot taught the ledger (%v → %v): its media was counted by slot", base, got)
	}
	encodeItem(int64(60 * out.FPS))
	if got := cost(); got >= base {
		t.Fatalf("SDR CPU cost = %v after a delivered item that used far less than the probe's %v: the ledger did not learn", got, base)
	}
}

// fakeVariantOrigin is a packager-shaped hlsOrigin: its variant playlists are rendered per request.
type fakeVariantOrigin struct {
	fakeHLSOrigin
	asked []string
}

func (f *fakeVariantOrigin) acquireMediaPlaylist(_ context.Context, _ string, rel string, speculative bool) (hlsPlaylistLease, bool, error) {
	f.asked = append(f.asked, rel)
	return hlsPlaylistLease{
		await: func(context.Context) error { return nil }, release: func() {},
		snapshot: func(context.Context) ([]byte, error) { return []byte("#EXTM3U\n" + rel + "\n"), nil },
	}, rel == "1080p-h264-sdr.m3u8", nil
}

// The packager's Tune answer is a master playlist (#1512 phase 2b); the player then fetches the
// variant it names as an asset. Origin renders that from the packager, marked as a playlist so the
// transport authenticates its URIs, and never looks for it on disk. Other assets are still files.
func TestOriginServesThePackagerVariantPlaylist(t *testing.T) {
	pk := &fakeVariantOrigin{fakeHLSOrigin: fakeHLSOrigin{assets: map[string]string{}}}
	o := newOrigin(nil, pk)

	asset, ok, err := o.OpenAsset(context.Background(), "ch", "1080p-h264-sdr.m3u8", false)
	if err != nil || !ok || !asset.Playlist {
		t.Fatalf("variant: ok %v playlist %v err %v", ok, asset.Playlist, err)
	}
	if b, _ := io.ReadAll(asset.Content); string(b) != "#EXTM3U\n1080p-h264-sdr.m3u8\n" {
		t.Fatalf("variant body %q", b)
	}
	if _, ok, _ := o.OpenAsset(context.Background(), "ch", "4k-hevc-hdr.m3u8", false); ok {
		t.Fatal("a variant the packager does not serve resolved")
	}
	if _, ok, _ := o.OpenAsset(context.Background(), "ch", "1080p-h264-sdr-seg00000001.m4s", false); ok {
		t.Fatal("a segment went to MediaPlaylist, or resolved with no file")
	}
	if len(pk.asked) != 2 {
		t.Fatalf("MediaPlaylist asked for %v, want only the two .m3u8", pk.asked)
	}
}

// premiumSource is a GPU channel whose lineup warrants premium (4K HDR10 unless set), airing a 4K
// HDR programme. The encoder is whatever ffmpeg the test gives the packager.
type premiumSource struct {
	hdrItemSource
	premium ffargs.FormatClass
	lookups atomic.Int32 // Premium calls
}

func (s *premiumSource) Premium(context.Context, string) ffargs.FormatClass {
	s.lookups.Add(1)
	return s.premium
}

func (s *premiumSource) Output(_ context.Context, _ string, class ffargs.FormatClass, _ int) (encode.HostProfile, ffargs.OutputProfile) {
	base := ffargs.OutputProfile{Width: 1920, Height: 1080, FPS: 25, GOPSeconds: 2, TargetKbps: 8000, MaxKbps: 12000, AudioKbps: 160}
	out := base
	if class != ffargs.FormatBaseline {
		out, _ = ffargs.PremiumOutput(class, base)
	}
	return encode.HostFor(encode.EncoderNVENC, false, encode.GPUFilters{Libplacebo: true}), out
}

// premiumFacts is a measured NVENC host: SDR 1080p at 6x, 4K HDR tone-map at 2.4x, and the premium
// class at 2.4x (a 0.5 GPU share); premium is left unmeasured when measured is false.
func premiumFacts(measured bool) admission.BudgetFacts {
	f := admission.BudgetFacts{Hardware: true, SessionLimit: 12, CPUAllowance: 8, Rungs: []int{1080}, Costs: map[admission.CostKey]admission.ClassCost{
		{Class: media.ClassSDR, Height: 1080}:                            {Speed: 6, CPUCores: 0.2},
		admission.HDRKey(media.ClassHDR4K, 1080, media.DefaultToneCurve): {Speed: 2.4, CPUCores: 0.4},
		{Class: media.ClassPremium4K, Height: ffargs.PremiumHeight}:      {Speed: 2.4, CPUCores: 0.5},
	}}
	if !measured {
		delete(f.Costs, admission.CostKey{Class: media.ClassPremium4K, Height: ffargs.PremiumHeight})
	}
	return f
}

func sleepingFFmpeg(t *testing.T) string {
	t.Helper()
	ffmpeg := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return ffmpeg
}

// A premium variant waits for a client opt-in (#1512 G10): the master names it beside the baseline,
// from its output alone (HEVC Main 10 CODECS, 3840x2160, VIDEO-RANGE=PQ), so a baseline viewer
// never starts the premium encode.
func TestPackagerHLSMasterListsThePremiumWithoutStartingIt(t *testing.T) {
	source := &premiumSource{premium: ffargs.Format4KHDR}
	budget := admission.NewResourceBudget(func() admission.BudgetFacts { return premiumFacts(true) })
	m, err := NewPackagerHLS(source, sleepingFFmpeg(t), t.TempDir(), time.Hour, nil, WithBudget(budget))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)

	lease, err := m.acquirePlaylist("ch", false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.release()
	body, err := lease.snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	master := string(body)
	for _, want := range []string{
		",RESOLUTION=1920x1080,FRAME-RATE=25.000,VIDEO-RANGE=SDR\n1080p-h264-sdr.m3u8\n",
		`#EXT-X-STREAM-INF:BANDWIDTH=24160000,AVERAGE-BANDWIDTH=16160000,CODECS="hvc1.2.4.L150.90,mp4a.40.2",RESOLUTION=3840x2160,FRAME-RATE=25.000,VIDEO-RANGE=PQ` + "\n4k-hevc-hdr.m3u8\n",
	} {
		if !strings.Contains(master, want) {
			t.Errorf("master lacks %q:\n%s", want, master)
		}
	}
	m.mu.Lock()
	keys := len(m.channels)
	_, premiumRunning := m.channels[packagedKey{channel: "ch", format: ffargs.Format4KHDR}]
	m.mu.Unlock()
	if keys != 1 || premiumRunning {
		t.Fatalf("a baseline tune started %d packagers (premium running: %v); want the baseline only", keys, premiumRunning)
	}
	if use := budget.Snapshot().InUse; use.Transcodes != 1 {
		t.Fatalf("ledger after a baseline tune = %+v, want one transcode", use)
	}
}

// stalledPremiumSource is a lineup lookup that ignores its context, as a slow cycle walk did on a
// live channel.
type stalledPremiumSource struct {
	premiumSource
	unblock chan struct{}
}

func (s *stalledPremiumSource) Premium(context.Context, string) ffargs.FormatClass {
	<-s.unblock
	return ffargs.Format4KHDR
}

// A premium lookup that outruns its bound must not hold the master: the master lists the baseline
// alone at the deadline, well inside a player's request timeout.
func TestPackagerHLSMasterDoesNotWaitPastThePremiumLookupBound(t *testing.T) {
	source := &stalledPremiumSource{unblock: make(chan struct{})}
	t.Cleanup(func() { close(source.unblock) })
	m, err := NewPackagerHLS(source, sleepingFFmpeg(t), t.TempDir(), time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.premiumLookup = 100 * time.Millisecond
	t.Cleanup(m.Stop)

	lease, err := m.acquirePlaylist("ch", false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.release()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	body, err := lease.snapshot(ctx)
	if err != nil {
		t.Fatalf("master waited on the stalled lookup until its request gave up: %v", err)
	}
	master := string(body)
	if !strings.Contains(master, "1080p-h264-sdr.m3u8") || strings.Contains(master, "4k-hevc-hdr.m3u8") {
		t.Fatalf("master = %q, want the baseline alone", master)
	}
}

// Playing the premium variant starts the channel's second packager, admitted at the premium class's
// own measured price (NVENC 2.4x = a 0.5 GPU share, 0.5 cores), never the item's; a premium the
// channel does not air is not served and starts nothing.
func TestPackagerHLSPremiumPlaylistStartsThePremiumPackager(t *testing.T) {
	source := &premiumSource{premium: ffargs.Format4KHDR}
	budget := admission.NewResourceBudget(func() admission.BudgetFacts { return premiumFacts(true) })
	m, err := NewPackagerHLS(source, sleepingFFmpeg(t), t.TempDir(), time.Hour, nil, WithBudget(budget))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)

	if _, ok, err := m.MediaPlaylist(t.Context(), "ch", "4k-hevc-sdr.m3u8", false); ok || err != nil {
		t.Fatalf("4k-hevc-sdr on a 4K HDR channel = %v, %v; want not found", ok, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, _, err := m.MediaPlaylist(ctx, "ch", "4k-hevc-hdr.m3u8", false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("premium playlist err = %v, want the wait for its first segment", err)
	}
	m.mu.Lock()
	c := m.channels[packagedKey{channel: "ch", format: ffargs.Format4KHDR}]
	keys := len(m.channels)
	m.mu.Unlock()
	if c == nil || keys != 1 {
		t.Fatalf("premium play started %d packagers (premium: %v); want the premium only", keys, c != nil)
	}
	if !c.out.HDR || c.out.Height != ffargs.PremiumHeight {
		t.Fatalf("premium packager encodes %+v, want 4K HDR10", c.out)
	}
	use := budget.Snapshot().InUse
	if use.Transcodes != 1 || math.Abs(use.GPUShare-0.5) > 1e-9 || math.Abs(use.CPUCores-0.5) > 1e-9 {
		t.Fatalf("ledger = %+v, want one premium lease at 0.5 GPU and 0.5 cores", use)
	}
}

// A player takes up the premium its master named, even when the lineup has lost its 4K in between:
// the master came from the channel's last known formats, and the player holds it. A premium no master
// named stays refused.
func TestPackagerHLSPremiumPlaylistHonoursTheMasterThatNamedIt(t *testing.T) {
	source := &premiumSource{premium: ffargs.Format4KHDR}
	m, err := NewPackagerHLS(source, sleepingFFmpeg(t), t.TempDir(), time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	lease, err := m.acquirePlaylist("ch", false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.release()
	master, err := lease.snapshot(t.Context())
	if err != nil || !strings.Contains(string(master), "4k-hevc-hdr.m3u8") {
		t.Fatalf("master = %q, %v; want the premium named", master, err)
	}

	source.premium = ""
	if _, ok, err := m.MediaPlaylist(t.Context(), "ch", "4k-hevc-sdr.m3u8", false); ok || err != nil {
		t.Fatalf("a premium no master named = %v, %v; want not found", ok, err)
	}
	if _, ok, err := m.MediaPlaylist(t.Context(), "other", "4k-hevc-hdr.m3u8", false); ok || err != nil {
		t.Fatalf("another channel's premium = %v, %v; want not found", ok, err)
	}
	// Another viewer's master naming the channel's new premium leaves this one's offer standing.
	m.offerPremium("ch", ffargs.Format4KSDR)
	takePremium(t, m, "", "ch")

	m.offerPremium("later", ffargs.Format4KHDR)
	m.mu.Lock()
	m.premiumOffers[packagedKey{channel: "later", format: ffargs.Format4KHDR}] = time.Now().Add(-premiumOfferLife)
	m.mu.Unlock()
	if _, ok, err := m.MediaPlaylist(t.Context(), "later", "4k-hevc-hdr.m3u8", false); ok || err != nil {
		t.Fatalf("a premium offered too long ago = %v, %v; want not found", ok, err)
	}
}

// ctxPremiumSource is a lineup lookup that runs until its context ends.
type ctxPremiumSource struct{ premiumSource }

func (*ctxPremiumSource) Premium(ctx context.Context, _ string) ffargs.FormatClass {
	<-ctx.Done()
	return ""
}

// A premium play no master named waits for the lineup no longer than a master does.
func TestPackagerHLSPremiumPlaylistBoundsItsLookup(t *testing.T) {
	m, err := NewPackagerHLS(&ctxPremiumSource{}, sleepingFFmpeg(t), t.TempDir(), time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	m.premiumLookup = 20 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, ok, err := m.MediaPlaylist(ctx, "ch", "4k-hevc-hdr.m3u8", false); ok || err != nil || ctx.Err() != nil {
		t.Fatalf("premium play = %v, %v (request: %v); want not found within the lookup's bound", ok, err, ctx.Err())
	}
}

// Premium is admitted only on its own measurement (#1520): a measured host that has not measured
// premium drops it from the master and refuses a premium play (503) before any encoder runs; so does
// a host with no room left for it.
func TestPackagerHLSDropsPremiumThatDoesNotFit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		measured bool
		held     int // SDR leases already running
	}{
		{"premium unmeasured", false, 0},
		{"no room", true, 4}, // 0.8 of the GPU held; premium needs 0.5
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			ran := filepath.Join(dir, "ran")
			ffmpeg := filepath.Join(dir, "ffmpeg")
			if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\ntouch "+ran+"\nexec sleep 5\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			budget := admission.NewResourceBudget(func() admission.BudgetFacts { return premiumFacts(tc.measured) })
			for range tc.held {
				if _, err := budget.Admit(t.Context(), admission.AdmitRequest{Class: media.ClassSDR}); err != nil {
					t.Fatal(err)
				}
			}
			m, err := NewPackagerHLS(&premiumSource{premium: ffargs.Format4KHDR}, ffmpeg, t.TempDir(), time.Hour, nil,
				WithBudget(budget))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(m.Stop)
			var launches, slates atomic.Int32
			m.onPackagerLaunch = func() { launches.Add(1) }
			m.onSlateEncode = func() { slates.Add(1) }

			if _, _, err := m.MediaPlaylist(t.Context(), "ch", "4k-hevc-hdr.m3u8", false); !errors.Is(err, admission.ErrAtCapacity) {
				t.Fatalf("premium play err = %v, want ErrAtCapacity", err)
			}
			// Every encoder is started by a launched packager or a slate encode, and both are
			// announced before MediaPlaylist returns.
			if _, err := os.Stat(ran); err == nil || launches.Load() != 0 || slates.Load() != 0 {
				t.Fatalf("an encoder started for a refused premium (ran %v, packagers %d, slates %d)",
					err == nil, launches.Load(), slates.Load())
			}
			if v := m.premiumVariant(t.Context(), "ch", ffargs.Format4KHDR); v != nil {
				t.Fatalf("master offers %+v, want the premium dropped", *v)
			}
		})
	}
}

func TestPackagerHLSMediaPlaylistServesOnlyTheChannelsFormats(t *testing.T) {
	m := &PackagerHLS{channels: map[packagedKey]*packagedChannel{}, source: &premiumSource{}}
	for _, rel := range []string{"4k-hevc-sdr.m3u8", "4k-hevc-hdr.m3u8", "../1080p-h264-sdr.m3u8", "live.m3u8", "1080p-h264-sdr"} {
		if _, ok, err := m.MediaPlaylist(context.Background(), "ch", rel, false); ok || err != nil {
			t.Errorf("MediaPlaylist(%q, false) = %v, %v; want not found, without starting a packager", rel, ok, err)
		}
	}
	if len(m.channels) != 0 {
		t.Fatal("a rejected variant started a packager")
	}
}

func TestMasterPlaylistNamesEachVariant(t *testing.T) {
	got := string(masterPlaylist([]hlsVariant{
		{uri: "1080p-h264-sdr.m3u8", bandwidth: 12_160_000, average: 8_160_000, codecs: "avc1.640028,mp4a.40.2", width: 1920, height: 1080, rate: 25},
		{uri: "4k-hevc-hdr.m3u8", bandwidth: 40_000_000, average: 30_000_000, width: 3840, height: 2160, rate: 25},
	}))
	want := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-INDEPENDENT-SEGMENTS\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=12160000,AVERAGE-BANDWIDTH=8160000,CODECS=\"avc1.640028,mp4a.40.2\",RESOLUTION=1920x1080,FRAME-RATE=25.000\n1080p-h264-sdr.m3u8\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=40000000,AVERAGE-BANDWIDTH=30000000,RESOLUTION=3840x2160,FRAME-RATE=25.000\n4k-hevc-hdr.m3u8\n"
	if got != want {
		t.Fatalf("master:\n%s\nwant:\n%s", got, want)
	}
}

// An encoder's source ran out only when its own output ended and it then exited 0: a failed
// encoder, or one a ladder step cut at a box boundary while it still runs, did not read its input
// to the end, and its airing must rejoin through the schedule.
func TestEncoderOutputReportsASourceThatRanOut(t *testing.T) {
	const box = `printf '\000\000\000\020free12345678'`
	for _, tc := range []struct {
		name, tail string
		cut, want  bool
	}{
		{"read to the end", "exit 0", false, true},
		{"failed", "exit 3", false, false},
		// The step's encoder would go on to exit 0; it still did not air its source to the end.
		{"cut for a ladder step", "sleep 0.3; exit 0", true, false},
	} {
		ffmpeg := filepath.Join(t.TempDir(), "ffmpeg")
		if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\n"+box+"\n"+tc.tail+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := startFragmentEncoder(t.Context(), ffmpeg, nil, slog.New(slog.DiscardHandler), nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(out, make([]byte, 16)); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if tc.cut {
			out.cut.stop.Store(true)
		}
		if _, err := io.ReadAll(out); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := out.SourceEnded(); got != tc.want {
			t.Errorf("%s: SourceEnded = %v, want %v", tc.name, got, tc.want)
		}
		_ = out.Close()
	}
}

// The stream the schedule hands the packager tells it that a source ran out. The schedule adds its
// own clean-up to the encoder's stream, and a stream that hides the encoder's answer reopens every
// clip that ends a frame short of its slot, starting an encoder that can only fail (#5123).
func TestScheduledItemReportsASourceThatRanOut(t *testing.T) {
	ffmpeg := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\nprintf '\\000\\000\\000\\020free12345678'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := NewPackagerHLS(fixedItemSource{item: progItem(media.MediaFormat{})}, ffmpeg, t.TempDir(), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	sched := m.schedule(packagedKey{channel: "ch", format: ffargs.FormatBaseline}, encode.HostProfile{}, ffargs.OutputProfile{FPS: 25},
		nil, nil, slog.New(slog.DiscardHandler))
	item, err := sched(t.Context(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	rc, err := item.Open(t.Context(), packager.Slot{Frames: 250, AudioFrames: 469})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	if _, err := io.ReadAll(rc); err != nil {
		t.Fatal(err)
	}
	end, ok := rc.(packager.SourceEnd)
	if !ok {
		t.Fatalf("the item's stream (%T) cannot say its source ran out", rc)
	}
	if !end.SourceEnded() {
		t.Error("SourceEnded = false for an encoder that read its input to the end, want true")
	}
}

// boxCut passes whole top-level boxes and, stopped, ends the stream cleanly at the next box
// boundary: the packager never reads a partial fragment of an encoder it is replacing.
func TestBoxCutEndsAtABoxBoundary(t *testing.T) {
	box := func(typ string, body int) []byte {
		b := make([]byte, 8+body)
		b[3] = byte(8 + body)
		copy(b[4:], typ)
		return b
	}
	stream := slices.Concat(box("moof", 8), box("mdat", 40), box("moof", 8), box("mdat", 40))
	c := &boxCut{r: bytes.NewReader(stream)}
	first := make([]byte, 3) // smaller than a header: reads must still split correctly
	got := []byte{}
	for len(got) < 16+48 {
		n, err := c.Read(first)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, first[:n]...)
	}
	c.stop.Store(true)
	rest, err := io.ReadAll(c)
	if err != nil || len(rest) != 0 || !bytes.Equal(got, stream[:64]) {
		t.Fatalf("after a stop at a boundary: %d more bytes, err %v; want a clean EOF after the first fragment", len(rest), err)
	}

	c = &boxCut{r: bytes.NewReader(stream)}
	head := make([]byte, 20)
	if _, err := io.ReadFull(c, head); err != nil { // inside the first mdat
		t.Fatal(err)
	}
	c.stop.Store(true)
	rest, err = io.ReadAll(c)
	if err != nil || 20+len(rest) != 64 {
		t.Fatalf("a stop mid-box read %d bytes in all (err %v); want the box finished, then EOF at 64", 20+len(rest), err)
	}

	c = &boxCut{r: bytes.NewReader(stream[:30])}
	if _, err := io.ReadAll(c); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("a stream cut mid-box: err = %v, want ErrUnexpectedEOF", err)
	}
}

// On a software host the item encoder's -progress drives the ladder (#1517): a slow encoder is
// stepped down, its stream ends at a box boundary, the lease is re-priced, and the airing resumes on
// the new rung with a hold instead of a slate. A GPU host's encoder is not watched.
func TestPackagerLadderStepsASlowItemDownAndResumesIt(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	ffmpeg := filepath.Join(dir, "ffmpeg")
	// A 0.5x encoder: 50 ms of media per 100 ms, and 8-byte boxes on stdout.
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + argsFile + "\nt=0\nwhile :; do\n  printf '\\000\\000\\000\\010free'\n" +
		"  t=$((t+50000))\n  printf 'out_time_ms=%d\\nprogress=continue\\n' $t >&3 2>/dev/null\n  sleep 0.1\ndone\n"
	if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := NewPackagerHLS(hdrItemSource{}, ffmpeg, t.TempDir(), time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	m.ladderCfg = admission.RungMonitorConfig{Settle: 100 * time.Millisecond, Window: 300 * time.Millisecond, DownFor: 400 * time.Millisecond}
	budget := admission.NewResourceBudget(func() admission.BudgetFacts { return softwareHDRFacts(8) })
	lease, err := budget.Admit(context.Background(), admission.AdmitRequest{Class: media.ClassHDR4K})
	if err != nil || lease.SoftwareRung() != admission.RungFull {
		t.Fatalf("admission: %v, rung %s; want full on 8 cores", err, lease.SoftwareRung())
	}
	host, out := hdrItemSource{}.Output(context.Background(), "ch", "", 0)
	sched := m.schedule(packagedKey{channel: "ch"}, host, out, lease, nil, slog.New(slog.DiscardHandler))
	at := time.Now()
	slot := packager.Slot{Frames: 100_000, AudioFrames: 100_000}

	item, err := sched(t.Context(), at)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := item.Open(t.Context(), slot)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(rc); done <- b }()
	select {
	case b := <-done:
		if len(b) == 0 || len(b)%8 != 0 {
			t.Fatalf("the stepped encoder's stream ended with %d bytes; want whole boxes", len(b))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a 0.5x encoder was never stepped down")
	}
	_ = rc.Close()
	if lease.SoftwareRung() != admission.RungLight || budget.Snapshot().InUse.CPUCores > 3.6*admission.HeavyRungCosts[admission.RungLight]+1e-9 {
		t.Fatalf("lease after the step: rung %s, %.3f cores; want rung 1 re-priced", lease.SoftwareRung(), budget.Snapshot().InUse.CPUCores)
	}

	resumed, err := sched(t.Context(), at.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Wait != ladderResumeWait {
		t.Errorf("resumed airing Wait = %s, want %s so it holds instead of slating", resumed.Wait, ladderResumeWait)
	}
	rc, err = resumed.Open(t.Context(), slot)
	if err != nil {
		t.Fatal(err)
	}
	var args []byte
	recorded := func(commands int) func() bool {
		return func() bool {
			args, _ = os.ReadFile(argsFile)
			return strings.Count(string(args), "\n") >= commands
		}
	}
	waitfor.Eventually(t, 5*time.Second, "two encoder commands", recorded(2))
	_ = rc.Close()
	lines := strings.Split(strings.TrimSpace(string(args)), "\n")
	if len(lines) != 2 || strings.Contains(lines[0], "-skip_loop_filter") || !strings.Contains(lines[1], "-skip_loop_filter:v all") ||
		!strings.Contains(lines[0], "-progress pipe:3") {
		t.Fatalf("encoder commands: want a watched rung-0 encode, then rung 1:\n%s", args)
	}
	if again, _ := sched(t.Context(), at.Add(3*time.Second)); again.Wait != 0 {
		t.Error("a resume without a new step still held")
	}

	gpu := m.schedule(packagedKey{channel: "gpu"}, encode.HostFor(encode.EncoderNVENC, true, encode.GPUFilters{}), out, nil, nil, slog.New(slog.DiscardHandler))
	if item, err := gpu(t.Context(), at); err == nil {
		if rc, err := item.Open(t.Context(), slot); err == nil {
			waitfor.Eventually(t, 5*time.Second, "the GPU host's encoder command", recorded(3))
			_ = rc.Close()
		}
	}
	args, _ = os.ReadFile(argsFile)
	lines = strings.Split(strings.TrimSpace(string(args)), "\n")
	// A GPU host has no rung monitor, but its progress is still read: the dashboard's speed.
	if len(lines) != 3 || !strings.Contains(lines[2], "-progress pipe:3") {
		t.Fatalf("a GPU host's item encoder: want one command reporting progress, got:\n%s", args)
	}
}
