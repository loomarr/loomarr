package identity

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/defects"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/testkit/fillerfixture"
)

type identityMemStore struct {
	clips        []IdentityClip
	fingerprints map[string]creative.Fingerprint
	variants     map[string][]string
	merges       []InferiorCopy
	links        [][2]string
	wanted       []WantedCopy
	compared     []string
}

const (
	heldRun   = "held"       // a download the database holds
	brokenRun = "unreadable" // one it cannot look up
)

func (m *identityMemStore) HasAcquisition(_ context.Context, id string) (bool, error) {
	if id == brokenRun {
		return false, errors.New("the download could not be read")
	}
	return id == heldRun, nil
}

func (m *identityMemStore) ListIdentityClips(context.Context) ([]IdentityClip, error) {
	return m.clips, nil
}
func (m *identityMemStore) ListClipFingerprints(context.Context, string) (map[string]creative.Fingerprint, error) {
	return m.fingerprints, nil
}
func (m *identityMemStore) UpsertClipFingerprint(_ context.Context, hash, _ string, fp creative.Fingerprint) error {
	m.fingerprints[hash] = fp
	return nil
}
func (m *identityMemStore) ListClipVariants(context.Context) (map[string][]string, error) {
	out := map[string][]string{}
	for k, v := range m.variants {
		out[k] = append([]string(nil), v...)
	}
	return out, nil
}
func (m *identityMemStore) LinkClipVariants(_ context.Context, a, b string) error {
	m.links = append(m.links, [2]string{a, b})
	m.variants[a], m.variants[b] = append(m.variants[a], b), append(m.variants[b], a)
	return nil
}
func (m *identityMemStore) MergeInferiorCopy(_ context.Context, c InferiorCopy) error {
	m.merges = append(m.merges, c)
	m.wanted = slices.DeleteFunc(m.wanted, func(w WantedCopy) bool { return w.ClipHash == c.ClipHash })
	return nil
}
func (m *identityMemStore) MarkClipsCompared(_ context.Context, hashes []string) error {
	m.compared = append(m.compared, hashes...)
	return nil
}
func (m *identityMemStore) ListWantedCopies(context.Context) ([]WantedCopy, error) {
	return slices.Clone(m.wanted), nil
}

// identityTools fingerprints each clip from a table keyed by its content hash.
type identityTools struct {
	fillerfixture.SilentTools
	byHash map[string]creative.Fingerprint
	calls  int
}

func (f *identityTools) Fingerprint(_ context.Context, path string, _, _ int64) (creative.Fingerprint, error) {
	f.calls++
	return f.byHash[strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))], nil
}

// identitySpot is a 30 s advert's fingerprint, one picture per 2.5 s shot; the same seed is the
// same advert.
func identitySpot(seed uint64) creative.Fingerprint {
	r := rand.New(rand.NewPCG(seed, 2033))
	var video []uint64
	for range 12 {
		shot := r.Uint64() | 1<<63 | 0xff
		for range 10 {
			video = append(video, shot)
		}
	}
	return creative.Fingerprint{DurationMs: 30_000, Video: video}
}

