package records

import (
	"context"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/taxonomy"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// Fixtures and helpers shared by the filler conformance files (§10), one file per sub-store.

// clipAt builds a catalog clip whose identity (`Hash`) is DISTINCT from its location (`Path`).
//
// ⚠ Hash and Path must never be equal here, and this is the whole point of the helper. They were
// the same string until V41, and that single fact hid two production defects for two releases:
// `DeleteClipsNotIn` wiped the entire catalog on every sync (see the post-mortem on
// `store.SetClipsRemoved`), and `UpdateClipClassification`/`RecordClipPlay` were called with a path
// against a `WHERE hash = ?` — so the AI tagger aborted on its first clip and play counters never
// moved. Every assertion passed throughout, because a fixture where the two keys are equal cannot
// tell them apart. A key-confusion bug is invisible by construction against such a fixture.
//
// ⚠ Real 64-hex hashes are still deliberately NOT used. The store does not care what a hash looks
// like — only `cliplibrary.ClipPath` validates the shape, and that is tested where it belongs
// (`filler/clippath_test.go`). A wall of hex would cost readability without buying coverage. The
// property that matters is that the two fields are DISTINGUISHABLE, not that the hash is realistic,
// so the readable path gets a short readable hash beside it.
func clipAt(path, name string, kind clips.Role, durationMs int64) clips.Clip {
	return clips.Clip{Hash: clipHashFor(path), Path: path, Name: name, Role: kind, DurationMs: durationMs}
}

// clipHashFor derives a fixture clip's identity from its path, and clipPathFor derives a fixture
// clip's location from its identity. The two builders in this file start from opposite ends —
// `clipAt` is given a readable path, `sampleClip` a readable id — so each needs the other half.
//
// Both are deterministic (the suite asserts exact values and runs against two backends), readable
// in failure output, and — the load-bearing property — never equal to the value they derive from.
func clipHashFor(path string) string { return "h:" + path }

func clipPathFor(hash string) string { return "p/" + hash + ".mp4" }

func sampleClip(id, name string, kind clips.Role, era int, aud clips.Audience, cat string) Clip {
	c := Clip{}
	// ⚠ Identity is the HASH since V38c, not the path (§10).
	//
	// These tests use the READABLE id as the hash — "c1", not 64 hex characters — so assertions
	// stay legible (`GetClip(ctx, "c1")`) and a failure names a clip a human recognises. The
	// store does not care what a hash looks like; only `cliplibrary.ClipPath` validates the shape, and
	// that is covered where it belongs, in `filler/clippath_test.go`. Using real hashes here
	// would make every assertion a wall of hex and would test nothing extra.
	//
	// ⚠ But `Path` must NOT be the id as well. It was until V41, and hash-keyed and path-keyed
	// store methods became indistinguishable to this suite: `UpdateClipClassification` (`WHERE hash = ?`)
	// was being called with a path in production and every test still passed. See `clipAt` for
	// the full post-mortem. Keep the two fields distinct in every fixture, always.
	c.Hash = id
	c.Path = clipPathFor(id)
	c.TunarrProgramID = "tun-" + id
	c.Name = name
	c.Role = kind
	c.Era = era
	c.Audience = aud
	c.Category = cat
	c.DurationMs = 30000
	c.Source = "archive"
	c.UpdatedAt = time.Unix(1_700_000_000, 0).UTC()
	return c
}

// putClip upserts a sample clip and asserts its category as a taxonomy leaf. Category is derived
// from the tags on read (#2323), so a fixture's category exists only once it is tagged.
func putClip(t *testing.T, s Combined, c Clip) {
	t.Helper()
	ctx := context.Background()
	if err := s.UpsertClip(ctx, c); err != nil {
		t.Fatal(err)
	}
	if c.Category != "" {
		if err := s.SetClipTags(ctx, c.Hash, []string{c.Category}); err != nil {
			t.Fatal(err)
		}
	}
}

// cachedClipFingerprint reads one clip's cached video frames under an algorithm.
func cachedClipFingerprint(ctx context.Context, s Combined, clipHash, algorithm string) ([]uint64, bool, error) {
	all, err := s.ListClipFingerprints(ctx, algorithm)
	if err != nil {
		return nil, false, err
	}
	fp, found := all[clipHash]
	return fp.Video, found, nil
}

// frames is a fingerprint carrying only the given video frames.
func frames(video ...uint64) creative.Fingerprint {
	return creative.Fingerprint{DurationMs: 30_000, Video: video}
}

func ids2(clips []Clip) []string {
	out := make([]string, len(clips))
	for i, c := range clips {
		out[i] = c.Path
	}
	return out
}

// findSource returns one source by id, and whether it is still listed.
//
// ⚠ By id, not by position. V37's migration seeds two singleton rows (`folder`, `library`) so a
// fresh store can still express "not configured", which means `ListFillerSources(ctx)[0]` is no
// longer the row a test just added — it is whichever seeded row sorts first. Every positional
// read in this suite was rewritten through here after exactly that broke.
func findSource(t *testing.T, s Combined, id string) (FillerSource, bool) {
	t.Helper()
	all, err := s.ListFillerSources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		if f.ID == id {
			return f, true
		}
	}
	return FillerSource{}, false
}

