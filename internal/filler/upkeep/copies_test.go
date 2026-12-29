package upkeep

import (
	"os"
	"path/filepath"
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
	later := f.merge(t, "merged later", "", t0.Add(time.Hour))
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

// What is on disk says whether a copy's files have gone. A move that was cut short is finished by a later
// pass, also with only the sidecar left, and a copy with an unreadable sidecar waits until it is readable.
func TestARetiredCopysMoveIsFinishedByALaterPass(t *testing.T) {
	f := newFixture(t)
	f.store.copies = map[string]time.Time{}
	merged := f.merge(t, "merged", masterRel("own"), t0)
	damaged := f.merge(t, "damaged", "", t0)
	good, err := os.ReadFile(tools.SidecarPathFor(damaged))
	if err != nil {
		t.Fatal(err)
	}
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
	if res, err := job.Run(t.Context()); err != nil || res.Copies != 0 || !exists(tools.SidecarPathFor(merged)) || !exists(damaged) {
		t.Fatalf("with a sidecar unreadable: Run = %+v, %v; want both left as they are", res, err)
	}
	if err := os.WriteFile(tools.SidecarPathFor(damaged), good, 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err := job.Run(t.Context()); err != nil || res.Copies != 2 || exists(tools.SidecarPathFor(merged)) || exists(damaged) {
		t.Fatalf("once it is readable: Run = %+v, %v; want both finished", res, err)
	}
}
