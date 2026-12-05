package splitjob_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

func TestConfirm_DurableFailureCannotExposeAnAirablePartialGeneration(t *testing.T) {
	for _, operation := range []string{"catalog", "tag", "enrollment", "composite", "pipeline filing", "generation", "parent filing", "proposal", "partial proposal"} {
		t.Run(operation, func(t *testing.T) {
			base := newSplitMemStore()
			drop := t.TempDir()
			parentFull := filepath.Join(drop, "parent.mp4")
			if err := os.WriteFile(parentFull, []byte("honest parent bytes"), 0o600); err != nil {
				t.Fatal(err)
			}
			parentHash, err := asset.ClipID(parentFull)
			if err != nil {
				t.Fatal(err)
			}
			base.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
				Hash: parentHash, Path: "parent.mp4", Name: "Parent", DurationMs: 60_000, Held: true,
			}}
			failOn := 1
			if operation == "catalog" || operation == "tag" || operation == "enrollment" {
				failOn = 2
			}
			store := &failingSplitStore{splitMemStore: base, operation: operation, failOn: failOn}
			tools := &fakeTools{chapters: []tools.Chapter{
				{StartMs: 0, EndMs: 30_000, Title: "First"},
				{StartMs: 30_000, EndMs: 60_000, Title: "Second"},
			}}
			sp := splitjob.NewSplitter(portsOf(store), tools, nil, drop, func() time.Duration { return 0 },
				func() string { return "generation-failure" }, time.Now, discardLog())
			proposal, err := sp.Propose(context.Background(), parentHash)
			if err != nil {
				t.Fatal(err)
			}
			segments := append([]split.Segment(nil), proposal.Segments...)
			for i := range segments {
				segments[i].Tags = []string{"toys"}
			}

			var confirmErr error
			if operation == "partial proposal" {
				_, confirmErr = sp.ConfirmSome(context.Background(), proposal.ID, segments[:1], segments[1:])
			} else {
				_, confirmErr = sp.Confirm(context.Background(), proposal.ID, segments)
			}
			if confirmErr == nil {
				t.Fatalf("Confirm succeeded despite injected %s failure", operation)
			}
			if operation == "partial proposal" {
				for hash, pipeline := range base.pipelines {
					if hash != parentHash && pipeline.Disposition == pipelinestate.DispositionRunning {
						t.Fatalf("failed partial confirmation left child %s runnable: %+v", hash, pipeline)
					}
				}
			}
			if _, statErr := os.Stat(parentFull); statErr != nil {
				t.Fatalf("parent source was lost: %v", statErr)
			}
			scanStore := newMemStore()
			syncer := filler.NewSyncer(realScanSource{dir: drop}, scanStore, testLayout(drop), time.Now, discardLog())
			if _, err := syncer.Sync(context.Background()); err != nil {
				t.Fatal(err)
			}
			for hash, clip := range scanStore.clips {
				if hash != parentHash {
					t.Fatalf("%s failure left a scan-visible partial child %+v", operation, clip)
				}
			}
		})
	}
}

