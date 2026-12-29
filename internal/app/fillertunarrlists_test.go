package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/playout/tunarr"
	"github.com/loomarr/loomarr/internal/playout/tunarr/tunarrtest"
	"github.com/loomarr/loomarr/internal/testkit"
)

// The space job asks the household's own Tunarr what its channels may air (#5154): of two rejected ads
// past their week, the one still on a channel's list there keeps its files. So does one of two copies
// merged away, which only Tunarr's name for its file tells apart (#5169).
func TestTheSpaceJobReadsTheListsInTunarr(t *testing.T) {
	ctx := t.Context()
	mergedListed, mergedUnlisted := strings.Repeat("c", 64), strings.Repeat("d", 64)
	server := tunarrtest.NewTunarrHTTP(t, tunarrtest.TunarrHTTPConfig{TranscodeConfigID: "cfg", FillerProgramID: "p-listed",
		MoreFillerPrograms: map[string]string{"p-merged": mergedListed, "p-merged-too": mergedUnlisted}})
	dir := t.TempDir()
	t.Setenv("API_TOKEN", "space-token")
	t.Setenv("PLAYOUT_BACKEND", schedule.PlayoutBackendTunarr)
	t.Setenv("TUNARR_URL", server.URL)
	t.Setenv("FILLER_DIR", filepath.Join(dir, "filler"))
	t.Setenv("FILLER_WATCH_DIR", filepath.Join(dir, "filler", "_watch"))
	st := testkit.MigratedSQLiteStore(t)
	filler := records.Extend(st)

	// A paused channel is one Tunarr goes on airing, and no background pass writes its list again.
	ch := channelstore.Channel{Channel: schedule.Channel{ID: "ch-1", Name: "Nineties", Number: 7, TunarrID: "t-1",
		Strategy: schedule.Sequential, Status: schedule.StatusPaused}}
	if _, err := st.SaveChannel(ctx, ch); err != nil {
		t.Fatal(err)
	}
	if err := tunarr.New(server.URL, "cfg").EnsureFillerList(ctx, "t-1", []string{"p-listed", "p-merged"}, tunarr.FillerListPolicy{}); err != nil {
		t.Fatal(err)
	}

	old := time.Now().UTC().Add(-30 * 24 * time.Hour).Truncate(time.Second)
	if err := filler.UpsertAcquisitionRun(ctx, acquisition.AcquisitionRun{ID: "run-1", Trigger: acquisition.TriggerSource,
		Status: acquisition.RunSuccess, Requested: 2, StartedAt: old, UpdatedAt: old, CompletedAt: old}); err != nil {
		t.Fatal(err)
	}
	reject := func(digit, program string) string {
		t.Helper()
		var c clipstore.Clip
		c.Hash = strings.Repeat(digit, 64)
		c.Path, c.Name, c.TunarrProgramID = c.Hash+".mp4", c.Hash, program
		c.Role, c.Held, c.DurationMs, c.UpdatedAt = clips.Commercial, true, 30_000, old
		if err := st.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetClipsRemoved(ctx, []string{c.Path}, old); err != nil {
			t.Fatal(err)
		}
		if err := filler.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{ClipHash: c.Hash, AcquisitionID: "run-1",
			Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone, Disposition: pipelinestate.DispositionRejected,
			RejectReason: pipelinestate.ReasonUnplayable, EnrolledAt: old, UpdatedAt: old}); err != nil {
			t.Fatal(err)
		}
		return c.Hash
	}
	listed, unlisted := reject("a", "p-listed"), reject("b", "p-unlisted")
	letGo := func(hash string) bool {
		t.Helper()
		row, found, err := filler.GetClipPipeline(context.Background(), hash)
		if err != nil || !found {
			t.Fatalf("pipeline row %s: %v, %v", hash, found, err)
		}
		return !row.FilesDeletedAt.IsZero()
	}
	merge := func(hash string) string {
		t.Helper()
		if err := st.MergeInferiorCopy(ctx, clipstore.InferiorCopy{
			ClipHash: hash, SourceHash: hash, SurvivorHash: listed, DecidedAt: old,
		}); err != nil {
			t.Fatal(err)
		}
		file, err := cliplibrary.ClipPath(filepath.Join(dir, "filler"), hash, ".mp4")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(hash), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	for _, hash := range []string{mergedListed, mergedUnlisted} {
		var c clipstore.Clip
		c.Hash, c.Path, c.Name, c.Role, c.UpdatedAt = hash, hash+".mp4", hash, clips.Commercial, old
		if err := st.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	keptFile, goneFile := merge(mergedListed), merge(mergedUnlisted)
	inPlace := func(file string) bool {
		_, err := os.Stat(file)
		return err == nil
	}

	application := buildTestApplication(t, st, Overrides{})
	request := httptest.NewRequest(http.MethodPost, "/v1/jobs/filler-upkeep/run", nil)
	request.Header.Set("Authorization", "Bearer space-token")
	response := httptest.NewRecorder()
	application.Handler().ServeHTTP(response, request)
	if response.Code >= 300 {
		t.Fatalf("run the space job: %d %s", response.Code, response.Body)
	}
	testkit.Eventually(t, 30*time.Second, "the reject on no list to be let go", func() bool { return letGo(unlisted) })
	if letGo(listed) {
		t.Error("the reject on a Tunarr channel's list was let go")
	}
	testkit.Eventually(t, 30*time.Second, "the merged copy on no list to be set aside", func() bool { return !inPlace(goneFile) })
	if !inPlace(keptFile) {
		t.Error("the merged copy on a Tunarr channel's list was set aside")
	}
}