// Same tolerates a few seconds of difference, so it does not chain: a dealer tag on B's end and
// another on C's start leave B matching both A and C while A and C differ by twice that. Only the
// copy that matches the survivor directly folds into it; C stays its own clip, linked as a version.
func TestCreativeIdentity_MergesOnlyCopiesThatMatchTheSurvivorDirectly(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0).UTC()
	r := rand.New(rand.NewPCG(9, 2033))
	retag := func(fp creative.Fingerprint, from, to int) creative.Fingerprint {
		out := creative.Fingerprint{DurationMs: fp.DurationMs, Video: slices.Clone(fp.Video)}
		for i := from; i < to; i++ {
			out.Video[i] = r.Uint64() | 1<<63 | 0xff
		}
		return out
	}
	a := identitySpot(3)
	b := retag(a, 105, 120)
	c := retag(b, 0, 15)
	if creative.Compare(a, b) != creative.Same || creative.Compare(b, c) != creative.Same || creative.Compare(a, c) == creative.Same {
		t.Fatalf("fixture: want A~B and B~C but not A~C; got %v %v %v",
			creative.Compare(a, b), creative.Compare(b, c), creative.Compare(a, c))
	}

	hashes := map[string]creative.Fingerprint{}
	var pool []IdentityClip
	for i, spec := range []struct {
		fp      creative.Fingerprint
		quality string
	}{{a, "480p"}, {b, "240p"}, {c, "240p"}} {
		hash := writeContentAddressedClip(t, dir, []byte{byte(i), 'x'}, ".mp4")
		hashes[hash] = spec.fp
		ic := IdentityClip{CreatedAt: t0.Add(time.Duration(i) * time.Hour), AcquisitionID: "run"}
		ic.Hash, ic.Path, ic.Quality, ic.DurationMs, ic.Role = hash, cliplibrary.ClipRelPath(hash, ".mp4"), spec.quality, 30_000, clips.Commercial
		ic.Placement = clips.PlacementBreakBody
		pool = append(pool, ic)
	}
	st := &identityMemStore{clips: pool, fingerprints: map[string]creative.Fingerprint{}, variants: map[string][]string{}}
	res, err := NewJob(st, &identityTools{byHash: hashes}, dir, nil, func() time.Time { return t0 }, nil).Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Merged != 1 || len(st.merges) != 1 || st.merges[0].ClipHash != pool[1].Hash || st.merges[0].SurvivorHash != pool[0].Hash {
		t.Fatalf("merges = %+v, want only B folded into A", st.merges)
	}
	if !reflect.DeepEqual(st.variants[pool[2].Hash], []string{pool[0].Hash}) {
		t.Fatalf("variants = %v, want C linked to A", st.variants)
	}
}

// floorRecord is what the defect floor keeps for a clip it assessed and, for a borderline one, asked
// the judge about.
func floorRecord(a defects.Assessment, j *defects.Judgement) *defects.Record {
	verdict, _ := defects.Decide(a, j)
	return &defects.Record{Assessment: a, Judgement: j, Verdict: verdict}
}

