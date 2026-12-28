package splitjob_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/research"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/filler/taxonomy"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/llm"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/testkit"
)

// splitMemStore is an in-memory store serving the splitter's four ports.
type splitMemStore struct {
	mu           sync.Mutex
	clips        map[string]clipstore.Clip
	proposals    map[string]splitjob.SplitProposal
	claims       map[string]string
	fingerprints map[string]creative.Fingerprint
	// roundTripProposals makes the fake cross the same JSON durability boundary as the SQL store.
	// It is opt-in because most splitter tests exercise domain behavior, while checkpoint tests
	// specifically need private in-memory fields to disappear between passes like they do live.
	roundTripProposals bool
	// Captures whether cache population incorrectly reused an expired pipeline context.
	fingerprintWriteCtxErr error
	fingerprintReadErr     error
	fingerprintWriteErr    error
	pipelines              map[string]pipelinestate.ClipPipeline
	observedEras           map[string]int // clip hash → recorded uncited era guess
	observedSources        []research.ObservationSource
}

type failingSplitStore struct {
	*splitMemStore
	operation string
	failOn    int
	calls     map[string]int
	before    func(string) error
}

type blockingGenerationStore struct {
	*splitMemStore
	reached chan struct{}
	release chan struct{}
}

type recoveringClaimStore struct {
	*splitMemStore
	firstAtPublication chan struct{}
	releaseFirst       chan struct{}
	recover            atomic.Bool
	firstRenewals      atomic.Int32
}

func (s *recoveringClaimStore) AcquireSplitProposalClaim(ctx context.Context, id, token string, at, expiresAt time.Time) (splitjob.SplitProposal, error) {
	if token == "owner-b" && s.recover.Load() {
		s.mu.Lock()
		defer s.mu.Unlock()
		p, ok := s.proposals[id]
		if !ok {
			return splitjob.SplitProposal{}, splitjob.ErrProposalGone
		}
		s.claims[id] = token
		return p, nil
	}
	return s.splitMemStore.AcquireSplitProposalClaim(ctx, id, token, at, expiresAt)
}

