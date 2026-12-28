package asset

import (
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
		"mediaAssets": {"version": 1, "sourceMaster": {"role": "source_master", "sha256": "SHA", "bytes": 9,
			"clipHash": "SHA"}},`
	for name, tc := range map[string]struct {
		sidecar string
		forgot  bool
		want    map[string]any
		wantErr bool
	}{
		"copies gone": {
			sidecar: `{"title": "Soda Splash", "formats": [1], "loomarr": {` + missingCopies + `
				"fetchedBy": "loomarr", "sourceId": "archive:classic", "acquisitionId": "run-1", "originalName": "Soda 1991", "era": 1991}}`,
			forgot: true,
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
			forgot, err := DisownSidecar(t.Context(), dir, "ad.mp4", strings.Repeat("b", 64))
			if (err != nil) != tc.wantErr || forgot != tc.forgot {
				t.Fatalf("DisownSidecar = %v, %v; want %v, error %v", forgot, err, tc.forgot, tc.wantErr)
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
