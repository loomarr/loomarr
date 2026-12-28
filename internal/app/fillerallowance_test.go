package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/testkit"
)

// The automatic allowance is sized for the channels by the time the app answers, so a library that
// fits them is not reported full after a start.
func TestTheAutomaticFillerAllowanceIsSizedForTheChannelsAtStart(t *testing.T) {
	t.Setenv("API_TOKEN", "allowance-token")
	dir := t.TempDir()
	t.Setenv("FILLER_DIR", filepath.Join(dir, "filler"))
	t.Setenv("FILLER_WATCH_DIR", filepath.Join(dir, "filler", "_watch"))

	// Ten channels, a decade each, on each of four audiences: 40 ad sets, far more than the base allowance holds
	// on any disk.
	st := testkit.MigratedSQLiteStore(t)
	number := 0
	for _, audience := range []string{"kids", "family", "general", "late_night"} {
		for decade := 1920; decade < 2020; decade += 10 {
			number++
			if _, err := st.SaveChannel(t.Context(), channelstore.Channel{
				Channel: schedule.Channel{
					ID: fmt.Sprintf("ch-%d", number), Name: fmt.Sprintf("Channel %d", number), Number: number,
					Strategy: schedule.Sequential, Status: schedule.StatusLive,
				},
				Policy: schedule.ChannelPolicy{Filler: &schedule.FillerSelection{
					Era: &schedule.Range{From: decade, To: decade + 9}, Audience: audience,
				}},
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	application := buildTestApplication(t, st, Overrides{})

	request := httptest.NewRequest(http.MethodGet, "/v1/filler/readiness", nil)
	request.Header.Set("Authorization", "Bearer allowance-token")
	response := httptest.NewRecorder()
	application.Handler().ServeHTTP(response, request)
	var got struct {
		Storage struct {
			Automatic       bool  `json:"automatic"`
			TotalBytes      int64 `json:"totalBytes"`
			SoftBudgetBytes int64 `json:"softBudgetBytes"`
		} `json:"storage"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || response.Code != http.StatusOK {
		t.Fatalf("readiness = %d %v: %s", response.Code, err, response.Body)
	}
	base := storagegovernor.AutomaticBudgetBytes(got.Storage.TotalBytes, 0)
	if !got.Storage.Automatic || got.Storage.TotalBytes == 0 || got.Storage.SoftBudgetBytes <= base {
		t.Fatalf("storage = %+v, want an automatic allowance above the %d it has with no channel", got.Storage, base)
	}
}