// A copy a person added outlives a better fetched one (#5135): the copy that loses is deleted, and a
// hand-added clip is never deleted for one Loomarr found. A clip whose row names no download is
// Loomarr's only if its sidecar names one the database does not hold: naming one it does, Loomarr
// fetched the same bytes after the person added them. A hand-added copy the defect floor refuses is
// going anyway, and two of a kind go by quality. While the floor has not passed the hand-added copy,
// or its sidecar or download cannot be read, neither copy goes: it may yet be retired, and the other
// would be lost with it.
func TestCreativeIdentity_KeepsTheCopyAPersonAdded(t *testing.T) {
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0).UTC()
	const softer, sharper, neither = "the softer copy", "the sharper copy", ""
	pass := floorRecord(defects.Assessment{Outcome: defects.Pass}, nil)
	fail := floorRecord(defects.Assessment{Outcome: defects.Fail, Findings: []defects.Finding{{Check: defects.CheckBlur, Outcome: defects.Fail}}}, nil)
	borderline := func(j *defects.Judgement) *defects.Record {
		return floorRecord(defects.Assessment{Outcome: defects.Borderline, Findings: []defects.Finding{{Check: defects.CheckBlur, Outcome: defects.Borderline}}}, j)
	}
	type copyOf struct {
		run        string // the download its row names
		sidecarRun string // the download its sidecar names
		unreadable bool   // whether its sidecar is damaged
		floor      *defects.Record
	}
	fetched, byHand, sidecarOnly := copyOf{run: "run", floor: pass}, copyOf{floor: pass}, copyOf{sidecarRun: "run", floor: pass}
	for name, tc := range map[string]struct {
		soft, sharp copyOf
		want        string // the copy that survives, or neither merged
	}{
		"added by hand against a sharper download": {soft: byHand, sharp: fetched, want: softer},
		"both downloaded":                          {soft: fetched, sharp: fetched, want: sharper},
		"both added by hand":                       {soft: byHand, sharp: byHand, want: sharper},
		"downloaded against a sharper one by hand": {soft: fetched, sharp: byHand, want: sharper},
		"only the sidecar names the download":      {soft: sidecarOnly, sharp: fetched, want: sharper},
		"added by hand against one only the sidecar calls downloaded": {
			soft: byHand, sharp: sidecarOnly, want: softer},
		"added by hand, then downloaded too": {
			soft: copyOf{sidecarRun: heldRun, floor: pass}, sharp: fetched, want: softer},
		"its sidecar's download cannot be looked up": {
			soft: copyOf{sidecarRun: brokenRun, floor: pass}, sharp: fetched, want: neither},
		"refused by the detectors":      {soft: copyOf{floor: fail}, sharp: fetched, want: sharper},
		"refused by the judge":          {soft: copyOf{floor: borderline(&defects.Judgement{Ruling: defects.RulingFail})}, sharp: fetched, want: sharper},
		"passed by the judge":           {soft: copyOf{floor: borderline(&defects.Judgement{Ruling: defects.RulingPass})}, sharp: fetched, want: softer},
		"waiting for the judge":         {soft: copyOf{floor: borderline(nil)}, sharp: fetched, want: neither},
		"not measured yet":              {soft: copyOf{}, sharp: fetched, want: neither},
		"its sidecar cannot be read":    {soft: copyOf{unreadable: true, floor: pass}, sharp: fetched, want: neither},
		"no model to judge it by":       {soft: copyOf{floor: borderline(&defects.Judgement{Ruling: defects.RulingNoJudge})}, sharp: fetched, want: neither},
		"a download not measured yet":   {soft: copyOf{run: "run"}, sharp: fetched, want: sharper},
		"by hand, not the best of them": {soft: copyOf{floor: borderline(nil)}, sharp: byHand, want: sharper},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			clip := func(body, quality string, c copyOf) IdentityClip {
				t.Helper()
				hash := writeContentAddressedClip(t, dir, []byte(body), ".mp4")
				ic := IdentityClip{CreatedAt: t0, AcquisitionID: c.run, Defects: c.floor}
				ic.Hash, ic.Path, ic.Quality, ic.DurationMs, ic.Role = hash, cliplibrary.ClipRelPath(hash, ".mp4"), quality, 30_000, clips.Commercial
				ic.Placement = clips.PlacementBreakBody
				full := filepath.Join(dir, ic.Path)
				if c.sidecarRun != "" {
					if err := asset.WriteSidecarTags(full, asset.SidecarTags{AcquisitionID: c.sidecarRun}, true); err != nil {
						t.Fatal(err)
					}
				}
				if c.unreadable {
					if err := os.WriteFile(tools.SidecarPathFor(full), []byte("{"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				return ic
			}
			soft, sharp := clip("soft", "240p", tc.soft), clip("sharp", "480p", tc.sharp)
			st := &identityMemStore{clips: []IdentityClip{soft, sharp}, fingerprints: map[string]creative.Fingerprint{}, variants: map[string][]string{}}
			fakeTools := &identityTools{byHash: map[string]creative.Fingerprint{soft.Hash: identitySpot(1), sharp.Hash: identitySpot(1)}}
			if _, err := NewJob(st, fakeTools, dir, nil, func() time.Time { return t0 }, nil).Run(ctx); err != nil {
				t.Fatal(err)
			}
			named := map[string]string{soft.Hash: softer, sharp.Hash: sharper}
			got := neither
			if len(st.merges) == 1 {
				got = named[st.merges[0].SurvivorHash]
			}
			if got != tc.want || len(st.merges) > 1 {
				t.Fatalf("%q survives a merge (%+v), want %q", got, st.merges, tc.want)
			}
			// Two copies that wait to be merged are not yet known to be ads of their own.
			var compared []string
			for _, hash := range st.compared {
				compared = append(compared, named[hash])
			}
			if want := slices.DeleteFunc([]string{tc.want}, func(s string) bool { return s == neither }); !slices.Equal(compared, want) {
				t.Fatalf("compared = %q, want %q", compared, want)
			}
		})
	}
}

