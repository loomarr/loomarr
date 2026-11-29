package defectfloor

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/defects"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

type defectMemStore struct {
	clips   []DefectClip
	records map[string]defects.Record
	fps     map[string]creative.Fingerprint
	retired []string
	// gone is copies merged away after the listing; heldNow is clips held after it.
	gone, heldNow map[string]bool
}

func (m *defectMemStore) RetireDefectiveCopy(_ context.Context, hash string, at time.Time) error {
	if m.gone[hash] {
		return ErrCopyGone
	}
	for i := range m.clips {
		if m.clips[i].Hash == hash {
			m.clips[i].RemovedAt = at
			m.retired = append(m.retired, hash)
			return nil
		}
	}
	return ErrCopyGone
}

func (m *defectMemStore) GetClip(_ context.Context, hash string) (clipstore.Clip, bool, error) {
	for _, c := range m.clips {
		if c.Hash == hash {
			c.Held = c.Held || m.heldNow[hash]
			return c.Clip, true, nil
		}
	}
	return clipstore.Clip{}, false, nil
}

func (m *defectMemStore) ListClipPaths(context.Context) ([]string, error) {
	paths := make([]string, len(m.clips))
	for i, c := range m.clips {
		paths[i] = c.Path
	}
	return paths, nil
}

func (m *defectMemStore) ListClipFingerprints(context.Context, string) (map[string]creative.Fingerprint, error) {
	out := map[string]creative.Fingerprint{}
	for k, v := range m.fps {
		out[k] = v
	}
	return out, nil
}

func (m *defectMemStore) UpsertClipFingerprint(_ context.Context, hash, _ string, fp creative.Fingerprint) error {
	if m.fps == nil {
		m.fps = map[string]creative.Fingerprint{}
	}
	m.fps[hash] = fp
	return nil
}

// someFingerprint stands in for a real one: the floor only needs one to exist.
func someFingerprint(context.Context, string, int64) (creative.Fingerprint, error) {
	return creative.Fingerprint{DurationMs: 30_000, Video: []uint64{1}}, nil
}

func (m *defectMemStore) ListDefectClips(context.Context) ([]DefectClip, error) { return m.clips, nil }
func (m *defectMemStore) ListClipDefects(context.Context) (map[string]defects.Record, error) {
	out := make(map[string]defects.Record, len(m.records))
	for k, v := range m.records {
		out[k] = v
	}
	return out, nil
}
func (m *defectMemStore) UpsertClipDefects(_ context.Context, r defects.Record) error {
	m.records[r.ClipHash] = r
	return nil
}

