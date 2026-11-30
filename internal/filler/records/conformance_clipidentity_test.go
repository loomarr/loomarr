package records

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/enrichment"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/research"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/defects"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// An internal transform changes the content hash without changing what the clip means to the
// operator. Every durable reference must follow in one transaction; otherwise a rescan produces
// a fresh hash-titled row while tags, lineage, pipeline progress and channel overrides stay on an
// orphan identity.
func testClipIdentityReplacement(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()

	old := sampleClip("old-content", "Burger Barn 1993", clips.Commercial, 1993, clips.Kids, "fast_food")
	old.ParentHash = "parent-reel"
	old.Held = true
	old.Transcript = "two all beef patties"
	if err := s.UpsertClip(ctx, old); err != nil {
		t.Fatal(err)
	}
	saveFillerSources(t, s, "youtube:ads")
	run := acquisition.AcquisitionRun{
		ID: "identity-acquisition", Trigger: acquisition.TriggerSource, SourceID: "youtube:ads",
		Status: acquisition.RunSuccess, Requested: 1, Fetched: 1,
		StartedAt: now, CompletedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertAcquisitionRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	artifact := acquisition.Artifact{
		ID: "identity-artifact", AcquisitionID: run.ID, SourceID: run.SourceID,
		Provider: "youtube", SourceURL: "https://www.youtube.com/watch?v=identity-artifact",
		RemoteID: "identity-artifact", MediaPath: old.Path,
		MediaSHA256: strings.Repeat("a", 64), MediaBytes: 42, ClipHash: old.Hash,
		State: acquisition.ArtifactConsumed, CompletedAt: now, UpdatedAt: now,
	}
	if err := s.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{artifact}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertClipFingerprint(ctx, old.Hash, "creative-test", frames(1, 2, 3)); err != nil {
		t.Fatal(err)
	}
	child := sampleClip("child", "Child", clips.Commercial, 1993, clips.Kids, "toys")
	child.ParentHash = old.Hash
	if err := s.UpsertClip(ctx, child); err != nil {
		t.Fatal(err)
	}

	if err := s.SetClipTags(ctx, old.Hash, []string{"cereal"}); err != nil {
		t.Fatal(err)
	}
	pipeline := pipelinestate.ClipPipeline{
		ClipHash: old.Hash, Stage: pipelinestate.StageTranscode, Status: pipelinestate.StatusRunning,
		Disposition: pipelinestate.DispositionRunning, EnrolledAt: now, UpdatedAt: now,
	}
	if err := s.UpsertClipPipeline(ctx, pipeline); err != nil {
		t.Fatal(err)
	}
	proposal := splitjob.SplitProposal{ID: "proposal", ClipHash: old.Hash, CreatedAt: now}
	if err := s.UpsertSplitProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	channel := sampleChannel("clip-ref", 711, now)
	channel.Policy.Filler = &schedule.FillerSelection{
		Pinned: []string{"keep", old.Hash}, Excluded: []string{old.Hash, "other"},
	}
	channel, err := s.SaveChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}

	replacement := old
	replacement.Hash = "new-content"
	replacement.Path = "ne/wc/new-content.mp4"
	replacement.DurationMs = 30_033
	replacement.Quality = "480p"
	replacement.UpdatedAt = now.Add(time.Minute)
	if err := s.ReplaceClipIdentity(ctx, old.Hash, replacement); err != nil {
		t.Fatal(err)
	}

	if _, err := s.GetClip(ctx, old.Hash); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old identity still resolves: %v", err)
	}
	got, err := s.GetClip(ctx, replacement.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != old.Name || got.Source != old.Source || got.ParentHash != old.ParentHash ||
		got.Transcript != old.Transcript || !got.Held {
		t.Errorf("metadata did not follow identity replacement: %+v", got)
	}
	if got.Path != replacement.Path || got.DurationMs != replacement.DurationMs || got.Quality != replacement.Quality {
		t.Errorf("transformed facts were not installed: %+v", got)
	}
	if len(got.Tags) == 0 {
		t.Error("taxonomy tags stayed behind on the old identity")
	}
	if row, found, err := s.GetClipPipeline(ctx, replacement.Hash); err != nil || !found || row.Stage != pipelinestate.StageTranscode {
		t.Errorf("pipeline did not follow replacement: %+v, %v, %v", row, found, err)
	}
	if _, found, err := s.GetClipPipeline(ctx, old.Hash); err != nil || found {
		t.Errorf("old pipeline row survived: found=%v err=%v", found, err)
	}
	proposals, err := s.ListSplitProposals(ctx)
	if err != nil || len(proposals) != 1 || proposals[0].ClipHash != replacement.Hash {
		t.Errorf("split proposal did not follow replacement: %+v (%v)", proposals, err)
	}
	gotChild, err := s.GetClip(ctx, child.Hash)
	if err != nil || gotChild.ParentHash != replacement.Hash {
		t.Errorf("child lineage did not follow replacement: %+v (%v)", gotChild, err)
	}
	gotChannel, err := s.GetChannel(ctx, channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotChannel.Policy.Filler == nil || gotChannel.Policy.Filler.Pinned[1] != replacement.Hash ||
		gotChannel.Policy.Filler.Excluded[0] != replacement.Hash {
		t.Errorf("channel overrides did not follow replacement: %+v", gotChannel.Policy.Filler)
	}
	if gotChannel.Revision != channel.Revision+1 {
		t.Errorf("channel policy rekey revision = %d, want %d", gotChannel.Revision, channel.Revision+1)
	}
	if _, found, err := cachedClipFingerprint(ctx, s, old.Hash, "creative-test"); err != nil || found {
		t.Errorf("old-byte fingerprint survived identity replacement: found=%v err=%v", found, err)
	}
	if _, found, err := cachedClipFingerprint(ctx, s, replacement.Hash, "creative-test"); err != nil || found {
		t.Errorf("old-byte fingerprint was re-keyed onto replacement bytes: found=%v err=%v", found, err)
	}
	gotArtifact, found, err := s.AcquisitionArtifactForClip(ctx, replacement.Path, replacement.Hash)
	if err != nil || !found || gotArtifact.ID != artifact.ID || gotArtifact.ClipHash != replacement.Hash {
		t.Errorf("acquisition provenance did not follow replacement: %+v, found=%v err=%v", gotArtifact, found, err)
	}
}

// A Ready clip has been screened, enriched and researched. When its bytes are re-encoded, that
// history is about the same content and moves with it, including the web-research ledger, whose
// foreign key to clips(hash) has no ON UPDATE and used to make the re-key fail outright (#2121).
func testReadyClipIdentityReplacement(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 2, 18, 0, 0, 0, time.UTC)

	old := sampleClip("ready-old-bytes", "Soda Splash 1991", clips.Commercial, 1991, clips.Kids, "drinks")
	old.Held, old.UpdatedAt = true, at
	if err := s.UpsertClip(ctx, old); err != nil {
		t.Fatal(err)
	}
	attempt := research.WebAttempt{ClipHash: old.Hash, InputRevision: 2,
		AdapterVersion: "web-v1:brave", ReservedAt: at}
	if _, err := s.ReserveFillerResearchWebRequest(ctx, "2026-11", research.WebProviderBrave, 5, attempt); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ApplyFillerEnrichment(ctx, enrichment.State{
		ClipHash: old.Hash, Axis: enrichment.AxisRole, Status: enrichment.StatusComplete,
		Value: enrichment.Value{Text: "commercial"},
		Evidence: enrichment.Evidence{Kind: enrichment.EvidenceItem, Reference: "item.title", Confidence: 100,
			Producer: enrichment.DeterministicProducer, ProducerVersion: enrichment.DeterministicProducerVersion,
			ObservedAt: at},
	}, at); err != nil {
		t.Fatal(err)
	}
	saveAcquisitionRun(t, s, "ready-acquisition")
	pipeline := pipelinestate.ClipPipeline{
		ClipHash: old.Hash, AcquisitionID: "ready-acquisition", Stage: pipelinestate.StageFinish,
		Status: pipelinestate.StatusRunning, Progress: 100, Disposition: pipelinestate.DispositionRunning,
		EnrolledAt: at, UpdatedAt: at,
	}
	for _, stage := range pipelinestate.StageOrder[:len(pipelinestate.StageOrder)-1] {
		pipeline.Stages = append(pipeline.Stages, pipelinestate.StageRecord{Stage: stage, Status: pipelinestate.StatusDone, At: at})
	}
	if err := s.UpsertClipPipeline(ctx, pipeline); err != nil {
		t.Fatal(err)
	}
	pipeline.Status, pipeline.Disposition = pipelinestate.StatusDone, pipelinestate.DispositionReady
	pipeline.Stages = append(pipeline.Stages, pipelinestate.StageRecord{Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone, At: at})
	if err := s.CommitFillerReady(ctx, filler.ReadyCommit{Pipeline: pipeline, Event: filler.ReadyEvent{
		ID: "ready:" + old.Hash, ClipHash: old.Hash, AcquisitionID: pipeline.AcquisitionID,
		Enrollment: filler.Enrollment{Kind: filler.EnrollmentAcquisition, Reference: pipeline.AcquisitionID},
		Placement:  clips.PlacementBreakBody, CreatedAt: at,
	}}); err != nil {
		t.Fatal(err)
	}
	reencoded := old
	reencoded.Hash, reencoded.Path = "ready-new-bytes", "re/ad/ready-new-bytes.mp4"
	reencoded.UpdatedAt = at.Add(time.Hour)
	if err := s.ReplaceClipIdentity(ctx, old.Hash, reencoded); err != nil {
		t.Fatalf("re-key a researched Ready clip: %v", err)
	}

	moved := attempt
	moved.ClipHash = reencoded.Hash
	if _, err := s.ReserveFillerResearchWebRequest(ctx, "2026-11", research.WebProviderBrave, 5, moved); !errors.Is(err, research.ErrWebSearchAttempted) {
		t.Errorf("web-research attempt did not follow the re-key: reserve again = %v, want already attempted", err)
	}
	if axes, err := s.ListFillerEnrichment(ctx, reencoded.Hash); err != nil || len(axes) != 1 {
		t.Errorf("enrichment did not follow the re-key: %+v, %v", axes, err)
	}
	if axes, err := s.ListFillerEnrichment(ctx, old.Hash); err != nil || len(axes) != 0 {
		t.Errorf("enrichment stayed on the retired identity: %+v, %v", axes, err)
	}
	if event, found, err := s.GetFillerReadyEvent(ctx, reencoded.Hash); err != nil || !found || event.ID != "ready:"+old.Hash {
		t.Errorf("ready event did not follow the re-key: %+v, found=%v err=%v", event, found, err)
	}
}

