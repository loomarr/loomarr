package channelbug

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/watermark"
)

type staticChannelReader struct{ channel channelstore.Channel }

func (s staticChannelReader) GetChannel(context.Context, string) (channelstore.Channel, error) {
	return s.channel, nil
}

// defaultInstall is the install-wide look and opacity a fresh install has: Text at 40%.
func defaultInstall() schedule.WatermarkInstall {
	return schedule.WatermarkInstall{Opacity: 0.40, Look: "text"}
}

func testWatermarks(t *testing.T, ch channelstore.Channel, gatePassed bool) *Service {
	return testWatermarksWith(t, defaultInstall, ch, gatePassed)
}

// testWatermarksWith reads the install-wide opacity and look from install on every bug.
func testWatermarksWith(t *testing.T, install func() schedule.WatermarkInstall, ch channelstore.Channel, gatePassed bool) *Service {
	g := &watermarkGate{}
	g.works.Store(gatePassed)
	return &Service{dir: t.TempDir(), channels: staticChannelReader{channel: ch}, log: slog.New(slog.DiscardHandler),
		install: install, gates: map[encode.Encoder]*watermarkGate{encode.EncoderNVENC: g}}
}

// sameBug fails unless the aired PNG at path is exactly the renderer's bug for the callsign in the
// style at 1080 lines, the default size and opacity.
func sameBug(t *testing.T, path, callsign string, style watermark.Style, opacity float64) {
	t.Helper()
	mask, err := watermark.CallsignMask(callsign, style)
	if err != nil {
		t.Fatal(err)
	}
	want := watermark.Render(mask, 1080, style.Adjust(watermark.Look{Size: schedule.WatermarkDefaultSize, Opacity: opacity, Shadow: true})).Straight
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	got := image.NewNRGBA(img.Bounds())
	draw.Draw(got, got.Rect, img, img.Bounds().Min, draw.Src)
	if got.Rect.Size() != want.Rect.Size() || !bytes.Equal(got.Pix, want.Pix) {
		t.Errorf("aired bug %v is not the %s bug %v", got.Rect.Size(), style, want.Rect.Size())
	}
}

