package resolve

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/library/inventory"
	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/media/measure"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
	"github.com/loomarr/loomarr/internal/testkit"
)

type staticChannelReader struct{ channel channelstore.Channel }

func (s staticChannelReader) GetChannel(context.Context, string) (channelstore.Channel, error) {
	return s.channel, nil
}

func TestPlayoutResolver_AudioTrackHonoursChannelOverride(t *testing.T) {
	r := &Resolver{
		audioLanguage: func() string { return "eng" },
		probeSource: func(context.Context, string) (playout.SourceObservation, error) {
			return playout.SourceObservation{Streams: []playout.ObservedStream{
				{Index: 1, Kind: "audio", Language: "eng"}, {Index: 2, Kind: "audio", Language: "jpn"},
			}}, nil
		},
		channels: staticChannelReader{channel: channelstore.Channel{Policy: schedule.ChannelPolicy{
			OperatorPolicy: schedule.OperatorPolicy{Playout: &schedule.PlayoutPolicy{AudioLanguage: "jpn"}},
		}}},
	}

	if got := r.AudioTrackFor(context.Background(), "channel-1", "", "movie.mkv"); got != 1 {
		t.Fatalf("AudioTrackFor = %d, want channel override track 1", got)
	}
}

// A file the scanner read takes its tracks from the Library, whose "en" matches the preferred
// "eng", with no probe; once the file changes on disk the Library's read of it is stale, so
// playout probes it as before.
func TestPlayoutResolver_AudioTrackReadsTheLibraryForAScannedFile(t *testing.T) {
	st := testkit.MigratedSQLiteStore(t)
	path := filepath.Join(t.TempDir(), "film.mkv")
	if err := os.WriteFile(path, []byte("matroska"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	if err := st.SaveLibraryItems(t.Context(), []librarystore.LibraryItem{{ID: "m1", Kind: "movie", Name: "Film",
		Sources: []librarystore.LibrarySource{{Path: path, Plays: true, Streams: []librarystore.LibraryStream{
			{Index: 0, Kind: "video"}, {Index: 1, Kind: "audio", Language: "ru"}, {Index: 2, Kind: "audio", Language: "en"},
		}}}}}, at); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveLibraryFiles(t.Context(), []librarystore.LibraryFile{{Path: path, Root: filepath.Dir(path),
		Size: info.Size(), ModifiedNs: info.ModTime().UnixNano(), Identity: "digest", Kind: "movie",
		Header: librarystore.LibraryHeaderRead, SeenAt: at, ItemID: "m1"}}); err != nil {
		t.Fatal(err)
	}
	probeCalls := 0
	r := &Resolver{
		libraryAudio: st, audioLanguage: func() string { return "eng" },
		probeSource: func(context.Context, string) (playout.SourceObservation, error) {
			probeCalls++
			return playout.SourceObservation{Streams: []playout.ObservedStream{
				{Index: 1, Kind: "audio", Language: "eng"}, {Index: 2, Kind: "audio", Language: "rus"},
			}}, nil
		},
	}
	if got := r.AudioTrackFor(t.Context(), "channel-1", "", path); got != 1 || probeCalls != 0 {
		t.Fatalf("AudioTrackFor = %d with %d probes; want the Library's en track (ordinal 1) and no probe", got, probeCalls)
	}
	if err := os.WriteFile(path, []byte("matroska, remuxed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := r.AudioTrackFor(t.Context(), "channel-1", "", path); got != 0 || probeCalls != 1 {
		t.Fatalf("after the file changed, AudioTrackFor = %d with %d probes; want the probe's eng track (ordinal 0)", got, probeCalls)
	}
}

func TestPlayoutResolver_LocalFileRevisionInvalidatesMeasuredAudio(t *testing.T) {
	st := testkit.MigratedSQLiteStore(t)
	path := t.TempDir() + "/movie.mkv"
	if err := os.WriteFile(path, []byte("first revision"), 0o600); err != nil {
		t.Fatal(err)
	}
	probeCalls := 0
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	r := &Resolver{
		inventory: inventory.New(st), now: func() time.Time { return now },
		audioLanguage: func() string { return "eng" },
		probeSource: func(context.Context, string) (playout.SourceObservation, error) {
			probeCalls++
			return playout.SourceObservation{Streams: []playout.ObservedStream{
				{Index: 1, Kind: "audio", Language: "jpn"}, {Index: 2, Kind: "audio", Language: "eng"},
			}}, nil
		},
	}
	if got := r.AudioTrackFor(context.Background(), "channel-1", "item-1", path); got != 1 {
		t.Fatalf("cold local AudioTrackFor = %d, want ordinal 1", got)
	}
	if got := r.AudioTrackFor(context.Background(), "channel-1", "item-1", path); got != 1 || probeCalls != 1 {
		t.Fatalf("warm local = %d, probes %d; want 1, 1", got, probeCalls)
	}
	changed := now.Add(time.Hour)
	if err := os.Chtimes(path, changed, changed); err != nil {
		t.Fatal(err)
	}
	if got := r.AudioTrackFor(context.Background(), "channel-1", "item-1", path); got != 1 || probeCalls != 2 {
		t.Fatalf("changed local = %d, probes %d; want revision invalidation and second probe", got, probeCalls)
	}
}

func TestPlayoutResolver_LocalAudioProbeFeedsCopyPlanWithoutSecondProbe(t *testing.T) {
	st := testkit.MigratedSQLiteStore(t)
	path := t.TempDir() + "/movie.mkv"
	if err := os.WriteFile(path, []byte("one stable local revision"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceProbes, formatProbes := 0, 0
	r := &Resolver{
		inventory: inventory.New(st), now: time.Now,
		audioLanguage: func() string { return "eng" },
		probeSource: func(context.Context, string) (playout.SourceObservation, error) {
			sourceProbes++
			return playout.SourceObservation{
				Container: "matroska", DurationMillis: 90_000, Bitrate: 4_000_000,
				Streams: []playout.ObservedStream{
					{Index: 0, Kind: "video", Codec: "h264", Width: 1920, Height: 1080,
						FrameRate: "25/1", PixelFormat: "yuv420p"},
					{Index: 1, Kind: "audio", Codec: "aac", Language: "jpn", Channels: 2, SampleRate: 48_000},
					{Index: 2, Kind: "audio", Codec: "aac", Language: "eng", Channels: 2, SampleRate: 48_000},
				},
			}, nil
		},
		probeFormat: func(context.Context, string) (media.MediaFormat, error) {
			formatProbes++
			return media.MediaFormat{}, nil
		},
	}

	if got := r.AudioTrackFor(t.Context(), "channel-1", "item-1", path); got != 1 {
		t.Fatalf("AudioTrackFor = %d, want English audio ordinal 1", got)
	}
	format := r.FormatOf(t.Context(), "", path)
	if format.VideoCodec != "h264" || format.AudioCodec != "aac" ||
		format.Width != 1920 || format.Height != 1080 || format.FrameRate != 25 {
		t.Fatalf("inventory-backed FormatOf = %+v, want 1080p25 h264/aac", format)
	}
	if sourceProbes != 1 || formatProbes != 0 {
		t.Fatalf("probe calls = source %d, format %d; want one shared source probe", sourceProbes, formatProbes)
	}
}

func TestPlayoutResolver_EmptyAudioPreferenceSkipsTheLibraryAndProbe(t *testing.T) {
	probeCalls := 0
	r := &Resolver{
		audioLanguage: func() string { return "  " },
		libraryAudio:  libraryAudioPanics{t},
		probeSource: func(context.Context, string) (playout.SourceObservation, error) {
			probeCalls++
			return playout.SourceObservation{}, nil
		},
	}
	if got := r.AudioTrackFor(context.Background(), "channel-1", "item-1", "movie.mkv"); got != 0 {
		t.Fatalf("AudioTrackFor = %d, want first track", got)
	}
	if probeCalls != 0 {
		t.Fatalf("empty preference probed %d times", probeCalls)
	}
}

type libraryAudioPanics struct{ t *testing.T }

func (f libraryAudioPanics) LibraryAudioTracks(context.Context, string, int64, int64) ([]librarystore.LibraryStream, bool, error) {
	f.t.Fatal("an empty preference read the Library")
	return nil, false, nil
}

// A source that has never been measured is probed ONCE at first play, its facts are recorded, and
// the builder then receives them: the minimal probe flags appear only because facts exist. The
// second tune reads the stored facts and asks nothing of ffprobe.
func TestPlayoutResolver_FirstPlayMeasuresFactsOnceAndActivatesMinimalProbe(t *testing.T) {
	st := testkit.MigratedSQLiteStore(t)
	path := t.TempDir() + "/movie.mkv"
	if err := os.WriteFile(path, []byte("one stable local revision"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceProbes, formatProbes := 0, 0
	r := &Resolver{
		inventory: inventory.New(st), now: time.Now,
		probeSource: func(context.Context, string) (playout.SourceObservation, error) {
			sourceProbes++
			return playout.SourceObservation{
				Container: "matroska,webm", DurationMillis: 90_000,
				Streams: []playout.ObservedStream{
					{Index: 0, Kind: "video", Codec: "h264", Width: 1920, Height: 1080, FrameRate: "25/1", PixelFormat: "yuv420p"},
					{Index: 1, Kind: "audio", Codec: "aac", Channels: 2, SampleRate: 48_000},
				},
			}, nil
		},
		probeFormat: func(context.Context, string) (media.MediaFormat, error) {
			formatProbes++
			return media.MediaFormat{}, nil
		},
	}
	r.measurer = r.newMeasurer(measure.Tools{}, st)

	format := r.FormatOf(t.Context(), "", path)
	pipe, err := ffargs.Build(encode.HostFor(encode.EncoderSoftware, false, encode.GPUFilters{}), format, playout.ChannelOutput(playout.DefaultProfile()))
	if err != nil || len(pipe.MissingFacts) != 0 || !slices.Contains(pipe.PreInput, "-fpsprobesize") {
		t.Fatalf("first-play pipeline = %+v, err %v; want measured facts to activate the minimal probe", pipe, err)
	}
	if sourceProbes != 1 || formatProbes != 0 {
		t.Fatalf("first play probes = source %d, format %d; want exactly one source probe", sourceProbes, formatProbes)
	}
	if format2 := r.FormatOf(t.Context(), "", path); format2.VideoCodec != "h264" || sourceProbes != 1 || formatProbes != 0 {
		t.Fatalf("second tune: format %+v, probes source %d format %d; want stored facts and no probe", format2, sourceProbes, formatProbes)
	}
}

// The channel watermark anchors to the measured picture (#1512 1d): once the source's analysis
// holds its active picture, the airtime format carries it, so a letterboxed film's bug sits on
// the picture's corner, not in the black bar.
func TestPlayoutResolver_AirtimeFormatCarriesTheMeasuredActivePicture(t *testing.T) {
	st := testkit.MigratedSQLiteStore(t)
	path := t.TempDir() + "/film.mkv"
	if err := os.WriteFile(path, []byte("one stable local revision"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Resolver{
		inventory: inventory.New(st), analyses: st, now: time.Now,
		probeSource: func(context.Context, string) (playout.SourceObservation, error) {
			return playout.SourceObservation{
				Container: "matroska,webm", DurationMillis: 90_000,
				Streams: []playout.ObservedStream{
					{Index: 0, Kind: "video", Codec: "h264", Width: 1920, Height: 1080, FrameRate: "25/1", PixelFormat: "yuv420p"},
				},
			}, nil
		},
	}
	r.measurer = r.newMeasurer(measure.Tools{}, st)
	if format := r.FormatOf(t.Context(), "", path); format.Active != (media.Rect{}) {
		t.Fatalf("unmeasured source: active %+v, want unknown", format.Active)
	}
	origin, ok := r.ensureLocalInventorySource(t.Context(), path)
	if !ok {
		t.Fatal("no local inventory source")
	}
	source, found, err := r.inventory.ResolveSource(t.Context(), inventory.SourceRequest{
		Item: inventory.ItemRef{Origin: &origin}, Now: time.Now(), Kinds: []inventory.SourceKind{inventory.SourceLocalFile}})
	if err != nil || !found {
		t.Fatalf("resolve source: found %v err %v", found, err)
	}
	if err := st.RecordInventoryAnalysis(t.Context(), inventory.Analysis{SourceID: source.ID, Revision: source.Revision,
		AnalyzedAt: time.Now(), ActivePicture: &inventory.PictureArea{Y: 140, W: 1920, H: 800}}); err != nil {
		t.Fatal(err)
	}
	if format := r.FormatOf(t.Context(), "", path); format.Active != (media.Rect{Y: 140, W: 1920, H: 800}) {
		t.Fatalf("measured source: active %+v, want the stored letterbox picture", format.Active)
	}
}

// Stored facts that don't cover the pixels' shape (#4567) are measured again, once, when the file
// next plays: a widescreen DVD must not air by facts that leave out its 32:27 pixels. The picture
// area its analysis already holds still places the watermark.
func TestPlayoutResolver_FactsWithoutThePixelsShapeAreMeasuredAgain(t *testing.T) {
	st := testkit.MigratedSQLiteStore(t)
	path := t.TempDir() + "/disc.mkv"
	if err := os.WriteFile(path, []byte("one stable local revision"), 0o600); err != nil {
		t.Fatal(err)
	}
	probes := 0
	r := &Resolver{
		inventory: inventory.New(st), analyses: st, now: time.Now,
		probeSource: func(context.Context, string) (playout.SourceObservation, error) {
			probes++
			return playout.SourceObservation{Container: "matroska,webm", DurationMillis: 90_000, Streams: []playout.ObservedStream{
				{Index: 0, Kind: "video", Codec: "mpeg2video", Width: 720, Height: 480, SampleAspect: "32:27", FrameRate: "30000/1001", PixelFormat: "yuv420p"},
			}}, nil
		},
	}
	r.measurer = r.newMeasurer(measure.Tools{}, st)
	origin, ok := r.ensureLocalInventorySource(t.Context(), path)
	if !ok {
		t.Fatal("no local inventory source")
	}
	source, found, err := r.inventory.ResolveSource(t.Context(), inventory.SourceRequest{
		Item: inventory.ItemRef{Origin: &origin}, Now: time.Now(), Kinds: []inventory.SourceKind{inventory.SourceLocalFile}})
	if err != nil || !found {
		t.Fatalf("resolve source: found %v err %v", found, err)
	}
	if err := r.inventory.RecordMeasurement(t.Context(), inventory.Measurement{SourceID: source.ID, Revision: source.Revision,
		Observation: inventory.Observation[inventory.SourceFacts]{SchemaVersion: 1, ObservedAt: time.Now().Add(-time.Hour),
			Coverage: map[string]inventory.Coverage{"streams": inventory.CoveragePresent, "audioStreams": inventory.CoverageEmpty},
			Facts: inventory.SourceFacts{Container: "matroska,webm", Streams: []inventory.Stream{
				{Kind: inventory.StreamVideo, Codec: "mpeg2video", Width: 720, Height: 480, FrameRate: "30000/1001", PixelFormat: "yuv420p"}}}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordInventoryAnalysis(t.Context(), inventory.Analysis{SourceID: source.ID, Revision: source.Revision,
		AnalyzedAt: time.Now(), ActivePicture: &inventory.PictureArea{Y: 60, W: 720, H: 360}}); err != nil {
		t.Fatal(err)
	}
	for _, play := range []string{"first", "second"} {
		format := r.FormatOf(t.Context(), "", path)
		if format.SampleAspect != (media.Ratio{Num: 32, Den: 27}) || format.Active != (media.Rect{Y: 60, W: 720, H: 360}) || probes != 1 {
			t.Errorf("%s play: pixels %v, active %+v after %d probes; want 32:27, the stored picture area and one probe",
				play, format.SampleAspect, format.Active, probes)
		}
	}
}

func TestPlayoutResolver_UnmeasurableSourceKeepsFullProbe(t *testing.T) {
	st := testkit.MigratedSQLiteStore(t)
	path := t.TempDir() + "/movie.ts"
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Resolver{
		inventory: inventory.New(st), now: time.Now,
		probeSource: func(context.Context, string) (playout.SourceObservation, error) {
			return playout.SourceObservation{}, errors.New("unreadable")
		},
		probeFormat: func(context.Context, string) (media.MediaFormat, error) { return media.MediaFormat{}, nil },
	}
	r.measurer = r.newMeasurer(measure.Tools{}, st)
	format := r.FormatOf(t.Context(), "", path)
	pipe, err := ffargs.Build(encode.HostFor(encode.EncoderSoftware, false, encode.GPUFilters{}), format, playout.ChannelOutput(playout.DefaultProfile()))
	if err != nil || len(pipe.MissingFacts) == 0 || slices.Contains(pipe.PreInput, "-fpsprobesize") {
		t.Fatalf("pipeline without facts = %+v, err %v; want no minimal probe", pipe, err)
	}
}

// Real ffprobe, real store: a Matroska file's measured facts must be complete enough that the
// builder activates minimal probing, and the background analysis must then land in the store.
func TestPlayoutResolver_FirstPlayWithRealFFprobeActivatesMinimalProbeAndStoresAnalysis(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	path := filepath.Join(t.TempDir(), "clip.mkv")
	if out, err := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=s=320x240:r=25:d=4", "-f", "lavfi", "-i", "sine=f=440:r=48000:d=4",
		"-c:v", "mpeg4", "-g", "25", "-c:a", "aac", path).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v: %s", err, out)
	}
	st := testkit.MigratedSQLiteStore(t)
	r := &Resolver{inventory: inventory.New(st), now: time.Now,
		probeSource: playout.FFprobeSourceNextTo(ffmpeg)}
	m := r.newMeasurer(measure.DefaultTools(ffmpeg, playout.FFprobeBeside(ffmpeg)), st)
	r.measurer = m
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go m.Run(ctx)

	format := r.FormatOf(ctx, "", path)
	pipe, err := ffargs.Build(encode.HostFor(encode.EncoderSoftware, false, encode.GPUFilters{}), format, playout.ChannelOutput(playout.DefaultProfile()))
	if err != nil || len(pipe.MissingFacts) != 0 || !slices.Contains(pipe.PreInput, "-fpsprobesize") {
		t.Fatalf("real-ffprobe facts %+v left MissingFacts %v (err %v)", format, pipe.MissingFacts, err)
	}
	m.Drain()
	origin, _ := r.ensureLocalInventorySource(ctx, path)
	item, ok, err := st.InventoryItem(ctx, inventory.ItemRef{Origin: &origin})
	if err != nil || !ok {
		t.Fatalf("item: ok %v err %v", ok, err)
	}
	a, ok, err := st.InventoryAnalysis(ctx, item.Sources[0].ID)
	if err != nil || !ok || len(a.Keyframes) != 4 || a.IntegratedLUFS == nil {
		t.Fatalf("stored analysis = %+v ok %v err %v; want 4 keyframes and loudness", a, ok, err)
	}
}
