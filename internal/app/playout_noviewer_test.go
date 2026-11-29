package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/testkit"
)

// #1512 G1: no encoding ahead of a viewer. With live channels configured and the whole application
// running (its jobs registered, its boot work done), no FFmpeg process starts; the first viewer's
// tune is what starts one. The second half keeps the first honest: the stub is on the real tune
// path, so its absence before the tune means nothing ran, not that the stub was unreachable.
func TestNoFFmpegRunsUntilAViewerTunes(t *testing.T) {
	t.Setenv("API_TOKEN", "g1-token")
	t.Setenv("PLAYOUT_BACKEND", schedule.PlayoutBackendInternal)

	dir := t.TempDir()
	ffmpeg := filepath.Join(dir, "ffmpeg")
	marker := ffmpeg + ".invoked"
	stub := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$0.invoked\"\nexit 99\n"
	if err := os.WriteFile(ffmpeg, []byte(stub), 0o755); err != nil { //nolint:gosec // executable test double
		t.Fatal(err)
	}
	t.Setenv("PLAYOUT_FFMPEG_PATH", ffmpeg)
	// Writable roots: the channel packager cannot start on the conventional /data in a test.
	t.Setenv("PLAYOUT_HLS_DIR", filepath.Join(dir, "hls"))
	t.Setenv("PLAYOUT_STATE_DIR", filepath.Join(dir, "state"))

	st := testkit.MigratedSQLiteStore(t)
	for i := range 8 {
		if _, err := st.SaveChannel(t.Context(), channelstore.Channel{Channel: schedule.Channel{
			ID: fmt.Sprintf("g1-%d", i), Name: fmt.Sprintf("G1 %d", i), Number: i + 1,
			Strategy: schedule.Sequential, Status: schedule.StatusLive,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	application, err := Build(t.Context(), st, slog.New(slog.DiscardHandler), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Shutdown(context.Background()) })

	// The codec backfill and the retired-library reclaim run in the background after Build.
	select {
	case <-application.bootPassesDone():
	case <-time.After(30 * time.Second):
		t.Fatal("the boot passes never finished")
	}
	// The generation's long-running loops start beside the boot passes and have no done signal,
	// so proving they launch no FFmpeg needs a window of real time.
	time.Sleep(2 * time.Second)
	if b, err := os.ReadFile(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("FFmpeg ran with no viewer: %q (err %v)", b, err)
	}

	mint := httptest.NewRequest(http.MethodPost, "/v1/channels/g1-0/play-url", strings.NewReader("{}"))
	mint.Header.Set("Content-Type", "application/json")
	mint.Header.Set("Authorization", "Bearer g1-token")
	mint.Header.Set("X-Loomarr-Csrf", "1")
	minted := httptest.NewRecorder()
	application.Handler().ServeHTTP(minted, mint)
	var play struct {
		RelativeURL string `json:"relativeUrl"`
	}
	body := minted.Body.String()
	if err := json.Unmarshal([]byte(body), &play); err != nil || play.RelativeURL == "" {
		t.Fatalf("play-url = %d %v: %s", minted.Code, err, body)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tune := httptest.NewRequestWithContext(ctx, http.MethodGet, play.RelativeURL, nil)
	application.Handler().ServeHTTP(httptest.NewRecorder(), tune)

	// Without this the idle half proves nothing: the stub would not be on the tune path.
	testkit.Eventually(t, 5*time.Second, "the viewer's tune to start FFmpeg", func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})
}