// THE LOOK (#1617): playout.watermark_look (Text by default) styles every channel's generated bug
// unless the channel overrides it, and a change applies to the next bug asked for.
func TestChannelWatermarks_LookFollowsTheInstallSettingLive(t *testing.T) {
	name, number := "Retro Cartoons", 7
	call := watermark.DeriveCallsign(name, number)
	install := defaultInstall()
	set := func() schedule.WatermarkInstall { return install }
	c := testWatermarksWith(t, set, channelstore.Channel{Channel: schedule.Channel{Name: name, Number: number}}, true)
	wm := c.For(context.Background(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason)
	if wm == nil {
		t.Fatal("no bug")
	}
	sameBug(t, wm.Straight, call, watermark.StyleText, 0.40)

	install.Look = "plate"
	again := c.For(context.Background(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason)
	if again == nil || again.Straight == wm.Straight {
		t.Fatalf("a changed look did not re-render the bug: %+v", again)
	}
	sameBug(t, again.Straight, call, watermark.StylePlate, 0.40)

	ch := channelstore.Channel{Channel: schedule.Channel{Name: name, Number: number}}
	ch.Policy.Watermark = &schedule.WatermarkPolicy{Look: "small-plate"}
	over := testWatermarksWith(t, set, ch, true).For(context.Background(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason)
	sameBug(t, over.Straight, call, watermark.StyleSmallPlate, 0.40)
}

// peakWhite is a rendered bug's peak premultiplied white out of 255: its opacity (the shadow beneath
// adds alpha, not light).
func peakWhite(t *testing.T, path string) uint32 {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("rendered file missing: %v", err)
	}
	img, err := png.Decode(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	var peak uint32
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			peak = max(peak, (uint32(c.R)*uint32(c.A)+127)/255)
		}
	}
	return peak
}

// THE INSTALL SETTING (#1617): playout.watermark_opacity_pct is every channel's opacity unless the
// channel overrides it, and a change applies to the next bug asked for, without a restart.
func TestChannelWatermarks_OpacityFollowsTheInstallSettingLive(t *testing.T) {
	install := schedule.WatermarkInstall{Opacity: 0.55, Look: "text"}
	set := func() schedule.WatermarkInstall { return install }
	c := testWatermarksWith(t, set, channelstore.Channel{Channel: schedule.Channel{Name: "Retro Cartoons", Number: 7}}, true)
	wm := c.For(context.Background(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason)
	if wm == nil {
		t.Fatal("no bug")
	}
	if got, want := peakWhite(t, wm.Straight), uint32(140); got < want-1 || got > want+1 { // 0.55 × 255
		t.Errorf("bug peaks at %d/255, want %d (the install setting, 55%%)", got, want)
	}
	install.Opacity = 0.70
	again := c.For(context.Background(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason)
	if again == nil || again.Straight == wm.Straight {
		t.Fatalf("a changed setting did not re-render the bug: %+v", again)
	}
	if got, want := peakWhite(t, again.Straight), uint32(179); got < want-1 || got > want+1 { // 0.70 × 255
		t.Errorf("after the change the bug peaks at %d/255, want %d", got, want)
	}
	// The channel's own opacity overrides the install setting.
	own := 0.25
	ch := channelstore.Channel{Channel: schedule.Channel{Name: "Retro Cartoons", Number: 7}}
	ch.Policy.Watermark = &schedule.WatermarkPolicy{Opacity: &own}
	over := testWatermarksWith(t, set, ch, true).For(context.Background(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason)
	if got, want := peakWhite(t, over.Straight), uint32(64); got < want-1 || got > want+1 { // 0.25 × 255
		t.Errorf("channel override: bug peaks at %d/255, want %d", got, want)
	}
}

// ON BY DEFAULT: a channel with no watermark policy gets the generated bug at the approved placement.
func TestChannelWatermarks_DefaultBug(t *testing.T) {
	c := testWatermarks(t, channelstore.Channel{Channel: schedule.Channel{Name: "Retro Cartoons", Number: 7}}, true)
	wm := c.For(context.Background(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason)
	if wm == nil {
		t.Fatal("no bug for a channel on the defaults")
	}
	if wm.Corner != ffargs.CornerTopRight || wm.MarginX != 96 || wm.MarginY != 54 || wm.Width%2 != 0 || wm.Height%2 != 0 {
		t.Errorf("placement %+v", wm)
	}
	// The install setting's default, 40% (#1617), baked into the aired PNG.
	if peak, want := peakWhite(t, wm.Straight), uint32(102); peak < want-1 || peak > want+1 { // 0.40 × 255
		t.Errorf("default bug peaks at %d/255, want %d (opacity 0.40)", peak, want)
	}
	// Cached: the second ask returns the same files without re-rendering.
	again := c.For(context.Background(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason)
	if again == nil || again.Straight != wm.Straight {
		t.Errorf("not cached: %+v vs %+v", again, wm)
	}
}

func TestChannelWatermarks_OffOrUnverifiedMeansNoBug(t *testing.T) {
	off := false
	ch := channelstore.Channel{Channel: schedule.Channel{Name: "Kids", Number: 3}}
	ch.Policy.Watermark = &schedule.WatermarkPolicy{Enabled: &off}
	if wm := testWatermarks(t, ch, true).For(context.Background(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason); wm != nil {
		t.Error("a channel that turned the bug off got one")
	}
	ch.Policy.Watermark = nil
	if wm := testWatermarks(t, ch, false).For(context.Background(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason); wm != nil {
		t.Error("a host whose overlay has not passed its self-check got a bug")
	}
}

type recordedEvents struct{ got []diagnostics.Event }

func (r *recordedEvents) Record(_ context.Context, e diagnostics.Event) { r.got = append(r.got, e) }

// NO SILENT DROP (#1595): a host whose overlay fails its self-check (a wrong picture, or too slow
// to air) keeps every programme bug-free, and the Diagnostics event says so with the check's own
// reason, which is where the UI shows it.
func TestChannelWatermarks_FailedCheckIsAWarningWithItsReason(t *testing.T) {
	ffmpeg := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\necho 'no such encoder' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	events := &recordedEvents{}
	c := &Service{dir: t.TempDir(), channels: staticChannelReader{channel: channelstore.Channel{}}, log: slog.New(slog.DiscardHandler),
		ffmpeg: func() string { return ffmpeg }, tonemap: func() bool { return false }, gpu: func() encode.GPUFilters { return encode.GPUFilters{} },
		events: events}
	g := &watermarkGate{}
	c.check(t.Context(), encode.EncoderVAAPI, g)

	if g.works.Load() {
		t.Fatal("a failed self-check left the watermark on")
	}
	if len(events.got) != 1 {
		t.Fatalf("%d Diagnostics events, want 1: %+v", len(events.got), events.got)
	}
	e := events.got[0]
	detail, _ := e.Attributes["detail"].(string)
	if e.Level != diagnostics.LevelWarn || e.Name != "watermark.disabled" || !strings.Contains(detail, "no such encoder") ||
		!strings.Contains(e.Message, detail) || e.Attributes["encoder"] != string(encode.EncoderVAAPI) {
		t.Errorf("the event does not say why the watermark is off: %+v", e)
	}
}

// A self-check that shutdown cancelled reached no verdict: it must not log or record that this host
// cannot draw watermarks.
func TestChannelWatermarks_CancelledCheckRecordsNoVerdict(t *testing.T) {
	ffmpeg := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\necho 'killed' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	events := &recordedEvents{}
	c := &Service{dir: t.TempDir(), channels: staticChannelReader{channel: channelstore.Channel{}}, log: slog.New(slog.DiscardHandler),
		ffmpeg: func() string { return ffmpeg }, tonemap: func() bool { return false }, gpu: func() encode.GPUFilters { return encode.GPUFilters{} },
		events: events}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.check(ctx, encode.EncoderVAAPI, &watermarkGate{})

	if len(events.got) != 0 {
		t.Fatalf("a cancelled check recorded %d Diagnostics events: %+v", len(events.got), events.got)
	}
}

// checkedService is a service whose self-check answers from results in turn, the last one repeating.
// It returns the count of checks run.
func checkedService(t *testing.T, events *recordedEvents, results ...playout.WatermarkCheckResult) (*Service, *int) {
	t.Helper()
	runs := 0
	return &Service{dir: t.TempDir(), log: slog.New(slog.DiscardHandler), events: events,
		ffmpeg: func() string { return "ffmpeg-not-run" }, tonemap: func() bool { return false },
		gpu: func() encode.GPUFilters { return encode.GPUFilters{} },
		measure: func(context.Context, string, encode.HostProfile, string) playout.WatermarkCheckResult {
			r := results[min(runs, len(results)-1)]
			runs++
			return r
		}}, &runs
}

var (
	checkPassed      = playout.WatermarkCheckResult{Works: true, Colour: true, Detail: "ok"}
	checkSlow        = playout.WatermarkCheckResult{Slow: true, Detail: "sdr: too slow"}
	checkSlowColour  = playout.WatermarkCheckResult{Works: true, Slow: true, Detail: "ok", ColourDetail: "sdr: too slow"}
	checkLostPicture = playout.WatermarkCheckResult{Detail: "sdr: the overlay lost the programme picture"}
)

// A GPU busy with several channel starts measures as too slow. The logo comes back when a later
// check passes, without a restart, and Diagnostics never says the host cannot draw it.
func TestChannelWatermarks_SlowCheckIsMeasuredAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		events := &recordedEvents{}
		c, runs := checkedService(t, events, checkSlow, checkSlow, checkPassed)
		g, done := &watermarkGate{}, make(chan struct{})
		go func() { defer close(done); c.check(t.Context(), encode.EncoderVAAPI, g) }()

		synctest.Wait()
		if g.works.Load() {
			t.Fatal("the logo is on after a slow check")
		}
		<-done
		if *runs != 3 || !g.works.Load() || !g.colour.Load() {
			t.Fatalf("%d checks, works %v, colour %v, want 3 checks and the logo on", *runs, g.works.Load(), g.colour.Load())
		}
		if len(events.got) != 1 || events.got[0].Name != "watermark.overlay_verified" {
			t.Errorf("events %+v, want one verified event", events.got)
		}
	})
}

// A coloured check that failed on speed alone airs the white logo while it is measured again.
func TestChannelWatermarks_SlowColourAirsWhiteUntilItPasses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := checkedService(t, &recordedEvents{}, checkSlowColour, checkPassed)
		g, done := &watermarkGate{}, make(chan struct{})
		go func() { defer close(done); c.check(t.Context(), encode.EncoderVAAPI, g) }()

		synctest.Wait()
		if !g.works.Load() || g.colour.Load() {
			t.Fatalf("works %v, colour %v, want the white logo", g.works.Load(), g.colour.Load())
		}
		<-done
		if !g.colour.Load() {
			t.Error("the coloured logo stayed off after its check passed")
		}
	})
}

// A white logo that passed once is never taken away by a later check of its colour, whether the busy
// GPU makes that check slow or refuses its encode: the host ends with white logos and says so.
func TestChannelWatermarks_ARetryNeverTakesAwayAPassedLogo(t *testing.T) {
	refused := playout.WatermarkCheckResult{Detail: "sdr: bug on: encode: exit status 1"}
	for name, later := range map[string]playout.WatermarkCheckResult{"slow": checkSlow, "encode refused": refused} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				events := &recordedEvents{}
				c, runs := checkedService(t, events, checkSlowColour, later)
				g := &watermarkGate{}
				c.check(t.Context(), encode.EncoderVAAPI, g)
				if !g.works.Load() || g.colour.Load() || *runs != 1+len(slowRetries) {
					t.Errorf("works %v, colour %v after %d checks, want the white logo after %d", g.works.Load(), g.colour.Load(), *runs, 1+len(slowRetries))
				}
				if len(events.got) != 1 || events.got[0].Name != "watermark.colour_disabled" {
					t.Errorf("events %+v, want one colour warning", events.got)
				}
			})
		})
	}
}