// One pass measures what has no current record, re-judges a record whose era was corrected without
// decoding again, skips what is current, and leaves composites and unplayable clips alone. A clip
// that cannot be measured is counted and tried again next pass.
func TestDefectFloor_KeepsEveryRecordCurrentAndDecodesOnlyWhatIsNew(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0).UTC()
	soft := defects.Readings{Version: defects.MeasurementVersion, Width: 640, Height: 480, Frames: 40, BlurMean: 8.5}

	clip := func(body string, era int, edit func(*DefectClip)) DefectClip {
		hash := writeContentAddressedClip(t, dir, []byte(body), ".mp4")
		c := DefectClip{CreatedAt: t0}
		c.Hash, c.Path, c.Era, c.Role, c.Placement = hash, cliplibrary.ClipRelPath(hash, ".mp4"), era, clips.Commercial, clips.PlacementBreakBody
		if edit != nil {
			edit(&c)
		}
		return c
	}
	fresh := clip("fresh", 1988, nil)
	// A held clip reads as not playable until the ready commit, last in the conveyor, places it.
	held := clip("held", 2012, func(c *DefectClip) {
		c.Held, c.Stage, c.Placement = true, pipelinestate.StageDefects, clips.PlacementNotPlayable
	})
	// Held short of the rung: its bytes may not be the ones that air, or it may be a whole break.
	early := clip("early", 2012, func(c *DefectClip) {
		c.Held, c.Stage, c.Placement = true, pipelinestate.StageTranscode, clips.PlacementNotPlayable
	})
	current := clip("current", 1988, nil)
	recorrected := clip("re-dated", 2015, nil) // judged as 1988 before an operator fixed its era
	broken := clip("broken", 1999, nil)
	composite := clip("reel", 1990, func(c *DefectClip) { c.IsComposite = true })
	unplayable := clip("unplayable", 1990, func(c *DefectClip) { c.Placement = clips.PlacementNotPlayable })

	st := &defectMemStore{
		clips: []DefectClip{fresh, held, early, current, recorrected, broken, composite, unplayable},
		records: map[string]defects.Record{
			current.Hash:     {ClipHash: current.Hash, Readings: soft, Era: 1988, Assessment: defects.Assess(soft, 1988)},
			recorrected.Hash: {ClipHash: recorrected.Hash, Readings: soft, Era: 1988, Assessment: defects.Assess(soft, 1988)},
		},
	}
	var decoded []string
	measure := func(_ context.Context, file string, w, h int, hasAudio bool) (defects.Readings, error) {
		hash := strings.TrimSuffix(filepath.Base(file), ".mp4")
		decoded = append(decoded, hash)
		if hash == broken.Hash {
			return defects.Readings{}, errors.New("decoder gave up")
		}
		if w != 640 || h != 480 || !hasAudio {
			t.Errorf("measured %s as %dx%d audio=%v, want the probed 640x480 with sound", hash, w, h, hasAudio)
		}
		return soft, nil
	}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{Width: 640, Height: 480}, nil
	}

	res, err := NewDefectFloor(st, probe, measure, someFingerprint, nil, dir, func() time.Time { return t0 }, nil).Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Ruled: fresh and current are borderline tape softness, recorded as having no judge.
	if res != (DefectFloorResult{Measured: 2, Reassessed: 1, Failed: 1, Ruled: 2, Retired: 1}) {
		t.Fatalf("pass = %+v, want 2 measured (fresh, held), 1 re-judged, 1 failed, 2 ruled, 1 retired", res)
	}
	// #2036: the HD-era copies fail on the detectors' own reading. The one on air is retired, files
	// and all; the held one is left to the defects rung, which refuses it and settles its conveyor.
	// The tape-era one failed only for want of a judge, so it keeps its file.
	if !slices.Equal(st.retired, []string{recorrected.Hash}) {
		t.Fatalf("retired %v, want only the re-dated copy on air", st.retired)
	}
	if _, err := os.Stat(filepath.Join(dir, recorrected.Path)); !os.IsNotExist(err) {
		t.Errorf("retired copy is still on disk (err %v)", err)
	}
	if _, ok := st.fps[recorrected.Hash]; !ok {
		t.Error("retired copy has no fingerprint to match a better copy against")
	}
	for _, c := range []DefectClip{fresh, held} {
		if _, err := os.Stat(filepath.Join(dir, c.Path)); err != nil {
			t.Errorf("copy %s the floor does not retire lost its file: %v", c.Hash, err)
		}
	}
	if got := st.records[held.Hash]; got.Verdict != defects.VerdictFail {
		t.Fatalf("held record verdict %q, want the fail the rung acts on", got.Verdict)
	}
	if len(decoded) != 3 || slices.Contains(decoded, early.Hash) {
		t.Fatalf("decoded %v, want only fresh, held and broken", decoded)
	}
	if got := st.records[recorrected.Hash]; got.Era != 2015 || got.Assessment.Outcome != defects.Fail {
		t.Fatalf("re-dated record = era %d %q, want the HD bar's fail at 2015", got.Era, got.Assessment.Outcome)
	}
	if got := st.records[fresh.Hash]; got.Assessment.Outcome != defects.Borderline || got.Readings.Version != defects.MeasurementVersion ||
		got.Verdict != defects.VerdictFail || got.Judgement == nil || got.Judgement.Ruling != defects.RulingNoJudge {
		t.Fatalf("fresh tape-era record = %+v, want borderline softness failed for want of a judge", got)
	}
	for _, skipped := range []string{early.Hash, composite.Hash, unplayable.Hash} {
		if _, ok := st.records[skipped]; ok {
			t.Errorf("clip %s got a record", skipped)
		}
	}
	if got := st.records[broken.Hash]; got.Assessment.Outcome != defects.Undecided || got.Readings.Unmeasurable == "" {
		t.Fatalf("broken record = %+v, want undecided with the reason it could not be measured", got)
	}

	// The next pass decodes nothing: the failure is recorded, not retried every hour.
	decoded = nil
	res, err = NewDefectFloor(st, probe, measure, someFingerprint, nil, dir, func() time.Time { return t0 }, nil).Run(ctx)
	if err != nil || len(decoded) != 0 || res != (DefectFloorResult{}) {
		t.Fatalf("second pass = %+v, decoded %v, err %v; want nothing to do", res, decoded, err)
	}
}

