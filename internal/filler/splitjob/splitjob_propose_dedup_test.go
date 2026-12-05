package splitjob_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// Dedup flags a segment matching a catalog clip — and never matches the
// compilation itself.
func TestPropose_DedupFlagsExistingClips(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/1987.mp4", 60_000)
	existing := clipstore.Clip{}
	// ⚠ A distinct, non-empty hash. Left empty, this clip and any other unhashed fixture share
	// the map key "" — the collapsed-key trap that has now hidden four separate bugs in this file.
	existing.Hash = "hash-of-old/burgerbarn.mp4"
	existing.Path = "old/burgerbarn.mp4"
	existing.DurationMs = 30_000
	st.clips[existing.Hash] = existing

	tools := &fakeTools{
		blacks: []tools.Interval{{StartMs: 29800, EndMs: 30200}},
		spans: map[string]creative.Fingerprint{
			key3("1987.mp4", 0, 30000):        spot(1),
			key3("1987.mp4", 30000, 60_000):   spot(2), // matches ONLY the compilation
			key3("1987.mp4", 0, 60_000):       spot(2), // the compilation, fingerprinted whole
			key3("burgerbarn.mp4", 0, 30_000): spot(1),
		},
	}
	sp := newSplitter(st, tools, nil, t.TempDir())

	p, err := sp.Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if p.Segments[0].DupOf != "old/burgerbarn.mp4" {
		t.Errorf("duplicate not flagged: %+v", p.Segments[0])
	}
	// ⚠ The compilation itself is EXCLUDED from the candidate set — otherwise
	// every segment would "duplicate" the file it was cut from, and the flag
	// would cry wolf on exactly the clips that are new.
	if p.Segments[1].DupOf != "" {
		t.Errorf("segment flagged against its OWN compilation: %+v", p.Segments[1])
	}
}

// A segment whose fingerprint cannot be read keeps no duplicate verdict, and the pass says so
// instead of silently treating "could not check" as "not a copy".
func TestPropose_DedupWarnsWhenASegmentCannotBeFingerprinted(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/unreadable.mp4", 60_000)
	existing := clipstore.Clip{}
	existing.Hash = "hash-of-unreadable-candidate"
	existing.Path = "old/unreadable-candidate.mp4"
	existing.DurationMs = 30_000
	st.clips[existing.Hash] = existing

	tools := &fakeTools{
		blacks: []tools.Interval{{StartMs: 29800, EndMs: 30200}},
		spans: map[string]creative.Fingerprint{
			key3("unreadable.mp4", 0, 30000): spot(1), // the first segment reads and is a copy
			// the second segment has no entry: its fingerprint fails
			key3("unreadable.mp4", 0, 60_000):           spot(2),
			key3("unreadable-candidate.mp4", 0, 30_000): spot(1),
		},
	}
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	p, err := newSplitterLogging(st, tools, nil, t.TempDir(), log).Propose(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Segments) != 2 || p.Segments[0].DupOf != existing.Path || p.Segments[1].DupOf != "" {
		t.Fatalf("segments = %+v, want the readable copy flagged and the unreadable one left unflagged", p.Segments)
	}
	got := logs.String()
	if !strings.Contains(got, "level=WARN") || !strings.Contains(got, "unchecked=1") {
		t.Fatalf("an unfingerprintable segment was skipped without a WARN; log:\n%s", got)
	}
}