func TestConfirm_ConcurrentSyncDuringGenerationFailureSeesOnlyBoundHeldChildrenThenRollback(t *testing.T) {
	base := newSplitMemStore()
	store := &blockingGenerationStore{
		splitMemStore: base,
		reached:       make(chan struct{}),
		release:       make(chan struct{}),
	}
	drop := t.TempDir()
	parentFull := filepath.Join(drop, "parent.mp4")
	if err := os.WriteFile(parentFull, []byte("honest parent bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentHash, err := asset.ClipID(parentFull)
	if err != nil {
		t.Fatal(err)
	}
	base.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
		Hash: parentHash, Path: "parent.mp4", Name: "Parent", DurationMs: 60_000, Held: true,
	}}
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 30_000, Title: "First"},
		{StartMs: 30_000, EndMs: 60_000, Title: "Second"},
	}}
	sp := splitjob.NewSplitter(portsOf(store), tools, nil, drop, func() time.Duration { return 0 },
		func() string { return "concurrent-generation-failure" }, time.Now, discardLog())
	proposal, err := sp.Propose(context.Background(), parentHash)
	if err != nil {
		t.Fatal(err)
	}

	confirmDone := make(chan error, 1)
	go func() {
		_, confirmErr := sp.Confirm(context.Background(), proposal.ID, proposal.Segments)
		confirmDone <- confirmErr
	}()
	<-store.reached
	released := false
	defer func() {
		if !released {
			close(store.release)
		}
	}()

	scanStore := newMemStore()
	syncer := filler.NewSyncer(realScanSource{dir: drop}, scanStore, testLayout(drop), time.Now, discardLog())
	if _, err := syncer.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	children := 0
	for hash, clip := range scanStore.clips {
		if hash == parentHash {
			continue
		}
		children++
		if clip.ParentHash != parentHash || !clip.Held {
			t.Fatalf("concurrent Sync observed unbound or airable pre-selection child: %+v", clip)
		}
	}
	if children != 2 {
		t.Fatalf("concurrent Sync observed %d bound held children, want 2", children)
	}
	close(store.release)
	released = true
	if err := <-confirmDone; err == nil {
		t.Fatal("Confirm succeeded despite generation failure")
	}
	if _, err := syncer.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	for hash, clip := range scanStore.clips {
		if hash != parentHash {
			t.Fatalf("failed generation left replacement media scan-visible after rollback: %+v", clip)
		}
	}
}

func TestConfirm_LaterCutFailurePublishesNoGeneration(t *testing.T) {
	base := newSplitMemStore()
	drop := t.TempDir()
	parentFull := filepath.Join(drop, "parent.mp4")
	if err := os.WriteFile(parentFull, []byte("honest parent bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentHash, err := asset.ClipID(parentFull)
	if err != nil {
		t.Fatal(err)
	}
	base.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
		Hash: parentHash, Path: "parent.mp4", Name: "Parent", DurationMs: 60_000, Held: true,
	}}
	cuts := 0
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 30_000, Title: "First"},
		{StartMs: 30_000, EndMs: 60_000, Title: "Second"},
	}}
	tools.cutFn = func(_ string, start, end int64, out string) error {
		cuts++
		if cuts == 2 {
			return errors.New("later cut failed")
		}
		return os.WriteFile(out, []byte(fmt.Sprintf("cut %d-%d", start, end)), 0o600)
	}
	sp := newSplitter(base, tools, nil, drop)
	proposal, err := sp.Propose(context.Background(), parentHash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.Confirm(context.Background(), proposal.ID, proposal.Segments); err == nil {
		t.Fatal("Confirm succeeded despite later cut failure")
	}
	scanStore := newMemStore()
	if _, err := filler.NewSyncer(realScanSource{dir: drop}, scanStore, testLayout(drop), time.Now, discardLog()).Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(scanStore.clips) != 1 {
		t.Fatalf("later cut failure exposed a partial generation: %+v", scanStore.clips)
	}
}