// One pass over a catalog holding an ad twice and a cut-down of it: the sharper copy survives even
// though the other arrived first, the other is merged with its source identity and its own files
// (media, sidecar, source master) deleted, and the cut-down is linked to the survivor.
// #2036: a copy of an ad the floor retired arrives cleaner from another source and takes the
// retired copy's place, inheriting its rotation through the merge. Between two published copies,
// the one with fewer defect findings wins even over a higher resolution.
func TestCreativeIdentity_UpgradesAWantedAdAndPrefersTheCleanerCopy(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0).UTC()
	clip := func(body, quality string, a *defects.Assessment) IdentityClip {
		hash := writeContentAddressedClip(t, dir, []byte(body), ".mp4")
		c := IdentityClip{CreatedAt: t0, AcquisitionID: "run"}
		if a != nil {
			c.Defects = floorRecord(*a, nil)
		}
		c.Hash, c.Path, c.Quality, c.DurationMs, c.Role = hash, cliplibrary.ClipRelPath(hash, ".mp4"), quality, 30_000, clips.Commercial
		c.Placement = clips.PlacementBreakBody
		return c
	}
	clean := &defects.Assessment{Outcome: defects.Pass, Findings: []defects.Finding{{Check: defects.CheckBlur, Outcome: defects.Pass}}}
	soft := &defects.Assessment{Outcome: defects.Borderline, Findings: []defects.Finding{{Check: defects.CheckBlur, Outcome: defects.Borderline}}}

	// A retired copy is a row whose file upkeep has taken.
	retired := func(body string) WantedCopy {
		c := clip(body, "", nil)
		if err := os.Remove(filepath.Join(dir, c.Path)); err != nil {
			t.Fatal(err)
		}
		return WantedCopy{ClipHash: c.Hash, Path: c.Path}
	}
	arrival := clip("the soap ad, clean, from a second source", "480p", clean)
	cleanLow := clip("the cola ad, clean", "360p", clean)
	softHigh := clip("the cola ad, sharper but smeared", "480p", soft)
	retiredSoap, unmatched := retired("the soap ad, blocky"), retired("an ad nothing has matched")
	// Its only new copy fails the floor as well: no upgrade, and the floor retires that one next.
	retiredJuice := retired("the juice ad, blocky")
	blockyJuice := clip("the juice ad, blocky again", "480p", &defects.Assessment{Outcome: defects.Fail})
	soap, cola, juice := identitySpot(1), identitySpot(2), identitySpot(4)
	st := &identityMemStore{
		clips: []IdentityClip{arrival, cleanLow, softHigh, blockyJuice},
		fingerprints: map[string]creative.Fingerprint{retiredSoap.ClipHash: soap, unmatched.ClipHash: identitySpot(3),
			retiredJuice.ClipHash: juice},
		variants: map[string][]string{},
		wanted:   []WantedCopy{retiredSoap, unmatched, retiredJuice},
	}
	tools := &identityTools{byHash: map[string]creative.Fingerprint{arrival.Hash: soap, cleanLow.Hash: cola, softHigh.Hash: cola,
		blockyJuice.Hash: juice}}

	res, err := NewJob(st, tools, dir, nil, func() time.Time { return t0 }, nil).Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Upgraded != 1 || res.Merged != 1 {
		t.Fatalf("pass = %+v, want 1 upgrade and 1 merge", res)
	}
	want := []InferiorCopy{
		{ClipHash: softHigh.Hash, SourceHash: softHigh.Hash, SurvivorHash: cleanLow.Hash, DecidedAt: t0},
		{ClipHash: retiredSoap.ClipHash, SourceHash: retiredSoap.ClipHash, SurvivorHash: arrival.Hash, DecidedAt: t0},
	}
	if !reflect.DeepEqual(st.merges, want) {
		t.Fatalf("merges = %+v, want the smeared copy into the clean one, and the retired soap into its arrival", st.merges)
	}
	if len(st.wanted) != 2 || st.wanted[0].ClipHash != unmatched.ClipHash || st.wanted[1].ClipHash != retiredJuice.ClipHash {
		t.Fatalf("still wanted = %+v, want the ad nothing has matched and the one matched only by a failing copy", st.wanted)
	}
}

// sharedMasterFixture is a catalog of a sharp copy, a soft copy of the same ad that names a source
// master, and a third, unrelated clip. The third clip's sidecar is whatever neighbour writes: the
// unreadable sidecar is the one that might name the soft copy's master too.
type sharedMasterFixture struct {
	dir                           string
	store                         *identityMemStore
	fakeTools                     *identityTools
	soft, sharp, neighbour        string
	softFull, neighbourFull       string
	masterFull                    string
	master                        asset.Identity
	neighbourSidecar, softSidecar string
}

