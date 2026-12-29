package upkeep

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/quarantine"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

var t0 = time.Unix(1_900_000_000, 0).UTC()

// hashOf is a clip hash of the shape intake produces (64 hex characters), distinct per name.
func hashOf(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

// fakeStore keeps rows and clips in memory. RetireRejectedClip applies the same qualification as
// the SQL store, which the store conformance suite pins on both backends.
type fakeStore struct {
	rows    map[string]pipelinestate.ClipPipeline
	clips   map[string]clipstore.Clip
	pinned  map[string]bool
	retires int
	// artifacts is each fetched clip's acquisition, by clip hash.
	artifacts map[string]acquisition.Artifact
	// reaped and proposals are a reel's tombstone and whether a split proposal is left for it.
	reaped, proposals map[string]bool
	// splitSources is the file each waiting split is cut from.
	splitSources []string
	// markErr makes MarkFilesMoved fail, as a crash between the move and the mark would.
	markErr error
	// idle is the clips marked as fitting no channel, by hash, and idleSeen when they last were.
	idle     map[string]pipelinestate.IdleClip
	idleSeen time.Time
	// onPaths, when set, runs as the clips' paths are listed to count what their sidecars name.
	onPaths func()
	// fresh is the clips that have not taken a place in an ad set yet, by hash.
	fresh map[string]bool
	// listed is the clips each pass said are on a Tunarr channel's list, and when; listErr fails it.
	listed  []listedMark
	listErr error
	// copies is when each copy was merged away or retired by the defect floor, by hash.
	copies map[string]time.Time
}

func (f *fakeStore) ListRetiredCopies(_ context.Context, by time.Time) ([]string, error) {
	var out []string
	for hash, at := range f.copies {
		if !at.After(by) {
			out = append(out, hash)
		}
	}
	slices.Sort(out)
	return out, nil
}

type listedMark struct {
	hashes []string
	at     time.Time
	gap    time.Duration
}

func (f *fakeStore) MarkListedClips(_ context.Context, hashes []string, at time.Time, gap time.Duration) error {
	if f.listErr != nil {
		return f.listErr
	}
	f.listed = append(f.listed, listedMark{hashes: slices.Sorted(slices.Values(hashes)), at: at, gap: gap})
	return nil
}

// SettleClips applies the SQL store's rule: a settled clip is not fresh.
func (f *fakeStore) SettleClips(_ context.Context, hashes []string) error {
	for _, hash := range hashes {
		delete(f.fresh, hash)
	}
	return nil
}

// RetireWornClip applies the SQL store's rule: the clip goes only for one that is still fresh, which it
// settles.
func (f *fakeStore) RetireWornClip(ctx context.Context, hash, fresh string, at time.Time) (bool, error) {
	if !f.fresh[fresh] {
		return false, nil
	}
	retired, err := f.RetireReadyClip(ctx, hash, at)
	if retired {
		delete(f.fresh, fresh)
	}
	return retired, err
}

// MarkIdleClips applies the SQL store's rule: only a fetched, unpinned Ready clip not yet let go is
// marked, it keeps its first mark while it stays idle with no gap in the marking, and every other mark
// is cleared.
func (f *fakeStore) MarkIdleClips(_ context.Context, why map[string]string, at time.Time, gap time.Duration) ([]pipelinestate.IdleClip, error) {
	if since := at.Sub(f.idleSeen); since < 0 || since > gap {
		f.idle = nil
	}
	f.idleSeen = at
	marked := map[string]pipelinestate.IdleClip{}
	for hash, reason := range why {
		r, ok := f.rows[hash]
		if !ok || r.Disposition != pipelinestate.DispositionReady || r.AcquisitionID == "" || !r.FilesDeletedAt.IsZero() || f.pinned[hash] {
			continue
		}
		since := at
		if was, ok := f.idle[hash]; ok {
			since = was.Since
		}
		marked[hash] = pipelinestate.IdleClip{Hash: hash, Reason: reason, Since: since}
	}
	f.idle = marked
	return slices.SortedFunc(maps.Values(marked), func(a, b pipelinestate.IdleClip) int {
		return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(a.Hash, b.Hash))
	}), nil
}

