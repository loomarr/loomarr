package asset

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/loomarr/loomarr/internal/media/tools"
)

// A clip added back keeps what its sidecar says about the ad and everything the downloader wrote,
// and loses the download's claim and the copies that are not there (#5129).
func TestDisownSidecarKeepsWhatIsAboutTheAd(t *testing.T) {
	// An original with no path is one upkeep released.
	const missingCopies = `"mezzanine": "h264-crf20-aac192", "splitPublicationToken": "token",
		"mediaQuality": {}, "supersededByHash": "another",
		"conditioningLineage": {"childHash": "SHA", "parentHash": "SHA", "intendedStartMs": 0, "intendedEndMs": 30000},
		"conditioning": {"beforeRewriteHash": "SHA", "afterRewriteHash": "SHA"},
		"conditioningPublication": {"state": "pending", "owner": "owner", "sourceHash": "SHA", "targetHash": "SHA"},
		"segmentScreening": {"schemaVersion": 1, "subjectSha256": "SHA", "evidenceSha256": "SHA"},
		"mediaAssets": {"version": 1, "sourceMaster": {"role": "source_master", "sha256": "SHA", "bytes": 9,
			"clipHash": "SHA"}},`
	for name, tc := range map[string]struct {
		sidecar string
		want    map[string]any
		wantErr bool
	}{
		"copies gone": {
			sidecar: `{"title": "Soda Splash", "formats": [1], "loomarr": {` + missingCopies + `
				"fetchedBy": "loomarr", "sourceId": "archive:classic", "acquisitionId": "run-1", "originalName": "Soda 1991", "era": 1991}}`,
			want: map[string]any{"title": "Soda Splash", "formats": []any{1.0}, "loomarr": map[string]any{
				"fetchedBy": "loomarr", "sourceId": "archive:classic", "originalName": "Soda 1991", "era": 1991.0}},
		},
		"no copies named": {
			sidecar: `{"loomarr": {"acquisitionId": "run-1", "mezzanine": "h264-crf20-aac192"}}`,
			want:    map[string]any{"loomarr": map[string]any{"mezzanine": "h264-crf20-aac192"}},
		},
		"nothing of Loomarr's": {
			sidecar: `{"title": "Soda Splash"}`,
			want:    map[string]any{"title": "Soda Splash"},
		},
		"unreadable": {sidecar: `{broken`, wantErr: true},
		"absent":     {},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			sidecar := tools.SidecarPathFor(filepath.Join(dir, "ad.mp4"))
			before := strings.ReplaceAll(tc.sidecar, "SHA", strings.Repeat("a", 64))
			if before != "" {
				if err := os.WriteFile(sidecar, []byte(before), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := DisownSidecar(t.Context(), dir, "ad.mp4", strings.Repeat("b", 64)); (err != nil) != tc.wantErr {
				t.Fatalf("DisownSidecar = %v; want error %v", err, tc.wantErr)
			}
			after, err := os.ReadFile(sidecar)
			if before == "" {
				if !os.IsNotExist(err) {
					t.Fatalf("a sidecar was written where there was none: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantErr {
				if string(after) != before {
					t.Fatalf("an unreadable sidecar was rewritten: %s", after)
				}
				return
			}
			var got map[string]any
			if err := json.Unmarshal(after, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("sidecar = %v, want %v", got, tc.want)
			}
		})
	}
}

// A check cut off by a shutdown says nothing about the copies, so it forgets none of them.
func TestDisownSidecarLeavesTheSidecarOnACancelledCheck(t *testing.T) {
	dir := t.TempDir()
	sidecar := tools.SidecarPathFor(filepath.Join(dir, "ad.mp4"))
	before := `{"loomarr": {"acquisitionId": "run-1", "mediaAssets": {"version": 1, "sourceMaster": {
		"role": "source_master", "sha256": "` + strings.Repeat("a", 64) + `", "bytes": 9, "clipHash": "` + strings.Repeat("a", 64) + `"}}}}`
	if err := os.WriteFile(sidecar, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := DisownSidecar(ctx, dir, "ad.mp4", strings.Repeat("b", 64)); err == nil {
		t.Fatal("DisownSidecar did not report the cancellation")
	}
	if after, err := os.ReadFile(sidecar); err != nil || string(after) != before {
		t.Fatalf("sidecar = %s, %v; want it untouched", after, err)
	}
}