func newSharedMasterFixture(t *testing.T, neighbour func(t *testing.T, f *sharedMasterFixture)) *sharedMasterFixture {
	t.Helper()
	f := &sharedMasterFixture{dir: t.TempDir()}
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0).UTC()
	f.sharp = writeContentAddressedClip(t, f.dir, []byte("the 480p copy"), ".mp4")
	f.soft = writeContentAddressedClip(t, f.dir, []byte("the 240p copy"), ".mp4")
	f.neighbour = writeContentAddressedClip(t, f.dir, []byte("an unrelated ad"), ".mp4")
	f.softFull = filepath.Join(f.dir, cliplibrary.ClipRelPath(f.soft, ".mp4"))
	f.neighbourFull = filepath.Join(f.dir, cliplibrary.ClipRelPath(f.neighbour, ".mp4"))
	f.softSidecar, f.neighbourSidecar = tools.SidecarPathFor(f.softFull), tools.SidecarPathFor(f.neighbourFull)

	sourceFile := filepath.Join(f.dir, "soft-source.mkv")
	if err := os.WriteFile(sourceFile, []byte("the soft copy's downloaded bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	sourceHash, err := asset.ClipID(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if f.master, err = preserveSourceMaster(ctx, f.dir, sourceFile, sourceHash, asset.SidecarTags{}); err != nil {
		t.Fatal(err)
	}
	f.masterFull = filepath.Join(f.dir, filepath.FromSlash(f.master.Path))
	if err := asset.WriteSidecarTags(f.softFull, asset.SidecarTags{MediaAssets: &asset.Manifest{
		Version: asset.ManifestVersion, SourceMaster: f.master,
	}}, false); err != nil {
		t.Fatal(err)
	}
	neighbour(t, f)

	clip := func(hash, quality string, created time.Time) IdentityClip {
		c := IdentityClip{CreatedAt: created, AcquisitionID: "run"}
		c.Hash, c.Path, c.Quality, c.DurationMs, c.Role = hash, cliplibrary.ClipRelPath(hash, ".mp4"), quality, 30_000, clips.Commercial
		c.Placement = clips.PlacementBreakBody
		return c
	}
	f.store = &identityMemStore{
		clips: []IdentityClip{clip(f.soft, "240p", t0), clip(f.sharp, "480p", t0.Add(time.Hour)),
			clip(f.neighbour, "480p", t0.Add(2*time.Hour))},
		fingerprints: map[string]creative.Fingerprint{},
		variants:     map[string][]string{},
	}
	f.fakeTools = &identityTools{byHash: map[string]creative.Fingerprint{
		f.sharp: identitySpot(1), f.soft: identitySpot(1), f.neighbour: identitySpot(7)}}
	return f
}

func (f *sharedMasterFixture) run(t *testing.T) (Result, string) {
	t.Helper()
	var logged strings.Builder
	log := slog.New(slog.NewTextHandler(&logged, nil))
	t0 := time.Unix(1_800_000_000, 0).UTC()
	res, err := NewJob(f.store, f.fakeTools, f.dir, nil, func() time.Time { return t0 }, log).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return res, logged.String()
}

