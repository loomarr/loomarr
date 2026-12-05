package splitjob_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/language"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/testkit"
	"github.com/loomarr/loomarr/internal/testkit/mediaassetfixture"
)

// Confirm cuts, catalogs, and consumes — and leaves the compilation behind.
func TestConfirm_WritesReviewedSegments(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/1987.mp4", 91_000)
	drop := t.TempDir()
	if err := os.MkdirAll(filepath.Join(drop, "comps"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(drop, "comps", "1987.mp4")
	if err := os.WriteFile(src, []byte("compilation"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash = bindCompilationIdentity(t, st, hash, src)
	stageParentForSplitReview(st, hash)
	tools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 30_000, Title: "Burger Barn"},
		{StartMs: 30_000, EndMs: 61_000, Title: "Brickle"},
		{StartMs: 61_000, EndMs: 91_000, Title: "Boundary edit"},
	}}
	detector := &spanLanguageDetector{answers: map[[2]int64]string{
		{0, 30_000}:      "en",
		{30_500, 60_500}: language.None,
		{61_000, 91_000}: "en",
	}}
	sp := newSplitter(st, tools, nil, drop).WithSegmentLanguage(splitjob.SegmentLanguagePolicy{
		Detector: detector,
		Want:     func(context.Context) (string, error) { return "en", nil },
		Budget:   func() int { return 10 },
	})
	// ⚠ Capture the proposal id from Propose's return, NOT by ranging st.proposals — Go randomises map
	// order, so if the store ever holds >1 proposal the range picked an arbitrary one and Confirm ran
	// against the wrong id (an intermittent "compilation not marked composite" flake, now fixed
	// deterministically). See [[loomarr-splitjob-test-map-order-flake]].
	prop, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	propID := prop.ID

	// The operator's EDITED list accepts tags but also forges language evidence. Language is detector
	// evidence, not an editable tag: Confirm must bind it back to the persisted exact intervals.
	edited := []split.Segment{
		{StartMs: 0, EndMs: 30000, Name: "Burger Barn", Era: 1987, Audience: clips.Kids, Category: "fast_food", Language: "pl", LanguageChecked: true},
		{StartMs: 30000, EndMs: 61000, Name: "Brickle", Era: 1987, Audience: clips.Kids, Category: "toys", Language: "pl", LanguageChecked: true},
		// Moving the start makes this a different audio span, so even a truthful copied answer must
		// not bypass the child's downstream language check.
		// The operator left this one's era unset, so its guessed era becomes an uncited observation.
		{StartMs: 62000, EndMs: 91000, Name: "Edited boundary", SuggestedEra: 1985, Audience: clips.General, Category: "retail", Language: "en", LanguageChecked: true},
	}
	if _, err := sp.Confirm(context.Background(), propID, edited); err != nil {
		t.Fatal(err)
	}

	if len(tools.cutCalls) != 3 {
		t.Fatalf("cuts = %v", tools.cutCalls)
	}
	// ⚠ V45: the compilation is KEPT and marked a composite (NOT deleted — the reversal of V34). Its
	// row survives, flagged is_composite so pod assembly excludes it, and its file stays for re-split.
	comp, found, _ := st.GetClip(context.Background(), hash)
	if !found {
		t.Fatal("compilation row was deleted on confirm — V45 keeps the parent as a composite")
	}
	if !comp.IsComposite {
		t.Error("compilation survived but was not marked is_composite — it would still be airable")
	}
	if _, err := os.Stat(src); err != nil {
		t.Error("compilation file was removed on confirm — V45 keeps it for re-splitting")
	}
	// …the proposal is consumed…
	if _, err := st.GetSplitProposal(context.Background(), propID); err == nil {
		t.Error("proposal survived confirm")
	}
	// …and the segments are real clips with tags, durations, provenance, AND lineage back to the
	// composite. Skip the kept composite itself when counting segments.
	var segments []clipstore.Clip
	for path, c := range st.clips {
		if c.IsComposite {
			continue // the kept parent, not a segment
		}
		if c.DurationMs <= 0 || c.Role != clips.Commercial || c.License == "" || c.Source != "archive" {
			t.Errorf("clip %s missing duration/kind/provenance: %+v", path, c.Clip)
		}
		if c.ParentHash != comp.Hash {
			t.Errorf("segment %s parent_hash = %q, want the composite's hash %q — lineage is the point of V45", c.Name, c.ParentHash, comp.Hash)
		}
		segments = append(segments, c)
	}
	if len(segments) != 3 {
		t.Fatalf("segments = %+v", segments)
	}
	confirmedNames := make(map[string]bool, len(segments))
	for _, segment := range segments {
		confirmedNames[segment.Name] = true
	}
	for _, want := range []string{"Burger Barn", "Brickle", "Edited boundary"} {
		if !confirmedNames[want] {
			t.Errorf("confirmed child names = %v; missing operator-chosen name %q", confirmedNames, want)
		}
	}
	for _, seg := range segments {
		wantObserved := map[string]int{"Edited boundary": 1985}[seg.Name]
		if st.observedEras[seg.Hash] != wantObserved {
			t.Errorf("segment %q observed era = %d, want %d", seg.Name, st.observedEras[seg.Hash], wantObserved)
		}
		wantLanguage := map[string]string{"Burger Barn": "en", "Brickle": language.None, "Edited boundary": ""}[seg.Name]
		if seg.Language != wantLanguage {
			t.Errorf("confirmed segment %q language = %q, want inherited %q", seg.Name, seg.Language, wantLanguage)
		}
		if len(seg.AssertedTags) != 1 || seg.AssertedTags[0] != seg.Category {
			t.Errorf("confirmed segment %q taxonomy = category %q / asserted %v", seg.Name, seg.Category, seg.AssertedTags)
		}
		tags, ok := asset.ReadSidecarTags(filepath.Join(drop, seg.Path))
		// #1988: a chapter title is the source's and the operator's edit is curated, in the catalog
		// row and beside the bytes, so a rebuild restores both.
		wantSource := map[string]clips.NameSource{
			"Burger Barn": clips.NameFromSource, "Brickle": clips.NameFromSource,
			"Edited boundary": clips.NameFromCurated,
		}[seg.Name]
		if seg.NameSource != wantSource || tags.DisplayName != seg.Name || tags.NameProvenance != string(wantSource) {
			t.Errorf("confirmed segment %q name source = %q, sidecar %q/%q; want %q", seg.Name, seg.NameSource,
				tags.DisplayName, tags.NameProvenance, wantSource)
		}
		if !ok || tags.ConditioningLineage == nil || tags.ConditioningLineage.ChildHash != seg.Hash {
			t.Errorf("confirmed segment %q child identity binding = %+v, ok=%v", seg.Name, tags.ConditioningLineage, ok)
		} else if tags.ConditioningLineage.ParentAssetRole != string(split.SourceLegacyPlayback) ||
			tags.ConditioningLineage.ParentAssetSHA256 != prop.Source.SHA256 {
			t.Errorf("confirmed segment %q parent asset binding = %+v, want role %q digest %q",
				seg.Name, tags.ConditioningLineage, split.SourceLegacyPlayback, prop.Source.SHA256)
		}
	}
	// The cut files exist at cataloged paths (segments only; the composite keeps its own file).
	for _, seg := range segments {
		if _, err := os.Stat(filepath.Join(drop, seg.Path)); err != nil {
			t.Errorf("cataloged segment %s has no file: %v", seg.Path, err)
		}
	}
}

func TestConfirm_RefusesHostCapacityBeforeCreatingSplitStaging(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/full-host.mp4", 60_000)
	drop := t.TempDir()
	materializeSplitSources(st, drop)
	parent := filepath.Join(drop, "comps", "full-host.mp4")
	hash = bindCompilationIdentity(t, st, hash, parent)
	stageParentForSplitReview(st, hash)
	tools := &fakeTools{}
	sp := newSplitter(st, tools, nil, drop)
	proposal, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	governor := storagegovernor.New(mediaassetfixture.CapacityMeter{Measurement: storagegovernor.Measurement{
		ID: "clips", TotalBytes: 64 * storagegovernor.GiB, FreeBytes: 2 * storagegovernor.GiB,
	}}, nil)
	sp.WithStorageGovernor(governor)

	_, err = sp.Confirm(context.Background(), proposal.ID, []split.Segment{{
		StartMs: 0, EndMs: 60_000, Name: "Reviewed clip",
	}})
	if err == nil || !strings.Contains(err.Error(), string(storagegovernor.ReasonHostReserve)) {
		t.Fatalf("Confirm error = %v, want host-reserve refusal", err)
	}
	if len(tools.cutCalls) != 0 {
		t.Fatalf("cut calls = %v, want no media work", tools.cutCalls)
	}
	if _, err := os.Stat(filepath.Join(drop, ".split")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("split staging exists after refusal: %v", err)
	}
	if _, err := st.GetSplitProposal(context.Background(), proposal.ID); err != nil {
		t.Fatalf("proposal was consumed after capacity refusal: %v", err)
	}
}

func TestConfirm_StopsAndPublishesNothingWhenSplitOutputExceedsReservation(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/split-overrun.mp4", 60_000)
	drop := t.TempDir()
	materializeSplitSources(st, drop)
	parent := filepath.Join(drop, "comps", "split-overrun.mp4")
	hash = bindCompilationIdentity(t, st, hash, parent)
	stageParentForSplitReview(st, hash)
	tools := &fakeTools{}
	sp := newSplitter(st, tools, nil, drop)
	proposal, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	budget, ok := storagegovernor.EstimateMedia(storagegovernor.MediaEstimate{
		DeclaredBytes: proposal.Source.Bytes, DurationMS: proposal.Source.DurationMs,
	})
	if !ok {
		t.Fatal("proposal has no split storage estimate")
	}
	tools.cutFn = func(_ string, _, _ int64, out string) error {
		if err := os.WriteFile(out, nil, 0o600); err != nil {
			return err
		}
		return os.Truncate(out, budget.ReservationBytes+1)
	}
	sp.WithStorageGovernor(storagegovernor.New(mediaassetfixture.CapacityMeter{Measurement: storagegovernor.Measurement{
		ID: "clips", TotalBytes: 64 * storagegovernor.GiB, FreeBytes: 60 * storagegovernor.GiB,
	}}, func(storagegovernor.Domain) storagegovernor.Policy {
		return storagegovernor.Policy{SoftBudgetBytes: storagegovernor.GiB}
	}))

	_, err = sp.Confirm(context.Background(), proposal.ID, []split.Segment{{
		StartMs: 0, EndMs: 60_000, Name: "Oversized clip",
	}})
	if err == nil || !strings.Contains(err.Error(), string(storagegovernor.ReasonEstimateUnknown)) {
		t.Fatalf("Confirm error = %v, want estimate ceiling", err)
	}
	if _, err := st.GetSplitProposal(context.Background(), proposal.ID); err != nil {
		t.Fatalf("proposal was consumed after storage overrun: %v", err)
	}
	if entries, readErr := os.ReadDir(filepath.Join(drop, ".split")); readErr != nil || len(entries) != 0 {
		t.Fatalf("split staging after overrun = %v, err=%v", entries, readErr)
	}
	clips, err := st.ListClips(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(clips) != 1 {
		t.Fatalf("catalog clips after overrun = %d, want only parent", len(clips))
	}
}

// A parent whose sidecar is present but damaged holds the confirm: cutting children from it would
// inherit empty source and acquisition ids, and the catalog would read them as hand-added media.
// Nothing is cut or published, and the proposal stays for a retry once the sidecar is repaired.
func TestConfirm_HoldsWhenTheParentSidecarIsInvalid(t *testing.T) {
	st := newSplitMemStore()
	parentHash := seedCompilation(st, "comps/damaged-sidecar.mp4", 60_000)
	drop := t.TempDir()
	parent := filepath.Join(drop, "comps", "damaged-sidecar.mp4")
	if err := os.MkdirAll(filepath.Dir(parent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parent, []byte("compilation"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentHash = bindCompilationIdentity(t, st, parentHash, parent)
	mediaTools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 30_000, Title: "First reviewed child"},
		{StartMs: 30_000, EndMs: 60_000, Title: "Second reviewed child"},
	}}
	sp := newSplitter(st, mediaTools, nil, drop)
	proposal, err := sp.Propose(context.Background(), parentHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tools.SidecarPathFor(parent), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := sp.Confirm(context.Background(), proposal.ID, proposal.Segments); err == nil {
		t.Fatal("Confirm succeeded from a parent with a damaged sidecar")
	}
	if len(mediaTools.cutCalls) != 0 {
		t.Errorf("cuts made from a parent with a damaged sidecar: %v", mediaTools.cutCalls)
	}
	if _, err := st.GetSplitProposal(context.Background(), proposal.ID); err != nil {
		t.Errorf("the proposal was consumed despite the hold: %v", err)
	}
	if clips, err := st.ListClips(context.Background()); err != nil || len(clips) != 1 {
		t.Errorf("catalog clips = %d, err %v, want only the parent", len(clips), err)
	}
}

func TestConfirm_SidecarFailurePublishesNoChildMedia(t *testing.T) {
	st := newSplitMemStore()
	parentHash := seedCompilation(st, "comps/sidecar-failure.mp4", 60_000)
	drop := t.TempDir()
	parent := filepath.Join(drop, "comps", "sidecar-failure.mp4")
	if err := os.MkdirAll(filepath.Dir(parent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parent, []byte("compilation"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentHash = bindCompilationIdentity(t, st, parentHash, parent)
	mediaTools := &fakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 30_000, Title: "First reviewed child"},
		{StartMs: 30_000, EndMs: 60_000, Title: "Second reviewed child"},
	}}
	sp := newSplitter(st, mediaTools, nil, drop)
	proposal, err := sp.Propose(context.Background(), parentHash)
	if err != nil {
		t.Fatal(err)
	}

	children := make([]string, 0, 2)
	childHashes := make([]string, 0, 2)
	for _, body := range []string{"cut 0-30000", "cut 30000-60000"} {
		expected := filepath.Join(t.TempDir(), "expected.mp4")
		if err := os.WriteFile(expected, []byte(body), 0o600); err != nil {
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
		if err := os.MkdirAll(filepath.Dir(child), 0o755); err != nil {
			t.Fatal(err)
		}
		children = append(children, child)
		childHashes = append(childHashes, childHash)
	}
	// A directory at the final sidecar name is an unrecoverable metadata publication failure.
	// Confirm must roll back the first prepared sidecar when the later child fails, before either
	// media name reaches the scan tree.
	if err := os.Mkdir(tools.SidecarPathFor(children[1]), 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := sp.Confirm(context.Background(), proposal.ID, proposal.Segments); err == nil {
		t.Fatal("Confirm succeeded despite an unwritable final sidecar")
	}
	for i, child := range children {
		if _, err := os.Stat(child); !os.IsNotExist(err) {
			t.Fatalf("child %d media became scan-visible without a complete batch: %v", i, err)
		}
		if _, err := os.Stat(tools.SidecarPathFor(child)); i == 0 && !os.IsNotExist(err) {
			t.Fatalf("first child sidecar survived later sidecar failure: %v", err)
		}
		if _, found, err := st.GetClip(context.Background(), childHashes[i]); err != nil || found {
			t.Fatalf("child %d catalog row = found %v, err %v; want absent", i, found, err)
		}
	}
}

func TestConfirm_SourceReplacementAfterValidationPublishesNothing(t *testing.T) {
	st := newSplitMemStore()
	drop := t.TempDir()
	parentFull := filepath.Join(drop, "reviewed-parent.mp4")
	if err := os.WriteFile(parentFull, []byte("reviewed parent bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentHash, err := asset.ClipID(parentFull)
	if err != nil {
		t.Fatal(err)
	}
	st.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
		Hash: parentHash, Path: "reviewed-parent.mp4", Name: "Parent", DurationMs: 30_000,
	}}
	stageParentForSplitReview(st, parentHash)
	replaced := false
	tools := &fakeTools{chapters: []tools.Chapter{{StartMs: 0, EndMs: 30_000, Title: "Child"}}}
	tools.cutFn = func(in string, start, end int64, out string) error {
		if !replaced {
			replaced = true
			if err := os.WriteFile(parentFull, []byte("replacement parent bytes"), 0o600); err != nil {
				return err
			}
		}
		return os.WriteFile(out, []byte(fmt.Sprintf("cut %d-%d from %s", start, end, filepath.Base(in))), 0o600)
	}
	sp := newSplitter(st, tools, nil, drop)
	proposal, err := sp.Propose(context.Background(), parentHash)
	if err != nil {
		t.Fatal(err)
	}
	beforeCatalog := len(st.clips)

	if _, err := sp.Confirm(context.Background(), proposal.ID, proposal.Segments); err == nil {
		t.Fatal("Confirm accepted a parent pathname replaced during cutting")
	}
	if len(st.clips) != beforeCatalog {
		t.Fatalf("catalog changed after source replacement: %+v", st.clips)
	}
	if _, ok := st.proposals[proposal.ID]; !ok {
		t.Fatal("source replacement consumed the retryable proposal")
	}
	if err := filepath.WalkDir(drop, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() && filepath.Ext(path) == ".mp4" && filepath.Clean(path) != filepath.Clean(parentFull) {
			t.Fatalf("source replacement published child media %q", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestConfirm_SparseIdentityCollisionCannotHideCompositeReplacement(t *testing.T) {
	original, replacement := testkit.SparseIdentityCollision()
	st := newSplitMemStore()
	drop := t.TempDir()
	parentFull := filepath.Join(drop, "reviewed-parent.mp4")
	if err := os.WriteFile(parentFull, original, 0o600); err != nil {
		t.Fatal(err)
	}
	parentHash, err := asset.ClipID(parentFull)
	if err != nil {
		t.Fatal(err)
	}
	check := filepath.Join(t.TempDir(), "replacement.mp4")
	if err := os.WriteFile(check, replacement, 0o600); err != nil {
		t.Fatal(err)
	}
	if replacementHash, err := asset.ClipID(check); err != nil || replacementHash != parentHash {
		t.Fatalf("fixture does not collide under ClipID: %q, %v", replacementHash, err)
	}
	st.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
		Hash: parentHash, Path: "reviewed-parent.mp4", Name: "Parent", DurationMs: 30_000,
	}}
	tools := &fakeTools{chapters: []tools.Chapter{{StartMs: 0, EndMs: 30_000, Title: "Child"}}}
	tools.cutFn = func(_ string, _, _ int64, out string) error {
		if err := os.WriteFile(parentFull, replacement, 0o600); err != nil {
			return err
		}
		return os.WriteFile(out, []byte("reviewed child"), 0o600)
	}
	sp := newSplitter(st, tools, nil, drop)
	proposal, err := sp.Propose(context.Background(), parentHash)
	if err != nil {
		t.Fatal(err)
	}
	beforeCatalog := len(st.clips)
	if _, err := sp.Confirm(context.Background(), proposal.ID, proposal.Segments); err == nil {
		t.Fatal("Confirm accepted different composite bytes hidden by the sparse catalog identity")
	}
	if len(st.clips) != beforeCatalog {
		t.Fatalf("catalog changed after exact-byte mismatch: %+v", st.clips)
	}
	if _, ok := st.proposals[proposal.ID]; !ok {
		t.Fatal("exact-byte mismatch consumed the retryable proposal")
	}
}

func TestConfirm_ExistingChildReuseRejectsBytesThatDoNotMatchTheirAddress(t *testing.T) {
	st := newSplitMemStore()
	parentHash := seedCompilation(st, "parent.mp4", 30_000)
	drop := t.TempDir()
	parentFull := filepath.Join(drop, "parent.mp4")
	if err := os.WriteFile(parentFull, []byte("parent"), 0o600); err != nil {
		t.Fatal(err)
	}
	honestParentHash, err := asset.ClipID(parentFull)
	if err != nil {
		t.Fatal(err)
	}
	delete(st.clips, parentHash)
	parentHash = honestParentHash
	st.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
		Hash: parentHash, Path: "parent.mp4", Name: "Parent", DurationMs: 30_000,
	}}
	sp := newSplitter(st, &fakeTools{chapters: []tools.Chapter{{StartMs: 0, EndMs: 30_000, Title: "Child"}}}, nil, drop)
	proposal, err := sp.Propose(context.Background(), parentHash)
	if err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(t.TempDir(), "expected.mp4")
	if err := os.WriteFile(expected, []byte("cut 0-30000"), 0o600); err != nil {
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
	if err := os.MkdirAll(filepath.Dir(childFull), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(childFull, []byte("corrupt bytes under the staged hash"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := asset.WriteSidecarTags(childFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
		ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 0, IntendedEndMs: 30_000,
	}}, false); err != nil {
		t.Fatal(err)
	}

	if _, err := sp.Confirm(context.Background(), proposal.ID, proposal.Segments); err == nil {
		t.Fatal("Confirm reused corrupt bytes at a content-addressed child path")
	}
	if _, ok := st.proposals[proposal.ID]; !ok {
		t.Fatal("corrupt child reuse consumed the retryable proposal")
	}
}

func TestConfirm_ExistingChildRequiresExactStagedBytesBeyondClipID(t *testing.T) {
	st := newSplitMemStore()
	drop := t.TempDir()
	parentFull := filepath.Join(drop, "parent.mp4")
	if err := os.WriteFile(parentFull, []byte("parent"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentHash, err := asset.ClipID(parentFull)
	if err != nil {
		t.Fatal(err)
	}
	st.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
		Hash: parentHash, Path: "parent.mp4", Name: "Parent", DurationMs: 30_000,
	}}
	stagedBytes, existingBytes := testkit.SparseIdentityCollision()
	tools := &fakeTools{chapters: []tools.Chapter{{StartMs: 0, EndMs: 30_000, Title: "Child"}}}
	tools.cutFn = func(_ string, _, _ int64, out string) error {
		return os.WriteFile(out, stagedBytes, 0o600)
	}
	sp := newSplitter(st, tools, nil, drop)
	proposal, err := sp.Propose(context.Background(), parentHash)
	if err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(t.TempDir(), "staged.mp4")
	if err := os.WriteFile(expected, stagedBytes, 0o600); err != nil {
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
	if err := os.MkdirAll(filepath.Dir(childFull), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(childFull, existingBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := asset.WriteSidecarTags(childFull, asset.SidecarTags{ConditioningLineage: &asset.ConditioningLineage{
		ChildHash: childHash, ParentHash: parentHash, IntendedStartMs: 0, IntendedEndMs: 30_000,
	}}, false); err != nil {
		t.Fatal(err)
	}

	if _, err := sp.Confirm(context.Background(), proposal.ID, proposal.Segments); err == nil {
		t.Fatal("Confirm reused different child bytes hidden by the sparse catalog identity")
	}
	if _, ok := st.proposals[proposal.ID]; !ok {
		t.Fatal("exact child mismatch consumed the retryable proposal")
	}
}

func TestConfirm_ConcurrentScanNeverObservesAnUnboundChild(t *testing.T) {
	st := newSplitMemStore()
	drop := t.TempDir()
	parent := filepath.Join(drop, "parent-staging.mp4")
	if err := os.WriteFile(parent, []byte("compilation"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentFileHash, err := asset.ClipID(parent)
	if err != nil {
		t.Fatal(err)
	}
	parentFinal, err := cliplibrary.ClipPath(drop, parentFileHash, ".mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(parentFinal), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(parent, parentFinal); err != nil {
		t.Fatal(err)
	}
	parentHash := parentFileHash
	st.clips[parentHash] = clipstore.Clip{Clip: clips.Clip{
		Hash: parentHash, Path: filepath.ToSlash(cliplibrary.ClipRelPath(parentHash, ".mp4")),
		Name: "Compilation", Role: clips.Commercial, DurationMs: 30_000,
	}}
	stageParentForSplitReview(st, parentHash)
	// The large reviewed display name makes the historical media-first then sidecar-write window
	// deterministic enough for the scanner to enter; atomic sidecar-first publication has no such
	// state regardless of how long metadata encoding takes.
	name := "Reviewed child " + strings.Repeat("x", 4<<20)
	tools := &fakeTools{chapters: []tools.Chapter{{StartMs: 0, EndMs: 30_000, Title: name}}}
	sp := newSplitter(st, tools, nil, drop)
	proposal, err := sp.Propose(context.Background(), parentHash)
	if err != nil {
		t.Fatal(err)
	}

	var stop, sawUnbound atomic.Bool
	var scans atomic.Int64
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanStore := newMemStore()
		syncer := filler.NewSyncer(realScanSource{dir: drop}, scanStore, testLayout(drop), time.Now, discardLog())
		close(started)
		for !stop.Load() {
			if _, syncErr := syncer.Sync(context.Background()); syncErr != nil {
				continue
			}
			scans.Add(1)
			for _, clip := range scanStore.clips {
				if clip.Hash != parentFileHash && clip.ParentHash == "" {
					sawUnbound.Store(true)
				}
			}
		}
	}()
	<-started
	if _, err := sp.Confirm(context.Background(), proposal.ID, proposal.Segments); err != nil {
		t.Fatal(err)
	}
	stop.Store(true)
	<-done
	if scans.Load() == 0 {
		t.Fatal("concurrent scanner did not complete an observation")
	}
	if sawUnbound.Load() {
		t.Fatal("concurrent scan observed child media without durable lineage")
	}
}