func (f *fakeStore) ListSplitSources(context.Context) ([]string, error) { return f.splitSources, nil }

// MarkFilesMoved applies the SQL store's rule: only a clip let go is marked, and only once.
func (f *fakeStore) MarkFilesMoved(_ context.Context, hash string, at time.Time) error {
	r := f.rows[hash]
	if f.markErr != nil {
		return f.markErr
	}
	if r.OwesFileMove() {
		r.FilesMovedAt = at
		f.rows[hash] = r
	}
	return nil
}

func (f *fakeStore) AcquisitionArtifactForClip(_ context.Context, _, clipHash string) (acquisition.Artifact, bool, error) {
	a, ok := f.artifacts[clipHash]
	return a, ok, nil
}

func (f *fakeStore) AcquisitionHasArtifacts(_ context.Context, acquisitionID string) (bool, error) {
	for _, a := range f.artifacts {
		if acquisitionID != "" && a.AcquisitionID == acquisitionID {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeStore) ListClipPipelines(_ context.Context, filter pipelinestate.PipelineFilter) ([]pipelinestate.ClipPipeline, error) {
	var out []pipelinestate.ClipPipeline
	for _, r := range f.rows {
		if slices.Contains(filter.Dispositions, r.Disposition) {
			out = append(out, r)
		}
	}
	return out, nil
}

// RetireReadyClip applies the same qualification as the SQL store: a fetched, unpinned Ready clip
// not yet let go.
func (f *fakeStore) RetireReadyClip(_ context.Context, hash string, at time.Time) (bool, error) {
	r, c := f.rows[hash], f.clips[hash]
	if r.Disposition != pipelinestate.DispositionReady || r.AcquisitionID == "" || !r.FilesDeletedAt.IsZero() ||
		f.pinned[hash] || c.Held || !c.RemovedAt.IsZero() || c.IsComposite {
		return false, nil
	}
	f.retires++
	r.FilesDeletedAt = at
	c.RemovedAt = at
	f.rows[hash], f.clips[hash] = r, c
	return true, nil
}

// settledReel applies the SQL store's rule (records.settledReelWhere): a fetched composite off the
// belt, not let go, with no proposal left and every present piece in a final state.
func (f *fakeStore) settledReel(hash string) bool {
	r, c := f.rows[hash], f.clips[hash]
	if r.Disposition != pipelinestate.DispositionComplete || r.AcquisitionID == "" || !r.FilesDeletedAt.IsZero() ||
		!c.IsComposite || !c.RemovedAt.IsZero() || f.reaped[hash] || f.proposals[hash] {
		return false
	}
	for _, k := range f.clips {
		if k.ParentHash != hash || !k.RemovedAt.IsZero() {
			continue
		}
		kr, ok := f.rows[k.Hash]
		if !ok || !slices.Contains([]pipelinestate.Disposition{pipelinestate.DispositionReady, pipelinestate.DispositionRejected,
			pipelinestate.DispositionDismissed, pipelinestate.DispositionComplete}, kr.Disposition) {
			return false
		}
	}
	return true
}

func (f *fakeStore) ListSettledReels(context.Context) ([]string, error) {
	var out []string
	for hash := range f.clips {
		if f.settledReel(hash) {
			out = append(out, hash)
		}
	}
	return out, nil
}

func (f *fakeStore) RetireSettledReel(_ context.Context, hash string, at time.Time) (bool, error) {
	if !f.settledReel(hash) {
		return false, nil
	}
	f.retires++
	r := f.rows[hash]
	r.FilesDeletedAt = at
	f.rows[hash], f.reaped[hash] = r, true
	return true, nil
}

// RetireUncutReel applies the SQL store's rule: a held reel with a proposal, its row unchanged since
// gaveUpAt, that is settled once the proposal is gone. A refusal keeps the proposal.
func (f *fakeStore) RetireUncutReel(ctx context.Context, hash string, gaveUpAt, at time.Time) (bool, error) {
	if !f.proposals[hash] || !f.clips[hash].Held || !f.rows[hash].UpdatedAt.Equal(gaveUpAt) {
		return false, nil
	}
	f.proposals[hash] = false
	retired, err := f.RetireSettledReel(ctx, hash, at)
	f.proposals[hash] = !retired
	return retired, err
}

func (f *fakeStore) RetireRejectedClip(_ context.Context, hash string, rejectedBy, at time.Time) (bool, error) {
	r := f.rows[hash]
	if r.Disposition != pipelinestate.DispositionRejected || r.AcquisitionID == "" || !r.FilesDeletedAt.IsZero() ||
		r.UpdatedAt.After(rejectedBy) || f.pinned[hash] {
		return false, nil
	}
	f.retires++
	r.FilesDeletedAt = at
	f.rows[hash] = r
	return true, nil
}

func (f *fakeStore) GetClip(_ context.Context, hash string) (clipstore.Clip, bool, error) {
	c, ok := f.clips[hash]
	return c, ok, nil
}

func (f *fakeStore) ListReadyClips(context.Context) ([]clipstore.Clip, error) {
	var out []clipstore.Clip
	for _, c := range f.clips {
		if !c.Held && c.RemovedAt.IsZero() && !c.IsComposite {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeStore) GetClipPipeline(_ context.Context, hash string) (pipelinestate.ClipPipeline, bool, error) {
	r, ok := f.rows[hash]
	return r, ok, nil
}

func (f *fakeStore) ListClipPaths(context.Context) ([]string, error) {
	if f.onPaths != nil {
		f.onPaths()
	}
	var out []string
	for _, c := range f.clips {
		out = append(out, c.Path)
	}
	return out, nil
}

type fixture struct {
	dir   string
	store *fakeStore
}

func newFixture(t *testing.T) *fixture {
	return &fixture{dir: t.TempDir(), store: &fakeStore{
		rows: map[string]pipelinestate.ClipPipeline{}, clips: map[string]clipstore.Clip{}, pinned: map[string]bool{},
		artifacts: map[string]acquisition.Artifact{}, reaped: map[string]bool{}, proposals: map[string]bool{},
	}}
}

func (f *fixture) write(t *testing.T, rel string) string {
	t.Helper()
	return f.writeContent(t, rel, rel)
}

func (f *fixture) writeContent(t *testing.T, rel, content string) string {
	t.Helper()
	full := filepath.Join(f.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

// reject adds a rejected clip with a playback file and a sidecar naming master, and returns the
// playback file's full path. With a master, the playback file holds the master's bytes, as a clip
// with no separate playback copy does, so its airing copy checks against the master's identity.
func (f *fixture) reject(t *testing.T, hash, acquisition, master string, rejectedAt time.Time) string {
	t.Helper()
	rel := cliplibrary.ClipRelPath(hash, ".mp4")
	full := f.write(t, rel)
	var tags asset.SidecarTags
	if master != "" {
		masterFull := f.writeContent(t, master, master)
		f.writeContent(t, rel, master)
		sum, size, err := asset.FileSHA256(masterFull)
		if err != nil {
			t.Fatal(err)
		}
		sparse, err := asset.ClipID(masterFull)
		if err != nil {
			t.Fatal(err)
		}
		tags.MediaAssets = &asset.Manifest{Version: 1, SourceMaster: asset.Identity{
			Role: asset.RoleSourceMaster, SHA256: sum, Bytes: size, ClipHash: sparse, Path: master,
		}}
	}
	if err := asset.WriteSidecarTags(full, tags, false); err != nil {
		t.Fatal(err)
	}
	c := clipstore.Clip{}
	c.Hash, c.Path, c.Held = hash, rel, true
	f.store.clips[hash] = c
	f.store.rows[hash] = pipelinestate.ClipPipeline{ClipHash: hash, AcquisitionID: acquisition,
		Disposition: pipelinestate.DispositionRejected, RejectReason: pipelinestate.ReasonUnplayable,
		UpdatedAt: rejectedAt}
	return full
}

// ready adds a clip on air with a playback file whose sidecar names master, and returns the
// playback file's full path. A fetched one's acquisition is consumed, as intake leaves it.
func (f *fixture) ready(t *testing.T, hash, run, master string) string {
	t.Helper()
	full := f.reject(t, hash, run, master, t0)
	c := f.store.clips[hash]
	c.Held = false
	f.store.clips[hash] = c
	row := f.store.rows[hash]
	row.Disposition, row.RejectReason = pipelinestate.DispositionReady, ""
	f.store.rows[hash] = row
	if run != "" {
		f.store.artifacts[hash] = acquisition.Artifact{AcquisitionID: run, ClipHash: hash, State: acquisition.ArtifactConsumed}
	}
	return full
}

func masterRel(name string) string {
	return filepath.ToSlash(filepath.Join(split.MediaAssetRootName, "masters", "aa", "bb", name+".mkv"))
}

// sidecarMaster is the source master a playback file's sidecar records.
func sidecarMaster(t *testing.T, full string) asset.Identity {
	t.Helper()
	tags, ok := asset.ReadSidecarTags(full)
	if !ok || tags.MediaAssets == nil {
		t.Fatalf("no manifest beside %s", full)
	}
	return tags.MediaAssets.SourceMaster
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

type cleanerFunc func(context.Context) (acquisition.StorageCleanupResult, error)

func (c cleanerFunc) Clean(ctx context.Context) (acquisition.StorageCleanupResult, error) {
	return c(ctx)
}

func TestRejectsLetGoAfterAWeekAndNothingElseDoes(t *testing.T) {
	f := newFixture(t)
	masterOf := func(name string) string {
		return filepath.ToSlash(filepath.Join(split.MediaAssetRootName, "masters", "aa", "bb", name+".mkv"))
	}
	weekAgo := t0.Add(-RejectRest)
	old := f.reject(t, hashOf("old"), "run-1", masterOf("old"), weekAgo.Add(-time.Hour))
	sharing := f.reject(t, hashOf("sharing"), "run-1", masterOf("shared"), weekAgo.Add(-time.Hour))
	f.reject(t, hashOf("recent sharer"), "run-1", masterOf("shared"), t0) // a recent reject sharing that master
	recent := f.reject(t, hashOf("recent"), "run-1", "", weekAgo.Add(time.Hour))
	byHand := f.reject(t, hashOf("by hand"), "", "", weekAgo.Add(-time.Hour))
	f.store.pinned[hashOf("pinned")] = true
	pinned := f.reject(t, hashOf("pinned"), "run-1", "", weekAgo.Add(-time.Hour))

	cleaned := 0
	job := New(f.store, quarantine.New(f.dir, func() time.Time { return t0 }),
		cleanerFunc(func(context.Context) (acquisition.StorageCleanupResult, error) {
			cleaned++
			return acquisition.StorageCleanupResult{RemovedItems: 2, RemovedBytes: 100}, nil
		}), f.dir, func() time.Time { return t0 }, nil)
	res, err := job.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The pinned clip is past its rest and fetched, so the store is asked and refuses it.
	if res.LetGo != 2 || res.HeldBack != 1 || res.Quarantined != 2 || res.Leftovers != 2 || cleaned != 1 {
		t.Fatalf("Run = %+v (cleaner ran %d times), want 2 let go, 1 held back, 2 quarantined, 2 leftovers", res, cleaned)
	}
	for _, gone := range []string{old, tools.SidecarPathFor(old), filepath.Join(f.dir, masterOf("old")), sharing} {
		if exists(gone) {
			t.Errorf("%s is still in place, want it in quarantine", gone)
		}
	}
	for _, kept := range []string{filepath.Join(f.dir, masterOf("shared")), recent, byHand, pinned} {
		if !exists(kept) {
			t.Errorf("%s was moved, want it kept", kept)
		}
	}
	held := filepath.Join(f.dir, quarantine.DirName, "1900000000", filepath.FromSlash(cliplibrary.ClipRelPath(hashOf("old"), ".mp4")))
	if !exists(held) {
		t.Fatalf("the retired clip's file is not in quarantine at %s", held)
	}
}

// A reject that a Tunarr channel still has on its list waits until it is off, and every reject waits while
// the lists cannot be read. One let go by an earlier pass still has its files moved.
func TestARejectOnATunarrListWaits(t *testing.T) {
	f := newFixture(t)
	old := t0.Add(-RejectRest - time.Hour)
	listed, unlisted := f.reject(t, hashOf("listed"), "run-1", "", old), f.reject(t, hashOf("unlisted"), "run-1", "", old)
	owed := f.reject(t, hashOf("owed"), "run-1", "", old)
	if gone, err := f.store.RetireRejectedClip(t.Context(), hashOf("owed"), t0, t0); err != nil || !gone {
		t.Fatalf("setup: RetireRejectedClip = %v, %v", gone, err)
	}
	now := func() time.Time { return t0 }
	lists, down := map[string]bool{hashOf("listed"): true}, errors.New("Tunarr down")
	readErr := down
	job := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).
		WithRoom(Room{Listed: func(context.Context) (map[string]bool, error) { return lists, readErr }})

	res, err := job.Run(t.Context())
	if !errors.Is(err, down) || res.LetGo != 0 || res.HeldBack != 2 || !exists(listed) || !exists(unlisted) || exists(owed) {
		t.Fatalf("with the lists unread: Run = %+v, %v; want both rejects held back, the owed files moved and %v", res, err, down)
	}
	readErr = nil
	if res, err := job.Run(t.Context()); err != nil || res.LetGo != 1 || res.HeldBack != 1 || !exists(listed) || exists(unlisted) {
		t.Fatalf("with one on a list: Run = %+v, %v; want only the other let go", res, err)
	}
	lists = nil
	if res, err := job.Run(t.Context()); err != nil || res.LetGo != 1 || exists(listed) {
		t.Fatalf("once it is off the list: Run = %+v, %v; want it let go", res, err)
	}
}

// failingBin injects a failure at the destructive step after the retire has committed.
type failingBin struct{ quarantine.Bin }

func (failingBin) Put(files []string) map[string]error {
	failed := map[string]error{}
	for _, f := range files {
		failed[f] = errors.New("injected: disk went away")
	}
	return failed
}

// sidecarStuckBin moves everything except a sidecar: a crash part-way through one clip's files.
type sidecarStuckBin struct{ quarantine.Bin }

func (b sidecarStuckBin) Put(files []string) map[string]error {
	var rest []string
	failed := map[string]error{}
	for _, f := range files {
		if filepath.Ext(f) == ".json" {
			failed[f] = errors.New("injected: interrupted")
			continue
		}
		rest = append(rest, f)
	}
	for f, err := range b.Bin.Put(rest) {
		failed[f] = err
	}
	return failed
}

func TestAPartlyMovedClipIsFinishedByTheNextPass(t *testing.T) {
	f := newFixture(t)
	master := filepath.ToSlash(filepath.Join(split.MediaAssetRootName, "masters", "aa", "bb", "m.mkv"))
	old := f.reject(t, hashOf("old"), "run-1", master, t0.Add(-RejectRest-time.Hour))
	now := func() time.Time { return t0 }
	bin := quarantine.New(f.dir, now)

	if _, err := New(f.store, sidecarStuckBin{bin}, nil, f.dir, now, nil).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if exists(old) || exists(filepath.Join(f.dir, master)) || !exists(tools.SidecarPathFor(old)) {
		t.Fatal("after the interrupted pass, want the media moved and the sidecar left")
	}
	res, err := New(f.store, bin, nil, f.dir, now, nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Quarantined != 1 || exists(tools.SidecarPathFor(old)) {
		t.Fatalf("second pass = %+v, sidecar present=%v; want the sidecar moved", res, exists(tools.SidecarPathFor(old)))
	}
}

// A clip's files are its own until its row says they have gone, in whichever process that was; what
// is at its path after that belongs to somebody else (#5129).
func TestAFileAtALetGoClipsPathGoesOnlyUntilItsOwnHaveGone(t *testing.T) {
	for name, letGo := range map[string]func(*testing.T, *fixture) string{
		"a reject": func(t *testing.T, f *fixture) string {
			return f.reject(t, hashOf("gone"), "run-1", "", t0.Add(-RejectRest-time.Hour))
		},
		"a clip evicted from the air": func(t *testing.T, f *fixture) string {
			return letGoReady(t, f, func(*clipstore.Clip, *pipelinestate.ClipPipeline) {})
		},
		"a split reel": func(t *testing.T, f *fixture) string {
			return letGoReady(t, f, func(c *clipstore.Clip, r *pipelinestate.ClipPipeline) {
				c.IsComposite, r.Disposition = true, pipelinestate.DispositionComplete
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			file := letGo(t, f)
			now := func() time.Time { return t0 }
			pass := func() (Result, error) {
				return New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).Run(context.Background())
			}

			f.store.markErr = errors.New("database is gone")
			if _, err := pass(); err == nil {
				t.Fatal("a pass that could not record the move reported success")
			}
			f.store.markErr = nil
			if exists(file) || !f.store.rows[hashOf("gone")].OwesFileMove() {
				t.Fatalf("after the crash: file present=%v; want it moved and not yet recorded", exists(file))
			}
			if _, err := pass(); err != nil {
				t.Fatal(err)
			}
			if f.store.rows[hashOf("gone")].OwesFileMove() {
				t.Fatal("the next pass did not record that the files have gone")
			}

			f.write(t, cliplibrary.ClipRelPath(hashOf("gone"), ".mp4"))
			if res, err := pass(); err != nil || res.Quarantined != 0 || !exists(file) {
				t.Fatalf("pass = %+v, %v, file present=%v; want a file added since left alone", res, err, exists(file))
			}
		})
	}
}

// letGoReady adds a clip on air that has been let go and whose files are still in place.
func letGoReady(t *testing.T, f *fixture, change func(*clipstore.Clip, *pipelinestate.ClipPipeline)) string {
	t.Helper()
	hash := hashOf("gone")
	full := f.ready(t, hash, "run-1", "")
	c, r := f.store.clips[hash], f.store.rows[hash]
	r.FilesDeletedAt, c.RemovedAt = t0, t0
	change(&c, &r)
	f.store.clips[hash], f.store.rows[hash] = c, r
	return full
}

func TestACrashAfterTheRetireIsFinishedByTheNextPass(t *testing.T) {
	f := newFixture(t)
	master := filepath.ToSlash(filepath.Join(split.MediaAssetRootName, "masters", "aa", "bb", "m.mkv"))
	old := f.reject(t, hashOf("old"), "run-1", master, t0.Add(-RejectRest-time.Hour))
	now := func() time.Time { return t0 }

	first := New(f.store, failingBin{quarantine.New(f.dir, now)}, nil, f.dir, now, nil)
	if _, err := first.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.store.retires != 1 || !exists(old) || !exists(tools.SidecarPathFor(old)) {
		t.Fatalf("after the failed move: retires=%d file=%v sidecar=%v; want retired once, files kept",
			f.store.retires, exists(old), exists(tools.SidecarPathFor(old)))
	}

	// A new process: nothing remembered, the row already says its files are deleted.
	second := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil)
	res, err := second.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if f.store.retires != 1 || res.LetGo != 0 || res.Quarantined != 1 {
		t.Fatalf("second pass = %+v, retires=%d; want the files moved without retiring again", res, f.store.retires)
	}
	if exists(old) || exists(tools.SidecarPathFor(old)) || exists(filepath.Join(f.dir, master)) {
		t.Fatal("the second pass left a file of the retired clip in place")
	}
}
