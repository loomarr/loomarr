package app

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/filler/splitstage"
	"github.com/loomarr/loomarr/internal/filler/storeadapter"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/events"
	"github.com/loomarr/loomarr/internal/platform/llm"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// These tests join the real pipeline, split rung, splitter and store. Each half has its own suite
// over a stand-in for the other, and a stand-in cannot show that the state the rung cuts from is a
// state the store accepts a cut in.

// wholeSpotTools is a reel of whole spots: each cut has its own picture and opens and closes on quiet.
type wholeSpotTools struct {
	splitFakeTools
	cutErr error
}

func (f *wholeSpotTools) Cut(ctx context.Context, src string, start, end int64, out string) error {
	if f.cutErr != nil {
		return f.cutErr
	}
	return f.splitFakeTools.Cut(ctx, src, start, end, out)
}

func (f *wholeSpotTools) Fingerprint(_ context.Context, _ string, start, end int64) (creative.Fingerprint, error) {
	picture := rand.New(rand.NewPCG(uint64(start), uint64(end)))
	video := make([]uint64, 64)
	for i := range video {
		video[i] = picture.Uint64()
	}
	return creative.Fingerprint{DurationMs: end - start, Video: video}, nil
}

func (f *wholeSpotTools) VisionKeyframesIn(context.Context, string, int64, int64, int) ([][]byte, error) {
	return [][]byte{[]byte("frame")}, nil
}

func (f *wholeSpotTools) LoudnessWindows(_ context.Context, _ string, startMs, endMs, winMs int64) ([]float64, error) {
	var levels []float64
	for at := startMs; at < endMs; at += winMs {
		level := -20.0
		for _, chapter := range f.chapters {
			for _, edge := range []int64{chapter.StartMs, chapter.EndMs} {
				if at >= edge-winMs && at <= edge+winMs {
					level = -60
				}
			}
		}
		levels = append(levels, level)
	}
	return levels, nil
}

type wholeSpotVision struct{}

func (wholeSpotVision) AskAboutImages(context.Context, string, [][]byte) (llm.Response, error) {
	return llm.Response{Content: `{"role":"commercial","whole":"one"}`}, nil
}

// unattendedReel is one fetched reel on an install that splits without a person.
type unattendedReel struct {
	store records.Combined
	tools *wholeSpotTools
	start func() *filler.Pipeline
	now   time.Time
}

func newUnattendedReel(t *testing.T) *unattendedReel {
	t.Helper()
	ctx := context.Background()
	_, st := newSplitAdapter(t, events.NewBus(), false)
	reel := &unattendedReel{store: st, now: time.Now().UTC()}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(compPath)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, compPath), []byte("compilation"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.SetClipComposite(ctx, compHash, true, reel.now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.HoldClips(ctx, []string{compPath}, reel.now); err != nil {
		t.Fatal(err)
	}
	reel.tools = &wholeSpotTools{splitFakeTools: splitFakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 30_000, Title: "Burger Barn"},
		{StartMs: 30_000, EndMs: 61_000, Title: "Brickle"},
	}}}
	clock := func() time.Time { return reel.now }
	floor := func() time.Duration { return 10 * time.Second }
	splitter := splitjob.NewSplitter(storeadapter.NewSplit(st, nil).Ports(), reel.tools, nil, dir, floor,
		func() string { return "sp-unattended" }, clock, nil)
	// A new pipeline is a new process: what it retries at start is decided once per pipeline.
	reel.start = func() *filler.Pipeline {
		rung := splitstage.New(splitter, storeadapter.NewSplit(st, nil)).
			WithAutoConfirm(splitjob.AutoSplitPolicy{Enabled: func() bool { return true }}, floor).
			WithSegmentVision(&splitstage.SegmentVision{
				Tools: reel.tools, Loudness: reel.tools, Provider: wholeSpotVision{}, ClipDir: dir,
			})
		return filler.NewPipeline(st, storeadapter.NewPipelineClips(st), []filler.Stage{rung}, filler.Budget{}, nil, clock, nil)
	}
	return reel
}

// settle runs passes, far enough apart that no retry is still waiting, until the reel is complete.
func (r *unattendedReel) settle(t *testing.T, p *filler.Pipeline) pipelinestate.ClipPipeline {
	t.Helper()
	ctx := context.Background()
	for range 12 {
		if _, err := p.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
		row, found, err := r.store.GetClipPipeline(ctx, compHash)
		if err != nil || !found {
			t.Fatalf("reel pipeline row: found=%v err=%v", found, err)
		}
		if row.Disposition == pipelinestate.DispositionComplete {
			return row
		}
		r.now = r.now.Add(24 * time.Hour)
	}
	t.Fatal("the reel never settled")
	return pipelinestate.ClipPipeline{}
}

func (r *unattendedReel) pieces(t *testing.T) int {
	t.Helper()
	pieces, err := r.store.ListClips(context.Background(), clipstore.ClipFilter{ParentHash: compHash, IncludeHeld: true})
	if err != nil {
		t.Fatal(err)
	}
	return len(pieces)
}

func (r *unattendedReel) proposals(t *testing.T) int {
	t.Helper()
	proposals, err := r.store.ListSplitProposals(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(proposals)
}

func TestUnattendedSplit_CutsAReelWhileItsOwnRowIsRunning(t *testing.T) {
	t.Parallel()
	reel := newUnattendedReel(t)

	row := reel.settle(t, reel.start())

	if got := reel.pieces(t); got != 2 {
		t.Fatalf("the reel left %d pieces, want its 2 spots; ladder: %+v", got, row.Stages)
	}
	if got := reel.proposals(t); got != 0 {
		t.Errorf("%d proposals left behind by a finished cut, want none", got)
	}
	parent, err := reel.store.GetClip(context.Background(), compHash)
	if err != nil || parent.Held || !parent.IsComposite {
		t.Errorf("cut reel = held %v composite %v err %v, want a released composite", parent.Held, parent.IsComposite, err)
	}
}

func TestUnattendedSplit_RetriesAReelItGaveUpOnAtTheNextStart(t *testing.T) {
	t.Parallel()
	reel := newUnattendedReel(t)
	reel.tools.cutErr = errors.New("the cutter is broken")
	running := reel.start()
	reel.settle(t, running)
	if got := reel.pieces(t); got != 0 {
		t.Fatalf("precondition: a broken cutter left %d pieces", got)
	}
	if got := reel.proposals(t); got != 1 {
		t.Fatalf("precondition: a reel given up on keeps its proposal, got %d", got)
	}

	reel.tools.cutErr = nil
	reel.settle(t, running)
	if got := reel.pieces(t); got != 0 {
		t.Fatalf("the same process cut a reel it had given up on (%d pieces); retries are once per start", got)
	}

	// The restarted process takes the reel back in its first pass, so the row is running again
	// before it settles: a pass that ends complete at once has cut it.
	row := reel.settle(t, reel.start())
	if got := reel.pieces(t); got != 2 {
		t.Fatalf("after a restart the reel left %d pieces, want 2; ladder: %+v", got, row.Stages)
	}

	// A reel that was cut is not a reel that was given up on.
	reel.settle(t, reel.start())
	if got := reel.pieces(t); got != 2 {
		t.Fatalf("another restart left %d pieces, want the same 2", got)
	}
}