// An encode the busy GPU refuses after a slow check does not end the checks: the logo still comes
// back when one passes.
func TestChannelWatermarks_ARefusedRetryIsMeasuredAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, runs := checkedService(t, &recordedEvents{}, checkSlow, playout.WatermarkCheckResult{Detail: "sdr: bug on: encode: exit status 1"}, checkPassed)
		g := &watermarkGate{}
		c.check(t.Context(), encode.EncoderVAAPI, g)
		if !g.works.Load() || *runs != 3 {
			t.Errorf("works %v after %d checks, want the logo on after 3", g.works.Load(), *runs)
		}
	})
}

// A host that is slow every time ends with the logo off and one warning, and stops spending its GPU
// on checks. A first check that finds a wrong picture is final: a busy GPU does not lose the programme.
func TestChannelWatermarks_FailedVerdictStands(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result playout.WatermarkCheckResult
		runs   int
	}{
		{"always slow", checkSlow, 1 + len(slowRetries)},
		{"wrong picture", checkLostPicture, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				events := &recordedEvents{}
				c, runs := checkedService(t, events, tc.result)
				g := &watermarkGate{}
				c.check(t.Context(), encode.EncoderVAAPI, g)
				if *runs != tc.runs || g.works.Load() {
					t.Errorf("%d checks, works %v, want %d and the logo off", *runs, g.works.Load(), tc.runs)
				}
				if len(events.got) != 1 || events.got[0].Name != "watermark.disabled" {
					t.Errorf("events %+v, want one disabled warning", events.got)
				}
			})
		})
	}
}