// exposuresBefore is a break's rotation snapshot the way pod assembly reads it: the household's
// stored airings, cut before `before` by the filler domain (a zero cutoff keeps everything).
func exposuresBefore(ctx context.Context, s Combined, before time.Time, settle time.Duration) (map[string]pod.Exposure, error) {
	airings, err := s.FillerAirings(ctx)
	if err != nil {
		return nil, err
	}
	return pod.ExposuresBefore(pod.AiringHistory{Airings: airings, Settle: settle}, before), nil
}

// src1 is the source this suite registers first, re-read. Fatals if it has gone missing, so a
// caller can assert on its fields without a nil check at every use.
func src1(t *testing.T, s Combined) FillerSource {
	t.Helper()
	f, ok := findSource(t, s, "src-1")
	if !ok {
		t.Fatal("src-1 is not listed")
	}
	return f
}

// setClipGeography writes a clip's projected geography the way the enrichment pass does, inside a
// transaction on the core's handle.
func setClipGeography(t *testing.T, s Combined, hash string, g clipstore.ClipGeography, evidence string, at time.Time) {
	t.Helper()
	ctx := context.Background()
	h := store.HandleOf(s)
	tx, err := h.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := h.Clips(tx).SetGeography(ctx, hash, g, evidence, at); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func containsHash(clips []Clip, hash string) bool {
	for _, c := range clips {
		if c.Hash == hash {
			return true
		}
	}
	return false
}

// mustList fetches the whole taxonomy or fails the test — a small helper for the reindex assertions
// that rebuild a forest from the live graph.
func mustList(t *testing.T, s Combined, ctx context.Context) []taxonomy.Taxon {
	t.Helper()
	taxa, err := s.ListTaxa(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return taxa
}

// assertSet compares two string slices as SETS (order-independent), for the tag assertions above.
func assertSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	gm := map[string]bool{}
	for _, g := range got {
		gm[g] = true
	}
	if len(got) != len(want) {
		t.Errorf("%s = %v, want %v (set)", what, got, want)
		return
	}
	for _, w := range want {
		if !gm[w] {
			t.Errorf("%s = %v, missing %q (want %v)", what, got, w, want)
		}
	}
}

// clipHashes is the identity projection the paging property compares on. ⚠ Hashes, not paths:
// `ids2` returns paths and the tie-break sorts on `hash`, so comparing paths would be comparing a
// column the ORDER BY never mentions.
func clipHashes(clips []Clip) []string {
	out := make([]string, len(clips))
	for i, c := range clips {
		out[i] = c.Hash
	}
	return out
}

func sameHashes(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func restartConformanceStore(t *testing.T, s Combined) Combined {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatalf("close conformance store for restart: %v", err)
	}
	reopened, err := reopenConformanceStore(t, s)
	if err != nil {
		t.Fatalf("reopen conformance store: %v", err)
	}
	return reopened
}

// reopenConformanceStore opens a new pool on s's database: SQLite through the full boot path
// (migrations are already applied, so it only re-runs startup healing), Postgres as a bare pool.
func reopenConformanceStore(t *testing.T, s Combined) (Combined, error) {
	t.Helper()
	url := reopenURL(t, s)
	return openExtended(t.Context(), url, store.DialectOf(s) != DialectPostgres)
}