// #2036: retiring a copy deletes only what is its own. A source master another clip's sidecar also
// names stays. A copy that cannot be fingerprinted keeps its file until a later pass can: without a
// fingerprint, no cleaner copy of the ad could be recognised.
func TestDefectFloor_RetiresOnlyWithAFingerprintAndKeepsSharedAssets(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0).UTC()
	blocky := defects.Readings{Version: defects.MeasurementVersion, Width: 640, Height: 480, Frames: 40, BlockMean: 90}

	master := func(name string) asset.Identity {
		src := filepath.Join(dir, name)
		if err := os.WriteFile(src, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		hash, err := asset.ClipID(src)
		if err != nil {
			t.Fatal(err)
		}
		m, err := preserveSourceMaster(dir, src, hash)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	clip := func(body string, m asset.Identity) DefectClip {
		hash := writeContentAddressedClip(t, dir, []byte(body), ".mp4")
		// A clip with no master has no manifest: a manifest naming an empty master is not a valid
		// sidecar, and an unreadable sidecar holds every shared asset.
		if m.Path != "" {
			if err := asset.WriteSidecarTags(filepath.Join(dir, cliplibrary.ClipRelPath(hash, ".mp4")), asset.SidecarTags{MediaAssets: &asset.Manifest{
				Version: mediaAssetManifestVersion, SourceMaster: m,
			}}, false); err != nil {
				t.Fatal(err)
			}
		}
		c := DefectClip{CreatedAt: t0}
		c.Hash, c.Path, c.Era, c.Role, c.Placement, c.DurationMs = hash, cliplibrary.ClipRelPath(hash, ".mp4"), 1988, clips.Commercial, clips.PlacementBreakBody, 30_000
		return c
	}
	shared, own, twins, kept := master("shared-source.mkv"), master("own-source.mkv"), master("twins-source.mkv"), master("kept-source.mkv")
	failing := clip("blocky copy", own)
	sibling := clip("blocky cut", shared) // also fails, but shares its master with a clean clip
	clean := clip("clean copy", shared)
	unfingerprintable := clip("blocky, no picture to fingerprint", asset.Identity{})
	// Two failing cuts of one master, retired in one pass: the master goes with the second.
	twinA, twinB := clip("blocky twin", twins), clip("blocky twin, other cut", twins)
	// A failing cut whose master an operator-removed clip also names: that clip can be restored.
	beside, removed := clip("blocky beside a removed cut", kept), clip("removed cut", kept)
	removed.RemovedAt = t0
	// Merged into a better copy by creative identity after the floor listed it.
	merged := clip("blocky, merged away mid-pass", asset.Identity{})
	merged.CreatedAt = t0.Add(-time.Hour) // first in line, so the rest of the pass must still run

	st := &defectMemStore{clips: []DefectClip{failing, sibling, clean, unfingerprintable, twinA, twinB, beside, removed, merged},
		records: map[string]defects.Record{}, gone: map[string]bool{merged.Hash: true}}
	measure := func(_ context.Context, file string, _, _ int, _ bool) (defects.Readings, error) {
		if strings.Contains(file, clean.Hash) {
			return defects.Readings{Version: defects.MeasurementVersion, Width: 640, Height: 480, Frames: 40}, nil
		}
		return blocky, nil
	}
	fingerprint := func(ctx context.Context, file string, ms int64) (creative.Fingerprint, error) {
		if strings.Contains(file, unfingerprintable.Hash) {
			return creative.Fingerprint{}, errors.New("no frames")
		}
		return someFingerprint(ctx, file, ms)
	}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{Width: 640, Height: 480}, nil
	}
	res, err := NewDefectFloor(st, probe, measure, fingerprint, nil, dir, func() time.Time { return t0 }, nil).Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{failing.Hash, sibling.Hash, twinA.Hash, twinB.Hash, beside.Hash}
	slices.Sort(want)
	got := slices.Sorted(slices.Values(st.retired))
	if res.Retired != len(want) || !slices.Equal(got, want) {
		t.Fatalf("pass = %+v retired %v, want the blocky copies still in the catalog that could be fingerprinted", res, st.retired)
	}
	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel)))
		return err == nil
	}
	if exists(own.Path) || exists(failing.Path) || exists(sibling.Path) {
		t.Error("a retired copy's own file or master survived")
	}
	if exists(twins.Path) {
		t.Error("the master of two copies retired in one pass leaked")
	}
	if !exists(shared.Path) || !exists(clean.Path) {
		t.Error("a master the clean copy still names, or the clean copy itself, was deleted")
	}
	if !exists(kept.Path) {
		t.Error("a master a removed, restorable clip names was deleted")
	}
	if !exists(unfingerprintable.Path) {
		t.Error("a failing copy with no fingerprint was deleted, losing the ad")
	}
}