func TestPropose_CatalogFingerprintCacheSurvivesSplitterRestart(t *testing.T) {
	st := newSplitMemStore()
	firstHash := seedCompilation(st, "comps/first.mp4", 30_000)
	existing := clipstore.Clip{}
	existing.Hash = "hash-of-catalog-ad"
	existing.Path = "old/catalog-ad.mp4"
	existing.DurationMs = 30_000
	st.clips[existing.Hash] = existing

	tools := &fakeTools{
		chapters: []tools.Chapter{{StartMs: 0, EndMs: 30_000, Title: "advert"}},
		spans: map[string]creative.Fingerprint{
			key3("catalog-ad.mp4", 0, 30_000): spot(1),
			key3("first.mp4", 0, 30_000):      spot(1),
			key3("second.mp4", 0, 30_000):     spot(1),
		},
	}

	first := newSplitter(st, tools, nil, t.TempDir())
	p, err := first.Propose(context.Background(), firstHash)
	if err != nil {
		t.Fatal(err)
	}
	delete(st.proposals, p.ID)
	delete(st.clips, firstHash)

	secondHash := seedCompilation(st, "comps/second.mp4", 30_000)
	// A new Splitter represents a process restart: only the store is shared.
	second := newSplitter(st, tools, nil, t.TempDir())
	if _, err := second.Propose(context.Background(), secondHash); err != nil {
		t.Fatal(err)
	}

	catalogCall := key3("catalog-ad.mp4", 0, 30_000)
	calls := 0
	for _, call := range tools.fingerprintCalls {
		if call == catalogCall {
			calls++
		}
	}
	if calls != 1 {
		t.Errorf("catalog media decoded %d times across two splitters, want one persisted-cache fill; calls=%v", calls, tools.fingerprintCalls)
	}
}

func TestPropose_CatalogFingerprintCompletedAtDeadlineIsStillPersisted(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/deadline.mp4", 30_000)
	existing := clipstore.Clip{}
	existing.Hash = "hash-of-deadline-candidate"
	existing.Path = "old/deadline-candidate.mp4"
	existing.DurationMs = 30_000
	st.clips[existing.Hash] = existing

	ctx, cancel := context.WithCancel(context.Background())
	canceled := false
	tools := &fakeTools{
		chapters: []tools.Chapter{{StartMs: 0, EndMs: 30_000, Title: "advert"}},
		spans: map[string]creative.Fingerprint{
			key3("deadline-candidate.mp4", 0, 30_000): spot(1),
			key3("deadline.mp4", 0, 30_000):           spot(1),
		},
		fingerprintHook: func(path string, _, _ int64) {
			// Simulate the pass expiring after ffmpeg produced the catalog frames but before the
			// cache write. The write must detach from this context or the completed work is lost.
			if path == "deadline-candidate.mp4" && !canceled {
				canceled = true
				cancel()
			}
		},
	}
	defer cancel()

	if _, err := newSplitter(st, tools, nil, t.TempDir()).Propose(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if len(st.fingerprints) != 1 {
		t.Fatalf("completed catalog decode left %d cache rows, want 1", len(st.fingerprints))
	}
	if st.fingerprintWriteCtxErr != nil {
		t.Errorf("cache write inherited expired pass: %v", st.fingerprintWriteCtxErr)
	}
}

func TestPropose_CatalogFingerprintCacheFailureFallsBackToMedia(t *testing.T) {
	st := newSplitMemStore()
	hash := seedCompilation(st, "comps/cache-failure.mp4", 30_000)
	existing := clipstore.Clip{}
	existing.Hash = "hash-of-cache-failure-candidate"
	existing.Path = "old/cache-failure-candidate.mp4"
	existing.DurationMs = 30_000
	st.clips[existing.Hash] = existing
	st.fingerprintReadErr = errors.New("cache read unavailable")
	st.fingerprintWriteErr = errors.New("cache write unavailable")

	tools := &fakeTools{
		chapters: []tools.Chapter{{StartMs: 0, EndMs: 30_000, Title: "advert"}},
		spans: map[string]creative.Fingerprint{
			key3("cache-failure-candidate.mp4", 0, 30_000): spot(1),
			key3("cache-failure.mp4", 0, 30_000):           spot(1),
		},
	}
	p, err := newSplitter(st, tools, nil, t.TempDir()).Propose(context.Background(), hash)
	if err != nil {
		t.Fatalf("derived-cache outage failed split detection: %v", err)
	}
	if len(p.Segments) != 1 || p.Segments[0].DupOf != existing.Path {
		t.Errorf("media fallback did not preserve duplicate detection: %+v", p.Segments)
	}
}
