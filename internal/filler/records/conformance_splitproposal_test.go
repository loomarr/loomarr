package records

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/filler/structure"
	"github.com/loomarr/loomarr/internal/media/tools"
)

func testSplitConfirmationAtomic(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	parent := sampleClip("atomic-parent", "atomic-parent.mp4", clips.Commercial, 1994, clips.General, "")
	parent.Held = true
	old := sampleClip("atomic-old", "atomic-old.mp4", clips.Commercial, 1994, clips.General, "")
	old.ParentHash = parent.Hash
	first := sampleClip("atomic-first", "atomic-first.mp4", clips.Commercial, 1994, clips.General, "")
	first.ParentHash = parent.Hash
	second := sampleClip("atomic-second", "atomic-second.mp4", clips.Commercial, 1994, clips.General, "")
	second.ParentHash = parent.Hash
	for _, clip := range []Clip{parent, old, first, second} {
		if err := s.UpsertClip(ctx, clip); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetClipsRemoved(ctx, []string{first.Path, second.Path}, now); err != nil {
		t.Fatal(err)
	}
	parentPipeline := pipelinestate.ClipPipeline{
		ClipHash: parent.Hash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionReview, NextRun: now.Add(time.Hour),
		EnrolledAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute),
	}
	firstPipeline := pipelinestate.ClipPipeline{
		ClipHash: first.Hash, Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionReview, EnrolledAt: now, UpdatedAt: now,
	}
	if err := s.UpsertClipPipeline(ctx, parentPipeline); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertClipPipeline(ctx, firstPipeline); err != nil {
		t.Fatal(err)
	}
	proposal := splitjob.SplitProposal{
		ID: "atomic-proposal", ClipHash: parent.Hash, CreatedAt: now,
		Segments: []split.Segment{{StartMs: 0, EndMs: 10_000, Name: "first"}},
	}
	if err := s.UpsertSplitProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	completion := splitjob.SplitCompletion{
		ProposalID: proposal.ID, ClaimToken: "atomic-owner", ParentHash: parent.Hash,
		ChildHashes: []string{first.Hash, second.Hash}, ActivateHashes: []string{first.Hash, second.Hash}, At: now,
	}
	if _, err := s.AcquireSplitProposalClaim(ctx, proposal.ID, completion.ClaimToken, now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	wrongToken := completion
	wrongToken.ClaimToken = "stale-owner"
	if _, err := s.CompleteSplitConfirmation(ctx, wrongToken); !errors.Is(err, splitjob.ErrProposalClaimed) {
		t.Fatalf("stale full completion = %v, want ErrProposalClaimed", err)
	}

	// The missing second pipeline fails after the transaction has updated the parent and first
	// child. Every one of those statements must roll back with proposal consumption and selection.
	if _, err := s.CompleteSplitConfirmation(ctx, completion); err == nil {
		t.Fatal("completion succeeded without every staged child pipeline")
	}
	if got, err := s.GetSplitProposal(ctx, proposal.ID); err != nil || got.ClipHash != parent.Hash {
		t.Fatalf("failed completion consumed proposal: got %+v, err %v", got, err)
	}
	gotParent, err := s.GetClip(ctx, parent.Hash)
	if err != nil || gotParent.IsComposite || !gotParent.Held {
		t.Fatalf("failed completion changed parent: %+v, %v", gotParent, err)
	}
	gotParentPipeline, found, err := s.GetClipPipeline(ctx, parent.Hash)
	if err != nil || !found || gotParentPipeline.Disposition != pipelinestate.DispositionReview {
		t.Fatalf("failed completion changed parent pipeline: %+v, found=%v err=%v", gotParentPipeline, found, err)
	}
	gotFirstPipeline, found, err := s.GetClipPipeline(ctx, first.Hash)
	if err != nil || !found || gotFirstPipeline.Disposition != pipelinestate.DispositionReview {
		t.Fatalf("failed completion activated first child: %+v, found=%v err=%v", gotFirstPipeline, found, err)
	}
	active, err := s.ListClips(ctx, ClipFilter{ParentHash: parent.Hash})
	if err != nil || !containsHash(active, old.Hash) || containsHash(active, first.Hash) || containsHash(active, second.Hash) {
		t.Fatalf("failed completion changed selected generation: %+v, %v", active, err)
	}

	secondPipeline := firstPipeline
	secondPipeline.ClipHash = second.Hash
	if err := s.UpsertClipPipeline(ctx, secondPipeline); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteSplitConfirmation(ctx, completion); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSplitProposal(ctx, proposal.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("committed completion retained proposal: %v", err)
	}
	gotParent, err = s.GetClip(ctx, parent.Hash)
	if err != nil || !gotParent.IsComposite || gotParent.Held {
		t.Fatalf("committed completion parent = %+v, %v", gotParent, err)
	}
	gotParentPipeline, found, err = s.GetClipPipeline(ctx, parent.Hash)
	if err != nil || !found || gotParentPipeline.Disposition != pipelinestate.DispositionComplete {
		t.Fatalf("committed completion parent pipeline = %+v, found=%v err=%v", gotParentPipeline, found, err)
	}
	active, err = s.ListClips(ctx, ClipFilter{ParentHash: parent.Hash})
	if err != nil || containsHash(active, old.Hash) || !containsHash(active, first.Hash) || !containsHash(active, second.Hash) {
		t.Fatalf("committed selected generation = %+v, %v", active, err)
	}
	for _, hash := range []string{first.Hash, second.Hash} {
		pipeline, found, err := s.GetClipPipeline(ctx, hash)
		if err != nil || !found || pipeline.Disposition != pipelinestate.DispositionRunning {
			t.Errorf("committed child pipeline %s = %+v, found=%v err=%v", hash, pipeline, found, err)
		}
	}
}

// A person cuts a reel waiting in review; the split rung cuts the reel it is running. Neither may
// cut a reel in the other's state, or one that is finished or has no pipeline row.
func testSplitConfirmationRequiresItsParentState(t *testing.T, newStore NewStoreFunc) {
	for _, tc := range []struct {
		name              string
		parentDisposition pipelinestate.Disposition
		unattended        bool
		commits           bool
	}{
		{name: "person, no parent pipeline"},
		{name: "person, parent complete", parentDisposition: pipelinestate.DispositionComplete},
		{name: "person, parent running", parentDisposition: pipelinestate.DispositionRunning},
		{name: "rung, no parent pipeline", unattended: true},
		{name: "rung, parent complete", parentDisposition: pipelinestate.DispositionComplete, unattended: true},
		{name: "rung, parent in review", parentDisposition: pipelinestate.DispositionReview, unattended: true},
		{name: "rung, parent running", parentDisposition: pipelinestate.DispositionRunning, unattended: true, commits: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			ctx := context.Background()
			now := time.Unix(1_900_100_000, 0).UTC()
			parent := sampleClip("review-parent", "review-parent.mp4", clips.Commercial, 1994, clips.General, "")
			parent.Held = true
			old := sampleClip("review-old", "review-old.mp4", clips.Commercial, 1994, clips.General, "")
			old.ParentHash = parent.Hash
			child := sampleClip("review-child", "review-child.mp4", clips.Commercial, 1994, clips.General, "")
			child.ParentHash = parent.Hash
			for _, clip := range []Clip{parent, old, child} {
				if err := s.UpsertClip(ctx, clip); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.SetClipsRemoved(ctx, []string{child.Path}, now); err != nil {
				t.Fatal(err)
			}
			childPipeline := pipelinestate.ClipPipeline{
				ClipHash: child.Hash, Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusQueued,
				Disposition: pipelinestate.DispositionReview, EnrolledAt: now, UpdatedAt: now,
			}
			if err := s.UpsertClipPipeline(ctx, childPipeline); err != nil {
				t.Fatal(err)
			}
			if tc.parentDisposition != "" {
				if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
					ClipHash: parent.Hash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
					Disposition: tc.parentDisposition, EnrolledAt: now, UpdatedAt: now,
				}); err != nil {
					t.Fatal(err)
				}
			}
			proposal := splitjob.SplitProposal{
				ID: "review-proposal", ClipHash: parent.Hash, CreatedAt: now,
				Segments: []split.Segment{{StartMs: 0, EndMs: 10_000, Name: "child"}},
			}
			if err := s.UpsertSplitProposal(ctx, proposal); err != nil {
				t.Fatal(err)
			}
			const claimToken = "review-owner"
			if _, err := s.AcquireSplitProposalClaim(ctx, proposal.ID, claimToken, now, now.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}

			_, err := s.CompleteSplitConfirmation(ctx, splitjob.SplitCompletion{
				ProposalID: proposal.ID, ClaimToken: claimToken, ParentHash: parent.Hash,
				ChildHashes: []string{child.Hash}, ActivateHashes: []string{child.Hash}, At: now,
				Unattended: tc.unattended,
			})
			if tc.commits {
				if err != nil {
					t.Fatal(err)
				}
				row, found, err := s.GetClipPipeline(ctx, parent.Hash)
				if err != nil || !found || row.Disposition != pipelinestate.DispositionComplete {
					t.Fatalf("cut reel's pipeline = %+v, found=%v err=%v, want complete", row, found, err)
				}
				return
			}
			if !errors.Is(err, splitjob.ErrSplitParentNotWaiting) {
				t.Fatalf("completion = %v, want ErrSplitParentNotWaiting without exactly one parent pipeline transition", err)
			}
			if got, err := s.GetSplitProposal(ctx, proposal.ID); err != nil || got.ClipHash != parent.Hash {
				t.Fatalf("failed completion consumed proposal: got %+v, err %v", got, err)
			}
			gotParent, err := s.GetClip(ctx, parent.Hash)
			if err != nil || gotParent.IsComposite || !gotParent.Held {
				t.Fatalf("failed completion changed held parent: %+v, %v", gotParent, err)
			}
			gotChildPipeline, found, err := s.GetClipPipeline(ctx, child.Hash)
			if err != nil || !found || gotChildPipeline.Disposition != pipelinestate.DispositionReview {
				t.Fatalf("failed completion activated child: %+v, found=%v err=%v", gotChildPipeline, found, err)
			}
			active, err := s.ListClips(ctx, ClipFilter{ParentHash: parent.Hash})
			if err != nil || !containsHash(active, old.Hash) || containsHash(active, child.Hash) {
				t.Fatalf("failed completion changed selected generation: %+v, %v", active, err)
			}
		})
	}
}

