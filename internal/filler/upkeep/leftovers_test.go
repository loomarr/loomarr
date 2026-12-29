package upkeep

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/quarantine"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// unnamedMaster leaves an original as a transcode that never finished does: the file and the
// provenance beside it, which names the clip, and no clip's sidecar naming the file.
func (f *fixture) unnamedMaster(t *testing.T, name, clipHash string) string {
	t.Helper()
	rel := masterRel(name)
	full := f.write(t, rel)
	sum, size, err := asset.FileSHA256(full)
	if err != nil {
		t.Fatal(err)
	}
	if err := asset.WriteSidecarTags(full, asset.SidecarTags{MediaAssets: &asset.Manifest{
		Version: asset.ManifestVersion, SourceMaster: asset.Identity{
			Role: asset.RoleSourceMaster, SHA256: sum, Bytes: size, ClipHash: clipHash, Path: rel,
		}}}, false); err != nil {
		t.Fatal(err)
	}
	return full
}

func (f *fixture) evidence(t *testing.T, name string, builtAt time.Time) string {
	t.Helper()
	full := f.write(t, evidenceRel(name))
	if err := os.Chtimes(full, builtAt, builtAt); err != nil {
		t.Fatal(err)
	}
	return full
}

func evidenceRel(name string) string {
	return filepath.ToSlash(filepath.Join(split.MediaAssetRootName, split.MediaEvidenceDirName, "aa", "bb", "recipe", name+".mp4"))
}

// row adds a pipeline row with no files or clip of its own.
func (f *fixture) row(hash, acquisition string, d pipelinestate.Disposition, letGo time.Time) {
	f.store.rows[hash] = pipelinestate.ClipPipeline{
		ClipHash: hash, AcquisitionID: acquisition, Disposition: d, FilesDeletedAt: letGo, UpdatedAt: t0.Add(-time.Hour),
	}
}

func TestAnOriginalNothingNamesGoesOnlyWhenItsClipWasLetGo(t *testing.T) {
	letGo := t0.Add(-30 * 24 * time.Hour)
	for name, tc := range map[string]struct {
		setup func(f *fixture)
		goes  bool
	}{
		"clip let go": {goes: true, setup: func(f *fixture) {
			f.row(hashOf("clip"), "run-1", pipelinestate.DispositionRejected, letGo)
		}},
		"clip still being encoded": {setup: func(f *fixture) {
			f.row(hashOf("clip"), "run-1", pipelinestate.DispositionRunning, time.Time{})
		}},
		"clip rejected this week": {setup: func(f *fixture) {
			f.row(hashOf("clip"), "run-1", pipelinestate.DispositionRejected, time.Time{})
		}},
		"clip let go and back on the conveyor": {setup: func(f *fixture) {
			f.row(hashOf("clip"), "run-1", pipelinestate.DispositionRunning, letGo)
		}},
		"clip added by hand": {setup: func(f *fixture) {
			f.row(hashOf("clip"), "", pipelinestate.DispositionRejected, letGo)
		}},
		"clip unknown": {setup: func(*fixture) {}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(f)
			master := f.unnamedMaster(t, "original", hashOf("clip"))
			now := func() time.Time { return t0 }

			res, err := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).Run(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if exists(master) == tc.goes || exists(tools.SidecarPathFor(master)) == tc.goes {
				t.Errorf("original in place = %v, provenance in place = %v, want both %v",
					exists(master), exists(tools.SidecarPathFor(master)), !tc.goes)
			}
			if (res.Unnamed == 1) != tc.goes || (res.UnnamedBytes > 0) != tc.goes {
				t.Errorf("Run = %+v, want the leftover counted: %v", res, tc.goes)
			}
		})
	}
}

func TestAnOriginalAClipStillNamesIsNotALeftover(t *testing.T) {
	f := newFixture(t)
	f.row(hashOf("let go"), "run-1", pipelinestate.DispositionRejected, t0.Add(-30*24*time.Hour))
	f.ready(t, hashOf("by hand"), "", masterRel("shared"))
	f.unnamedMaster(t, "shared", hashOf("let go"))
	now := func() time.Time { return t0 }

	res, err := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Unnamed != 0 || !exists(filepath.Join(f.dir, masterRel("shared"))) {
		t.Fatalf("Run = %+v, want an original a clip on air names kept", res)
	}
}