// ownFiles is what upkeep may dispose of for the soft copy once it is merged, and what counting the
// clips' sidecars logged.
func (f *sharedMasterFixture) ownFiles(t *testing.T) (files []string, logged string, err error) {
	t.Helper()
	var out strings.Builder
	var paths []string
	for _, hash := range []string{f.sharp, f.soft, f.neighbour} {
		paths = append(paths, cliplibrary.ClipRelPath(hash, ".mp4"))
	}
	refs := ReferencedAssets(f.dir, paths, slog.New(slog.NewTextHandler(&out, nil)))
	tags, _ := asset.ReadSidecarTags(f.softFull)
	files, err = OwnFiles(f.dir, cliplibrary.ClipRelPath(f.soft, ".mp4"), tags, refs)
	return files, out.String(), err
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// A pass that runs out of time leaves clips without a fingerprint, and one of them may be a copy of a
// clip that has one. So no clip is known to be an ad of its own until every one has been measured.
func TestCreativeIdentity_MarksNoneComparedWhileAClipWaitsToBeMeasured(t *testing.T) {
	f := newSharedMasterFixture(t, func(*testing.T, *sharedMasterFixture) {})
	f.store.fingerprints[f.neighbour] = f.fakeTools.byHash[f.neighbour]
	now := time.Unix(1_800_000_000, 0).UTC()
	slow := func() time.Time { now = now.Add(2 * identityFingerprintBudget); return now }
	res, err := NewJob(f.store, f.fakeTools, f.dir, nil, slow, nil).Run(t.Context())
	if err != nil || res.Pending != 2 || len(f.store.compared) != 0 {
		t.Fatalf("pass = %+v, %v, compared %v; want two clips waiting and none compared", res, err, f.store.compared)
	}
	f.run(t)
	if want := []string{f.neighbour, f.sharp}; !slices.Equal(slices.Sorted(slices.Values(f.store.compared)), slices.Sorted(slices.Values(want))) {
		t.Errorf("compared = %v once all are measured, want %v", f.store.compared, want)
	}
}

// The catalog can list a better copy whose file is gone or replaced since the last sync. Merging the
// inferior copy into it would lose the ad altogether, so nothing merges until the file at the better
// copy's path is that clip.
func TestCreativeIdentity_KeepsTheInferiorCopyWhenTheBetterOneIsNotOnDisk(t *testing.T) {
	for name, damage := range map[string]func(path string) error{
		"missing":  os.Remove,
		"replaced": func(path string) error { return os.WriteFile(path, []byte("other bytes"), 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newSharedMasterFixture(t, func(*testing.T, *sharedMasterFixture) {})
			f.store.fingerprints[f.sharp] = f.fakeTools.byHash[f.sharp] // measured while it was there
			if err := damage(filepath.Join(f.dir, cliplibrary.ClipRelPath(f.sharp, ".mp4"))); err != nil {
				t.Fatal(err)
			}
			res, logged := f.run(t)
			if res.Merged != 0 || len(f.store.merges) != 0 {
				t.Errorf("pass = %+v, merges %+v, want nothing merged", res, f.store.merges)
			}
			if !slices.Equal(f.store.compared, []string{f.neighbour}) {
				t.Errorf("compared = %v, want only the unrelated ad: the two copies are still to be merged", f.store.compared)
			}
			for _, kept := range []string{f.softFull, f.softSidecar, f.masterFull} {
				if !fileExists(kept) {
					t.Errorf("%s was deleted although the better copy is not on disk", kept)
				}
			}
			if !strings.Contains(logged, "level=WARN") {
				t.Errorf("log = %q, want a warning", logged)
			}
		})
	}
}

// A file somebody put in the inferior copy's place since the last sync, such as a mended one, is not
// the copy that lost.
func TestCreativeIdentity_KeepsAFileThatReplacedTheInferiorCopy(t *testing.T) {
	f := newSharedMasterFixture(t, func(*testing.T, *sharedMasterFixture) {})
	f.store.fingerprints[f.soft] = f.fakeTools.byHash[f.soft]
	if err := os.WriteFile(f.softFull, []byte("a mended copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, _ := f.run(t); res.Merged != 0 || len(f.store.merges) != 0 {
		t.Errorf("pass = %+v, merges %+v, want nothing merged", res, f.store.merges)
	}
	if got, err := os.ReadFile(f.softFull); err != nil || string(got) != "a mended copy" {
		t.Errorf("the replacement is %q, %v; want it left as it was", got, err)
	}
}

// The master of a clip off the catalog goes with it only when no other clip names it. A sidecar that
// exists but cannot be read might name it, so none of the clip's files may go, and the log says which
// sidecar it was.
func TestOwnFiles_AnUnreadableSidecarHoldsAClipThatNamesAMaster(t *testing.T) {
	cases := map[string]func(t *testing.T, f *sharedMasterFixture){
		"corrupt json": func(t *testing.T, f *sharedMasterFixture) {
			if err := os.WriteFile(f.neighbourSidecar, []byte("{not json"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"invalid loomarr object": func(t *testing.T, f *sharedMasterFixture) {
			if err := os.WriteFile(f.neighbourSidecar, []byte(`{"loomarr":null}`), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"sidecar is a directory": func(t *testing.T, f *sharedMasterFixture) {
			if err := os.Mkdir(f.neighbourSidecar, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"clip's shard directory is a file": func(t *testing.T, f *sharedMasterFixture) {
			// The sidecar path cannot be listed at all: ENOTDIR, not ENOENT.
			if err := os.Remove(f.neighbourFull); err != nil {
				t.Fatal(err)
			}
			shard := filepath.Dir(f.neighbourFull)
			if err := os.Remove(shard); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(shard, []byte("not a directory"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, neighbour := range cases {
		t.Run(name, func(t *testing.T) {
			f := newSharedMasterFixture(t, neighbour)
			files, logged, err := f.ownFiles(t)
			if !errors.Is(err, ErrReferencesUnknown) || !strings.Contains(err.Error(), filepath.Base(f.neighbourSidecar)) || len(files) != 0 {
				t.Fatalf("OwnFiles = %v, %v; want no files and an error naming the unreadable sidecar", files, err)
			}
			if !strings.Contains(logged, "level=WARN") || !strings.Contains(logged, filepath.Base(f.neighbourSidecar)) {
				t.Errorf("log = %q, want a warning naming the unreadable sidecar", logged)
			}
		})
	}
}

// A clip with no sidecar names nothing, so it does not hold a master.
func TestOwnFiles_AMissingSidecarDoesNotHoldTheMaster(t *testing.T) {
	f := newSharedMasterFixture(t, func(*testing.T, *sharedMasterFixture) {})
	files, logged, err := f.ownFiles(t)
	if want := []string{f.softFull, f.softSidecar, f.masterFull, tools.SidecarPathFor(f.masterFull)}; err != nil || !slices.Equal(files, want) {
		t.Fatalf("OwnFiles = %v, %v; want the clip's own two and the master only it names: %v", files, err, want)
	}
	if strings.Contains(logged, "level=WARN") {
		t.Errorf("log = %q, want no warning for a clip that has no sidecar", logged)
	}
}

// A readable sidecar that names the same master still shares it.
func TestOwnFiles_AReadableSharerStillHoldsTheMaster(t *testing.T) {
	f := newSharedMasterFixture(t, func(t *testing.T, f *sharedMasterFixture) {
		if err := asset.WriteSidecarTags(f.neighbourFull, asset.SidecarTags{MediaAssets: &asset.Manifest{
			Version: asset.ManifestVersion, SourceMaster: f.master,
		}}, false); err != nil {
			t.Fatal(err)
		}
	})
	files, _, err := f.ownFiles(t)
	if want := []string{f.softFull, f.softSidecar}; err != nil || !slices.Equal(files, want) {
		t.Fatalf("OwnFiles = %v, %v; want only the clip's own two, the master being another clip's too: %v", files, err, want)
	}
}

func TestReferencedAssets_SeparatesAbsentFromUnreadable(t *testing.T) {
	f := newSharedMasterFixture(t, func(*testing.T, *sharedMasterFixture) {})
	paths := []string{cliplibrary.ClipRelPath(f.soft, ".mp4"), cliplibrary.ClipRelPath(f.neighbour, ".mp4")}

	refs := ReferencedAssets(f.dir, paths, nil)
	if len(refs.Unreadable()) != 0 || !refs.Claim(f.master.Path) {
		t.Fatalf("with one sidecar absent: unreadable %v, want none, and the lone reference claimable", refs.Unreadable())
	}

	if err := os.WriteFile(f.neighbourSidecar, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	refs = ReferencedAssets(f.dir, paths, nil)
	if got := refs.Unreadable(); len(got) != 1 || got[0] != f.neighbourSidecar {
		t.Fatalf("unreadable = %v, want only %s", got, f.neighbourSidecar)
	}
	if refs.Claim(f.master.Path) {
		t.Fatal("the master was claimed as unshared while a sidecar is unreadable")
	}
	if _, err := OwnFiles(f.dir, paths[0], asset.SidecarTags{MediaAssets: &asset.Manifest{SourceMaster: f.master}}, refs); !errors.Is(err, ErrReferencesUnknown) {
		t.Fatalf("OwnFiles error = %v, want ErrReferencesUnknown", err)
	}

	// A path that resolves to no sidecar location cannot be shown to name nothing.
	if got := ReferencedAssets(f.dir, []string{"../outside.mp4"}, nil).Unreadable(); len(got) != 1 {
		t.Fatalf("unreadable = %v, want the unresolvable path listed", got)
	}
	var none *AssetRefs
	if none.Claim(f.master.Path) || none.Unreadable() != nil {
		t.Fatal("the nil count claimed an asset")
	}
}

func TestCreativeIdentity_KeepsTheBestCopyAndLinksTheCutDown(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0).UTC()

	sharp := writeContentAddressedClip(t, dir, []byte("the 480p copy"), ".mp4")
	soft := writeContentAddressedClip(t, dir, []byte("the 240p copy, admitted first"), ".mp4")
	cutDown := writeContentAddressedClip(t, dir, []byte("the 15 s cut-down"), ".mp4")
	softFull := filepath.Join(dir, cliplibrary.ClipRelPath(soft, ".mp4"))

	sourceFile := filepath.Join(dir, "soft-source.mkv")
	if err := os.WriteFile(sourceFile, []byte("the soft copy's downloaded bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	sourceHash, err := asset.ClipID(sourceFile)
	if err != nil {
		t.Fatal(err)
	}
	master, err := preserveSourceMaster(ctx, dir, sourceFile, sourceHash, asset.SidecarTags{})
	if err != nil {
		t.Fatal(err)
	}
	if err := asset.WriteSidecarTags(softFull, asset.SidecarTags{MediaAssets: &asset.Manifest{
		Version: asset.ManifestVersion, SourceMaster: master,
	}}, false); err != nil {
		t.Fatal(err)
	}
	masterFull := filepath.Join(dir, filepath.FromSlash(master.Path))

	clip := func(hash, quality string, durationMs int64, created time.Time) IdentityClip {
		c := IdentityClip{CreatedAt: created, AcquisitionID: "run"}
		c.Hash, c.Path, c.Quality, c.DurationMs, c.Role = hash, cliplibrary.ClipRelPath(hash, ".mp4"), quality, durationMs, clips.Commercial
		c.Placement = clips.PlacementBreakBody
		return c
	}
	spot := identitySpot(1)
	cut := creative.Fingerprint{DurationMs: 15_000, Video: append(append([]uint64(nil), spot.Video[:30]...), spot.Video[60:90]...)}
	st := &identityMemStore{
		clips: []IdentityClip{
			clip(soft, "240p", 30_000, t0),
			clip(sharp, "480p", 30_000, t0.Add(time.Hour)),
			clip(cutDown, "480p", 15_000, t0.Add(2*time.Hour)),
		},
		fingerprints: map[string]creative.Fingerprint{},
		variants:     map[string][]string{},
	}
	fakeTools := &identityTools{byHash: map[string]creative.Fingerprint{sharp: spot, soft: spot, cutDown: cut}}

	res, err := NewJob(st, fakeTools, dir, func() float64 { return -23 }, func() time.Time { return t0 }, nil).Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Fingerprinted != 3 || res.Merged != 1 || res.Linked != 1 {
		t.Fatalf("pass = %+v, want 3 fingerprinted, 1 merged, 1 linked", res)
	}
	want := []InferiorCopy{{ClipHash: soft, SourceHash: sourceHash, SurvivorHash: sharp, DecidedAt: t0}}
	if !reflect.DeepEqual(st.merges, want) {
		t.Fatalf("merges = %+v, want %+v", st.merges, want)
	}
	if len(st.links) != 1 || !reflect.DeepEqual(st.variants[cutDown], []string{sharp}) {
		t.Fatalf("links = %v, want the cut-down linked to the survivor once", st.links)
	}
	// The merged copy may still be on a Tunarr channel's list, so its files are upkeep's to take (#5169).
	for _, kept := range []string{softFull, tools.SidecarPathFor(softFull), masterFull,
		filepath.Join(dir, cliplibrary.ClipRelPath(sharp, ".mp4")), filepath.Join(dir, cliplibrary.ClipRelPath(cutDown, ".mp4"))} {
		if !fileExists(kept) {
			t.Errorf("the merge deleted %s", kept)
		}
	}

	// The next pass reuses every fingerprint and finds nothing new to do.
	fakeTools.calls = 0
	st.clips = st.clips[1:]
	res, err = NewJob(st, fakeTools, dir, func() float64 { return -23 }, time.Now, nil).Run(ctx)
	if err != nil || fakeTools.calls != 0 || res.Merged != 0 || res.Linked != 0 {
		t.Fatalf("second pass = %+v (decodes %d, err %v), want cached fingerprints and no merge", res, fakeTools.calls, err)
	}
}