// Shutdown ends the wait for another check at once, and records no verdict.
func TestChannelWatermarks_ShutdownEndsTheRetryWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		events := &recordedEvents{}
		c, runs := checkedService(t, events, checkSlow)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); c.check(ctx, encode.EncoderVAAPI, &watermarkGate{}) }()
		synctest.Wait()
		start := time.Now()
		cancel()
		<-done
		if waited := time.Since(start); waited != 0 || *runs != 1 || len(events.got) != 0 {
			t.Errorf("shutdown waited %v, ran %d checks and recorded %+v", waited, *runs, events.got)
		}
	})
}

// offSeason is an airing start with no calendar holiday on.
var offSeason = time.Date(2026, time.July, 4, 20, 0, 0, 0, time.UTC)

// airedPixels decodes an aired bug PNG to NRGBA.
func airedPixels(t *testing.T, path string) *image.NRGBA {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	out := image.NewNRGBA(img.Bounds())
	draw.Draw(out, out.Rect, img, img.Bounds().Min, draw.Src)
	return out
}

// sameDesign fails unless the aired PNG is exactly the renderer's design at 1080 lines.
func sameDesign(t *testing.T, path string, d watermark.Design) {
	t.Helper()
	want, err := watermark.RenderDesign(d, 1080, watermark.Look{Size: schedule.WatermarkDefaultSize, Opacity: 0.40, Shadow: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := airedPixels(t, path); !bytes.Equal(got.Pix, want.Straight.Pix) {
		t.Errorf("aired bug is not %+v", d)
	}
}

// HOLIDAY VERSIONS (#1659): the airing's start picks the version, so a programme that starts on
// Oct 1 airs the Halloween logo and one that started Sep 30 keeps the plain one; the channel's
// picture choice and "Match the era" take the holiday colours; Ignore holidays and an own image
// never get one.
func TestChannelWatermarks_HolidayVersionFollowsTheAiringStart(t *testing.T) {
	ch := channelstore.Channel{Channel: schedule.Channel{Name: "Saturday Cartoons", Number: 7}}
	ch.Policy.Watermark = &schedule.WatermarkPolicy{Look: "tint", Motifs: map[string]string{"halloween": "ghost"}}
	ch.Policy.Scope.Dates = schedule.EraDates(schedule.Range{From: 1980, To: 1989})
	c := testWatermarks(t, ch, true)
	colour(c)
	sep30 := time.Date(2026, time.September, 30, 23, 30, 0, 0, time.UTC)
	oct1 := time.Date(2026, time.October, 1, 0, 30, 0, 0, time.UTC)

	plain := c.For(t.Context(), "ch", encode.EncoderNVENC, 1920, 1080, sep30)
	sameDesign(t, plain.Straight, watermark.Design{Style: watermark.StyleTint, Callsign: "SC", Number: 7,
		Colour: watermark.Red, Palette: watermark.EraPalette(1980)})
	spooky := c.For(t.Context(), "ch", encode.EncoderNVENC, 1920, 1080, oct1)
	h := watermark.HolidayLooks["halloween"]
	sameDesign(t, spooky.Straight, watermark.Design{Style: watermark.StyleTint, Callsign: "SC", Number: 7,
		Colour: h.Colour, Palette: h.Palette, Motif: watermark.MotifGhost})

	// A fixed colour gives way to the holiday's too: the holiday version is one design (the mock's holOpts).
	fixed := ch
	fixed.Policy.Watermark = &schedule.WatermarkPolicy{Look: "tint", Color: "cyan", Motifs: map[string]string{"halloween": "ghost"}}
	if wm := colour(testWatermarks(t, fixed, true)).For(t.Context(), "ch", encode.EncoderNVENC, 1920, 1080, oct1); wm == nil {
		t.Fatal("no bug")
	} else {
		sameDesign(t, wm.Straight, watermark.Design{Style: watermark.StyleTint, Callsign: "SC", Number: 7,
			Colour: h.Colour, Palette: h.Palette, Motif: watermark.MotifGhost})
	}

	ignore := ch
	ignore.Policy.Seasonal = schedule.SeasonalPolicy{Mode: schedule.SeasonalOff}
	if wm := colour(testWatermarks(t, ignore, true)).For(t.Context(), "ch", encode.EncoderNVENC, 1920, 1080, oct1); wm == nil {
		t.Fatal("no bug")
	} else {
		sameDesign(t, wm.Straight, watermark.Design{Style: watermark.StyleTint, Callsign: "SC", Number: 7,
			Colour: watermark.Red, Palette: watermark.EraPalette(1980)})
	}

	off := false
	optedOut := ch
	optedOut.Policy.Watermark = &schedule.WatermarkPolicy{Look: "tint", Color: "cyan", Holiday: &off}
	if wm := colour(testWatermarks(t, optedOut, true)).For(t.Context(), "ch", encode.EncoderNVENC, 1920, 1080, oct1); wm == nil {
		t.Fatal("no bug")
	} else {
		sameDesign(t, wm.Straight, watermark.Design{Style: watermark.StyleTint, Callsign: "SC", Number: 7,
			Colour: watermark.Cyan, Palette: watermark.EraPalette(1980)})
	}
}

// CHANNEL-LOCAL HOLIDAYS (#1930, #1659): the holiday version flips at the same local instant as the
// schedule's holiday. On a US/Eastern channel 9 pm on Oct 31 is still Halloween (UTC would have ended
// it at 8 pm), and 9 pm on Sep 30 is not yet (UTC would have started it); the section's rows agree.
func TestChannelWatermarks_HolidayVersionIsChannelLocal(t *testing.T) {
	eastern, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	ch := channelstore.Channel{Channel: schedule.Channel{ID: "ch", Name: "Saturday Cartoons", Number: 7}}
	ch.Policy.Watermark = &schedule.WatermarkPolicy{Look: "tint", Motifs: map[string]string{"halloween": "ghost"}}
	ch.Policy.Scope.Dates = schedule.EraDates(schedule.Range{From: 1980, To: 1989})
	c := colour(testWatermarks(t, ch, true))
	cal := schedule.Calendar{Zone: eastern}
	c.calendar = func() schedule.Calendar { return cal }
	oct31Night := time.Date(2026, time.October, 31, 21, 0, 0, 0, eastern) // Nov 1 01:00 UTC
	sep30Night := time.Date(2026, time.September, 30, 21, 0, 0, 0, eastern)
	h := watermark.HolidayLooks["halloween"]
	spooky := watermark.Design{Style: watermark.StyleTint, Callsign: "SC", Number: 7,
		Colour: h.Colour, Palette: h.Palette, Motif: watermark.MotifGhost}
	plain := watermark.Design{Style: watermark.StyleTint, Callsign: "SC", Number: 7,
		Colour: watermark.Red, Palette: watermark.EraPalette(1980)}

	if got := schedule.ActiveHolidayAt(oct31Night, ch.Policy.Seasonal, cal); got != "halloween" {
		t.Fatalf("the schedule's holiday at Oct 31 9 pm Eastern = %q, want halloween", got)
	}
	sameDesign(t, c.For(t.Context(), "ch", encode.EncoderNVENC, 1920, 1080, oct31Night).Straight, spooky)
	sameDesign(t, c.For(t.Context(), "ch", encode.EncoderNVENC, 1920, 1080, sep30Night).Straight, plain)

	opts, err := c.Options(t.Context(), "ch", oct31Night)
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.Holidays) == 0 || opts.Holidays[0].ID != "halloween" || !opts.Holidays[0].Active || opts.Holidays[0].End != "2026-10-31" {
		t.Fatalf("holidays at Oct 31 9 pm Eastern = %+v, want this year's Halloween in effect", opts.Holidays)
	}

	// The same instant in UTC is Nov 1: proof the zone, not the instant, decides.
	utc := colour(testWatermarks(t, ch, true))
	sameDesign(t, utc.For(t.Context(), "ch", encode.EncoderNVENC, 1920, 1080, oct31Night).Straight, plain)
}

// colour marks the test service's encoder as passing the coloured self-check.
func colour(c *Service) *Service {
	c.gates[encode.EncoderNVENC].colour.Store(true)
	return c
}

// COLOUR FALLBACK (#1659 Q2): a host whose coloured self-check failed airs the same look in white,
// never no logo, and the white bug is cached apart from the coloured one.
func TestChannelWatermarks_ColourFallsBackToWhite(t *testing.T) {
	ch := channelstore.Channel{Channel: schedule.Channel{Name: "Saturday Cartoons", Number: 7}}
	ch.Policy.Watermark = &schedule.WatermarkPolicy{Look: "badge", Color: "pink"}
	white := testWatermarks(t, ch, true).For(t.Context(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason)
	if white == nil {
		t.Fatal("a failed coloured check dropped the logo")
	}
	sameDesign(t, white.Straight, watermark.Design{Style: watermark.StyleBadge, Callsign: "SC", Number: 7,
		Colour: watermark.Pink, Palette: watermark.NoEraPalette, White: true})
	c := testWatermarks(t, ch, true)
	coloured := colour(c).For(t.Context(), "ch", encode.EncoderNVENC, 1920, 1080, offSeason)
	if filepath.Base(coloured.Straight) == filepath.Base(white.Straight) {
		t.Error("the white and coloured bugs share a cache key")
	}
	sameDesign(t, coloured.Straight, watermark.Design{Style: watermark.StyleBadge, Callsign: "SC", Number: 7,
		Colour: watermark.Pink, Palette: watermark.NoEraPalette})
}

// ONE LIST, TWO COPIES: the policy's colours and holiday pictures are the renderer's.
func TestWatermarkColoursAndMotifs_AgreeAcrossRendererAndPolicy(t *testing.T) {
	colours := []string{schedule.WatermarkDefaultColor}
	for _, c := range watermark.Colours {
		colours = append(colours, string(c))
	}
	if !slices.Equal(colours, schedule.WatermarkColors) {
		t.Errorf("renderer colours %v, policy %v", colours, schedule.WatermarkColors)
	}
	field, _ := reflect.TypeFor[schedule.WatermarkPolicy]().FieldByName("Color")
	if tag := field.Tag.Get("enum"); tag != strings.Join(schedule.WatermarkColors, ",") {
		t.Errorf("policy color enum tag %q", tag)
	}
	var motifs []string
	for holiday, choices := range schedule.WatermarkMotifs {
		if _, ok := watermark.HolidayLooks[holiday]; !ok {
			t.Errorf("holiday %q has no colours", holiday)
		}
		motifs = append(motifs, choices...)
	}
	slices.Sort(motifs)
	var drawn []string
	for _, m := range watermark.Motifs {
		drawn = append(drawn, string(m))
	}
	slices.Sort(drawn)
	if !slices.Equal(motifs, drawn) {
		t.Errorf("policy motifs %v, renderer %v", motifs, drawn)
	}
}

// The section's options come from the backend (#1659 W2c): the derived name, the era and its
// colours, and only the holidays the channel honours, with the scheduler's "in effect today".
func TestChannelWatermarks_Options(t *testing.T) {
	ch := channelstore.Channel{Channel: schedule.Channel{ID: "ch-1", Name: "Saturday Cartoons", Number: 7}}
	ch.Policy.Scope.Dates = schedule.EraDates(schedule.Range{From: 1980, To: 1989})
	ch.Policy.Seasonal = schedule.SeasonalPolicy{Holidays: []string{"christmas", "halloween"}}
	ch.Policy.Watermark = &schedule.WatermarkPolicy{Motifs: map[string]string{"halloween": "ghost"}}
	oct13 := time.Date(2026, time.October, 13, 20, 0, 0, 0, time.UTC)

	got, err := testWatermarks(t, ch, true).Options(context.Background(), "ch-1", oct13)
	if err != nil {
		t.Fatal(err)
	}
	if got.AutoCallsign != "SC" || got.Era != "1980s" || !slices.Equal(got.EraPalette, []string{"red", "amber", "cyan"}) {
		t.Fatalf("name/era = %q %q %v, want SC 1980s [red amber cyan]", got.AutoCallsign, got.Era, got.EraPalette)
	}
	if len(got.Holidays) != 2 {
		t.Fatalf("holidays = %+v, want halloween and christmas only", got.Holidays)
	}
	hw, xm := got.Holidays[0], got.Holidays[1]
	if hw.ID != "halloween" || hw.Name != "Halloween" || hw.Start != "2026-10-01" || hw.End != "2026-10-31" || !hw.Active ||
		hw.Picture != "ghost" || len(hw.Pictures) != 3 || hw.Pictures[0] != (HolidayPicture{ID: "pumpkin", Name: "Pumpkin"}) {
		t.Fatalf("halloween = %+v", hw)
	}
	if xm.ID != "christmas" || xm.Active || xm.Picture != "holly" || xm.Start != "2026-12-01" || xm.End != "2026-12-26" {
		t.Fatalf("christmas = %+v", xm)
	}

	// Ignore holidays: none, and no era is amber's palette.
	ch.Policy.Seasonal = schedule.SeasonalPolicy{Mode: schedule.SeasonalOff}
	ch.Policy.Scope.Dates = nil
	got, err = testWatermarks(t, ch, true).Options(context.Background(), "ch-1", oct13)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Holidays) != 0 || got.Holidays == nil || got.Era != "" || got.EraPalette[0] != "amber" {
		t.Fatalf("ignore holidays = %+v, want an empty list, no era, amber", got)
	}

	// Every holiday: only those with a holiday version are rows (#2030). Easter and the rest air
	// the plain logo, so a row for them would offer no picture.
	ch.Policy.Seasonal = schedule.SeasonalPolicy{}
	got, err = testWatermarks(t, ch, true).Options(context.Background(), "ch-1", oct13)
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, h := range got.Holidays {
		rows = append(rows, h.ID)
	}
	if want := []string{"halloween", "thanksgiving", "christmas", "newyear", "valentines"}; !slices.Equal(rows, want) {
		t.Fatalf("every holiday = %v, want the pictured ones %v", rows, want)
	}
}

// Preview draws the holiday version with the channel's picture, or the one the request names (the
// section's picture thumbnails), without changing the saved policy; the everyday logo has none.
func TestChannelWatermarks_PreviewHolidayPicture(t *testing.T) {
	ch := channelstore.Channel{Channel: schedule.Channel{ID: "ch-1", Name: "Saturday Cartoons", Number: 7}}
	read := func(path string, err error) []byte {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	preview := func(c channelstore.Channel, change schedule.WatermarkPolicy, holiday string) []byte {
		path, _, err := testWatermarks(t, c, true).Preview(context.Background(), "ch-1", change, holiday)
		return read(path, err)
	}
	everyday := preview(ch, schedule.WatermarkPolicy{}, "")
	pumpkin := preview(ch, schedule.WatermarkPolicy{}, "halloween")
	asked := preview(ch, schedule.WatermarkPolicy{Motifs: map[string]string{"halloween": "bat"}}, "halloween")
	saved := ch
	saved.Policy.Watermark = &schedule.WatermarkPolicy{Motifs: map[string]string{"halloween": "bat"}}
	if bytes.Equal(everyday, pumpkin) || bytes.Equal(pumpkin, asked) {
		t.Fatal("the holiday version and its pictures must differ from each other and from the everyday logo")
	}
	if !bytes.Equal(asked, preview(saved, schedule.WatermarkPolicy{}, "halloween")) {
		t.Fatal("a requested picture must draw exactly what the channel airs once it is saved")
	}
	if ch.Policy.Watermark != nil {
		t.Fatal("a preview must not change the channel's policy")
	}
}

// PICTURE CHIPS (#1659 W2f): the picture-only preview is the renderer's own motif — the channel's
// choice, or the asked-for one — white on a host without colour, and nothing for an unknown holiday.
func TestChannelWatermarks_PreviewMotifIsTheRenderersMotif(t *testing.T) {
	ch := channelstore.Channel{Channel: schedule.Channel{Name: "Saturday Cartoons", Number: 7}}
	ch.Policy.Watermark = &schedule.WatermarkPolicy{Motifs: map[string]string{"halloween": "bat"}}
	same := func(path string, m watermark.Motif, white bool) {
		t.Helper()
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		got, err := png.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		want, err := watermark.RenderMotif(m, white, motifChipPx)
		if err != nil {
			t.Fatal(err)
		}
		nrgba, ok := got.(*image.NRGBA)
		if !ok || nrgba.Rect != want.Rect || !bytes.Equal(nrgba.Pix, want.Pix) {
			t.Fatalf("%s: chip is not the renderer's %s (white %t)", path, m, white)
		}
	}
	c := colour(testWatermarks(t, ch, true))
	path, err := c.PreviewMotif(t.Context(), "ch", "halloween", "")
	if err != nil {
		t.Fatal(err)
	}
	same(path, watermark.MotifBat, false)
	if path, err = c.PreviewMotif(t.Context(), "ch", "halloween", "ghost"); err != nil {
		t.Fatal(err)
	}
	same(path, watermark.MotifGhost, false)
	white := testWatermarks(t, ch, true)
	if path, err = white.PreviewMotif(t.Context(), "ch", "halloween", ""); err != nil {
		t.Fatal(err)
	}
	same(path, watermark.MotifBat, true)
	if _, err := c.PreviewMotif(t.Context(), "ch", "arbor-day", ""); err == nil {
		t.Error("an unknown holiday drew a picture")
	}
}

// A PREVIEW NEVER DELAYS A TUNE (#1949): a preview renders under its own lock, so a tune's render
// in progress does not hold it up, and it never takes the tune's lock either.
func TestChannelWatermarks_PreviewDoesNotWaitOnATunesRender(t *testing.T) {
	ch := channelstore.Channel{Channel: schedule.Channel{ID: "ch-1", Name: "Saturday Cartoons", Number: 7}}
	c := testWatermarks(t, ch, true)
	c.render.Lock() // a tune's render in progress
	defer c.render.Unlock()
	done := make(chan error, 1)
	go func() {
		_, _, err := c.Preview(t.Context(), "ch-1", schedule.WatermarkPolicy{}, "")
		if err == nil {
			_, err = c.PreviewMotif(t.Context(), "ch-1", "halloween", "")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a preview waited on the tune's render lock")
	}
}

// BOUNDED PREVIEW CACHE (#1949): previews are kept apart from the bugs that air and pruned to the
// most recently used previewKeep, so browsing the options never grows the directory without limit.
func TestChannelWatermarks_PreviewCacheIsPrunedLeastRecentlyUsed(t *testing.T) {
	ch := channelstore.Channel{Channel: schedule.Channel{ID: "ch-1", Name: "Saturday Cartoons", Number: 7}}
	c := testWatermarks(t, ch, true)
	dir := filepath.Join(c.dir, "preview")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	for i := range previewKeep {
		p := filepath.Join(dir, "old-"+strconv.Itoa(i)+".png")
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		// old-0 is the least recently used.
		if err := os.Chtimes(p, old.Add(time.Duration(i)*time.Second), old.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	airing := colour(c).For(t.Context(), "ch-1", encode.EncoderNVENC, 1920, 1080, offSeason)
	if airing == nil {
		t.Fatal("no aired bug")
	}
	path, _, err := c.Preview(t.Context(), "ch-1", schedule.WatermarkPolicy{Look: "badge"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != dir {
		t.Fatalf("preview %s is not in the preview cache %s", path, dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != previewKeep {
		t.Errorf("preview cache holds %d files, want %d", len(entries), previewKeep)
	}
	if _, err := os.Stat(filepath.Join(dir, "old-0.png")); !os.IsNotExist(err) {
		t.Error("the least recently used preview survived the prune")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the new preview was pruned: %v", err)
	}
	if _, err := os.Stat(airing.Straight); err != nil {
		t.Errorf("a preview prune removed an aired bug: %v", err)
	}
}

// MIXED ENCODERS (#1949): a preview shows the logo white whenever any working encoder airs it white,
// since For whitens per encoder and the channel may air on that one.
func TestChannelWatermarks_PreviewIsWhiteWhenAnyWorkingEncoderIs(t *testing.T) {
	ch := channelstore.Channel{Channel: schedule.Channel{ID: "ch-1", Name: "Saturday Cartoons", Number: 7}}
	ch.Policy.Watermark = &schedule.WatermarkPolicy{Look: "badge", Color: "pink"}
	c := colour(testWatermarks(t, ch, true))
	whiteOnly := &watermarkGate{}
	whiteOnly.works.Store(true)
	broken := &watermarkGate{} // fails its check: never airs, so never whitens the preview
	broken.colour.Store(false)
	c.gates[encode.EncoderVAAPI] = whiteOnly
	c.gates[encode.EncoderQSV] = broken
	path, drawable, err := c.Preview(t.Context(), "ch-1", schedule.WatermarkPolicy{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !drawable {
		t.Fatal("a working encoder makes the logo drawable")
	}
	sameDesign(t, path, watermark.Design{Style: watermark.StyleBadge, Callsign: "SC", Number: 7,
		Colour: watermark.Pink, Palette: watermark.NoEraPalette, White: true})

	delete(c.gates, encode.EncoderVAAPI)
	if path, _, err = c.Preview(t.Context(), "ch-1", schedule.WatermarkPolicy{}, ""); err != nil {
		t.Fatal(err)
	}
	sameDesign(t, path, watermark.Design{Style: watermark.StyleBadge, Callsign: "SC", Number: 7,
		Colour: watermark.Pink, Palette: watermark.NoEraPalette})
}
