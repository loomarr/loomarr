package transcodestage

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

type transcodeStore struct {
	oldHash       string
	clip          clipstore.Clip
	err           error
	clips         map[string]clipstore.Clip
	beforeReplace func(string, clipstore.Clip)
}

// scanDir drives the real folder scanner over dir with the given prober and no watch folder. It
// returns the catalogued clips and how many files the scan boundary rejected.
func scanDir(ctx context.Context, dir string, probe tools.Prober) ([]cliplibrary.RawClip, int, error) {
	layout, err := cliplibrary.NewLayout(dir, "")
	if err != nil {
		return nil, 0, err
	}
	rejected := 0
	source := cliplibrary.DirSource{
		Layout: layout, Probe: probe,
		// Artwork is not under test here; a renderer that writes nothing keeps ffmpeg out of it.
		Artwork: func(context.Context, string, string, string, float64) error { return nil },
		Log: func(_ string, args ...any) {
			for i := 0; i+1 < len(args); i += 2 {
				if args[i] == "rejected" {
					rejected, _ = args[i+1].(int)
				}
			}
		},
	}
	scan, err := source.ScanLocalClips(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("scan %s: %w", dir, err)
	}
	return scan.Clips, rejected, nil
}

type cleanupSyncSource struct{ dir string }

func (s cleanupSyncSource) EnsureLocalSource(context.Context, string) error { return nil }
func (s cleanupSyncSource) ListLocalClips(ctx context.Context) ([]cliplibrary.RawClip, error) {
	clips, _, err := scanDir(ctx, s.dir, func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{DurationMs: 30_000, Height: 480}, nil
	})
	return clips, err
}

type cleanupSyncStore struct {
	clips map[string]clipstore.Clip
}

func (s *cleanupSyncStore) UpsertClip(_ context.Context, clip clipstore.Clip) error {
	s.clips[clip.Hash] = clip
	return nil
}
func (s *cleanupSyncStore) GetClip(_ context.Context, id string) (clipstore.Clip, bool, error) {
	clip, ok := s.clips[id]
	return clip, ok, nil
}
func (s *cleanupSyncStore) LiveClipPaths(context.Context) (map[string]string, error) {
	return nil, nil
}
func (s *cleanupSyncStore) DeleteClipsNotIn(context.Context, []string) (int, error) { return 0, nil }

func (s *transcodeStore) ReplaceClipIdentity(_ context.Context, oldHash string, c clipstore.Clip) error {
	if s.beforeReplace != nil {
		s.beforeReplace(oldHash, c)
	}
	s.oldHash, s.clip = oldHash, c
	err := s.err
	s.err = nil
	return err
}

func (s *transcodeStore) CommitConditioningPublication(_ context.Context, publication asset.ConditioningPublication, c clipstore.Clip) error {
	return s.ReplaceClipIdentity(context.Background(), publication.SourceHash, c)
}

func (s *transcodeStore) GetClip(_ context.Context, hash string) (clipstore.Clip, bool, error) {
	c, ok := s.clips[hash]
	return c, ok, nil
}

func writeContentAddressedClip(t *testing.T, dir string, body []byte, ext string) string {
	t.Helper()
	tmp := filepath.Join(dir, "source"+ext)
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		t.Fatal(err)
	}
	hash, err := asset.ClipID(tmp)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, cliplibrary.ClipRelPath(hash, ext))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		t.Fatal(err)
	}
	return hash
}

func sparseIdentityCollision() ([]byte, []byte) {
	const window = 64 << 10
	head := bytes.Repeat([]byte{'h'}, window)
	tail := bytes.Repeat([]byte{'t'}, window)
	left := append(append(append(make([]byte, 0, window*3), head...), bytes.Repeat([]byte{'a'}, window)...), tail...)
	right := append(append(append(make([]byte, 0, window*3), head...), bytes.Repeat([]byte{'b'}, window)...), tail...)
	return left, right
}