// #2036: an admitted clip keeps its source master and playback copy; its evidence copy is
// dropped, the sidecar first, and is rebuilt by a rewind that starts at the transcode. A copy
// still in the conveyor needs it, so one it shares stays on disk.
func TestDefectFloor_ReleasesAnAdmittedClipsEvidenceCopy(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0).UTC()
	manifest := screeningSubjectManifest(t)
	evidenceFile := filepath.Join(dir, filepath.FromSlash(manifest.Evidence.Asset.Path))
	if err := os.MkdirAll(filepath.Dir(evidenceFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evidenceFile, []byte("evidence"), 0o644); err != nil {
		t.Fatal(err)
	}
	clip := func(body string, held bool) DefectClip {
		hash := writeContentAddressedClip(t, dir, []byte(body), ".mp4")
		m := manifest
		if err := asset.WriteSidecarTags(filepath.Join(dir, cliplibrary.ClipRelPath(hash, ".mp4")), asset.SidecarTags{MediaAssets: &m}, false); err != nil {
			t.Fatal(err)
		}
		c := DefectClip{CreatedAt: t0}
		c.Hash, c.Path, c.Era, c.Role, c.Placement, c.Held = hash, cliplibrary.ClipRelPath(hash, ".mp4"), 1988, clips.Commercial, clips.PlacementBreakBody, held
		return c
	}
	admitted, waiting := clip("an admitted ad", false), clip("an ad still at the defects rung", true)
	waiting.Stage = pipelinestate.StageDefects
	// Listed as admitted, then held by an operator's rewind while the pass was judging.
	rewound := clip("an ad rewound mid-pass", false)
	st := &defectMemStore{clips: []DefectClip{admitted, waiting, rewound}, records: map[string]defects.Record{},
		heldNow: map[string]bool{rewound.Hash: true}}
	measure := func(context.Context, string, int, int, bool) (defects.Readings, error) {
		return defects.Readings{Version: defects.MeasurementVersion, Width: 640, Height: 480, Frames: 40}, nil
	}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{Width: 640, Height: 480}, nil
	}
	floor := NewDefectFloor(st, probe, measure, someFingerprint, nil, dir, func() time.Time { return t0 }, nil)

	res, err := floor.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Released != 1 {
		t.Fatalf("pass = %+v, want the admitted clip's evidence released", res)
	}
	if tags, ok := asset.ReadSidecarTags(filepath.Join(dir, admitted.Path)); !ok || tags.MediaAssets == nil ||
		tags.MediaAssets.Evidence != nil || tags.MediaAssets.SourceMaster != manifest.SourceMaster || tags.MediaAssets.Playback == nil {
		t.Fatalf("admitted sidecar = %+v (ok %v), want the master and playback kept and no evidence", tags.MediaAssets, ok)
	}
	if tags, _ := asset.ReadSidecarTags(filepath.Join(dir, waiting.Path)); tags.MediaAssets == nil || tags.MediaAssets.Evidence == nil {
		t.Fatal("a held clip's evidence was released before admission")
	}
	if tags, _ := asset.ReadSidecarTags(filepath.Join(dir, rewound.Path)); tags.MediaAssets == nil || tags.MediaAssets.Evidence == nil {
		t.Fatal("a clip held since the listing had its evidence released under its re-run")
	}
	if _, err := os.Stat(evidenceFile); err != nil {
		t.Fatalf("evidence the held clip still names was deleted: %v", err)
	}
	// That a sidecar with no evidence copy reads as "released" to a rewind is asserted in
	// internal/filler (TestEvidenceReleasedReadsTheSidecarTheDefectFloorLeaves).

	// Both admitted, now: the last clip naming the file releases it, and the file goes.
	for i := range st.clips {
		if st.clips[i].Hash == waiting.Hash {
			st.clips[i].Held = false
		}
	}
	st.heldNow = nil
	if res, err := floor.Run(ctx); err != nil || res.Released != 2 {
		t.Fatalf("second pass = %+v (err %v), want the other two clips released", res, err)
	}
	if _, err := os.Stat(evidenceFile); !os.IsNotExist(err) {
		t.Fatalf("evidence no clip names any more is still on disk (err %v)", err)
	}
	if res, err := floor.Run(ctx); err != nil || res.Released != 0 {
		t.Fatalf("third pass = %+v (err %v), want nothing left to release", res, err)
	}

	// Two admitted clips sharing one evidence copy, released in the same pass: the file goes with
	// the last of them, not never.
	if err := os.WriteFile(evidenceFile, []byte("evidence"), 0o644); err != nil {
		t.Fatal(err)
	}
	pair := &defectMemStore{clips: []DefectClip{clip("one cut", false), clip("its twin", false)}, records: map[string]defects.Record{}}
	res, err = NewDefectFloor(pair, probe, measure, someFingerprint, nil, dir, func() time.Time { return t0 }, nil).Run(ctx)
	if err != nil || res.Released != 2 {
		t.Fatalf("pair pass = %+v (err %v), want both released", res, err)
	}
	if _, err := os.Stat(evidenceFile); !os.IsNotExist(err) {
		t.Fatalf("evidence both clips released in one pass is still on disk (err %v)", err)
	}
}