func (s *recoveringClaimStore) RenewSplitProposalClaim(ctx context.Context, id, token string, expiresAt time.Time) error {
	if token == "owner-a" && s.firstRenewals.Add(1) == 2 {
		close(s.firstAtPublication)
		select {
		case <-s.releaseFirst:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.splitMemStore.RenewSplitProposalClaim(ctx, id, token, expiresAt)
}

func (s *blockingGenerationStore) ReplaceSplitChildren(context.Context, string, []string, time.Time) (int, error) {
	close(s.reached)
	<-s.release
	return 0, errors.New("injected generation failure")
}

func (s *blockingGenerationStore) CompleteSplitConfirmation(context.Context, splitjob.SplitCompletion) (int, error) {
	close(s.reached)
	<-s.release
	return 0, errors.New("injected generation failure")
}

func (s *failingSplitStore) fail(operation string) error {
	if s.calls == nil {
		s.calls = map[string]int{}
	}
	s.calls[operation]++
	if s.before != nil {
		if err := s.before(operation); err != nil {
			return err
		}
	}
	failOn := s.failOn
	if failOn == 0 {
		failOn = 1
	}
	if s.operation == operation && s.calls[operation] == failOn {
		return fmt.Errorf("injected %s failure", operation)
	}
	return nil
}

func (s *failingSplitStore) UpsertClip(ctx context.Context, clip clipstore.Clip) error {
	if err := s.fail("catalog"); err != nil {
		return err
	}
	return s.splitMemStore.UpsertClip(ctx, clip)
}

func (s *failingSplitStore) SetClipTags(ctx context.Context, hash string, leaves []string) error {
	if err := s.fail("tag"); err != nil {
		return err
	}
	return s.splitMemStore.SetClipTags(ctx, hash, leaves)
}

func (s *failingSplitStore) UpsertClipPipeline(ctx context.Context, row pipelinestate.ClipPipeline) error {
	if err := s.fail("enrollment"); err != nil {
		return err
	}
	return s.splitMemStore.UpsertClipPipeline(ctx, row)
}

func (s *failingSplitStore) SetClipComposite(ctx context.Context, hash string, composite bool, at time.Time) error {
	if err := s.fail("composite"); err != nil {
		return err
	}
	return s.splitMemStore.SetClipComposite(ctx, hash, composite, at)
}

func (s *failingSplitStore) ReplaceSplitChildren(ctx context.Context, parentHash string, keep []string, at time.Time) (int, error) {
	if err := s.fail("generation"); err != nil {
		return 0, err
	}
	return s.splitMemStore.ReplaceSplitChildren(ctx, parentHash, keep, at)
}

func (s *failingSplitStore) ReleaseCompositeHolds(ctx context.Context, paths []string, at time.Time) (int, error) {
	if err := s.fail("parent filing"); err != nil {
		return 0, err
	}
	return s.splitMemStore.ReleaseCompositeHolds(ctx, paths, at)
}

func (s *failingSplitStore) MarkPipelineComplete(ctx context.Context, hash string, at time.Time) error {
	if err := s.fail("pipeline filing"); err != nil {
		return err
	}
	return s.splitMemStore.MarkPipelineComplete(ctx, hash, at)
}

func (s *failingSplitStore) DeleteSplitProposal(ctx context.Context, id string) error {
	if err := s.fail("proposal"); err != nil {
		return err
	}
	return s.splitMemStore.DeleteSplitProposal(ctx, id)
}

func (s *failingSplitStore) UpdateSplitProposal(ctx context.Context, proposal splitjob.SplitProposal) error {
	if err := s.fail("partial proposal"); err != nil {
		return err
	}
	return s.splitMemStore.UpdateSplitProposal(ctx, proposal)
}

func (s *failingSplitStore) CompletePartialSplitConfirmation(ctx context.Context, completion splitjob.SplitPartialCompletion) error {
	if err := s.fail("partial proposal"); err != nil {
		return err
	}
	return s.splitMemStore.CompletePartialSplitConfirmation(ctx, completion)
}

func (s *failingSplitStore) CompleteSplitConfirmation(ctx context.Context, completion splitjob.SplitCompletion) (int, error) {
	// These are deliberately checked before the in-memory commit. They model failures at each
	// statement inside the production transaction; none may leak an intermediate durable state.
	for _, operation := range []string{"composite", "pipeline filing", "parent filing", "proposal", "generation"} {
		if err := s.fail(operation); err != nil {
			return 0, err
		}
	}
	return s.splitMemStore.CompleteSplitConfirmation(ctx, completion)
}

func newSplitMemStore() *splitMemStore {
	return &splitMemStore{
		clips: map[string]clipstore.Clip{}, proposals: map[string]splitjob.SplitProposal{},
		claims: map[string]string{}, fingerprints: map[string]creative.Fingerprint{}, pipelines: map[string]pipelinestate.ClipPipeline{},
	}
}

// ⚠ **Keyed by HASH, because `store.UpsertClip` is `ON CONFLICT(hash)` and `store.GetClip` is
// `WHERE hash = ?`.** This map was keyed on `Path`, and that single mismatch hid two shipped bugs
// at once: `Confirm` looked the compilation up by path (so no split could ever be committed), and
// every segment was upserted with an empty hash (so a 41-segment reel collapsed into one row).
// Both were invisible here because a path-keyed fixture answers a question production never asks.
// Keep this keyed exactly as the real store is — a fixture that indexes differently from the
// thing it stands in for cannot see key confusion by construction.
func (m *splitMemStore) GetClip(_ context.Context, id string) (clipstore.Clip, bool, error) {
	c, ok := m.clips[id]
	return c, ok, nil
}

// RecordFillerEraObservation keeps a split segment's era guess. Like the real store, a zero era
// records nothing.
func (m *splitMemStore) RecordFillerEraObservation(_ context.Context, hash string, era int, source research.ObservationSource, _ time.Time) error {
	if era <= 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.observedEras == nil {
		m.observedEras = map[string]int{}
	}
	m.observedEras[hash] = era
	m.observedSources = append(m.observedSources, source)
	return nil
}

func (m *splitMemStore) ListClips(context.Context) ([]clipstore.Clip, error) {
	var out []clipstore.Clip
	for _, c := range m.clips {
		out = append(out, c)
	}
	return out, nil
}
func (m *splitMemStore) ListClipFingerprints(_ context.Context, algorithm string) (map[string]creative.Fingerprint, error) {
	if m.fingerprintReadErr != nil {
		return nil, m.fingerprintReadErr
	}
	out := make(map[string]creative.Fingerprint)
	for key, fp := range m.fingerprints {
		parts := strings.SplitN(key, "|", 2)
		if len(parts) == 2 && parts[1] == algorithm {
			out[parts[0]] = fp
		}
	}
	return out, nil
}
func (m *splitMemStore) UpsertClipFingerprint(ctx context.Context, clipHash, algorithm string, fp creative.Fingerprint) error {
	m.fingerprintWriteCtxErr = ctx.Err()
	if m.fingerprintWriteErr != nil {
		return m.fingerprintWriteErr
	}
	m.fingerprints[clipHash+"|"+algorithm] = fp
	return nil
}
func (m *splitMemStore) UpsertClip(_ context.Context, c clipstore.Clip) error {
	if old, ok := m.clips[c.Hash]; ok {
		// Match production's lifecycle preservation on conflict.
		c.RemovedAt = old.RemovedAt
		c.ParentHash = old.ParentHash
	}
	m.clips[c.Hash] = c
	return nil
}
func (m *splitMemStore) GetClipTags(_ context.Context, hash string, leavesOnly bool) ([]string, error) {
	c, ok := m.clips[hash]
	if !ok {
		return nil, fmt.Errorf("clip not found: %s", hash)
	}
	if leavesOnly {
		return append([]string(nil), c.AssertedTags...), nil
	}
	return append([]string(nil), c.Tags...), nil
}
func (m *splitMemStore) SetClipTags(_ context.Context, hash string, leaves []string) error {
	c, ok := m.clips[hash]
	if !ok {
		return fmt.Errorf("clip not found: %s", hash)
	}
	forest := taxonomy.New(taxonomy.SeedForest())
	c.AssertedTags = unionStrings(c.AssertedTags, leaves)
	c.Tags = nil
	for _, leaf := range c.AssertedTags {
		c.Tags = unionStrings(c.Tags, []string{leaf})
		c.Tags = unionStrings(c.Tags, forest.Ancestors(leaf))
	}
	c.Category = forest.PrimaryProductLeaf(c.AssertedTags)
	m.clips[hash] = c
	return nil
}
func (m *splitMemStore) GetClipPipeline(_ context.Context, hash string) (pipelinestate.ClipPipeline, bool, error) {
	row, found := m.pipelines[hash]
	return row, found, nil
}
func (m *splitMemStore) UpsertClipPipeline(_ context.Context, row pipelinestate.ClipPipeline) error {
	m.pipelines[row.ClipHash] = row
	return nil
}

func unionStrings(left, right []string) []string {
	out := append([]string(nil), left...)
	seen := make(map[string]bool, len(out)+len(right))
	for _, value := range out {
		seen[value] = true
	}
	for _, value := range right {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}
func (m *splitMemStore) ReplaceSplitChildren(_ context.Context, parentHash string, keepHashes []string, at time.Time) (int, error) {
	keep := make(map[string]bool, len(keepHashes))
	for _, hash := range keepHashes {
		keep[hash] = true
	}
	retired := 0
	for hash, c := range m.clips {
		if c.ParentHash != parentHash {
			continue
		}
		if keep[hash] {
			c.RemovedAt = time.Time{}
		} else if c.RemovedAt.IsZero() {
			c.RemovedAt = at
			retired++
		}
		m.clips[hash] = c
	}
	return retired, nil
}
func (m *splitMemStore) CompleteSplitConfirmation(ctx context.Context, completion splitjob.SplitCompletion) (int, error) {
	if m.claims[completion.ProposalID] != completion.ClaimToken {
		return 0, splitjob.ErrProposalClaimed
	}
	parent, ok := m.clips[completion.ParentHash]
	if !ok || !parent.Held {
		return 0, errors.New("parent is not held for review")
	}
	if proposal, ok := m.proposals[completion.ProposalID]; !ok || proposal.ClipHash != completion.ParentHash {
		return 0, errors.New("proposal not found")
	}
	parentPipeline, ok := m.pipelines[completion.ParentHash]
	if !ok || parentPipeline.Disposition != completion.ParentDisposition() {
		return 0, fmt.Errorf("parent pipeline is not in %s", completion.ParentDisposition())
	}
	for _, hash := range completion.ActivateHashes {
		pipeline, ok := m.pipelines[hash]
		if !ok || pipeline.Disposition != pipelinestate.DispositionReview {
			return 0, fmt.Errorf("child %s is not staged for review", hash)
		}
	}
	parent.IsComposite = true
	parent.Held = false
	m.clips[completion.ParentHash] = parent
	parentPipeline.Disposition = pipelinestate.DispositionComplete
	parentPipeline.UpdatedAt = completion.At
	m.pipelines[completion.ParentHash] = parentPipeline
	for _, hash := range completion.ActivateHashes {
		pipeline := m.pipelines[hash]
		pipeline.Disposition = pipelinestate.DispositionRunning
		pipeline.UpdatedAt = completion.At
		m.pipelines[hash] = pipeline
	}
	delete(m.proposals, completion.ProposalID)
	delete(m.claims, completion.ProposalID)
	return m.ReplaceSplitChildren(ctx, completion.ParentHash, completion.ChildHashes, completion.At)
}
func (m *splitMemStore) DeleteClip(_ context.Context, id string) error {
	delete(m.clips, id)
	return nil
}

// SetClipComposite marks the parent composite by HASH (§10 V45) — a direct lookup now that the
// map is keyed the way the real store is. It used to scan for a matching `Hash` because the key
// was the path; that workaround was the fixture quietly admitting it indexed clips differently
// from production.
func (m *splitMemStore) SetClipComposite(_ context.Context, hash string, composite bool, _ time.Time) error {
	c, ok := m.clips[hash]
	if !ok {
		return fmt.Errorf("composite target not found: %s", hash)
	}
	c.IsComposite = composite
	m.clips[hash] = c
	return nil
}
func (m *splitMemStore) ReleaseCompositeHolds(_ context.Context, paths []string, _ time.Time) (int, error) {
	wanted := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		wanted[path] = struct{}{}
	}
	updated := 0
	for hash, c := range m.clips {
		if _, ok := wanted[c.Path]; !ok {
			continue
		}
		if !c.IsComposite {
			continue
		}
		c.Held = false
		m.clips[hash] = c
		updated++
	}
	return updated, nil
}
func (m *splitMemStore) MarkPipelineComplete(_ context.Context, hash string, at time.Time) error {
	row, ok := m.pipelines[hash]
	if !ok {
		return nil
	}
	row.Disposition = pipelinestate.DispositionComplete
	row.UpdatedAt = at
	m.pipelines[hash] = row
	return nil
}
func (m *splitMemStore) UpsertSplitProposal(_ context.Context, p splitjob.SplitProposal) error {
	for id, existing := range m.proposals {
		if existing.ClipHash == p.ClipHash && id != p.ID {
			delete(m.proposals, id) // one proposal per clip, like the store's UNIQUE
		}
	}
	if m.roundTripProposals {
		p = durableProposalCopy(p)
	}
	m.proposals[p.ID] = p
	return nil
}

func durableProposalCopy(p splitjob.SplitProposal) splitjob.SplitProposal {
	copy := p
	if p.Segments != nil {
		raw, _ := json.Marshal(p.Segments)
		_ = json.Unmarshal(raw, &copy.Segments)
	}
	if p.Detection != nil {
		raw, _ := json.Marshal(p.Detection)
		var detection split.DetectionProgress
		_ = json.Unmarshal(raw, &detection)
		copy.Detection = &detection
	}
	if p.Language != nil {
		raw, _ := json.Marshal(p.Language)
		var language splitjob.SplitLanguageProgress
		_ = json.Unmarshal(raw, &language)
		copy.Language = &language
	}
	return copy
}
func (m *splitMemStore) GetSplitProposal(_ context.Context, id string) (splitjob.SplitProposal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.proposals[id]
	if !ok {
		return splitjob.SplitProposal{}, fmt.Errorf("not found")
	}
	return p, nil
}
func (m *splitMemStore) AcquireSplitProposalClaim(_ context.Context, id, token string, _, _ time.Time) (splitjob.SplitProposal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.proposals[id]
	if !ok {
		return splitjob.SplitProposal{}, splitjob.ErrProposalGone
	}
	if owner := m.claims[id]; owner != "" && owner != token {
		return splitjob.SplitProposal{}, splitjob.ErrProposalClaimed
	}
	m.claims[id] = token
	return p, nil
}
func (m *splitMemStore) RenewSplitProposalClaim(_ context.Context, id, token string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.claims[id] != token {
		return splitjob.ErrProposalClaimed
	}
	return nil
}
func (m *splitMemStore) ReleaseSplitProposalClaim(_ context.Context, id, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.claims[id] != token {
		return splitjob.ErrProposalClaimed
	}
	delete(m.claims, id)
	return nil
}
func (m *splitMemStore) DeleteSplitProposal(_ context.Context, id string) error {
	delete(m.proposals, id)
	return nil
}
func (m *splitMemStore) ListSplitProposals(context.Context) ([]splitjob.SplitProposal, error) {
	out := make([]splitjob.SplitProposal, 0, len(m.proposals))
	for _, p := range m.proposals {
		out = append(out, p)
	}
	return out, nil
}

// ⚠ REFUSES to insert, exactly as the real store does. A fake that happily created the row would
// hide the resurrection race this method exists to prevent — the class this repo has already been
// bitten by twice (a double that never refuses cannot catch a write-through-a-dead-handle bug).
func (m *splitMemStore) UpdateSplitProposal(_ context.Context, p splitjob.SplitProposal) error {
	_, ok := m.proposals[p.ID]
	if !ok {
		return fmt.Errorf("%w: %s", splitjob.ErrProposalGone, p.ID)
	}
	m.proposals[p.ID] = p
	return nil
}
func (m *splitMemStore) CompletePartialSplitConfirmation(_ context.Context, completion splitjob.SplitPartialCompletion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := completion.Proposal
	if m.claims[p.ID] != completion.ClaimToken {
		return splitjob.ErrProposalClaimed
	}
	if _, ok := m.proposals[p.ID]; !ok {
		return splitjob.ErrProposalGone
	}
	for _, hash := range completion.ActivateHashes {
		pipeline, ok := m.pipelines[hash]
		if !ok || pipeline.Disposition != pipelinestate.DispositionReview {
			return fmt.Errorf("child %s is not staged for review", hash)
		}
	}
	for _, hash := range completion.ActivateHashes {
		pipeline := m.pipelines[hash]
		pipeline.Disposition = pipelinestate.DispositionRunning
		pipeline.UpdatedAt = completion.At
		m.pipelines[hash] = pipeline
	}
	m.proposals[p.ID] = p
	delete(m.claims, p.ID)
	return nil
}

// ListTaxa serves the REAL seed forest (§10 V45a), like tagMemStore — the splitter grounds each
// segment's tags against it, so a segment tagged `toys` resolves and an off-vocabulary slug is dropped
// exactly as a directly-tagged clip is. An empty graph would ground nothing and prove nothing.
func (m *splitMemStore) ListTaxa(_ context.Context) ([]taxonomy.Taxon, error) {
	return taxonomy.SeedForest(), nil
}

// seedCompilation files a compilation and RETURNS ITS HASH — the identity every caller then hands
// to `Propose`.
//
// ⚠ Returning it is the point. Callers used to pass the PATH to `Propose`, which is an identity
// parameter, and a path-keyed fixture happily answered — so the suite asserted against a lookup
// production does not perform. Handing back the hash means no test re-derives the identity, and
// none can express "look this clip up by its location" even by accident.
func seedCompilation(st *splitMemStore, path string, durationMs int64) string {
	c := clipstore.Clip{}
	// ⚠ Hash is the IDENTITY (§10 V38c) SetClipComposite/ParentHash key on, and it must be NON-EMPTY
	// and DISTINCT from the path. Leaving it "" made SetClipComposite(clip.Hash=="") match whichever
	// empty-hash clip the map iteration reached first — the compilation OR a freshly-cut segment — an
	// intermittent "compilation not marked composite" flake ([[loomarr-fixture-collapsed-keys]]).
	c.Hash = splitFixtureIdentity(path)
	c.Path = path
	c.Name = filepath.Base(path)
	c.Role = clips.Commercial
	c.DurationMs = durationMs
	c.Source = "archive"
	c.License = "https://creativecommons.org/licenses/by/4.0/"
	c.Quality = "480p"
	st.clips[c.Hash] = c
	return c.Hash
}

func bindCompilationIdentity(t *testing.T, st *splitMemStore, oldHash, fullPath string) string {
	t.Helper()
	hash, err := asset.ClipID(fullPath)
	if err != nil {
		t.Fatal(err)
	}
	clip := st.clips[oldHash]
	delete(st.clips, oldHash)
	clip.Hash = hash
	st.clips[hash] = clip
	return hash
}

func stageParentForSplitReview(st *splitMemStore, hash string) {
	parent := st.clips[hash]
	parent.Held = true
	st.clips[hash] = parent
	st.pipelines[hash] = pipelinestate.ClipPipeline{
		ClipHash: hash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionReview, EnrolledAt: time.Now(), UpdatedAt: time.Now(),
	}
}

// splitTestStore is one store serving all four of the splitter's ports.
type splitTestStore interface {
	splitjob.SplitCatalog
	splitjob.SplitFingerprints
	splitjob.SplitChildMeta
	splitjob.SplitProposals
}

func portsOf(st splitTestStore) splitjob.SplitPorts {
	return splitjob.SplitPorts{SplitCatalog: st, SplitFingerprints: st, SplitChildMeta: st, SplitProposals: st}
}

func newSplitter(st splitTestStore, tools tools.MediaTools, provider *testkit.LLM, dropDir string) *splitjob.Splitter {
	return newSplitterLogging(st, tools, provider, dropDir, nil)
}

func newSplitterLogging(st splitTestStore, tools tools.MediaTools, provider *testkit.LLM, dropDir string, log *slog.Logger) *splitjob.Splitter {
	materializeSplitSources(st, dropDir)
	var p llm.Provider
	if provider != nil {
		p = provider
	}
	n := 0
	// ⚠ The REAL default (10s), not 0. The suite should exercise the number production runs with:
	// a splitter built with no floor would pass tests that the live 10s floor then fails, which is
	// exactly how the sub-floor problem stayed invisible until it was measured on a real reel.
	return splitjob.NewSplitter(portsOf(st), tools, p, dropDir,
		func() time.Duration { return 10 * time.Second },
		func() string { n++; return fmt.Sprintf("sp_%d", n) },
		func() time.Time { return time.Unix(1_800_000_000, 0).UTC() }, log)
}

func splitFixtureBytes(path string) []byte {
	return []byte("real split source fixture: " + path)
}

func splitFixtureIdentity(path string) string {
	contents := splitFixtureBytes(path)
	id, err := asset.ClipIDFromReaderAt(bytes.NewReader(contents), int64(len(contents)))
	if err != nil {
		panic(fmt.Sprintf("split fixture identity: %v", err))
	}
	return id
}

func materializeSplitSources(st splitjob.SplitCatalog, root string) {
	clips, err := st.ListClips(context.Background())
	if err != nil {
		panic(fmt.Sprintf("list split fixture clips: %v", err))
	}
	for _, clip := range clips {
		path := filepath.Join(root, filepath.FromSlash(clip.Path))
		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			panic(fmt.Sprintf("stat split fixture source %s: %v", path, err))
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			panic(fmt.Sprintf("create split fixture source directory: %v", err))
		}
		if err := os.WriteFile(path, splitFixtureBytes(clip.Path), 0o600); err != nil {
			panic(fmt.Sprintf("write split fixture source: %v", err))
		}
	}
}