func TestAnEvidenceCopyNothingNamesGoesOnceItIsAWeekOld(t *testing.T) {
	f := newFixture(t)
	old := t0.Add(-8 * 24 * time.Hour)
	leftover := f.evidence(t, "leftover", old)
	fresh := f.evidence(t, "fresh", t0.Add(-time.Hour))
	underReview := f.evidence(t, "under-review", old)
	f.store.splitSources = []string{evidenceRel("under-review")}
	now := func() time.Time { return t0 }

	res, err := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if exists(leftover) || res.Unnamed != 1 {
		t.Errorf("Run = %+v, leftover in place = %v; want the old unnamed copy gone", res, exists(leftover))
	}
	if !exists(fresh) {
		t.Error("a copy built an hour ago went: its clip's sidecar may not name it yet")
	}
	if !exists(underReview) {
		t.Error("the copy a waiting split is cut from went")
	}
}

// After a database restore the clip folder holds clips the catalog does not list until the next sync.
// Their sidecars still name their files.
func TestAClipTheCatalogDoesNotListStillNamesItsFiles(t *testing.T) {
	f := newFixture(t)
	hash := hashOf("not listed")
	full := f.ready(t, hash, "", "")
	kept := f.evidence(t, "kept", t0.Add(-8*24*time.Hour))
	if err := os.WriteFile(tools.SidecarPathFor(full), fmt.Appendf(nil,
		`{"loomarr":{"mediaAssets":{"version":1,"evidence":{"asset":{"path":%q}}}}}`, evidenceRel("kept")), 0o644); err != nil {
		t.Fatal(err)
	}
	delete(f.store.clips, hash)
	delete(f.store.rows, hash)
	now := func() time.Time { return t0 }

	res, err := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Unnamed != 0 || !exists(kept) {
		t.Fatalf("Run = %+v, evidence in place = %v; want the copy a clip on disk names kept", res, exists(kept))
	}
}

// The look reads every sidecar in the library, so a pass does it once a day, not every hour.
func TestLeftoversAreLookedForOnceADay(t *testing.T) {
	f := newFixture(t)
	clock := t0
	now := func() time.Time { return clock }
	job := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil)
	if _, err := job.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	leftover := f.evidence(t, "leftover", t0.Add(-8*24*time.Hour))
	for _, step := range []struct {
		after time.Duration
		goes  bool
	}{{after: UnnamedEvery - time.Minute}, {after: UnnamedEvery, goes: true}} {
		clock = t0.Add(step.after)
		if _, err := job.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if exists(leftover) == step.goes {
			t.Errorf("%v after the last look the leftover is in place = %v, want %v", step.after, exists(leftover), !step.goes)
		}
	}
}

// While a sidecar cannot be read, a file it might name looks like a leftover.
func TestNothingIsCalledALeftoverWhileASidecarIsUnreadable(t *testing.T) {
	f := newFixture(t)
	f.row(hashOf("let go"), "run-1", pipelinestate.DispositionRejected, t0.Add(-30*24*time.Hour))
	master := f.unnamedMaster(t, "original", hashOf("let go"))
	corrupt := f.ready(t, hashOf("on air"), "run-1", "")
	sidecar := tools.SidecarPathFor(corrupt)
	whole, err := os.ReadFile(sidecar)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sidecar, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return t0 }
	job := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil)

	if res, err := job.Run(context.Background()); err != nil || res.Unnamed != 0 || !exists(master) {
		t.Fatalf("Run = %+v, %v; want nothing set aside", res, err)
	}
	if err := os.WriteFile(sidecar, whole, 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err := job.Run(context.Background()); err != nil || res.Unnamed != 1 || exists(master) {
		t.Fatalf("Run = %+v, %v; want the leftover gone by the next pass once the sidecar reads", res, err)
	}
}

// A clip let go before this process started has nothing left to move, and must not be reported as
// moved: the line would announce room that never comes.
func TestAClipWhoseFilesAreAlreadyGoneIsNotCountedAsMoved(t *testing.T) {
	f := newFixture(t)
	hash := hashOf("let go long ago")
	c := clipstore.Clip{}
	c.Hash, c.Path = hash, "aa/bb/"+hash+".mp4"
	f.store.clips[hash] = c
	f.row(hash, "run-1", pipelinestate.DispositionRejected, t0.Add(-30*24*time.Hour))
	now := func() time.Time { return t0 }

	res, err := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Quarantined != 0 {
		t.Fatalf("Run = %+v, want no clip counted: nothing was on disk to move", res)
	}
}

