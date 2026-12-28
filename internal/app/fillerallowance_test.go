package app

import (
	"context"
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

// emptyDisk is a disk of 1000 GiB with nothing on it.
type emptyDisk struct{}

func (emptyDisk) Measure(context.Context, string) (storagegovernor.Measurement, error) {
	return storagegovernor.Measurement{ID: "disk", TotalBytes: 1000 * storagegovernor.GiB, FreeBytes: 1000 * storagegovernor.GiB}, nil
}

func (emptyDisk) ManagedBytes(context.Context, string, storagegovernor.Domain) (int64, error) {
	return 0, nil
}

// The automatic allowance is sized for the channels by the time the app answers, so a library that
// fits them is not reported full after a start.
func TestTheAutomaticFillerAllowanceIsSizedForTheChannelsAtStart(t *testing.T) {
	t.Setenv("API_TOKEN", "allowance-token")
	dir := t.TempDir()
	t.Setenv("FILLER_DIR", filepath.Join(dir, "filler"))
	t.Setenv("FILLER_WATCH_DIR", filepath.Join(dir, "filler", "_watch"))

	st := testkit.MigratedSQLiteStore(t)
	// Five channels of a decade each, with 80 ads and six bookends apiece, at 96 MiB with headroom.
	const want = 5 * 86 * 96 << 20
	for i := range 5 {
		from := 1950 + 10*i
		if _, err := st.SaveChannel(t.Context(), channelstore.Channel{
			Channel: schedule.Channel{
				ID: fmt.Sprintf("ch-%d", i), Name: fmt.Sprintf("Channel %d", i), Number: i + 1,
				Strategy: schedule.Sequential, Status: schedule.StatusLive,
			},
			Policy: schedule.ChannelPolicy{Filler: &schedule.FillerSelection{Era: &schedule.Range{From: from, To: from + 9}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	application := buildTestApplication(t, st, Overrides{StorageMeter: emptyDisk{}})

	request := httptest.NewRequest(http.MethodGet, "/v1/filler/readiness", nil)
	request.Header.Set("Authorization", "Bearer allowance-token")
	response := httptest.NewRecorder()
	application.Handler().ServeHTTP(response, request)
	var got struct {
		Storage struct {
			Automatic       bool  `json:"automatic"`
			SoftBudgetBytes int64 `json:"softBudgetBytes"`
		} `json:"storage"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || response.Code != http.StatusOK {
		t.Fatalf("readiness = %d %v: %s", response.Code, err, response.Body)
	}
	if !got.Storage.Automatic || got.Storage.SoftBudgetBytes != want {
		t.Fatalf("storage = %+v, want an automatic allowance of %d", got.Storage, want)
	}
}