// #2121: an airing clip switches to its re-encode in one transaction. The re-key drops the record
// measured on the old bytes and the replacement's takes its place under the new hash; a record
// the store refuses rolls the whole switch back, so the clip still airs under its old identity.
func testAiringClipReplacement(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 2, 18, 0, 0, 0, time.UTC)
	old := sampleClip("airing-old-bytes", "Soda Splash 1991", clips.Commercial, 1991, clips.Kids, "drinks")
	old.UpdatedAt = at
	if err := s.UpsertClip(ctx, old); err != nil {
		t.Fatal(err)
	}
	record := func(blur float64) defects.Record {
		r := defects.Readings{Version: defects.MeasurementVersion, Width: 640, Height: 480, Frames: 40, BlurMean: blur}
		a := defects.Assess(r, old.Era)
		verdict, reason := defects.Decide(a, nil)
		return defects.Record{ClipHash: old.Hash, Readings: r, Era: old.Era, Assessment: a,
			Verdict: verdict, VerdictReason: reason, MeasuredAt: at}
	}
	if err := s.UpsertClipDefects(ctx, record(4)); err != nil {
		t.Fatal(err)
	}
	reencoded := old
	reencoded.Hash, reencoded.Path = "airing-new-bytes", "ai/ri/airing-new-bytes.mp4"
	reencoded.UpdatedAt = at.Add(time.Hour)

	if err := s.ReplaceAiringClip(ctx, old.Hash, reencoded, defects.Record{}); err == nil {
		t.Fatal("a switch with no defect verdict committed")
	}
	if _, err := s.GetClip(ctx, old.Hash); err != nil {
		t.Fatalf("a refused switch moved the clip: %v", err)
	}
	if _, found, err := s.GetClipDefects(ctx, old.Hash); err != nil || !found {
		t.Fatalf("a refused switch dropped the airing clip's record: found=%v %v", found, err)
	}

	replacement := record(3)
	if err := s.ReplaceAiringClip(ctx, old.Hash, reencoded, replacement); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.GetClipDefects(ctx, old.Hash); err != nil || found {
		t.Errorf("the old bytes' record outlived the switch: found=%v %v", found, err)
	}
	got, found, err := s.GetClipDefects(ctx, reencoded.Hash)
	if err != nil || !found || got.Readings.BlurMean != 3 || got.Verdict != replacement.Verdict {
		t.Errorf("new bytes' record = %+v found=%v %v", got, found, err)
	}
	if c, err := s.GetClip(ctx, reencoded.Hash); err != nil || c.Path != reencoded.Path {
		t.Errorf("clip after switch = %+v, %v", c, err)
	}
}

