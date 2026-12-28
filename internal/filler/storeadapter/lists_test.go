package storeadapter_test

import (
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/filler/storeadapter"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/testkit"
)

// catalogStore holds one playable, one held, one removed and one composite clip.
func catalogStore(t *testing.T) records.Combined {
	t.Helper()
	st := testkit.MigratedSQLiteStore(t)
	for _, name := range []string{"ready", "held", "removed", "reel"} {
		clip := clipstore.Clip{Clip: clips.Clip{Hash: name, Path: name + ".mp4", Name: name, Role: clips.Commercial, DurationMs: 30_000}}
		if err := st.UpsertClip(t.Context(), clip); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.HoldClips(t.Context(), []string{"held.mp4"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetClipsRemoved(t.Context(), []string{"removed.mp4"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SetClipComposite(t.Context(), "reel", true, time.Now()); err != nil {
		t.Fatal(err)
	}
	return st
}

func hashes(t *testing.T, rows []clipstore.Clip, err error) []string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, row := range rows {
		out = append(out, row.Hash)
	}
	slices.Sort(out)
	return out
}

func sorted(paths []string, err error) []string {
	if err != nil {
		return []string{err.Error()}
	}
	slices.Sort(paths)
	return paths
}

func TestWorkListsTakeHeldClipsOnRequestAndNeverRemovedOnes(t *testing.T) {
	st := catalogStore(t)
	for name, list := range map[string]func(contextT, filler.ClipQuery) ([]clipstore.Clip, error){
		"airing":     storeadapter.NewAiringClips(st).ListClips,
		"language":   storeadapter.NewLanguage(st).ListClips,
		"transcribe": storeadapter.NewTranscribe(st).ListClips,
		"vision":     storeadapter.NewVision(st).ListClips,
	} {
		rows, err := list(t.Context(), filler.ClipQuery{IncludeHeld: true})
		if got := hashes(t, rows, err); !slices.Equal(got, []string{"held", "ready"}) {
			t.Errorf("%s with held = %v", name, got)
		}
		rows, err = list(t.Context(), filler.ClipQuery{})
		if got := hashes(t, rows, err); !slices.Equal(got, []string{"ready"}) {
			t.Errorf("%s default = %v", name, got)
		}
	}
}

func TestUpkeepReadsTheFileEachWaitingSplitIsCutFrom(t *testing.T) {
	st := catalogStore(t)
	for id, source := range map[string]string{"resolved": "evidence/reel.mp4", "unresolved": ""} {
		if err := st.UpsertSplitProposal(t.Context(), splitjob.SplitProposal{
			ID: id, ClipHash: "clip-" + id, CreatedAt: time.Now().UTC(), Source: split.SourceAsset{Path: source},
		}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := storeadapter.NewUpkeep(st).ListSplitSources(t.Context())
	if err != nil || !slices.Equal(got, []string{"evidence/reel.mp4"}) {
		t.Errorf("split sources = %v, %v; want the one resolved source", got, err)
	}
}

func TestAbsentClipIsNotFoundRatherThanAnError(t *testing.T) {
	st := catalogStore(t)
	for name, get := range map[string]func(contextT, string) (clipstore.Clip, bool, error){
		"sync":     storeadapter.NewSync(st).GetClip,
		"pipeline": storeadapter.NewPipelineClips(st).GetClip,
		"defects":  storeadapter.NewDefects(st).GetClip,
		"upkeep":   storeadapter.NewUpkeep(st).GetClip,
	} {
		if _, found, err := get(t.Context(), "absent"); found || err != nil {
			t.Errorf("%s absent: found=%v err=%v", name, found, err)
		}
		if clip, found, err := get(t.Context(), "ready"); !found || err != nil || clip.Hash != "ready" {
			t.Errorf("%s present: clip=%q found=%v err=%v", name, clip.Hash, found, err)
		}
	}
}

func TestCatalogViewsDifferInWhatTheyCount(t *testing.T) {
	st := catalogStore(t)
	ctx := t.Context()
	every := []string{"held.mp4", "ready.mp4", "reel.mp4", "removed.mp4"}
	if got := sorted(storeadapter.NewDefects(st).ListClipPaths(ctx)); !slices.Equal(got, every) {
		t.Errorf("defect paths = %v", got)
	}
	if got := sorted(storeadapter.NewUpkeep(st).ListClipPaths(ctx)); !slices.Equal(got, every) {
		t.Errorf("upkeep paths = %v", got)
	}
	// The held clip counts toward the catalog limit beside the one on air. The removed one does not, or
	// a library whose ads turn over would fill up with ads it let go.
	if got, err := storeadapter.NewFetch(st, nil, nil).CatalogSize(ctx); err != nil || got != 2 {
		t.Errorf("catalog size = %d, %v; want 2", got, err)
	}
	ready, err := storeadapter.NewUpkeep(st).ListReadyClips(ctx)
	if got := hashes(t, ready, err); !slices.Equal(got, []string{"ready"}) {
		t.Errorf("ready clips = %v", got)
	}
	// A held clip never enters a pod.
	pods, err := storeadapter.NewCatalog(st).AllClips(ctx)
	if err != nil || len(pods) != 1 || pods[0].Hash != "ready" {
		t.Errorf("pod catalog = %+v err=%v", pods, err)
	}
	identities, err := storeadapter.NewIdentity(st).ListIdentityClips(ctx)
	if err != nil || len(identities) != 4 {
		t.Errorf("identity clips = %d err=%v", len(identities), err)
	}
}
