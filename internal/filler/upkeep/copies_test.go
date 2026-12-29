package upkeep

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/quarantine"
	"github.com/loomarr/loomarr/internal/media/tools"
)

// merge adds the files of a copy merged into a better one, which has no row, and returns the playback
// file's path.
func (f *fixture) merge(t *testing.T, name, master string, at time.Time) string {
	t.Helper()
	full := f.ready(t, hashOf(name), "run-1", master)
	delete(f.store.clips, hashOf(name))
	delete(f.store.rows, hashOf(name))
	delete(f.store.artifacts, hashOf(name))
	f.store.copies[hashOf(name)] = at
	return full
}

// A copy off the catalog can still be on a Tunarr channel's list until reconcile writes it again, so its
// files stay in place for a day (#5169). Then they go, all but a master some other clip names.
func TestARetiredCopysFilesGoAfterADay(t *testing.T) {
	f := newFixture(t)
	f.store.copies = map[string]time.Time{}
	merged := f.merge(t, "merged", masterRel("own"), t0)
	filed := f.merge(t, "merged later", "", t0.Add(time.Hour))
	later := strings.TrimSuffix(filed, ".mp4") + ".mkv"
	if err := os.Rename(filed, later); err != nil {
		t.Fatal(err)
	}
	beside := f.merge(t, "a cut of an ad on air", masterRel("shared"), t0)
	sharer := f.ready(t, hashOf("the ad on air"), "", masterRel("shared"))
	twinA, twinB := f.merge(t, "a twin", masterRel("twins"), t0), f.merge(t, "the other twin", masterRel("twins"), t0)
	// The defect floor keeps a copy's row, off air. So does a person who removes a clip, and that one can
	// be restored.
	defective := f.ready(t, hashOf("defective"), "run-1", masterRel("restorable"))
	removed := f.ready(t, hashOf("removed"), "", masterRel("restorable"))
	for _, name := range []string{"defective", "removed"} {
		c := f.store.clips[hashOf(name)]
		c.RemovedAt = t0
		f.store.clips[hashOf(name)] = c
	}
	f.store.copies[hashOf("defective")] = t0

	now := t0.Add(CopyRest - time.Second)
	clock := func() time.Time { return now }
	job := New(f.store, quarantine.New(f.dir, clock), nil, f.dir, clock, nil)
	pass := func(copies int, gone, kept []string) {
		t.Helper()
		if res, err := job.Run(t.Context()); err != nil || res.Copies != copies || res.Quarantined != copies {
			t.Fatalf("Run = %+v, %v; want the files of %d copies set aside", res, err, copies)
		}
		for _, file := range gone {
			if exists(file) || exists(tools.SidecarPathFor(file)) {
				t.Errorf("%s or its sidecar is still in place", file)
			}
		}
		for _, file := range kept {
			if !exists(file) {
				t.Errorf("%s was moved", file)
			}
		}
	}
	master := func(name string) string { return filepath.Join(f.dir, filepath.FromSlash(masterRel(name))) }

	pass(0, nil, []string{merged, later, beside, sharer, twinA, twinB, defective, removed, master("own"), master("twins")})
	now = t0.Add(CopyRest)
	pass(5, []string{merged, beside, twinA, twinB, defective, master("own"), master("twins")},
		[]string{later, sharer, removed, master("shared"), master("restorable")})
	now = now.Add(time.Hour)
	pass(1, []string{later}, []string{sharer, removed})
	pass(0, nil, []string{sharer, removed, master("shared"), master("restorable")})
}

// A paused channel's list is not written again and Tunarr goes on airing it, so a copy on a list stays
// for as long as it is there, and every copy does while the lists can't be read (#5169).
func TestARetiredCopyOnATunarrListStays(t *testing.T) {
	f := newFixture(t)
	f.store.copies = map[string]time.Time{}
	merged := f.merge(t, "merged", "", t0)
	// Tunarr doesn't read a sidecar, and a damaged one would hold up the reject's original.
	if err := os.WriteFile(tools.SidecarPathFor(merged), []byte("{truncated"), 0o644); err != nil {
		t.Fatal(err)
	}
	rejected := f.reject(t, hashOf("rejected"), "run-1", masterRel("rejected"), t0)
	lists, listsErr := map[string]bool{hashOf("merged"): true}, error(nil)
	now := func() time.Time { return t0.Add(30 * CopyRest) }
	job := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).WithRoom(Room{
		Listed: func(context.Context) (map[string]bool, error) { return lists, listsErr },
	})
	if res, err := job.Run(t.Context()); err != nil || res.Copies != 0 || !exists(merged) {
		t.Fatalf("on a list: Run = %+v, %v; want the copy left in place", res, err)
	}
	if _, err := job.Run(t.Context()); err != nil || exists(rejected) {
		t.Fatalf("the pass after: %v; want the rejected clip's files gone", err)
	}
	lists, listsErr = nil, errors.New("Tunarr down")
	if res, err := job.Run(t.Context()); !errors.Is(err, listsErr) || res.Copies != 0 || !exists(merged) {
		t.Fatalf("with the lists unread: Run = %+v, %v; want the copy left in place and %v", res, err, listsErr)
	}
	listsErr = nil
	if res, err := job.Run(t.Context()); err != nil || res.Copies != 1 || exists(merged) {
		t.Fatalf("off the list: Run = %+v, %v; want the copy set aside", res, err)
	}
}

