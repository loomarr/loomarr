package asset

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A rebuilt copy that is byte for byte the one already on disk adopts it. The file is then dated
// today: upkeep takes a copy no sidecar names once it is old, and this one is about to be named.
func TestPublishRetainedMasterDatesAnAdoptedFileAsSavedNow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	staged, target := filepath.Join(dir, "staged.mp4"), filepath.Join(dir, "saved.mp4")
	for _, file := range []string{staged, target} {
		if err := os.WriteFile(file, []byte("the same bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	started := time.Now()
	old := started.Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(target, old, old); err != nil {
		t.Fatal(err)
	}
	digest, size, err := FileSHA256(staged)
	if err != nil {
		t.Fatal(err)
	}

	if err := PublishRetainedMaster(context.Background(), staged, target, digest, size); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if age := started.Sub(info.ModTime()); age > time.Minute {
		t.Errorf("the adopted file is dated %v before it was adopted", age)
	}
	if _, err := os.Lstat(staged); !os.IsNotExist(err) {
		t.Errorf("staged copy still in place: %v", err)
	}
}