// A transform may legitimately preserve the content hash: remuxing an already-normalized clip
// can produce byte-for-byte identical output. That is an update to transformed facts, not a
// re-key, and must not run self-referential updates through unique sibling keys.
func testClipIdentityReplacementSameHash(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()

	clip := sampleClip("unchanged-content", "Already normalized", clips.Commercial, 1995, clips.General, "")
	clip.Path = "un/ch/unchanged-content.mkv"
	clip.TunarrProgramID = "old-program"
	if err := s.UpsertClip(ctx, clip); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertClipFingerprint(ctx, clip.Hash, "creative-test", frames(1, 2, 3)); err != nil {
		t.Fatal(err)
	}
	pipeline := pipelinestate.ClipPipeline{
		ClipHash: clip.Hash, Stage: pipelinestate.StageTranscode, Status: pipelinestate.StatusRunning,
		Disposition: pipelinestate.DispositionRunning, EnrolledAt: now, UpdatedAt: now,
	}
	if err := s.UpsertClipPipeline(ctx, pipeline); err != nil {
		t.Fatal(err)
	}

	updated := clip
	updated.Path = "un/ch/unchanged-content.mp4"
	updated.DurationMs = 30_033
	updated.Quality = "480p"
	updated.UpdatedAt = now.Add(time.Minute)
	if err := s.ReplaceClipIdentity(ctx, clip.Hash, updated); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetClip(ctx, clip.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != updated.Path || got.DurationMs != updated.DurationMs || got.Quality != updated.Quality {
		t.Errorf("same-identity transformed facts = %+v, want path %q duration %d quality %q",
			got, updated.Path, updated.DurationMs, updated.Quality)
	}
	if got.TunarrProgramID != "" {
		t.Errorf("Tunarr program id = %q, want cleared after path change", got.TunarrProgramID)
	}
	// Once Tunarr knows the canonical path, an idempotent retry at that same path must not
	// manufacture registration work. This also pins the CASE expression to the pre-update path
	// semantics shared by SQLite and Postgres.
	got.TunarrProgramID = "canonical-program"
	if err := s.UpsertClip(ctx, got); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceClipIdentity(ctx, got.Hash, got); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetClip(ctx, clip.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if got.TunarrProgramID != "canonical-program" {
		t.Errorf("same-path retry cleared Tunarr program id: %q", got.TunarrProgramID)
	}
	if row, found, err := s.GetClipPipeline(ctx, clip.Hash); err != nil || !found || row.Stage != pipelinestate.StageTranscode {
		t.Errorf("same-identity pipeline changed: %+v, found=%v err=%v", row, found, err)
	}
	if cached, found, err := cachedClipFingerprint(ctx, s, clip.Hash, "creative-test"); err != nil || !found || len(cached) != 3 {
		t.Errorf("fingerprint for unchanged bytes = (%v, %v, %v), want preserved", cached, found, err)
	}
}

// testClipFingerprintCache pins the cache's two correctness properties on both backends: only an
// exact content+algorithm key hits, and catalog pruning removes sibling-table orphans.
func testClipFingerprintCache(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	one := sampleClip("fingerprint-one", "One", clips.Commercial, 1993, clips.General, "")
	two := sampleClip("fingerprint-two", "Two", clips.Commercial, 1994, clips.General, "")
	if err := s.UpsertClip(ctx, one); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertClip(ctx, two); err != nil {
		t.Fatal(err)
	}

	if err := s.UpsertClipFingerprint(ctx, one.Hash, "creative-test", frames()); err == nil {
		t.Fatal("empty fingerprint was persisted")
	}
	want := creative.Fingerprint{DurationMs: 30_000, Video: []uint64{0, 1, ^uint64(0)}, Audio: []uint32{5, creative.QuietHop}}
	if err := s.UpsertClipFingerprint(ctx, one.Hash, "creative-test", want); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListClipFingerprints(ctx, "creative-test")
	if got := all[one.Hash]; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("fingerprint round-trip = (%+v, %v), want %+v", got, err, want)
	}
	if _, found, err := cachedClipFingerprint(ctx, s, one.Hash, "creative-other"); err != nil || found {
		t.Errorf("different algorithm hit the cache: found=%v err=%v", found, err)
	}
	if err := s.UpsertClipFingerprint(ctx, one.Hash, "creative-test", frames(9)); err != nil {
		t.Fatal(err)
	}
	got, found, err := cachedClipFingerprint(ctx, s, one.Hash, "creative-test")
	if err != nil || !found || len(got) != 1 || got[0] != 9 {
		t.Errorf("idempotent upsert = (%v, %v, %v), want [9]", got, found, err)
	}
	if err := s.UpsertClipFingerprint(ctx, two.Hash, "creative-test", frames(7)); err != nil {
		t.Fatal(err)
	}

	// Keep only clip two. The cache has no FK by design, so DeleteClipsNotIn owns this cleanup.
	if _, err := s.DeleteClipsNotIn(ctx, []string{two.Hash}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := cachedClipFingerprint(ctx, s, one.Hash, "creative-test"); err != nil || found {
		t.Errorf("pruned clip left an orphan fingerprint: found=%v err=%v", found, err)
	}
	if got, found, err := cachedClipFingerprint(ctx, s, two.Hash, "creative-test"); err != nil || !found || len(got) != 1 || got[0] != 7 {
		t.Errorf("kept clip lost its fingerprint: got=%v found=%v err=%v", got, found, err)
	}
}

// testClipDefects pins the defect floor's record (#2034): it round-trips, a later measurement
// replaces it, a re-key drops it because it describes the old bytes, and a pruned clip takes its
// record with it.
func testClipDefects(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	one := sampleClip("defects-one", "One", clips.Commercial, 1988, clips.General, "")
	two := sampleClip("defects-two", "Two", clips.Commercial, 2012, clips.General, "")
	for _, c := range []Clip{one, two} {
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	record := func(hash string, era int, blur float64, j *defects.Judgement) defects.Record {
		r := defects.Readings{Version: defects.MeasurementVersion, Width: 640, Height: 480, Frames: 40, BlurMean: blur}
		a := defects.Assess(r, era)
		verdict, reason := defects.Decide(a, j)
		return defects.Record{ClipHash: hash, Readings: r, Era: era, Assessment: a, Judgement: j,
			Verdict: verdict, VerdictReason: reason, MeasuredAt: now}
	}
	if err := s.UpsertClipDefects(ctx, defects.Record{ClipHash: one.Hash}); err == nil {
		t.Fatal("a record with no measurement or verdict version was stored")
	}
	unjudged := record(one.Hash, 1988, 4, nil)
	unjudged.Verdict = ""
	if err := s.UpsertClipDefects(ctx, unjudged); err == nil {
		t.Fatal("a record with no verdict was stored")
	}
	if err := s.UpsertClipDefects(ctx, record(one.Hash, 1988, 4, nil)); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertClipDefects(ctx, record(one.Hash, 2012, 11, nil)); err != nil {
		t.Fatal(err)
	}
	// Borderline tape softness, settled by the judge: the ruling round-trips with the record.
	ruled := &defects.Judgement{Version: defects.JudgeVersion, Ruling: defects.RulingPass, Reason: "clean enough", Model: "m1"}
	if err := s.UpsertClipDefects(ctx, record(two.Hash, 1988, 8.5, ruled)); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListClipDefects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := record(one.Hash, 2012, 11, nil); !reflect.DeepEqual(got[one.Hash], want) {
		t.Fatalf("record = %+v, want the later measurement %+v", got[one.Hash], want)
	}
	if got[one.Hash].Assessment.Outcome != defects.Fail || got[one.Hash].Verdict != defects.VerdictFail {
		t.Fatalf("an HD-era blur of 11 was recorded as %q / %q", got[one.Hash].Assessment.Outcome, got[one.Hash].Verdict)
	}
	if want := record(two.Hash, 1988, 8.5, ruled); !reflect.DeepEqual(got[two.Hash], want) || got[two.Hash].Verdict != defects.VerdictPass {
		t.Fatalf("judged record = %+v, want %+v", got[two.Hash], want)
	}

	// The maintainer's labels (#2034 step 4c): only on a measured clip, for the era its record was
	// judged against, kept when the clip is judged again, cleared by an empty label.
	if err := s.SetClipDefectLabel(ctx, "never-measured", defects.LabelFail, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("labelling a clip with no record = %v, want ErrNotFound", err)
	}
	if err := s.SetClipDefectLabel(ctx, one.Hash, "maybe", now); err == nil {
		t.Fatal("an unknown label was stored")
	}
	if err := s.SetClipDefectLabel(ctx, one.Hash, defects.LabelFail, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClipDefectLabel(ctx, two.Hash, defects.LabelPass, now); err != nil {
		t.Fatal(err)
	}
	// Re-dated after labelling: the label keeps the era it was given for.
	if err := s.UpsertClipDefects(ctx, record(one.Hash, 1999, 11, nil)); err != nil {
		t.Fatal(err)
	}
	labels, err := s.ListClipDefectLabels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	labelTwo := clipstore.ClipDefectLabel{Label: defects.LabelPass, Era: 1988, LabelledAt: now}
	if want := map[string]clipstore.ClipDefectLabel{
		one.Hash: {Label: defects.LabelFail, Era: 2012, LabelledAt: now}, two.Hash: labelTwo,
	}; !reflect.DeepEqual(labels, want) {
		t.Fatalf("labels = %+v, want %+v: judging again must keep a label and the era it was given for", labels, want)
	}
	if err := s.SetClipDefectLabel(ctx, one.Hash, "", now); err != nil {
		t.Fatal(err)
	}
	if labels, err = s.ListClipDefectLabels(ctx); err != nil || len(labels) != 1 || labels[two.Hash] != labelTwo {
		t.Fatalf("labels after clearing one = %+v (%v), want only two's", labels, err)
	}

	transformed := two
	transformed.Hash = "defects-two-conditioned"
	if err := s.ReplaceClipIdentity(ctx, two.Hash, transformed); err != nil {
		t.Fatal(err)
	}
	got, err = s.ListClipDefects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := got[two.Hash]; kept || len(got) != 1 {
		t.Fatalf("records after re-key = %v, want only clip one's: the old bytes' verdict must not survive", got)
	}
	if labels, err = s.ListClipDefectLabels(ctx); err != nil || len(labels) != 0 {
		t.Fatalf("labels after re-key = %+v (%v), want none: a label describes the old bytes", labels, err)
	}
	if _, err := s.DeleteClipsNotIn(ctx, []string{transformed.Hash}); err != nil {
		t.Fatal(err)
	}
	got, err = s.ListClipDefects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("records = %v, want none: one was pruned with its clip, two re-keyed onto new bytes", got)
	}
}

// testCompositeLineage pins the V45 composite/lineage invariants (§10): a composite is excluded from
// the default listing (the pod-assembly path), its segments link back via parent_hash, and neither
// is_composite nor parent_hash is clobbered by a re-sync.
func testCompositeLineage(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()

	// A composite (the recorded break) and two segments split out of it.
	comp := sampleClip("break1", "wktl-1996.mp4", clips.Commercial, 1996, clips.General, "")
	comp.DurationMs = 971_000
	if err := s.UpsertClip(ctx, comp); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClipComposite(ctx, comp.Hash, true, now); err != nil {
		t.Fatal(err)
	}
	seg1 := sampleClip("seg1", "aw-root-beer.mp4", clips.Commercial, 1996, clips.General, "fast_food")
	seg1.ParentHash = comp.Hash
	seg2 := sampleClip("seg2", "drumstick-shack.mp4", clips.Commercial, 1996, clips.General, "fast_food")
	seg2.ParentHash = comp.Hash
	if err := s.UpsertClip(ctx, seg1); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertClip(ctx, seg2); err != nil {
		t.Fatal(err)
	}

	// ⚠ THE load-bearing exclusion: a composite must NOT appear in the default (pod-assembly) listing.
	// Airing a 16-minute break as one "commercial" is the bug the flag removes.
	def, _ := s.ListClips(ctx, ClipFilter{})
	for _, c := range def {
		if c.Hash == comp.Hash {
			t.Errorf("composite %q appeared in the default listing — pod assembly would air a 16-min block as one commercial", comp.Hash)
		}
	}
	// The two segments ARE airable and present by default.
	if !containsHash(def, seg1.Hash) || !containsHash(def, seg2.Hash) {
		t.Errorf("segments missing from the default listing — they are the airable clips")
	}

	// Opt-in surfaces the composite (the catalog/lineage view).
	withComp, _ := s.ListClips(ctx, ClipFilter{IncludeComposites: true})
	if !containsHash(withComp, comp.Hash) {
		t.Errorf("IncludeComposites did not surface the composite")
	}
	only, _ := s.ListClips(ctx, ClipFilter{CompositesOnly: true})
	if len(only) != 1 || only[0].Hash != comp.Hash {
		t.Errorf("CompositesOnly = %d clips, want just the composite", len(only))
	}

	// Lineage: the segments of one composite, by parent_hash.
	kids, _ := s.ListClips(ctx, ClipFilter{ParentHash: comp.Hash})
	if len(kids) != 2 {
		t.Errorf("parent_hash query returned %d segments, want 2", len(kids))
	}
	for _, k := range kids {
		if k.ParentHash != comp.Hash {
			t.Errorf("segment %q parent_hash = %q, want %q", k.Hash, k.ParentHash, comp.Hash)
		}
	}

	// ⚠ A re-sync (the folder scan finding the original file) must NOT flip the composite back to
	// airable, nor blank a segment's lineage — is_composite/parent_hash are omitted from DO UPDATE.
	resync := comp
	resync.IsComposite = false // the scan-built Clip knows nothing of the composite mark
	if err := s.UpsertClip(ctx, resync); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetClip(ctx, comp.Hash)
	if !got.IsComposite {
		t.Errorf("is_composite lost on re-sync — UpsertClip must omit it from DO UPDATE, else a confirmed break re-airs")
	}
	resyncSeg := seg1
	resyncSeg.ParentHash = "" // the scan does not know whose segment this is
	if err := s.UpsertClip(ctx, resyncSeg); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetClip(ctx, seg1.Hash)
	if got.ParentHash != comp.Hash {
		t.Errorf("parent_hash = %q after re-sync, want it PRESERVED — UpsertClip must omit it from DO UPDATE", got.ParentHash)
	}

	// A completed re-split replaces the old generation atomically. seg2 is explicitly pinned and
	// therefore survives even though the new detector did not reproduce it; seg1 is retired but
	// remains recoverable as a tombstoned row. A newly accepted hash is restored if an earlier
	// generation had already tombstoned it.
	seg3 := sampleClip("seg3", "better-cut.mp4", clips.Commercial, 1996, clips.General, "drinks")
	seg3.ParentHash = comp.Hash
	if err := s.UpsertClip(ctx, seg3); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetClipsRemoved(ctx, []string{seg3.Path}, now); err != nil {
		t.Fatal(err)
	}
	ch := sampleChannel("pinned-split-child", 809, time.Time{})
	ch.Policy.Filler = &schedule.FillerSelection{Pinned: []string{seg2.Hash}}
	if _, err := s.SaveChannel(ctx, ch); err != nil {
		t.Fatal(err)
	}
	retired, err := s.ReplaceSplitChildren(ctx, comp.Hash, []string{seg3.Hash}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if retired != 1 {
		t.Errorf("retired = %d, want only superseded unpinned seg1", retired)
	}
	active, err := s.ListClips(ctx, ClipFilter{ParentHash: comp.Hash})
	if err != nil {
		t.Fatal(err)
	}
	if containsHash(active, seg1.Hash) || !containsHash(active, seg2.Hash) || !containsHash(active, seg3.Hash) {
		t.Errorf("active replacement generation = %+v, want pinned seg2 + new seg3", active)
	}
	all, err := s.ListClips(ctx, ClipFilter{ParentHash: comp.Hash, IncludeRemoved: true})
	if err != nil {
		t.Fatal(err)
	}
	if !containsHash(all, seg1.Hash) {
		t.Error("superseded seg1 row was deleted instead of tombstoned")
	}
}

// testCreativeIdentityMerge pins #2033's merge on both backends: folding a losing copy into its
// survivor carries every airing, play, variant link, earlier inferior copy, curated name and
// channel override onto the survivor, deletes the loser's rows, and remembers both of its
// identities so neither is catalogued again.
func testCreativeIdentityMerge(t *testing.T, newStore NewStoreFunc) {
	s := newStore(t)
	ctx := context.Background()
	now := time.UnixMilli(1_800_000_000_000).UTC()
	mustSaveChannel(t, s, sampleChannel("channel-a", 1, time.Time{}))
	mustSaveChannel(t, s, sampleChannel("channel-b", 2, time.Time{}))
	loser := sampleClip("loser", "Burger Barn (curated)", clips.Commercial, 1988, clips.General, "food")
	loser.NameSource = clips.NameFromCurated
	survivor := sampleClip("survivor", "Untitled commercial", clips.Commercial, 1988, clips.General, "food")
	survivor.NameSource = clips.NameFromGrounded
	cutDown := sampleClip("cut-down", "Burger Barn 15", clips.Commercial, 1988, clips.General, "food")
	earlier := sampleClip("earlier-copy", "Burger Barn", clips.Commercial, 1988, clips.General, "food")
	for _, c := range []Clip{loser, survivor, cutDown, earlier} {
		if err := s.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	// One airing on each copy, one channel each; the loser's is the later one.
	if _, err := s.RecordClipPlay(ctx, "channel-a", survivor.Hash, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordClipPlay(ctx, "channel-b", loser.Hash, now.Add(time.Hour), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkClipVariants(ctx, loser.Hash, cutDown.Hash); err != nil {
		t.Fatal(err)
	}
	if err := s.MergeInferiorCopy(ctx, InferiorCopy{
		ClipHash: earlier.Hash, SourceHash: "earlier-source", SurvivorHash: loser.Hash, DecidedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	channel := sampleChannel("pinned", 3, now)
	channel.Policy.Filler = &schedule.FillerSelection{Pinned: []string{loser.Hash}}
	if _, err := s.SaveChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}

	if err := s.MergeInferiorCopy(ctx, InferiorCopy{ClipHash: survivor.Hash, SourceHash: "x", SurvivorHash: survivor.Hash}); err == nil {
		t.Fatal("a clip merged into itself")
	}
	if err := s.MergeInferiorCopy(ctx, InferiorCopy{ClipHash: "gone", SourceHash: "x", SurvivorHash: survivor.Hash}); err == nil {
		t.Fatal("a missing clip merged")
	}
	// The loser's defect record describes bytes that are about to be deleted (#2034).
	readings := defects.Readings{Version: defects.MeasurementVersion, Width: 640, Height: 480, Frames: 40}
	if err := s.UpsertClipDefects(ctx, defects.Record{
		ClipHash: loser.Hash, Readings: readings, Era: 1988, Assessment: defects.Assess(readings, 1988),
		Verdict: defects.VerdictPass, MeasuredAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.MergeInferiorCopy(ctx, InferiorCopy{
		ClipHash: loser.Hash, SourceHash: "loser-source", SurvivorHash: survivor.Hash, DecidedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := s.GetClip(ctx, loser.Hash); err == nil {
		t.Error("the losing copy's catalog row survived the merge")
	}
	if records, err := s.ListClipDefects(ctx); err != nil {
		t.Fatal(err)
	} else if _, ok := records[loser.Hash]; ok {
		t.Error("the losing copy's defect record survived the merge")
	}
	got, err := s.GetClip(ctx, survivor.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if got.PlayCount != 2 || !got.LastPlayedAt.Equal(now.Add(time.Hour)) {
		t.Errorf("survivor plays = %d, last %v; want both copies' 2, latest %v", got.PlayCount, got.LastPlayedAt, now.Add(time.Hour))
	}
	if got.Name != loser.Name || got.NameSource != clips.NameFromCurated {
		t.Errorf("survivor name = %q (%s), want the curated %q", got.Name, got.NameSource, loser.Name)
	}
	exposure, err := exposuresBefore(ctx, s, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if exposure[survivor.Hash].PlayCount != 2 || exposure[loser.Hash].PlayCount != 0 {
		t.Errorf("household rotation = %+v, want both airings on the survivor", exposure)
	}
	variants, err := s.ListClipVariants(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(variants[cutDown.Hash], []string{survivor.Hash}) || len(variants[loser.Hash]) != 0 {
		t.Errorf("variant links = %v, want the cut-down linked to the survivor only", variants)
	}
	inferior, err := s.InferiorCopyHashes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{loser.Hash, "loser-source", earlier.Hash, "earlier-source"} {
		if !inferior[h] {
			t.Errorf("inferior identity %q was not remembered: %v", h, inferior)
		}
	}
	if inferior[survivor.Hash] {
		t.Error("the survivor was remembered as inferior")
	}
	gotChannel, err := s.GetChannel(ctx, channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotChannel.Policy.Filler == nil || !reflect.DeepEqual(gotChannel.Policy.Filler.Pinned, []string{survivor.Hash}) {
		t.Errorf("channel pin did not follow the merge: %+v", gotChannel.Policy.Filler)
	}

	// A transform that files new bytes carries it to the new hash: the cut-down stays a variant,
	// airings still rest the ad, and copies that lost to it still name a live survivor.
	conditioned := got
	conditioned.Hash = "survivor-conditioned"
	if err := s.ReplaceClipIdentity(ctx, survivor.Hash, conditioned); err != nil {
		t.Fatal(err)
	}
	variants, err = s.ListClipVariants(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(variants[cutDown.Hash], []string{conditioned.Hash}) || len(variants[survivor.Hash]) != 0 {
		t.Errorf("variant links after re-key = %v, want the cut-down linked to %q", variants, conditioned.Hash)
	}
	exposure, err = exposuresBefore(ctx, s, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if exposure[conditioned.Hash].PlayCount != 2 || exposure[survivor.Hash].PlayCount != 0 {
		t.Errorf("household rotation after re-key = %+v, want both airings on %q", exposure, conditioned.Hash)
	}
}