func TestConfirm_MediaDeleteFailureRetainsOwnerLineageAndRebuildsHeld(t *testing.T) {
	ctx := context.Background()
	base := newSplitMemStore()
	drop := t.TempDir()
	parentFull := filepath.Join(drop, "parent.mp4")
	if err := os.WriteFile(parentFull, []byte("honest parent bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentHash, err := asset.ClipID(parentFull)
	if err != nil {
		t.Fatal(err)
	}
	base.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
		Hash: parentHash, Path: "parent.mp4", Name: "Parent", DurationMs: 30_000, Held: true,
	}}
	stageParentForSplitReview(base, parentHash)
	proposal := splitjob.SplitProposal{
		ID: "delete-denied", ClipHash: parentHash, CreatedAt: time.Now(),
		Segments: []split.Segment{{StartMs: 0, EndMs: 30_000, Name: "one"}},
	}
	if err := base.UpsertSplitProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	expectedBody := []byte("cut 0-30000")
	expected := filepath.Join(t.TempDir(), "expected.mp4")
	if err := os.WriteFile(expected, expectedBody, 0o600); err != nil {
		t.Fatal(err)
	}
	childHash, err := asset.ClipID(expected)
	if err != nil {
		t.Fatal(err)
	}
	childFull, err := cliplibrary.ClipPath(drop, childHash, ".mp4")
	if err != nil {
		t.Fatal(err)
	}
	store := &failingSplitStore{splitMemStore: base, operation: "generation"}
	store.before = func(operation string) error {
		if operation != "generation" {
			return nil
		}
		if err := os.Remove(childFull); err != nil {
			return err
		}
		if err := os.Mkdir(childFull, 0o700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(childFull, "open-handle"), []byte("delete denied"), 0o600)
	}
	sp := splitjob.NewSplitter(portsOf(store), &fakeTools{}, nil, drop, func() time.Duration { return 0 },
		func() string { return "delete-owner" }, time.Now, discardLog())
	if _, err := sp.Confirm(ctx, proposal.ID, proposal.Segments); err == nil {
		t.Fatal("Confirm succeeded despite generation failure")
	}
	tags, state := asset.ReadSidecarTagsState(childFull)
	if state != asset.SidecarValid || tags.ConditioningLineage == nil || tags.SplitPublicationToken != "delete-owner" {
		t.Fatalf("delete-denied rollback lost quarantine evidence: state=%v tags=%+v", state, tags)
	}

	// Model the Windows handle being released: the same surviving media bytes become readable
	// again, and the retained sidecar must reconstruct them as a held child rather than ordinary.
	if err := os.Remove(filepath.Join(childFull, "open-handle")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(childFull); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(childFull, expectedBody, 0o600); err != nil {
		t.Fatal(err)
	}
	rebuilt := newMemStore()
	if _, err := filler.NewSyncer(realScanSource{dir: drop}, rebuilt, testLayout(drop), time.Now, discardLog()).Sync(ctx); err != nil {
		t.Fatal(err)
	}
	child, found := rebuilt.clips[childHash]
	if !found || !child.Held || child.ParentHash != parentHash {
		t.Fatalf("delete-denied survivor rebuilt as airable or ordinary: %+v, found=%v", child, found)
	}
}

func TestConfirm_ReSplitReplacesOldChildrenOnlyWhenComplete(t *testing.T) {
	st := newSplitMemStore()
	parentHash := seedCompilation(st, "comps/resplit.mp4", 60_000)
	drop := t.TempDir()
	if err := os.MkdirAll(filepath.Join(drop, "comps"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(drop, "comps", "resplit.mp4"), []byte("reel"), 0o644); err != nil {
		t.Fatal(err)
	}
	parentHash = bindCompilationIdentity(t, st, parentHash, filepath.Join(drop, "comps", "resplit.mp4"))
	stageParentForSplitReview(st, parentHash)
	sp := newSplitter(st, &fakeTools{}, nil, drop)

	oldProposal := splitjob.SplitProposal{
		ID: "old", ClipHash: parentHash, CreatedAt: time.Now(),
		Segments: []split.Segment{
			{StartMs: 0, EndMs: 30_000, Name: "old one"},
			{StartMs: 30_000, EndMs: 60_000, Name: "old two"},
		},
	}
	if err := st.UpsertSplitProposal(context.Background(), oldProposal); err != nil {
		t.Fatal(err)
	}
	oldHashes, err := sp.Confirm(context.Background(), oldProposal.ID, oldProposal.Segments)
	if err != nil {
		t.Fatal(err)
	}

	newProposal := splitjob.SplitProposal{
		ID: "new", ClipHash: parentHash, CreatedAt: time.Now().Add(time.Second), ArtworkPrepared: true,
		Segments: []split.Segment{
			{StartMs: 0, EndMs: 20_000, Name: "new one", ArtworkChecked: true, ArtworkImageHash: "image-one"},
			{StartMs: 20_000, EndMs: 40_000, Name: "new two", ArtworkChecked: true, ArtworkImageHash: "image-two"},
			{StartMs: 40_000, EndMs: 60_000, Name: "new three", ArtworkChecked: true, ArtworkImageHash: "image-three"},
		},
	}
	if err := st.UpsertSplitProposal(context.Background(), newProposal); err != nil {
		t.Fatal(err)
	}
	parent := st.clips[parentHash]
	parent.Held = true
	st.clips[parentHash] = parent
	stageParentForSplitReview(st, parentHash)
	hold := append([]split.Segment(nil), newProposal.Segments[1:]...)
	for i := range hold {
		hold[i].ArtworkChecked = false
		hold[i].ArtworkImageHash = ""
	}
	// Simulate one operator-adjusted interval beside one untouched interval. The wire never carries
	// artwork fields, so exact evidence must be rebound while changed evidence is invalidated.
	hold[1].StartMs = 41_000
	first, err := sp.ConfirmSome(context.Background(), newProposal.ID, newProposal.Segments[:1], hold)
	if err != nil {
		t.Fatal(err)
	}
	for _, hash := range first {
		pipeline, found := st.pipelines[hash]
		if !found || pipeline.Disposition != pipelinestate.DispositionRunning {
			t.Fatalf("committed partial child pipeline %s = %+v, found=%v; want running", hash, pipeline, found)
		}
	}
	if len(first) != 1 || st.clips[first[0]].RemovedAt.IsZero() {
		t.Fatalf("partial re-split child = %v / %+v, want a tombstone until the generation is complete", first, st.clips[first[0]])
	}
	if !st.clips[parentHash].Held {
		t.Error("partial confirmation filed the parent before its proposal was resolved")
	}
	for _, hash := range oldHashes {
		if !st.clips[hash].RemovedAt.IsZero() {
			t.Errorf("old generation %s retired before the replacement was complete", hash)
		}
	}
	persisted := st.proposals[newProposal.ID]
	if len(persisted.Spawned) != 1 || persisted.Spawned[0] != first[0] {
		t.Fatalf("proposal spawned state = %v, want first partial child", persisted.Spawned)
	}
	if persisted.ArtworkPrepared || persisted.Segments[0].ArtworkImageHash != "image-two" || !persisted.Segments[0].ArtworkChecked {
		t.Fatalf("exact held segment artwork was not preserved: prepared=%v segments=%+v", persisted.ArtworkPrepared, persisted.Segments)
	}
	if persisted.Segments[1].ArtworkImageHash != "" || persisted.Segments[1].ArtworkChecked {
		t.Fatalf("edited held segment kept stale artwork: %+v", persisted.Segments[1])
	}

	last, err := sp.Confirm(context.Background(), newProposal.ID, persisted.Segments)
	if err != nil {
		t.Fatal(err)
	}
	for _, hash := range oldHashes {
		if st.clips[hash].RemovedAt.IsZero() {
			t.Errorf("superseded old child %s remained airable after final confirm", hash)
		}
	}
	for _, hash := range append(first, last...) {
		if !st.clips[hash].RemovedAt.IsZero() {
			t.Errorf("replacement child %s stayed tombstoned after final confirm", hash)
		}
	}
	if _, ok := st.proposals[newProposal.ID]; ok {
		t.Error("completed re-split proposal survived final confirm")
	}
	if st.clips[parentHash].Held {
		t.Error("final re-split confirmation left the parent held")
	}
}

func TestConfirm_ReSplitFailureKeepsTheSelectedGenerationAndPublishesNoReplacement(t *testing.T) {
	for _, tc := range []struct {
		name             string
		operation        string
		failOn           int
		publicationIndex int
	}{
		{name: "second child catalog write", operation: "catalog", failOn: 2, publicationIndex: -1},
		{name: "second child tag write", operation: "tag", failOn: 2, publicationIndex: -1},
		{name: "second child pipeline enrollment", operation: "enrollment", failOn: 2, publicationIndex: -1},
		{name: "parent composite transition inside atomic completion", operation: "composite", publicationIndex: -1},
		{name: "parent pipeline filing inside atomic completion", operation: "pipeline filing", publicationIndex: -1},
		{name: "parent filing inside atomic completion", operation: "parent filing", publicationIndex: -1},
		{name: "proposal deletion inside atomic completion", operation: "proposal", publicationIndex: -1},
		{name: "first media publication", publicationIndex: 0},
		{name: "second media publication", publicationIndex: 1},
		{name: "final generation selection", operation: "generation", publicationIndex: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			base := newSplitMemStore()
			drop := t.TempDir()
			parentFull := filepath.Join(drop, "parent.mp4")
			if err := os.WriteFile(parentFull, []byte("retained compilation bytes"), 0o600); err != nil {
				t.Fatal(err)
			}
			parentHash, err := asset.ClipID(parentFull)
			if err != nil {
				t.Fatal(err)
			}
			base.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
				Hash: parentHash, Path: "parent.mp4", Name: "Parent", DurationMs: 60_000, Held: true,
			}}
			stageParentForSplitReview(base, parentHash)
			sp := newSplitter(base, &fakeTools{}, nil, drop)
			oldProposal := splitjob.SplitProposal{ID: "old", ClipHash: parentHash, CreatedAt: time.Now(), Segments: []split.Segment{
				{StartMs: 0, EndMs: 30_000, Name: "old one"},
				{StartMs: 30_000, EndMs: 60_000, Name: "old two"},
			}}
			if err := base.UpsertSplitProposal(ctx, oldProposal); err != nil {
				t.Fatal(err)
			}
			oldHashes, err := sp.Confirm(ctx, oldProposal.ID, oldProposal.Segments)
			if err != nil {
				t.Fatal(err)
			}

			newSegments := []split.Segment{
				{StartMs: 0, EndMs: 20_000, Name: "new one", Tags: []string{"toys"}},
				{StartMs: 20_000, EndMs: 60_000, Name: "new two", Tags: []string{"toys"}},
			}
			newProposal := splitjob.SplitProposal{ID: "new", ClipHash: parentHash, CreatedAt: time.Now().Add(time.Second), Segments: newSegments}
			if err := base.UpsertSplitProposal(ctx, newProposal); err != nil {
				t.Fatal(err)
			}
			parent := base.clips[parentHash]
			parent.Held = true
			base.clips[parentHash] = parent
			parentPipeline := pipelinestate.ClipPipeline{
				ClipHash: parentHash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
				Disposition: pipelinestate.DispositionReview, NextRun: time.Now().Add(time.Hour),
				EnrolledAt: time.Now().Add(-time.Hour), UpdatedAt: time.Now().Add(-time.Minute),
			}
			base.pipelines[parentHash] = parentPipeline

			newHashes := make([]string, 0, len(newSegments))
			newPaths := make([]string, 0, len(newSegments))
			for _, segment := range newSegments {
				expected := filepath.Join(t.TempDir(), "expected.mp4")
				if err := os.WriteFile(expected, []byte(fmt.Sprintf("cut %d-%d", segment.StartMs, segment.EndMs)), 0o600); err != nil {
					t.Fatal(err)
				}
				hash, err := asset.ClipID(expected)
				if err != nil {
					t.Fatal(err)
				}
				full, err := cliplibrary.ClipPath(drop, hash, ".mp4")
				if err != nil {
					t.Fatal(err)
				}
				newHashes = append(newHashes, hash)
				newPaths = append(newPaths, full)
			}

			failing := &failingSplitStore{splitMemStore: base, operation: tc.operation, failOn: tc.failOn}
			if tc.publicationIndex >= 0 {
				if err := os.MkdirAll(filepath.Dir(newPaths[tc.publicationIndex]), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(newPaths[tc.publicationIndex], 0o700); err != nil {
					t.Fatal(err)
				}
			}
			sp = newSplitter(failing, &fakeTools{}, nil, drop)
			if _, err := sp.Confirm(ctx, newProposal.ID, newSegments); err == nil {
				t.Fatalf("Confirm succeeded despite injected %s failure", tc.name)
			}
			if got, err := base.GetSplitProposal(ctx, newProposal.ID); err != nil || !reflect.DeepEqual(got, newProposal) {
				t.Errorf("failed confirmation consumed or changed proposal: got %+v, err %v, want %+v", got, err, newProposal)
			}
			if got := base.clips[parentHash]; got.Held != true || got.IsComposite != true {
				// This is a re-split, so the retained parent was already composite before this attempt.
				t.Errorf("failed confirmation changed retained parent state: %+v", got)
			}
			if got := base.pipelines[parentHash]; !reflect.DeepEqual(got, parentPipeline) {
				t.Errorf("failed confirmation changed parent pipeline: got %+v, want %+v", got, parentPipeline)
			}

			for _, hash := range oldHashes {
				if !base.clips[hash].RemovedAt.IsZero() {
					t.Errorf("selected old child %s was retired", hash)
				}
			}
			for _, hash := range newHashes {
				if child, found := base.clips[hash]; found && child.RemovedAt.IsZero() {
					t.Errorf("replacement child %s became selected: %+v", hash, child)
				}
				if pipeline, found := base.pipelines[hash]; found && pipeline.Disposition == pipelinestate.DispositionRunning {
					t.Errorf("replacement child %s retained runnable pipeline after rollback: %+v", hash, pipeline)
				}
			}
			scanStore := newMemStore()
			if _, err := filler.NewSyncer(realScanSource{dir: drop}, scanStore, testLayout(drop), time.Now, discardLog()).Sync(ctx); err != nil {
				t.Fatal(err)
			}
			for _, hash := range newHashes {
				if child, found := scanStore.clips[hash]; found {
					t.Errorf("replacement media remained scan-visible: %+v", child)
				}
			}
		})
	}
}