// A clip whose sidecar cannot be read might name the same master or evidence copy as a clip the
// floor is disposing of. Retiring a failing copy still takes the copy off air and deletes its own
// playback file and sidecar, but keeps its master; releasing an admitted clip's evidence waits.
func TestDefectFloor_AnUnreadableSidecarHoldsSharedAssets(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0).UTC()
	manifest := screeningSubjectManifest(t)
	var logged strings.Builder
	log := slog.New(slog.NewTextHandler(&logged, nil))

	evidenceFile := filepath.Join(dir, filepath.FromSlash(manifest.Evidence.Asset.Path))
	masterFile := filepath.Join(dir, filepath.FromSlash(manifest.SourceMaster.Path))
	for _, f := range []string{evidenceFile, masterFile} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The failing copy's source master is its own, so only the damaged sidecar could be sharing it.
	ownMaster := ".loomarr-media/masters/22/22/own-source.mp4"
	ownMasterFile := filepath.Join(dir, filepath.FromSlash(ownMaster))
	if err := os.MkdirAll(filepath.Dir(ownMasterFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ownMasterFile, []byte("bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	clip := func(body, master string) DefectClip {
		hash := writeContentAddressedClip(t, dir, []byte(body), ".mp4")
		m := manifest
		if master != "" {
			m.SourceMaster.Path = master
		}
		if err := asset.WriteSidecarTags(filepath.Join(dir, cliplibrary.ClipRelPath(hash, ".mp4")), asset.SidecarTags{MediaAssets: &m}, false); err != nil {
			t.Fatal(err)
		}
		c := DefectClip{CreatedAt: t0}
		c.Hash, c.Path, c.Era, c.Role, c.Placement = hash, cliplibrary.ClipRelPath(hash, ".mp4"), 1988, clips.Commercial, clips.PlacementBreakBody
		return c
	}
	failing, admitted := clip("a blocky ad", ownMaster), clip("a clean ad", "")
	neighbour := clip("an ad whose sidecar is damaged", "")
	neighbourSidecar := tools.SidecarPathFor(filepath.Join(dir, neighbour.Path))
	if err := os.WriteFile(neighbourSidecar, []byte("{truncated"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := &defectMemStore{clips: []DefectClip{failing, admitted, neighbour}, records: map[string]defects.Record{}}
	measure := func(_ context.Context, file string, _, _ int, _ bool) (defects.Readings, error) {
		if strings.Contains(file, failing.Hash) {
			return defects.Readings{Version: defects.MeasurementVersion, Width: 640, Height: 480, Frames: 40, BlockMean: 90}, nil
		}
		return defects.Readings{Version: defects.MeasurementVersion, Width: 640, Height: 480, Frames: 40}, nil
	}
	probe := func(context.Context, string) (tools.Probed, error) { return tools.Probed{Width: 640, Height: 480}, nil }
	floor := NewDefectFloor(st, probe, measure, someFingerprint, nil, dir, func() time.Time { return t0 }, log)

	res, err := floor.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(st.retired, failing.Hash) || res.Retired != 1 {
		t.Fatalf("pass = %+v retired %v, want the failing copy taken off the catalog", res, st.retired)
	}
	for _, gone := range []string{filepath.Join(dir, failing.Path), tools.SidecarPathFor(filepath.Join(dir, failing.Path))} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("the retired copy's own file %s survived (err %v)", gone, err)
		}
	}
	for _, kept := range []string{ownMasterFile, masterFile, evidenceFile} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s was deleted although an unreadable sidecar might name it: %v", kept, err)
		}
	}
	if res.Released != 0 {
		t.Errorf("pass = %+v, want no evidence released while a sidecar is unreadable", res)
	}
	if tags, _ := asset.ReadSidecarTags(filepath.Join(dir, admitted.Path)); tags.MediaAssets == nil || tags.MediaAssets.Evidence == nil {
		t.Error("the admitted clip's sidecar lost its pointer to evidence that was not deleted")
	}
	if !strings.Contains(logged.String(), "level=WARN") || !strings.Contains(logged.String(), filepath.Base(neighbourSidecar)) {
		t.Errorf("log = %q, want a warning naming the unreadable sidecar", logged.String())
	}

	// Once the sidecar is readable again, the held evidence is released and the file goes. The
	// neighbour still names it, so only the last clip to release it deletes it.
	m := manifest
	if err := os.Remove(neighbourSidecar); err != nil {
		t.Fatal(err)
	}
	if err := asset.WriteSidecarTags(filepath.Join(dir, neighbour.Path), asset.SidecarTags{MediaAssets: &m}, false); err != nil {
		t.Fatal(err)
	}
	if res, err := floor.Run(ctx); err != nil || res.Released != 2 {
		t.Fatalf("repaired pass = %+v (err %v), want both remaining clips released", res, err)
	}
	if _, err := os.Stat(evidenceFile); !os.IsNotExist(err) {
		t.Fatalf("evidence no clip names any more is still on disk (err %v)", err)
	}
}

