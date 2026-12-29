package app

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/filler/storeadapter"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/llm"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/playout/tunarr"
	"github.com/loomarr/loomarr/internal/playout/tunarr/tunarrtest"
	"github.com/loomarr/loomarr/internal/testkit"
)

func TestFillerSourceAdapter_HotEnablesTunarrAnnotation(t *testing.T) {
	client := tunarrtest.NewTunarr()
	enabled := false
	adapter := fillerSourceAdapter{
		prog:       client,
		configured: func() bool { return enabled },
	}
	if got, err := adapter.LocalClipIDsByName(context.Background()); err != nil || len(got) != 0 {
		t.Fatalf("disabled annotation = %v, %v; want empty success", got, err)
	}
	if client.FillerClipReads != 0 {
		t.Fatalf("disabled adapter made %d Tunarr calls", client.FillerClipReads)
	}

	enabled = true
	if _, err := adapter.LocalClipIDsByName(context.Background()); err != nil {
		t.Fatalf("enabled annotation: %v", err)
	}
	if client.FillerClipReads != 1 {
		t.Fatalf("enabled adapter made %d calls, want 1", client.FillerClipReads)
	}
}

// A clip added by hand is filed under its hash and shows the name it came with. Tunarr titles the
// same file by its file name, and the scan still finds which program it is (#5195).
func TestAFiledClipGetsItsTunarrProgram(t *testing.T) {
	root := t.TempDir()
	layout, err := cliplibrary.NewLayout(filepath.Join(root, "clips"), filepath.Join(root, "watch"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(layout.WatchDir(), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Crunchy Oats 1988", "Dr. Fizz v1.5 spot"} {
		if err := os.WriteFile(filepath.Join(layout.WatchDir(), name+".mp4"), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	taken, err := cliplibrary.TakeInFrom(t.Context(), layout.WatchDir(), layout.ClipDir(), false, "", nil, nil, nil, nil)
	if err != nil || taken.Taken != 2 {
		t.Fatalf("TakeInFrom = %+v, %v; want both files filed", taken, err)
	}
	client := tunarrtest.NewTunarr()
	source := cliplibrary.DirSource{Layout: layout, Probe: func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000}, nil
	}, Tunarr: fillerSourceAdapter{prog: client}}
	filed, err := source.ListLocalClips(t.Context())
	if err != nil || len(filed) != 2 {
		t.Fatalf("ListLocalClips = %+v, %v; want both clips", filed, err)
	}
	for _, clip := range filed {
		title := strings.TrimSuffix(filepath.Base(clip.Path), filepath.Ext(clip.Path))
		client.LocalFillerClips = append(client.LocalFillerClips, tunarr.LocalClip{ProgramID: "program of " + clip.Path, Name: title})
	}
	clips, err := source.ListLocalClips(t.Context())
	if err != nil || len(clips) != 2 {
		t.Fatalf("ListLocalClips = %+v, %v; want both clips", clips, err)
	}
	for _, clip := range clips {
		if clip.TunarrProgramID != "program of "+clip.Path {
			t.Errorf("%s: Tunarr program = %q, want its own", clip.Name, clip.TunarrProgramID)
		}
	}
}

func TestFetchStoreAdapter_InheritsInstallationLocationAndDisablesOutOfCountrySources(t *testing.T) {
	st := testkit.MigratedSQLiteStore(t)
	for _, tc := range []struct {
		id, country string
	}{
		{"us-wide", "US"},
		{"canadian", "CA"},
		{"unknown", ""},
	} {
		src := records.NewFillerSource(tc.id, "archive", tc.id, tc.id, time.Now().UTC())
		src.Geography = pod.Geography{Country: tc.country}
		if err := st.UpsertFillerSource(t.Context(), src); err != nil {
			t.Fatal(err)
		}
	}
	adapter := storeadapter.NewFetch(
		st, func() time.Duration { return time.Hour },
		func() pod.Geography { return pod.Geography{Country: "US", Place: "4560349"} })

	sources, err := adapter.ListFetchSources(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, src := range sources {
		got[src.ID] = src.Enabled
	}
	canadianEnabled, canadianPresent := got["canadian"]
	// Sources without their own geography—including the built-in starters and the
	// explicit "unknown" row above—inherit the Installation country. Explicitly conflicting
	// sources stay visible to the fetcher as disabled so a manual check returns a refusal rather
	// than pretending that an absent source was checked successfully.
	if !got["us-wide"] || !got["unknown"] || !canadianPresent || canadianEnabled {
		t.Fatalf("fetch sources = %v, want inherited/matching sources enabled and out-of-country sources disabled", got)
	}
}

func TestFetchStoreAdapter_DisablesRemoteSourcesUntilInstallationHasALocation(t *testing.T) {
	st := testkit.MigratedSQLiteStore(t)
	src := records.NewFillerSource("archive:local", "archive", "local", "Local", time.Now().UTC())
	if err := st.UpsertFillerSource(t.Context(), src); err != nil {
		t.Fatal(err)
	}
	adapter := storeadapter.NewFetch(
		st, func() time.Duration { return time.Hour },
		func() pod.Geography { return pod.Geography{} })

	sources, err := adapter.ListFetchSources(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		if source.ID == src.ID {
			if source.Enabled {
				t.Fatal("source is enabled for downloading before the installation has a location")
			}
			return
		}
	}
	t.Fatalf("source %q disappeared instead of remaining visible as disabled", src.ID)
}

// listingProvider is the archive provider with its listing replaced by a function.
type listingProvider func(context.Context, source.Source) ([]source.Item, error)

func (listingProvider) ID() source.ID { return "archive" }

func (listingProvider) Describe() source.Description {
	return source.Description{Label: "Archive", Fetched: true}
}

func (f listingProvider) List(ctx context.Context, src source.Source, _ source.ListRequest) (source.Listing, error) {
	items, err := f(ctx, src)
	return source.Listing{Items: items, Checkpoint: src.Checkpoint, ReplaceOutcomes: true}, err
}

type fetchIngestorFunc func(context.Context, acquisition.IngestRequest) (string, error)

func (f fetchIngestorFunc) Ingest(ctx context.Context, req acquisition.IngestRequest) (string, error) {
	return f(ctx, req)
}

func TestFillerFetchJobSelectsDueGlobalAndPerSourcePoliciesThroughTheApplicationAdapter(t *testing.T) {
	now := time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC)
	st := testkit.MigratedSQLiteStore(t)

	// Keep the production starter rows out of this exact due-set assertion. The application
	// adapter still reads the real registry, policy columns, geography, and check-state columns.
	seeded, err := st.ListFillerSources(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range seeded {
		if err := st.SetFillerSourceEnabled(t.Context(), source.ID, false); err != nil {
			t.Fatal(err)
		}
	}

	addSource := func(id string, every *int, lastChecked time.Time) {
		t.Helper()
		source := records.NewFillerSource(id, "archive", id, id, now.Add(-24*time.Hour))
		if err := st.UpsertFillerSource(t.Context(), source); err != nil {
			t.Fatal(err)
		}
		if every != nil {
			if err := st.SetFillerSourceFetchPolicy(t.Context(), id, every, nil); err != nil {
				t.Fatal(err)
			}
		}
		leaseUntil := lastChecked.Add(-time.Minute)
		claimed, err := st.ClaimFillerSourceCheck(
			t.Context(), id, time.Time{}, lastChecked.Add(-2*time.Minute), leaseUntil,
		)
		if err != nil || !claimed {
			t.Fatalf("seed check claim for %s = %v, %v", id, claimed, err)
		}
		if err := st.CompleteFillerSourceCheck(t.Context(), id, leaseUntil, acquisition.SourceCheckCompletion{CheckedAt: lastChecked}); err != nil {
			t.Fatal(err)
		}
	}

	everyHour, everyTwelveHours := 3600, 12*3600
	addSource("due-default", nil, now.Add(-6*time.Hour))
	addSource("not-due-custom", &everyTwelveHours, now.Add(-6*time.Hour))
	addSource("due-custom", &everyHour, now.Add(-2*time.Hour))

	var enumerated []string
	providers, err := source.NewRegistry(listingProvider(func(_ context.Context, source source.Source) ([]source.Item, error) {
		enumerated = append(enumerated, source.ID)
		return nil, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	fetcher := acquisition.NewFetcher(
		storeadapter.NewFetch(
			st,
			func() time.Duration { return 6 * time.Hour },
			func() pod.Geography { return pod.Geography{Country: "US"} }),

		providers,
		fetchIngestorFunc(func(context.Context, acquisition.IngestRequest) (string, error) {
			t.Fatal("an empty provider listing must not enqueue an ingest")
			return "", nil
		}),
		acquisition.FetchLimits{
			MaxPerRun:       func() int { return 10 },
			MaxCatalogClips: func() int { return 2000 },
		},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	).WithClock(func() time.Time { return now })

	result, err := fetcher.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, id := range enumerated {
		got[id] = true
	}
	if result.SourcesPolled != 2 || !got["due-default"] || !got["due-custom"] || got["not-due-custom"] {
		t.Fatalf("scheduled pass = %+v, enumerated %v; want due global/default and due custom only", result, enumerated)
	}

	byID := map[string]records.FillerSource{}
	sources, err := st.ListFillerSources(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		byID[source.ID] = source
	}
	if !byID["due-default"].LastCheckedAt.Equal(now) || !byID["due-custom"].LastCheckedAt.Equal(now) {
		t.Fatalf("due check state was not committed at the controlled clock: %+v", byID)
	}
	if !byID["not-due-custom"].LastCheckedAt.Equal(now.Add(-6 * time.Hour)) {
		t.Fatalf("not-due source was advanced: %+v", byID["not-due-custom"])
	}
}

func TestBuildFetcher_DownloadsIntoTheAppliedWatchFolder(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("LOOMARR_YTDLP_ARGS", argsFile)
	ytdlp := testkit.Executable(t, "yt-dlp", "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$LOOMARR_YTDLP_ARGS\"\n")
	ffmpeg := testkit.Executable(t, "ffmpeg", "#!/bin/sh\nexit 0\n")
	clipDir := filepath.Join(t.TempDir(), "clips")
	watchDir := filepath.Join(t.TempDir(), "incoming")
	layout, err := cliplibrary.NewLayout(clipDir, watchDir)
	if err != nil {
		t.Fatal(err)
	}
	set := visionSet(t, map[string]string{
		"ingest.ytdlp_path":  ytdlp,
		"ingest.ffmpeg_path": ffmpeg,
	})
	governor, err := storagegovernor.NewFilesystem([]storagegovernor.ManagedRoot{
		{Path: layout.ClipDir(), Domain: storagegovernor.DomainFiller},
		{Path: layout.WatchDir(), Domain: storagegovernor.DomainFiller},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fetcher := buildFetcher(set, layout, slog.New(slog.NewTextHandler(io.Discard, nil)), &testkit.ArtifactWriter{}, governor)
	if fetcher == nil {
		t.Fatal("buildFetcher returned nil with both tools configured")
	}
	fetcher.Run(context.Background(), []fetch.Source{{Kind: fetch.YouTube, URL: "https://example.invalid/video"}})

	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := string(raw)
	if !strings.Contains(args, watchDir+"/.loomarr-acquisitions/") {
		t.Errorf("yt-dlp args = %q, want output staged under applied watch %q", args, watchDir)
	}
	if strings.Contains(args, clipDir+"/%(title)s") {
		t.Errorf("yt-dlp args = %q, unexpectedly write raw arrivals into clip library %q", args, clipDir)
	}
}

func TestHostedTranscriber_UsesTheSeparateSpeechService(t *testing.T) {
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"language":"en","text":"Buy now.","duration":1,"segments":[{"start":0,"end":1,"text":"Buy now."}]}`))
	}))
	t.Cleanup(server.Close)

	// The seam under test is provider selection, not ffmpeg. This stand-in writes the requested
	// output path so the production HostedTranscriber reaches its HTTP client without requiring a
	// media fixture or weakening its extraction contract.
	ffmpeg := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\nfor last; do :; done\nprintf wav > \"$last\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	set := visionSet(t, map[string]string{
		"playout.ffmpeg_path":    ffmpeg,
		"llm.provider":           "openai",
		"llm.hosted_provider":    "openrouter",
		"llm.url":                "https://chat.invalid/v1",
		"llm.model":              "openai/gpt-4o-mini",
		"llm.api_key.openrouter": "provider-secret",
		"asr.provider":           "hosted",
		"asr.url":                server.URL,
		"asr.api_key":            "speech-secret",
		"asr.model":              "whisper-large-v3-turbo-q5_0",
	})

	segments, err := buildFillerMediaTools(set, nil).Transcribe(context.Background(), "clip.mp4", 0, 1_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(segments) != 1 || segments[0].Text != "Buy now." {
		t.Fatalf("segments = %+v", segments)
	}
	if authorization != "Bearer speech-secret" {
		t.Errorf("authorization = %q, want the speech service's own key", authorization)
	}
}

func TestFillerEnrichment_UsesTheSelectedProvidersNamespacedKey(t *testing.T) {
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"}}]}`))
	}))
	t.Cleanup(server.Close)

	set := visionSet(t, map[string]string{
		"llm.provider":        "openai",
		"llm.hosted_provider": "custom", // the picker persists an arbitrary URL as the custom brand
		"llm.url":             server.URL,
		"llm.model":           "openai/gpt-4o-mini",
		"llm.api_key.custom":  "provider-secret",
	})
	selection := activeFillerTextSelection(set, nil)
	if selection.Provider == nil {
		t.Fatal("enrichment provider is nil for configured OpenRouter")
	}
	if _, err := selection.Provider.Chat(context.Background(), nil, llm.ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	if authorization != "Bearer provider-secret" {
		t.Errorf("authorization = %q, want the selected provider's namespaced key", authorization)
	}
}