type cancelAfterErrChecks struct {
	context.Context
	cancel  context.CancelFunc
	checks  int
	trigger int
}

func (c *cancelAfterErrChecks) Err() error {
	c.checks++
	if c.checks == c.trigger {
		c.cancel()
		return nil
	}
	return c.Context.Err()
}

func TestConfirm_CancellationAfterFinalExactComparisonPublishesAndWritesNothing(t *testing.T) {
	base := newSplitMemStore()
	drop := t.TempDir()
	parentFull := filepath.Join(drop, "parent.mp4")
	if err := os.WriteFile(parentFull, []byte("retained compilation bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentHash, err := asset.ClipID(parentFull)
	if err != nil {
		t.Fatal(err)
	}
	base.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
		Hash: parentHash, Path: "parent.mp4", Name: "Parent", DurationMs: 30_000, Held: true,
	}}
	proposal := splitjob.SplitProposal{ID: "cancel", ClipHash: parentHash, CreatedAt: time.Now(), Segments: []split.Segment{
		{StartMs: 0, EndMs: 30_000, Name: "child"},
	}}
	if err := base.UpsertSplitProposal(context.Background(), proposal); err != nil {
		t.Fatal(err)
	}
	counting := &failingSplitStore{splitMemStore: base}
	inner, cancel := context.WithCancel(context.Background())
	// Each complete-byte comparison checks before its one small-file read and again after the
	// loop. Trigger on the final comparison's post-loop check: initial pre/post are 1/2 and final
	// pre/post are 3/4. The next sidecar-preparation check must observe the real cancellation.
	ctx := &cancelAfterErrChecks{Context: inner, cancel: cancel, trigger: 4}
	_, err = newSplitter(counting, &fakeTools{}, nil, drop).Confirm(ctx, proposal.ID, proposal.Segments)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Confirm error = %v, want context cancellation", err)
	}
	for _, operation := range []string{"catalog", "tag", "enrollment", "composite", "generation", "parent filing", "proposal"} {
		if counting.calls[operation] != 0 {
			t.Errorf("%s writes after cancellation = %d, want zero", operation, counting.calls[operation])
		}
	}
	if _, err := base.GetSplitProposal(context.Background(), proposal.ID); err != nil {
		t.Fatalf("proposal consumed after cancellation: %v", err)
	}
	expected := filepath.Join(t.TempDir(), "expected.mp4")
	if err := os.WriteFile(expected, []byte("cut 0-30000"), 0o600); err != nil {
		t.Fatal(err)
	}
	childHash, err := asset.ClipID(expected)
	if err != nil {
		t.Fatal(err)
	}
	child, err := cliplibrary.ClipPath(drop, childHash, ".mp4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(child); !os.IsNotExist(err) {
		t.Fatalf("child media published after cancellation: %v", err)
	}
	if _, err := os.Stat(tools.SidecarPathFor(child)); !os.IsNotExist(err) {
		t.Fatalf("child sidecar published after cancellation: %v", err)
	}
}

