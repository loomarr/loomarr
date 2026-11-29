package splitjob_test

import (
	"context"
	"io"
	"log/slog"

	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// The helpers below stand a catalog scan beside a confirm, for the tests that run both at once.

type memStore struct {
	clips map[string]clipstore.Clip
}

func newMemStore() *memStore { return &memStore{clips: map[string]clipstore.Clip{}} }

func (m *memStore) UpsertClip(_ context.Context, c clipstore.Clip) error {
	m.clips[c.ID()] = c
	return nil
}

func (m *memStore) GetClip(_ context.Context, id string) (clipstore.Clip, bool, error) {
	c, ok := m.clips[id]
	return c, ok, nil
}

func (m *memStore) LiveClipPaths(context.Context) (map[string]string, error) {
	out := make(map[string]string, len(m.clips))
	for id, c := range m.clips {
		out[id] = c.Path
	}
	return out, nil
}

func (m *memStore) DeleteClipsNotIn(_ context.Context, keep []string) (int, error) {
	keepSet := map[string]bool{}
	for _, id := range keep {
		keepSet[id] = true
	}
	n := 0
	for id := range m.clips {
		if !keepSet[id] {
			delete(m.clips, id)
			n++
		}
	}
	return n, nil
}

// realScanSource runs the real directory scan over a temp folder: the property under test is an
// ordering one, and a fake source returning fixed clips cannot express it.
type realScanSource struct{ dir string }

func (r realScanSource) EnsureLocalSource(context.Context, string) error { return nil }

func (r realScanSource) ListLocalClips(ctx context.Context) ([]cliplibrary.RawClip, error) {
	layout, err := cliplibrary.NewLayout(r.dir, "")
	if err != nil {
		return nil, err
	}
	scan, err := cliplibrary.DirSource{
		Layout: layout,
		Probe: func(context.Context, string) (tools.Probed, error) {
			return tools.Probed{DurationMs: 30_000}, nil
		},
		// Artwork is not under test here; a renderer that writes nothing keeps ffmpeg out of it.
		Artwork: func(context.Context, string, string, string, float64) error { return nil },
		Log:     func(string, ...any) {},
	}.ScanLocalClips(ctx)
	if err != nil {
		return nil, err
	}
	return scan.Clips, nil
}

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func testLayout(root string) cliplibrary.Layout {
	layout, err := cliplibrary.NewLayout(root, "")
	if err != nil {
		panic(err)
	}
	return layout
}