type failingDefectStore struct{ defectMemStore }

func (failingDefectStore) ListClipDefects(context.Context) (map[string]defects.Record, error) {
	return nil, errors.New("database is locked")
}

// A failed read is not a partial one: carrying on would make every clip look unmeasured.
func TestDefectFloor_AFailedRecordReadStopsThePass(t *testing.T) {
	st := &failingDefectStore{defectMemStore{clips: []DefectClip{{}}, records: map[string]defects.Record{}}}
	measure := func(context.Context, string, int, int, bool) (defects.Readings, error) {
		t.Fatal("a clip was decoded after the record read failed")
		return defects.Readings{}, nil
	}
	if _, err := NewDefectFloor(st, nil, measure, someFingerprint, nil, t.TempDir(), time.Now, nil).Run(context.Background()); err == nil {
		t.Fatal("the pass carried on past a failed record read")
	}
}

// A pass that runs out of decode budget leaves the rest pending rather than overrunning its lease.
func TestDefectFloor_StopsDecodingWhenTheBudgetRunsOut(t *testing.T) {
	dir := t.TempDir()
	clock := time.Unix(1_800_000_000, 0).UTC()
	var pool []DefectClip
	for _, body := range []string{"a", "b", "c"} {
		hash := writeContentAddressedClip(t, dir, []byte(body), ".mp4")
		c := DefectClip{CreatedAt: clock}
		c.Hash, c.Path, c.Role, c.Placement = hash, cliplibrary.ClipRelPath(hash, ".mp4"), clips.Commercial, clips.PlacementBreakBody
		pool = append(pool, c)
	}
	st := &defectMemStore{clips: pool, records: map[string]defects.Record{}}
	measure := func(context.Context, string, int, int, bool) (defects.Readings, error) {
		clock = clock.Add(defectMeasureBudget) // each decode spends the whole budget
		return defects.Readings{Version: defects.MeasurementVersion}, nil
	}
	probe := func(context.Context, string) (tools.Probed, error) {
		return tools.Probed{Width: 640, Height: 480}, nil
	}
	res, err := NewDefectFloor(st, probe, measure, someFingerprint, nil, dir, func() time.Time { return clock }, nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Measured != 2 || res.Pending != 1 {
		t.Fatalf("pass = %+v, want 2 measured before the budget ran out and 1 pending", res)
	}
}