func TestConfirm_StaleRollbackCannotDeleteRecoveredWinnersMedia(t *testing.T) {
	ctx := context.Background()
	base := newSplitMemStore()
	store := &recoveringClaimStore{
		splitMemStore: base, firstAtPublication: make(chan struct{}), releaseFirst: make(chan struct{}),
	}
	drop := t.TempDir()
	parentFull := filepath.Join(drop, "parent.mp4")
	if err := os.WriteFile(parentFull, []byte("retained compilation bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentHash, err := asset.ClipID(parentFull)
	if err != nil {
		t.Fatal(err)
	}
	base.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
		Hash: parentHash, Path: "parent.mp4", Name: "Parent", DurationMs: 30_000, Held: true,
	}}
	stageParentForSplitReview(base, parentHash)
	proposal := splitjob.SplitProposal{
		ID: "proposal-recovery", ClipHash: parentHash, CreatedAt: time.Now(),
		Segments: []split.Segment{{StartMs: 0, EndMs: 30_000, Name: "one"}},
	}
	if err := base.UpsertSplitProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	first := splitjob.NewSplitter(portsOf(store), &fakeTools{}, nil, drop,
		func() time.Duration { return 10 * time.Second }, func() string { return "owner-a" }, time.Now, nil)
	second := splitjob.NewSplitter(portsOf(store), &fakeTools{}, nil, drop,
		func() time.Duration { return 10 * time.Second }, func() string { return "owner-b" }, time.Now, nil)

	firstErr := make(chan error, 1)
	go func() {
		_, err := first.Confirm(ctx, proposal.ID, proposal.Segments)
		firstErr <- err
	}()
	select {
	case <-store.firstAtPublication:
	case <-time.After(5 * time.Second):
		t.Fatal("first confirmer did not reach the pre-publication fence")
	}
	store.recover.Store(true)
	winner, err := second.Confirm(ctx, proposal.ID, proposal.Segments)
	if err != nil || len(winner) != 1 {
		t.Fatalf("recovered confirmer = %v, %v", winner, err)
	}
	final, err := cliplibrary.ClipPath(drop, winner[0], ".mp4")
	if err != nil {
		t.Fatal(err)
	}
	close(store.releaseFirst)
	if err := <-firstErr; !errors.Is(err, splitjob.ErrProposalClaimed) && !errors.Is(err, splitjob.ErrProposalGone) {
		t.Fatalf("stale confirmer = %v, want fenced error", err)
	}
	if _, err := os.Stat(final); err != nil {
		t.Fatalf("stale rollback removed recovered winner media: %v", err)
	}
	if tags, ok := asset.ReadSidecarTags(final); !ok || tags.ConditioningLineage == nil || tags.ConditioningLineage.ChildHash != winner[0] {
		t.Fatalf("winner sidecar was removed or changed: %+v, ok=%v", tags, ok)
	}
}

// Confirm REJECTS a gutted compilation and overlapping cuts (§10 — the write
// path is where the review gate's teeth are).
func TestConfirm_ValidatesTheEdit(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/1987.mp4", 61_000)
	tools := &fakeTools{}
	sp := newSplitter(st, tools, nil, t.TempDir())
	if _, err := sp.Propose(context.Background(), hash); err != nil {
		t.Fatal(err)
	}
	var propID string
	for id := range st.proposals {
		propID = id
	}

	if _, err := sp.Confirm(context.Background(), propID, nil); err == nil {
		t.Error("zero-segment confirm accepted — the compilation would be gutted")
	}
	overlap := []split.Segment{
		{StartMs: 0, EndMs: 31000, Name: "a"},
		{StartMs: 30000, EndMs: 61000, Name: "b"},
	}
	if _, err := sp.Confirm(context.Background(), propID, overlap); err == nil {
		t.Error("overlapping confirm accepted")
	}
	// Nothing was written on the failures.
	if len(st.clips) != 1 || len(tools.cutCalls) != 0 {
		t.Errorf("a rejected confirm still wrote: clips=%+v cuts=%v", st.clips, tools.cutCalls)
	}
}