// A proposal on a filed clip (not held for split review) cannot be confirmed (#1761). The store
// must say why, distinctly from a missing proposal, which the API renders as 404.
func testSplitConfirmationRefusesFiledParent(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_200_000, 0).UTC()
	parent := sampleClip("filed-parent", "filed-parent.mp4", clips.Commercial, 1994, clips.General, "")
	child := sampleClip("filed-child", "filed-child.mp4", clips.Commercial, 1994, clips.General, "")
	child.ParentHash = parent.Hash
	for _, clip := range []Clip{parent, child} {
		if err := s.UpsertClip(ctx, clip); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetClipsRemoved(ctx, []string{child.Path}, now); err != nil {
		t.Fatal(err)
	}
	for _, p := range []pipelinestate.ClipPipeline{
		{ClipHash: parent.Hash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
			Disposition: pipelinestate.DispositionReview, EnrolledAt: now, UpdatedAt: now},
		{ClipHash: child.Hash, Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusQueued,
			Disposition: pipelinestate.DispositionReview, EnrolledAt: now, UpdatedAt: now},
	} {
		if err := s.UpsertClipPipeline(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	proposal := splitjob.SplitProposal{
		ID: "filed-proposal", ClipHash: parent.Hash, CreatedAt: now,
		Segments: []split.Segment{{StartMs: 0, EndMs: 10_000, Name: "child"}},
	}
	if err := s.UpsertSplitProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	const claimToken = "filed-owner"
	if _, err := s.AcquireSplitProposalClaim(ctx, proposal.ID, claimToken, now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	_, err := s.CompleteSplitConfirmation(ctx, splitjob.SplitCompletion{
		ProposalID: proposal.ID, ClaimToken: claimToken, ParentHash: parent.Hash,
		ChildHashes: []string{child.Hash}, ActivateHashes: []string{child.Hash}, At: now,
	})
	if !errors.Is(err, splitjob.ErrSplitParentNotHeld) || errors.Is(err, ErrNotFound) {
		t.Fatalf("confirm on a filed parent = %v, want ErrSplitParentNotHeld and not ErrNotFound", err)
	}
	if got, err := s.GetSplitProposal(ctx, proposal.ID); err != nil || got.ClipHash != parent.Hash {
		t.Fatalf("refused completion consumed proposal: got %+v, err %v", got, err)
	}
	if got, err := s.GetClip(ctx, parent.Hash); err != nil || got.IsComposite || got.Held {
		t.Fatalf("refused completion changed the filed parent: %+v, %v", got, err)
	}
}

func testSplitProposalClaimFencesConfirmers(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_901_000_000, 0).UTC()
	proposal := splitjob.SplitProposal{
		ID: "claim-proposal", ClipHash: "claim-parent", CreatedAt: now,
		Segments: []split.Segment{{StartMs: 0, EndMs: 10_000, Name: "one"}},
	}
	if err := s.UpsertSplitProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.AcquireSplitProposalClaim(ctx, proposal.ID, "owner-a", now, now.Add(time.Minute))
	if err != nil || claimed.ID != proposal.ID {
		t.Fatalf("first claim = %+v, %v", claimed, err)
	}
	if _, err := s.AcquireSplitProposalClaim(ctx, proposal.ID, "owner-b", now.Add(time.Second), now.Add(2*time.Minute)); !errors.Is(err, splitjob.ErrProposalClaimed) {
		t.Fatalf("concurrent claim = %v, want ErrProposalClaimed", err)
	}

	changed := proposal
	changed.Segments = []split.Segment{{StartMs: 10_000, EndMs: 20_000, Name: "two"}}
	changed.Spawned = []string{"claim-child"}
	childPipeline := pipelinestate.ClipPipeline{
		ClipHash: "claim-child", Stage: pipelinestate.StageProbe, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionReview, EnrolledAt: now, UpdatedAt: now,
	}
	if err := s.UpsertClipPipeline(ctx, childPipeline); err != nil {
		t.Fatal(err)
	}
	partial := splitjob.SplitPartialCompletion{
		Proposal: changed, ClaimToken: "owner-b", ActivateHashes: []string{"claim-child"}, At: now,
	}
	if err := s.CompletePartialSplitConfirmation(ctx, partial); !errors.Is(err, splitjob.ErrProposalClaimed) {
		t.Fatalf("losing partial completion = %v, want ErrProposalClaimed", err)
	}
	if got, err := s.GetSplitProposal(ctx, proposal.ID); err != nil || !reflect.DeepEqual(got.Segments, proposal.Segments) {
		t.Fatalf("losing token mutated proposal: %+v, %v", got, err)
	}

	// Expiry is the crash-recovery path. The new fencing token takes ownership; the stale owner can
	// neither release nor complete after that transition.
	claimed, err = s.AcquireSplitProposalClaim(ctx, proposal.ID, "owner-b", now.Add(time.Minute), now.Add(2*time.Minute))
	if err != nil || claimed.ID != proposal.ID {
		t.Fatalf("expired claim recovery = %+v, %v", claimed, err)
	}
	if err := s.ReleaseSplitProposalClaim(ctx, proposal.ID, "owner-a"); !errors.Is(err, splitjob.ErrProposalClaimed) {
		t.Fatalf("stale release = %v, want ErrProposalClaimed", err)
	}
	partial.ClaimToken = "owner-a"
	if err := s.CompletePartialSplitConfirmation(ctx, partial); !errors.Is(err, splitjob.ErrProposalClaimed) {
		t.Fatalf("stale completion = %v, want ErrProposalClaimed", err)
	}
	partial.ClaimToken = "owner-b"
	partial.ActivateHashes = []string{"claim-child", "missing-child"}
	if err := s.CompletePartialSplitConfirmation(ctx, partial); err == nil {
		t.Fatal("partial completion succeeded without every staged child pipeline")
	}
	if pipeline, found, err := s.GetClipPipeline(ctx, "claim-child"); err != nil || !found || pipeline.Disposition != pipelinestate.DispositionReview {
		t.Fatalf("failed partial completion activated first child: %+v, found=%v err=%v", pipeline, found, err)
	}
	if got, err := s.GetSplitProposal(ctx, proposal.ID); err != nil || !reflect.DeepEqual(got.Segments, proposal.Segments) {
		t.Fatalf("failed child activation mutated proposal: %+v, %v", got, err)
	}
	partial.ActivateHashes = []string{"claim-child"}
	if err := s.CompletePartialSplitConfirmation(ctx, partial); err != nil {
		t.Fatalf("winning partial completion: %v", err)
	}
	got, err := s.GetSplitProposal(ctx, proposal.ID)
	if err != nil || !reflect.DeepEqual(got.Segments, changed.Segments) {
		t.Fatalf("winning partial completion = %+v, %v", got, err)
	}
	if pipeline, found, err := s.GetClipPipeline(ctx, "claim-child"); err != nil || !found || pipeline.Disposition != pipelinestate.DispositionRunning {
		t.Fatalf("winning partial completion pipeline: %+v, found=%v err=%v", pipeline, found, err)
	}
	if _, err := s.AcquireSplitProposalClaim(ctx, proposal.ID, "owner-c", now.Add(2*time.Minute), now.Add(3*time.Minute)); err != nil {
		t.Fatalf("partial completion did not release claim: %v", err)
	}
	if err := s.ReleaseSplitProposalClaim(ctx, proposal.ID, "owner-c"); err != nil {
		t.Fatalf("release current claim: %v", err)
	}
}

// testSplitProposals covers the persisted split proposal (§10, V34) on BOTH backends: the
// segments JSON round-trip, ONE proposal per clip (re-detection replaces, and the new id
// wins), delete, and DeleteClip (the confirm path's drop of the compilation row).
func testSplitProposals(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	ctx := context.Background()
	s := newStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	source := split.SourceAsset{
		Role: split.SourceEvidence, SHA256: strings.Repeat("a", 64), Bytes: 42,
		ClipHash: strings.Repeat("b", 64), Path: ".loomarr-media/evidence/aa/bb/evidence.mp4", DurationMs: 149_000,
	}
	assessed, err := split.Assess(split.Input{
		Source: source, AssessedAt: now,
		Observations: []split.Observation{
			{ID: "black", Kind: split.ObservationBlackInterval, Effect: split.ObservationProposesBoundary, StartMs: 29_900, EndMs: 30_100, Producer: "fixture:v1", EvidenceSHA256: strings.Repeat("c", 64)},
			{ID: "silence", Kind: split.ObservationSilenceInterval, Effect: split.ObservationProposesBoundary, StartMs: 29_900, EndMs: 30_100, Producer: "fixture:v1", EvidenceSHA256: strings.Repeat("d", 64)},
			{ID: "role-left", Kind: split.ObservationOCRLogoChange, Effect: split.ObservationSupportsBoundary, StartMs: 30_000, EndMs: 30_000, Producer: "fixture:v1", EvidenceSHA256: strings.Repeat("e", 64)},
			{ID: "role-right", Kind: split.ObservationTranscriptChange, Effect: split.ObservationSupportsBoundary, StartMs: 30_000, EndMs: 30_000, Producer: "fixture:v1", EvidenceSHA256: strings.Repeat("f", 64)},
		},
		RoleClaims: []split.RoleClaim{
			{StartMs: 0, EndMs: 30_000, Role: split.RoleCommercial, EvidenceIDs: []string{"role-left"}, Reason: "commercial evidence"},
			{StartMs: 30_000, EndMs: 149_000, Role: split.RolePromo, EvidenceIDs: []string{"role-right"}, Reason: "promo evidence"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	roleEvidence, err := split.NewRoleEvidence(split.RoleEvidenceInput{
		Source: source, StartMs: 0, EndMs: 30_000, Role: split.RoleCommercial,
		Reason: "product offer and closing brand card", Frames: [][]byte{[]byte("opening"), []byte("closing")},
		PromptVersion: "filler-vision-grounding-v2", Prompt: "bounded segment prompt", Response: `{"role":"commercial"}`,
		RequestedProvider: "ollama", ResolvedProvider: "ollama", RequestedModel: "vision", ResolvedModel: "vision@sha256:fixture",
		Modalities: []string{"image", "text"}, Tokens: split.RoleTokenUsage{Prompt: 20, Completion: 5, Image: 2},
		LatencyMs: 100, Attempts: 1, AssessedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	videoRoleEvidence, err := split.NewRoleEvidence(split.RoleEvidenceInput{
		Source: source, StartMs: 30_000, EndMs: 61_000, Role: split.RolePromo,
		Reason: "complete sequence promotes a programme", Video: []byte("bounded-video-derivative"),
		PromptVersion: "filler-segment-video-role-v1", Prompt: "bounded video prompt", Response: `{"role":"promo"}`,
		RequestedProvider: "openrouter", ResolvedProvider: "openrouter", RequestedModel: "video", ResolvedModel: "video",
		Modalities: []string{"audio", "text", "video"}, Tokens: split.RoleTokenUsage{Prompt: 30, Completion: 5, Video: 4, Audio: 2},
		LatencyMs: 200, Attempts: 1, GenerationID: "video-generation", AssessedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	decisionSource := structure.Source{SHA256: source.SHA256, Bytes: source.Bytes, DurationMS: source.DurationMs}
	structureMedia := structure.AssessmentMedia{SHA256: strings.Repeat("6", 64), Bytes: source.Bytes, DurationMS: source.DurationMs, ProfileSHA256: strings.Repeat("5", 64), LineageSHA256: strings.Repeat("4", 64)}
	structureInput, err := structure.NewCompleteVideoInput(decisionSource, structureMedia)
	if err != nil {
		t.Fatal(err)
	}
	structureCandidate := func(id, family, assessmentDigest string) structure.Candidate {
		return structure.Candidate{
			Source: decisionSource, InputSHA256: structureInput.SHA256,
			Assessor: structure.Assessor{
				ID: id, ModelFamily: family, Provider: "fixture-provider", Model: "fixture-model",
				ModelDigest: strings.Repeat("8", 64), CapabilitySHA256: strings.Repeat("7", 64),
				PromptVersion: "structure-prompt-v1", EvidenceContract: "assessment-v1",
				AssessmentSHA256: assessmentDigest,
			},
			Unit: structure.UnitCompilation,
			Segments: []structure.Segment{
				{StartMS: 0, EndMS: 30_000, Role: structure.RoleCommercial},
				{StartMS: 30_000, EndMS: 149_000, Role: structure.RolePromo},
			},
		}
	}
	structureDecision, err := structure.NewArtifact(structure.Request{
		Source: decisionSource, Input: structureInput, BoundaryToleranceMS: 2_000,
		Candidates: []structure.Candidate{
			structureCandidate("structure-assessor-a", "structure-family-a", strings.Repeat("9", 64)),
			structureCandidate("structure-assessor-b", "structure-family-b", strings.Repeat("a", 64)),
		},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	p := splitjob.SplitProposal{
		ID: "sp_1", ClipHash: clipHashFor("comps/1987.mp4"), CreatedAt: now,
		Source: source, Structure: &assessed, StructureDecision: &structureDecision,
		ArtworkPrepared:    true,
		LanguagePreference: "en",
		LanguageExclusions: []splitjob.SplitLanguageExclusion{{StartMs: 149_000, EndMs: 179_000, Name: "Polish advert", DetectedLanguage: "pl", ExpectedLanguage: "en", Reason: splitjob.SplitExclusionLanguageMismatch}},
		Segments: []split.Segment{
			{Index: 0, StartMs: 0, EndMs: 30000, Name: "comps/1987 part 1", Era: 1987, Audience: clips.Kids, Category: "toys", RoleEvidence: &roleEvidence, Language: "en", LanguageChecked: true, ArtworkChecked: true, ArtworkImageHash: "preview-one"},
			{Index: 1, StartMs: 30000, EndMs: 61000, Name: "unknown", SuggestedEra: 1985, DupOf: "old/ad.mp4", Looked: true, RoleEvidence: &videoRoleEvidence, ArtworkChecked: true},
			{Index: 2, StartMs: 61000, EndMs: 149000, Name: "comps/1987 part 3", Unsplittable: true, Transcript: "[00:00] …", LanguageChecked: true, LanguageReason: splitjob.SplitLanguageFailed, LanguageNote: "Language could not be checked"},
		},
	}
	if err := s.UpsertSplitProposal(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSplitProposal(ctx, "sp_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ClipHash != p.ClipHash || got.Source != p.Source || !reflect.DeepEqual(got.Structure, p.Structure) || !reflect.DeepEqual(got.StructureDecision, p.StructureDecision) || got.LanguagePreference != "en" || !reflect.DeepEqual(got.LanguageExclusions, p.LanguageExclusions) || len(got.Segments) != 3 || !got.CreatedAt.Equal(now) {
		t.Fatalf("proposal round-trip = %+v", got)
	}
	// Every segment field survives the JSON round-trip — including the V34-specific
	// suggestion, dedup flag, and unsplittable marker the review renders.
	s1 := got.Segments[1]
	if s1.SuggestedEra != 1985 || s1.DupOf != "old/ad.mp4" || s1.Era != 0 || !s1.Looked {
		t.Errorf("segment suggestion/dedup fields lost: %+v", s1)
	}
	if !got.Segments[2].Unsplittable || got.Segments[2].Transcript == "" {
		t.Errorf("unsplittable marker/transcript lost: %+v", got.Segments[2])
	}
	if got.Segments[0].Language != "en" || !got.Segments[0].LanguageChecked || !got.Segments[2].LanguageChecked || got.Segments[2].LanguageReason != splitjob.SplitLanguageFailed || got.Segments[2].LanguageNote == "" {
		t.Errorf("pre-review language fields lost: %+v / %+v", got.Segments[0], got.Segments[2])
	}
	if !reflect.DeepEqual(got.Segments[0].RoleEvidence, &roleEvidence) {
		t.Errorf("segment role evidence lost: %+v", got.Segments[0].RoleEvidence)
	}
	if !reflect.DeepEqual(got.Segments[1].RoleEvidence, &videoRoleEvidence) || got.Segments[1].RoleEvidence.VideoSHA256 == "" {
		t.Errorf("segment video role evidence lost: %+v", got.Segments[1].RoleEvidence)
	}
	if !got.ArtworkPrepared || !got.Segments[0].ArtworkChecked || got.Segments[0].ArtworkImageHash != "preview-one" || !got.Segments[1].ArtworkChecked || got.Segments[1].ArtworkImageHash != "" {
		t.Errorf("segment artwork state lost: prepared=%v segments=%+v", got.ArtworkPrepared, got.Segments)
	}

	draft := splitjob.SplitProposal{
		ID: "sp_draft", ClipHash: clipHashFor("comps/long.mp4"), CreatedAt: now.Add(time.Minute),
		Language: &splitjob.SplitLanguageProgress{Want: "en", Next: 1},
		Detection: &split.DetectionProgress{
			ScannedThroughMs: 600_000,
			Black:            []tools.Interval{{StartMs: 29_900, EndMs: 30_100}},
			ChapterEdges:     []int64{0, 30_000, 33_000, 600_000},
			Discarded:        []tools.Interval{{StartMs: 30_000, EndMs: 33_000}},
		},
	}
	if err := s.UpsertSplitProposal(ctx, draft); err != nil {
		t.Fatal(err)
	}
	gotDraft, err := s.GetSplitProposal(ctx, draft.ID)
	if err != nil || gotDraft.Ready() || gotDraft.Language == nil || gotDraft.Language.Want != "en" || gotDraft.Language.Next != 1 || gotDraft.Detection.ScannedThroughMs != 600_000 || len(gotDraft.Detection.Black) != 1 || len(gotDraft.Detection.ChapterEdges) != 4 || len(gotDraft.Detection.Discarded) != 1 {
		t.Fatalf("detector checkpoint round-trip = (%+v, %v)", gotDraft, err)
	}
	if err := s.DeleteSplitProposal(ctx, draft.ID); err != nil {
		t.Fatal(err)
	}

	// ⚠ Re-detection REPLACES the pending proposal for the same clip — two competing
	// cut-lists for one file is a review bug, not a choice. The NEW id answers the old
	// one's GET with ErrNotFound.
	p2 := splitjob.SplitProposal{ID: "sp_2", ClipHash: p.ClipHash, CreatedAt: now.Add(time.Hour),
		Segments: []split.Segment{{Index: 0, StartMs: 0, EndMs: 149000, Name: "whole"}}}
	if err := s.UpsertSplitProposal(ctx, p2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSplitProposal(ctx, "sp_1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("stale proposal after re-detection = %v, want ErrNotFound", err)
	}
	got2, err := s.GetSplitProposal(ctx, "sp_2")
	if err != nil || len(got2.Segments) != 1 {
		t.Fatalf("replacement proposal = (%+v, %v)", got2, err)
	}

	// DeleteClip (confirm drops the compilation row) + proposal cleanup.
	if err := s.UpsertClip(ctx, Clip{Clip: clipAt("comps/1987.mp4", "1987", clips.Commercial, 149000), UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteClip(ctx, "comps/1987.mp4"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetClip(ctx, "comps/1987.mp4"); !errors.Is(err, ErrNotFound) {
		t.Errorf("compilation row survived DeleteClip: %v", err)
	}
	if err := s.DeleteClip(ctx, "comps/1987.mp4"); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteClip twice = %v, want ErrNotFound", err)
	}
	if err := s.DeleteSplitProposal(ctx, "sp_2"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSplitProposal(ctx, "sp_2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteSplitProposal twice = %v, want ErrNotFound", err)
	}

	// --- UpdateSplitProposal: grounding and partial output accumulate across passes (§10 V54) ---
	//
	// Split-time grounding is a read-modify-write spanning MINUTES of vision calls, so the write
	// races `Confirm`. Two properties are pinned here, and the second is the load-bearing one.
	p3 := splitjob.SplitProposal{
		ID: "sp_3", ClipHash: "h:comps/1991.mp4", CreatedAt: now,
		Segments: []split.Segment{
			{Index: 0, StartMs: 0, EndMs: 30_000, Name: "one"},
			{Index: 1, StartMs: 30_000, EndMs: 61_000, Name: "two"},
		},
	}
	if err := s.UpsertSplitProposal(ctx, p3); err != nil {
		t.Fatal(err)
	}

	// 1. The grounding fields round-trip — including `Looked`, which is what distinguishes
	// "looked at and found nothing" from "not reached yet". Inferring it from Category/Era would
	// make a resumable budget retry the ungroundable segments forever.
	grounded := []split.Segment{
		{Index: 0, StartMs: 0, EndMs: 30_000, Name: "one", Looked: true, Category: "toys", Era: 1991},
		{Index: 1, StartMs: 30_000, EndMs: 61_000, Name: "two", Looked: true},
	}
	p3.Segments = grounded
	p3.Spawned = []string{"new-child"}
	if err := s.UpdateSplitProposal(ctx, p3); err != nil {
		t.Fatal(err)
	}
	got3, err := s.GetSplitProposal(ctx, "sp_3")
	if err != nil {
		t.Fatal(err)
	}
	if len(got3.Segments) != 2 {
		t.Fatalf("segments after update = %+v, want 2", got3.Segments)
	}
	if !got3.Segments[0].Looked || got3.Segments[0].Category != "toys" || got3.Segments[0].Era != 1991 {
		t.Errorf("grounding lost in round-trip: %+v", got3.Segments[0])
	}
	if !got3.Segments[1].Looked || got3.Segments[1].Category != "" {
		t.Errorf("segment 1 = %+v, want Looked with NO category — 'looked and found nothing'", got3.Segments[1])
	}
	if len(got3.Spawned) != 1 || got3.Spawned[0] != "new-child" {
		t.Errorf("partial-confirm output lost in round-trip: %+v", got3.Spawned)
	}
	// ⚠ `created_at` must be untouched: ListSplitProposals orders by it, so writing it would let a
	// reel jump the review queue merely for having been grounded.
	if !got3.CreatedAt.Equal(p3.CreatedAt) {
		t.Errorf("created_at moved on a grounding write: %v, want %v", got3.CreatedAt, p3.CreatedAt)
	}

	// 2. ⚠ **THE safety property: the update must NEVER insert.** If it were an upsert, a grounding
	// write landing after `Confirm` consumed the proposal would RESURRECT it — a pending review for
	// a reel already cut, pointing at a composite whose segments are in the catalog.
	if err := s.DeleteSplitProposal(ctx, "sp_3"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSplitProposal(ctx, p3); !errors.Is(err, ErrNotFound) {
		t.Errorf("update after delete = %v, want ErrNotFound", err)
	}
	if _, err := s.GetSplitProposal(ctx, "sp_3"); !errors.Is(err, ErrNotFound) {
		t.Error("a grounding write RESURRECTED a confirmed proposal — the reel would be reviewed twice")
	}
	p3.ID = "sp_never_existed"
	if err := s.UpdateSplitProposal(ctx, p3); !errors.Is(err, ErrNotFound) {
		t.Errorf("update of an unknown id = %v, want ErrNotFound", err)
	}

	// --- The other side of the no-foreign-key independence: the PRUNE takes proposals too ---
	//
	// ⚠ `filler_split_proposals` is a sibling of `clips` with no FK, so nothing cleaned it up.
	// Measured 2026-08-11: deleting every clip file and running filler-sync pruned `clips` to 0
	// and left **48** proposals behind, which Incoming rendered as 48 "compilations to review"
	// titled with raw content hashes, each opening a review of a file that was gone.
	keeper := clipAt("comps/keeper.mp4", "Keeper", clips.Commercial, 149_000)
	orphan := clipAt("comps/orphan.mp4", "Orphan", clips.Commercial, 149_000)
	for _, c := range []clips.Clip{keeper, orphan} {
		if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	seg := []split.Segment{{Index: 0, StartMs: 0, EndMs: 30_000}}
	for id, hash := range map[string]string{"sp_keep": keeper.Hash, "sp_orphan": orphan.Hash} {
		if err := s.UpsertSplitProposal(ctx, splitjob.SplitProposal{
			ID: id, ClipHash: hash, CreatedAt: now, Segments: seg,
		}); err != nil {
			t.Fatal(err)
		}
	}
	preview := Image{
		Hash: "split-preview", Origin: "extracted", Visibility: "member", Role: "thumb",
		MIME: "image/jpeg", Width: 320, Height: 180, Bytes: 12,
		CreatedAt: now, UpdatedAt: now, LastUsedAt: now,
	}
	if err := s.PutImage(ctx, preview); err != nil {
		t.Fatal(err)
	}
	for _, proposalID := range []string{"sp_keep", "sp_orphan"} {
		if err := s.PutImageRef(ctx, ImageRef{
			ImageHash: preview.Hash, OwnerKind: "filler_split_proposal", OwnerID: proposalID, Role: "thumb",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// ⚠ A KEEPER is enrolled first on purpose, so the assertion distinguishes "pruned the orphan"
	// from "emptied the table" — a prune with a broken predicate passes the orphan check alone.
	if _, err := s.DeleteClipsNotIn(ctx, []string{keeper.Hash}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSplitProposal(ctx, "sp_orphan"); !errors.Is(err, ErrNotFound) {
		t.Errorf("orphan proposal survived the prune = %v; Incoming would render it as a "+
			"hash-titled reel pointing at a deleted compilation", err)
	}
	if _, err := s.GetSplitProposal(ctx, "sp_keep"); err != nil {
		t.Errorf("the prune took a LIVE proposal with it: %v", err)
	}
	if images, err := s.ImagesForOwner(ctx, "filler_split_proposal", "sp_orphan"); err != nil || len(images) != 0 {
		t.Errorf("orphan proposal kept its image references: images=%+v err=%v", images, err)
	}
	if images, err := s.ImagesForOwner(ctx, "filler_split_proposal", "sp_keep"); err != nil || len(images) != 1 {
		t.Errorf("live proposal lost its image references: images=%+v err=%v", images, err)
	}
	// ⚠ Asserted on the LIST too, because that is the surface the defect was seen on.
	remaining, err := s.ListSplitProposals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].ID != "sp_keep" {
		t.Errorf("ListSplitProposals = %+v, want only sp_keep", remaining)
	}

	// --- the sweep's tombstone: a REAPED composite survives the prune (§10 V54) ---
	//
	// ⚠ **The cascade this prevents.** The split sweep deletes a spent recording on purpose, so the
	// next scan legitimately does not see it. Without the exemption `DeleteClipsNotIn` removes the
	// row — and every clip cut out of that reel carries `parent_hash` pointing at it, so one sweep
	// would dangle all of its children and take V45's lineage with it.
	reaped := clipAt("comps/reaped.mp4", "Reaped", clips.Commercial, 149_000)
	child := clipAt("cuts/child.mp4", "Child", clips.Commercial, 30_000)
	child.ParentHash = reaped.Hash
	for _, c := range []clips.Clip{reaped, child} {
		if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MarkClipReaped(ctx, reaped.Hash, now); err != nil {
		t.Fatal(err)
	}

	// The scan now reports only the child — the reel's bytes are gone, which is the point.
	if _, err := s.DeleteClipsNotIn(ctx, []string{child.Hash}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetClip(ctx, reaped.Hash); err != nil {
		t.Errorf("a reaped composite was pruned (%v) — every clip cut from it now has a dangling "+
			"parent_hash", err)
	}

	// ⚠ …and the EMPTY-scan branch takes the same exemption. An unreadable drop folder is exactly
	// when a swept reel looks most like a deleted one.
	if _, err := s.DeleteClipsNotIn(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetClip(ctx, reaped.Hash); err != nil {
		t.Errorf("an empty scan pruned the reaped composite: %v", err)
	}
}

// testIncomingConveyorCount keeps the bounded Incoming total on the same readiness rule as the
// list it describes. A split detection checkpoint is private pipeline state, so its composite
// remains on the conveyor; only a completed proposal claims that composite into the reels list.
// This runs unchanged against SQLite and Postgres because a backend-specific JSON predicate here
// would be an easy source of a count that disagrees on one install type.
func testIncomingConveyorCount(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()

	for _, c := range []Clip{
		{Clip: clips.Clip{Hash: "draft-reel", Path: "reels/draft.mp4", Name: "Draft reel",
			Role: clips.Commercial, DurationMs: 1_180_000, IsComposite: true, Source: "archive:test"}},
		{Clip: clips.Clip{Hash: "ready-reel", Path: "reels/ready.mp4", Name: "Ready reel",
			Role: clips.Commercial, DurationMs: 1_180_000, IsComposite: true, Source: "archive:test"}},
	} {
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
			ClipHash: c.Hash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
			Disposition: pipelinestate.DispositionRunning, UpdatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertSplitProposal(ctx, splitjob.SplitProposal{
		ID: "sp-draft", ClipHash: "draft-reel", CreatedAt: time.Now().UTC(),
		Detection: &split.DetectionProgress{ScannedThroughMs: 600_000},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSplitProposal(ctx, splitjob.SplitProposal{
		ID: "sp-ready", ClipHash: "ready-reel", CreatedAt: time.Now().UTC(),
		Segments: []split.Segment{{Index: 0, StartMs: 0, EndMs: 30_000}},
	}); err != nil {
		t.Fatal(err)
	}

	bySource, err := s.CountIncomingConveyorBySource(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bySource) != 1 || bySource["archive:test"] != 1 {
		t.Errorf("Incoming conveyor count = %v, want 1 draft reel under archive:test; the ready reel has its own row", bySource)
	}
}