// The advice to raise the limit is given once a day, and only by a pass that tried everything.
func TestAShortageIsWarnedAboutOnceADayAndOnlyWhenEveryStepRan(t *testing.T) {
	r := newRoomFixture(t)
	clock := t0
	standing := error(nil)
	var logs bytes.Buffer
	now := func() time.Time { return clock }
	job := New(r.store, quarantine.New(r.dir, now), nil, r.dir, now, slog.New(slog.NewTextHandler(&logs, nil))).WithRoom(Room{
		Shortfall: func(context.Context) (Shortfall, error) { return shortOf(1_000_000), nil },
		Standing:  func(context.Context) (Standing, error) { return Standing{}, standing },
		InBreak:   func(context.Context) (map[string]bool, error) { return nil, nil },
	})
	warned := func() int { return strings.Count(logs.String(), "raise the filler storage limit") }

	standing = errors.New("db busy")
	if res, err := job.Run(context.Background()); err == nil || res.StillShort != 0 || warned() != 0 {
		t.Fatalf("a pass that could not read the channels = %+v, %v, %d warnings; want no advice", res, err, warned())
	}
	standing = nil
	for _, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {time.Hour, 1}, {23 * time.Hour, 1}, {25 * time.Hour, 2}} {
		clock = t0.Add(step.after)
		if _, err := job.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		// A pass that cannot tell does not count as the shortage having cleared.
		standing = errors.New("db busy")
		_, _ = job.Run(context.Background())
		standing = nil
		if warned() != step.want {
			t.Errorf("after %v of shortage: %d warnings, want %d", step.after, warned(), step.want)
		}
	}
}

// refusingBin is a quarantine that cannot be written.
type refusingBin struct{ Bin }

func (refusingBin) Put(files []string) map[string]error {
	failed := map[string]error{}
	for _, f := range files {
		failed[f] = errors.New("read-only file system")
	}
	return failed
}

// A quarantine that takes no files makes every eviction free nothing, so clips do not go on leaving
// the air for it: the first refusal, or one left from an earlier pass, ends them.
func TestARefusingQuarantineDoesNotEmptyTheAir(t *testing.T) {
	r := newRoomFixture(t)
	for name := range r.files {
		if strings.HasPrefix(name, "reject") {
			delete(r.store.rows, hashOf(name))
		}
	}
	now := func() time.Time { return t0 }
	job := r.job(1, now)
	job.bin = refusingBin{quarantine.New(r.dir, now)}

	for pass := range 3 {
		res, err := job.Run(context.Background())
		if err == nil || res.StillShort != 0 {
			t.Errorf("pass %d = %+v, %v; want it to report that quarantine takes no files", pass, res, err)
		}
	}

	off := 0
	for _, row := range r.store.rows {
		if !row.FilesDeletedAt.IsZero() {
			off++
		}
	}
	if off > 1 {
		t.Errorf("%d clips left the air for a quarantine that takes no files, want at most the first", off)
	}
}

// A reject's original goes with it only when no other clip names it, one the catalog does not list
// included.
func TestARejectLeavesAnOriginalAnUnlistedClipNames(t *testing.T) {
	f := newFixture(t)
	f.reject(t, hashOf("old"), "run-1", masterRel("shared"), t0.Add(-RejectRest-1))
	f.ready(t, hashOf("not listed"), "", masterRel("shared"))
	delete(f.store.clips, hashOf("not listed"))
	delete(f.store.rows, hashOf("not listed"))
	now := func() time.Time { return t0 }

	res, err := New(f.store, quarantine.New(f.dir, now), nil, f.dir, now, nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Quarantined != 1 || !exists(filepath.Join(f.dir, masterRel("shared"))) {
		t.Fatalf("Run = %+v, original in place = %v; want the reject gone and the shared original kept",
			res, exists(filepath.Join(f.dir, masterRel("shared"))))
	}
}

// Taking a clip off the air frees nothing while another clip's sidecar is unreadable and might share
// its original, so the clip stays on air.
func TestAClipWhoseFilesCannotBeMovedStaysOnAir(t *testing.T) {
	r := newRoomFixture(t)
	shares := hashOf("shares")
	r.ready(t, shares, "run-9", masterRel("shared"))
	r.idle, r.surplus = []string{shares}, []string{hashOf("surplus, most aired")}
	if err := os.WriteFile(tools.SidecarPathFor(r.files["needed"]), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := r.job(1_000_000, func() time.Time { return t0 }).Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if !r.store.rows[shares].FilesDeletedAt.IsZero() {
		t.Error("a clip was taken off the air although its files had to stay")
	}
	if !r.gone()["surplus, most aired"] {
		t.Error("a clip that shares nothing was held up by another clip's sidecar")
	}
}

// A refused fetch nothing can make room for says so, with how much is still missing.
func TestAPassThatCannotMakeTheRoomSaysHowMuchIsMissing(t *testing.T) {
	r := newRoomFixture(t)
	res, err := r.job(1_000_000, func() time.Time { return t0 }).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := 1_000_000 - res.EvictedBytes; res.StillShort != want || res.EvictedBytes == 0 {
		t.Fatalf("Run = %+v, want %d bytes still short", res, want)
	}
	res, err = newRoomFixture(t).job(500, func() time.Time { return t0 }).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.StillShort != 0 {
		t.Fatalf("Run = %+v, want nothing short once room is on its way", res)
	}
}