// An encode can file a merged copy's bytes again while the pass reads every sidecar.
func TestARetiredCopyFiledAgainDuringThePassStays(t *testing.T) {
	f := newFixture(t)
	hash := hashOf("again")
	again := f.ready(t, hash, "", "")
	f.store.copies = map[string]time.Time{hash: t0}
	clip := f.store.clips[hash]
	delete(f.store.clips, hash)
	f.store.onPaths = func() { f.store.clips[hash] = clip }
	now := func() time.Time { return t0.Add(CopyRest) }
	if res, err := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).Run(t.Context()); err != nil || res.Copies != 0 || !exists(again) {
		t.Fatalf("Run = %+v, %v; want the clip's file left in place", res, err)
	}
}

// A clip in the catalog can have a merged copy's very bytes. The file is the clip's.
func TestARetiredCopysFileStaysWhileAClipHasIt(t *testing.T) {
	f := newFixture(t)
	f.store.copies = map[string]time.Time{}
	again := f.ready(t, hashOf("again"), "", "")
	f.store.copies[hashOf("again")] = t0
	now := func() time.Time { return t0.Add(CopyRest) }
	job := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil)
	if res, err := job.Run(t.Context()); err != nil || res.Copies != 0 || !exists(again) {
		t.Fatalf("Run = %+v, %v; want the clip's file left in place", res, err)
	}
	sidecar := tools.SidecarPathFor(again)
	if err := os.WriteFile(sidecar, []byte("{truncated"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err := job.Run(t.Context()); err != nil || res.Copies != 0 || !exists(again) || !exists(sidecar) {
		t.Fatalf("with its sidecar damaged: Run = %+v, %v; want both left in place", res, err)
	}
}

// A sidecar that can't be read just now is not a damaged one. The copy waits, since it may name an
// original that nothing else leads to.
func TestARetiredCopyWaitsForASidecarOutOfReach(t *testing.T) {
	f := newFixture(t)
	f.store.copies = map[string]time.Time{}
	merged := f.merge(t, "merged", masterRel("own"), t0)
	// A folder in its place fails to be read whoever runs the test.
	sidecar := tools.SidecarPathFor(merged)
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sidecar, 0o755); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return t0.Add(CopyRest) }
	if res, err := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).Run(t.Context()); err != nil || res.Copies != 0 || !exists(merged) || !exists(sidecar) {
		t.Fatalf("Run = %+v, %v; want the copy left in place", res, err)
	}
}

// The files of a copy that waits out its day are room on its way, so nothing else goes for it.
func TestNoClipMakesRoomThatARetiredCopyIsAboutTo(t *testing.T) {
	r := newRoomFixture(t)
	r.store.copies = map[string]time.Time{}
	r.fill(t, r.merge(t, "merged", "", t0), 1000)
	now := t0.Add(CopyRest - time.Minute)
	job := r.job(r.clipSize, func() time.Time { return now })
	if res, err := job.Run(t.Context()); err != nil || res.Evicted != 0 || res.StillShort != 0 {
		t.Fatalf("while the copy waits: Run = %+v, %v; want nothing evicted", res, err)
	}
	// On a list it can wait for good.
	now, r.lists = t0.Add(CopyRest), map[string]bool{hashOf("merged"): true}
	if res, err := job.Run(t.Context()); err != nil || res.Evicted != 1 {
		t.Fatalf("with the copy held by a list: Run = %+v, %v; want one clip evicted", res, err)
	}
}

// What is on disk says whether a copy's files have gone. A move that was cut short is finished by a later
// pass, also with only the sidecar left. A copy whose sidecar is damaged goes with it, since the sidecar
// would hold up the originals of every other clip.
func TestARetiredCopysMoveIsFinishedByALaterPass(t *testing.T) {
	f := newFixture(t)
	f.store.copies = map[string]time.Time{}
	merged := f.merge(t, "merged", masterRel("own"), t0)
	damaged := f.merge(t, "damaged", "", t0)
	now := func() time.Time { return t0.Add(CopyRest) }
	bin := quarantine.New(f.dir, now)

	if res, err := New(f.store, failingBin{bin}, nil, f.dir, now, nil).Run(t.Context()); err != nil || res.Copies != 0 || !exists(merged) {
		t.Fatalf("with nothing moved: Run = %+v, %v; want no copy counted", res, err)
	}
	if res, err := New(f.store, sidecarStuckBin{bin}, nil, f.dir, now, nil).Run(t.Context()); err != nil || res.Copies != 0 ||
		exists(merged) || !exists(tools.SidecarPathFor(merged)) {
		t.Fatalf("with the sidecars stuck: Run = %+v, %v; want only the media moved and no copy counted", res, err)
	}
	if err := os.WriteFile(damaged, []byte("back"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tools.SidecarPathFor(damaged), []byte("{truncated"), 0o644); err != nil {
		t.Fatal(err)
	}
	job := New(f.store, bin, nil, f.dir, now, nil)
	// The pass that takes the damaged one may have read it already.
	for range 2 {
		if _, err := job.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{damaged, tools.SidecarPathFor(damaged), tools.SidecarPathFor(merged)} {
		if exists(file) {
			t.Errorf("%s is still in place", file)
		}
	}
}
