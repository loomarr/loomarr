// Package identity merges copies of the same advert: it fingerprints the catalog's clips, picks
// the best copy of each, retires the inferior ones and re-points everything that referenced them.
// It depends on the clip catalog and media-tool layers only, so the filler pipeline above can call
// RemoveRetiredCopy and ReferencedAssets without a cycle.
package identity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/defects"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// identityFingerprintBudget bounds how long one pass spends decoding. A catalog that needs more
// is fingerprinted over several passes; comparison only ever uses what is already measured.
const identityFingerprintBudget = 40 * time.Second

// InferiorCopy is one copy of an ad folded into the better copy that survives (#2033).
type InferiorCopy struct {
	ClipHash, SourceHash, SurvivorHash string
	DecidedAt                          time.Time
}

// Store is the slice of the store creative identity needs.
type Store interface {
	// ListIdentityClips is every catalog clip, composites, held and removed clips included, with
	// its admission time. Only published clips are compared, but every sidecar guards shared
	// assets: a removed clip can be restored.
	ListIdentityClips(ctx context.Context) ([]IdentityClip, error)
	ListClipFingerprints(ctx context.Context, algorithm string) (map[string]creative.Fingerprint, error)
	UpsertClipFingerprint(ctx context.Context, clipHash, algorithm string, fp creative.Fingerprint) error
	ListClipVariants(ctx context.Context) (map[string][]string, error)
	LinkClipVariants(ctx context.Context, a, b string) error
	MergeInferiorCopy(ctx context.Context, c InferiorCopy) error
	// MarkClipsCompared records that these clips are ads of their own: compared with every other one
	// measured, their copies merged and their versions linked. No worn ad makes way for a clip before
	// that (#5154).
	MarkClipsCompared(ctx context.Context, hashes []string) error
	// ListWantedCopies is every retired defective copy still waiting for a better one (#2036).
	ListWantedCopies(ctx context.Context) ([]WantedCopy, error)
	// HasAcquisition reports whether the database holds a download.
	HasAcquisition(ctx context.Context, id string) (bool, error)
}

// IdentityClip is a catalog clip and when it was admitted, the last tie-break between copies.
type IdentityClip struct {
	clipstore.Clip
	// Defects is what the defect floor makes of the clip; nil until it has measured it.
	Defects *defects.Record
	// AcquisitionID is the download the clip's pipeline row names. It is empty for a clip added by
	// hand, and for one whose download the database does not hold, which its sidecar still names.
	AcquisitionID string
}

// WantedCopy is an ad whose only copy failed the defect floor and was retired. Its row keeps the
// fingerprint and the airings a cleaner copy inherits.
type WantedCopy struct {
	ClipHash, Path string
}

// Result reports one pass.
type Result struct {
	Fingerprinted int // clips measured this pass
	Merged        int // inferior copies folded into their survivor
	Upgraded      int // retired defective copies a cleaner copy of the same ad replaced
	Linked        int // new variant links
	Pending       int // published clips still waiting for a fingerprint
}

// Job makes the catalog hold each ad once (#2033). Every pass fingerprints published
// clips that lack one, folds every copy of an ad into its best copy, deletes the losers' files,
// and links variants. It is the one writer of merges and links, for new arrivals and for a
// catalog that predates it alike: a clip's turn comes when it has a fingerprint.
type Job struct {
	store   Store
	tools   tools.MediaTools
	clipDir string
	// targetLUFS is the live air-time target; a copy closer to it needs less correction.
	targetLUFS func() float64
	now        func() time.Time
	log        *slog.Logger
}

func NewJob(store Store, tools tools.MediaTools, clipDir string,
	targetLUFS func() float64, now func() time.Time, log *slog.Logger) *Job {
	return &Job{store: store, tools: tools, clipDir: clipDir, targetLUFS: targetLUFS, now: now, log: log}
}

// Run is one pass. A failure on one clip or pair is logged and left for the next pass.
func (ci *Job) Run(ctx context.Context) (Result, error) {
	var res Result
	all, err := ci.store.ListIdentityClips(ctx)
	if err != nil {
		return res, err
	}
	cached, err := ci.store.ListClipFingerprints(ctx, creative.Algorithm)
	if err != nil {
		// Corrupt rows are omitted; the valid rest is still usable and the rest is remeasured.
		ci.warn("identity: some cached fingerprints were unreadable", "err", err)
	}
	published := make([]IdentityClip, 0, len(all))
	for _, c := range all {
		if identityCandidate(c.Clip.Clip) {
			published = append(published, c)
		}
	}
	// Oldest first, so a backlog is measured in admission order and the result is deterministic.
	slices.SortFunc(published, func(a, b IdentityClip) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.Hash, b.Hash))
	})
	deadline := ci.now().Add(identityFingerprintBudget)
	measured := make([]IdentityClip, 0, len(published))
	fps := make(map[string]creative.Fingerprint, len(published))
	for _, c := range published {
		if fp, ok := cached[c.Hash]; ok {
			fps[c.Hash] = fp
			measured = append(measured, c)
			continue
		}
		if ctx.Err() != nil || ci.now().After(deadline) {
			res.Pending++
			continue
		}
		full, err := cliplibrary.ClipPath(ci.clipDir, c.Path, filepath.Ext(c.Path))
		if err != nil {
			continue
		}
		fp, err := ci.tools.Fingerprint(ctx, full, 0, c.DurationMs)
		if err != nil || len(fp.Video) == 0 {
			ci.warn("identity: clip could not be fingerprinted", "clip", c.Hash, "err", err)
			continue
		}
		if err := ci.store.UpsertClipFingerprint(ctx, c.Hash, creative.Algorithm, fp); err != nil {
			return res, err
		}
		res.Fingerprinted++
		fps[c.Hash] = fp
		measured = append(measured, c)
	}

	// Copies group transitively, but a copy is merged only into a survivor it matches directly (see
	// below): Same tolerates a few seconds of difference, so a chain of matches can span more.
	group := newUnionFind(len(measured))
	same := map[[2]int]bool{}
	var variants [][2]int
	for i := range measured {
		// Every pair is compared each pass; the job stops cleanly when its lease ends.
		if err := ctx.Err(); err != nil {
			return res, err
		}
		for j := i + 1; j < len(measured); j++ {
			switch creative.Compare(fps[measured[i].Hash], fps[measured[j].Hash]) {
			case creative.Same:
				group.union(i, j)
				same[[2]int{i, j}] = true
			case creative.Variant:
				variants = append(variants, [2]int{i, j})
			}
		}
	}
	members := map[int][]int{}
	for i := range measured {
		members[group.find(i)] = append(members[group.find(i)], i)
	}
	paths := make([]string, len(all))
	for i, c := range all {
		paths[i] = c.Path
	}
	referenced := ReferencedAssets(ci.clipDir, paths, ci.log)
	survivorOf := make([]int, len(measured))
	for i := range survivorOf {
		survivorOf[i] = i
	}
	unmerged := map[int]bool{} // groups with copies a later pass may yet merge
	for root, copies := range members {
		if len(copies) < 2 {
			continue
		}
		best := slices.MinFunc(copies, func(a, b int) int { return ci.compareCopies(ctx, measured[a], measured[b]) })
		if byHand, settled := ci.addedByHand(ctx, measured[best]); byHand && !settled {
			unmerged[root] = true
			continue // its lead may not hold, and the copies it would replace are deleted for good
		}
		for _, loser := range copies {
			if loser == best || !same[[2]int{min(loser, best), max(loser, best)}] {
				// Only reachable through another copy, e.g. a trimmed edit matching the full one
				// while the survivor is trimmed the other way. It stays its own clip.
				continue
			}
			survivorOf[loser] = best
			if err := ci.merge(ctx, measured[loser], measured[best], referenced); err != nil {
				ci.warn("identity: copy could not be merged", "clip", measured[loser].Hash,
					"survivor", measured[best].Hash, "err", err)
				survivorOf[loser] = loser
				unmerged[root] = true
				continue
			}
			res.Merged++
		}
	}
	if err := ci.upgradeWanted(ctx, cached, measured, fps, survivorOf, referenced, &res); err != nil {
		return res, err
	}

	existing, err := ci.store.ListClipVariants(ctx)
	if err != nil {
		return res, err
	}
	for _, pair := range variants {
		a, b := measured[survivorOf[pair[0]]].Hash, measured[survivorOf[pair[1]]].Hash
		if a == b || slices.Contains(existing[a], b) {
			continue
		}
		if err := ci.store.LinkClipVariants(ctx, a, b); err != nil {
			return res, err
		}
		existing[a], existing[b] = append(existing[a], b), append(existing[b], a)
		res.Linked++
	}
	var compared []string
	for i, c := range measured {
		// A clip still waiting for a fingerprint may be a copy of any of them.
		if res.Pending == 0 && survivorOf[i] == i && !unmerged[group.find(i)] {
			compared = append(compared, c.Hash)
		}
	}
	if err := ci.store.MarkClipsCompared(ctx, compared); err != nil {
		return res, err
	}
	if ci.log != nil && (res.Merged > 0 || res.Linked > 0 || res.Upgraded > 0) {
		ci.log.Info("identity: catalog holds each ad once",
			"merged", res.Merged, "upgraded", res.Upgraded, "linked", res.Linked, "fingerprinted", res.Fingerprinted,
			"pending", res.Pending)
	}
	return res, nil
}

// upgradeWanted folds each retired defective copy into the best published copy of the same ad
// (#2036). The merge moves the retired copy's airings, plays and pins to it, so the upgrade airs in
// the old copy's place in rotation, and the ad leaves the wanted list. Every source's arrivals meet
// this check once they are published and fingerprinted, here.
func (ci *Job) upgradeWanted(ctx context.Context, cached map[string]creative.Fingerprint,
	measured []IdentityClip, fps map[string]creative.Fingerprint, survivorOf []int, referenced *AssetRefs,
	res *Result) error {
	wanted, err := ci.store.ListWantedCopies(ctx)
	if err != nil {
		return err
	}
	for _, w := range wanted {
		fp, ok := cached[w.ClipHash]
		if !ok {
			continue // retired before it could be fingerprinted; nothing can match it
		}
		best := -1
		for i, c := range measured {
			if survivorOf[i] != i || creative.Compare(fp, fps[c.Hash]) != creative.Same {
				continue
			}
			if c.Defects != nil && c.Defects.Refuses() {
				continue // no upgrade: the floor retires it in turn
			}
			if best < 0 || ci.compareCopies(ctx, c, measured[best]) < 0 {
				best = i
			}
		}
		if best < 0 {
			continue
		}
		retired := IdentityClip{}
		retired.Hash, retired.Path = w.ClipHash, w.Path
		if err := ci.merge(ctx, retired, measured[best], referenced); err != nil {
			ci.warn("identity: a retired copy could not be replaced by its upgrade", "clip", w.ClipHash,
				"survivor", measured[best].Hash, "err", err)
			continue
		}
		res.Upgraded++
	}
	return nil
}

// identityCandidate is a clip that airs as an ad of its own: published, not a compilation.
func identityCandidate(c clips.Clip) bool {
	return !c.IsComposite && !c.Held && c.RemovedAt.IsZero() && c.Placement != clips.PlacementNotPlayable
}

// compareCopies orders two copies of one ad best first: a copy a person added, then the cleaner copy,
// with fewer checks near or past their bar (#2036), then the higher resolution, then the copy needing
// less air-time loudness correction (within 1 dB is a tie), then the more complete edit, then the
// earlier admission. An unmeasured copy ranks after every measured one on the second rung.
//
// The copy that loses is deleted, and a clip added by hand is never deleted for a fetched one
// (decision 15 of #3838). One the defect floor refuses gets no such lead: the floor retires it.
func (ci *Job) compareCopies(ctx context.Context, a, b IdentityClip) int {
	ha, _ := ci.addedByHand(ctx, a)
	if hb, _ := ci.addedByHand(ctx, b); ha != hb {
		if ha {
			return -1
		}
		return 1
	}
	if d := cmp.Compare(defectsFound(a), defectsFound(b)); d != 0 {
		return d
	}
	if d := cmp.Compare(qualityRank(b.Quality), qualityRank(a.Quality)); d != 0 {
		return d
	}
	if ga, gb := ci.correctionNeeded(a), ci.correctionNeeded(b); math.Abs(ga-gb) >= 1 {
		return cmp.Compare(ga, gb)
	}
	return cmp.Or(cmp.Compare(b.DurationMs, a.DurationMs), a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.Hash, b.Hash))
}

// addedByHand reports whether a person added a copy and the defect floor has not refused it. The row
// decides: a copy whose row names a download is Loomarr's. A row can only name a download the
// database holds, so for one it does not hold the sidecar decides. A sidecar naming one it does hold
// changes nothing: Loomarr fetched the same bytes after a person had added them.
//
// settled is false while that can still change, so that no other copy is deleted on the strength of
// it: the sidecar or the download cannot be looked up, or the floor has yet to pass the copy and may
// retire it.
func (ci *Job) addedByHand(ctx context.Context, c IdentityClip) (byHand, settled bool) {
	if c.AcquisitionID != "" || (c.Defects != nil && c.Defects.Refuses()) {
		return false, true
	}
	full, err := cliplibrary.ClipPath(ci.clipDir, c.Path, filepath.Ext(c.Path))
	if err != nil {
		return true, false
	}
	tags, state := asset.ReadSidecarTagsState(full)
	if tags.AcquisitionID != "" {
		held, err := ci.store.HasAcquisition(ctx, tags.AcquisitionID)
		if err != nil {
			ci.warn("identity: what fetched a clip could not be looked up", "clip", c.Hash, "err", err)
			return true, false
		}
		if !held {
			return false, true
		}
	}
	return true, state != asset.SidecarInvalid && c.Defects != nil && c.Defects.Admits()
}

// defectsFound counts a copy's findings short of a clean pass, a failing one counting for more
// than any number of borderline ones. An unmeasured copy counts as worst.
func defectsFound(c IdentityClip) int {
	if c.Defects == nil {
		return math.MaxInt
	}
	n := 0
	for _, f := range c.Defects.Assessment.Findings {
		switch f.Outcome {
		case defects.Fail:
			n += 1000
		case defects.Borderline:
			n++
		}
	}
	return n
}

// correctionNeeded is how far a copy's measured playback loudness sits from the target, in dB. An
// unmeasured copy ranks last on this rung.
func (ci *Job) correctionNeeded(c IdentityClip) float64 {
	full, err := cliplibrary.ClipPath(ci.clipDir, c.Path, filepath.Ext(c.Path))
	if err != nil || ci.targetLUFS == nil {
		return math.Inf(1)
	}
	tags, ok := asset.ReadSidecarTags(full)
	if !ok || tags.MediaAssets == nil || tags.MediaAssets.Playback == nil {
		return math.Inf(1)
	}
	measured := tags.MediaAssets.Playback.QC.Loudness
	if !measured.Available || math.IsNaN(measured.IntegratedLUFS) || math.IsInf(measured.IntegratedLUFS, 0) {
		return math.Inf(1)
	}
	return math.Abs(ci.targetLUFS() - measured.IntegratedLUFS)
}

// qualityRank reads the height out of a quality label: "720p" is 720, "4K" 2160, unknown 0.
func qualityRank(q string) int {
	if strings.EqualFold(q, "4K") {
		return 2160
	}
	n, err := strconv.Atoi(strings.TrimSuffix(strings.ToLower(q), "p"))
	if err != nil {
		return 0
	}
	return n
}

// merge folds loser into survivor durably, then deletes the loser's own files. The order is the
// correctness story, as in SplitSweeper.retire: once the merge commits, Sync never catalogues the
// loser again, so a failed unlink leaves only bytes, never a second copy on air.
//
// The catalog lists what the last sync found, so both files are read first. With the survivor's gone
// or replaced, the loser holds the only copy of the ad. A file that has replaced the loser's is some
// other clip's.
func (ci *Job) merge(ctx context.Context, loser, survivor IdentityClip, referenced *AssetRefs) error {
	kept, err := cliplibrary.ClipPath(ci.clipDir, survivor.Path, filepath.Ext(survivor.Path))
	if err != nil {
		return fmt.Errorf("survivor path: %w", err)
	}
	if onDisk, err := asset.ClipID(kept); err != nil {
		return fmt.Errorf("the better copy cannot be read: %w", err)
	} else if onDisk != survivor.Hash {
		return errors.New("the better copy's file has been replaced")
	}
	full, err := cliplibrary.ClipPath(ci.clipDir, loser.Path, filepath.Ext(loser.Path))
	if err != nil {
		return fmt.Errorf("loser path: %w", err)
	}
	if onDisk, err := asset.ClipID(full); err == nil && onDisk != loser.Hash {
		return errors.New("the inferior copy's file has been replaced")
	}
	tags, _ := asset.ReadSidecarTags(full)
	source := loser.Hash
	if tags.MediaAssets != nil && tags.MediaAssets.SourceMaster.ClipHash != "" {
		source = tags.MediaAssets.SourceMaster.ClipHash
	}
	if err := ci.store.MergeInferiorCopy(ctx, InferiorCopy{
		ClipHash: loser.Hash, SourceHash: source, SurvivorHash: survivor.Hash, DecidedAt: ci.now().UTC(),
	}); err != nil {
		return err
	}
	for f, err := range removeOwnFiles(ci.clipDir, full, tags, referenced) {
		ci.warn("identity: an inferior copy's file could not be removed; it is already off the catalog",
			"clip", loser.Hash, "file", f, "err", err)
	}
	return nil
}

// removeOwnFiles deletes a clip that is already off the catalog from disk: its playback file, its
// sidecar, and the source master and evidence copy its sidecar names, unless another clip's sidecar
// names them too. It reports each file it could not remove.
func removeOwnFiles(clipDir, full string, tags asset.SidecarTags, referenced *AssetRefs) map[string]error {
	failed := map[string]error{}
	for _, f := range ownFiles(clipDir, full, tags, referenced) {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			failed[f] = err
		}
	}
	// An incomplete count keeps the assets this clip names; each is reported, since it is left behind.
	if hold := referenced.holdError(); hold != nil && tags.MediaAssets != nil {
		m := tags.MediaAssets
		for _, p := range []string{m.SourceMaster.Path, asset.DerivativePath(m.Evidence)} {
			if p != "" {
				failed[filepath.Join(clipDir, filepath.FromSlash(p))] = hold
			}
		}
	}
	return failed
}

// ownFiles is the files of a clip off the catalog: its playback file, its sidecar, and the source
// master and evidence copy its sidecar names unless another clip's sidecar names them too. It
// claims those assets by decrementing referenced.
func ownFiles(clipDir, full string, tags asset.SidecarTags, referenced *AssetRefs) []string {
	files := []string{full, tools.SidecarPathFor(full)}
	if m := tags.MediaAssets; m != nil {
		// An asset another clip's sidecar also names is shared; it stays, and so does every asset
		// while a sidecar is unreadable. The count drops either way, so the last of two copies
		// removed in one pass takes it.
		for _, asset := range []string{m.SourceMaster.Path, asset.DerivativePath(m.Evidence)} {
			if asset == "" {
				continue
			}
			if referenced.Claim(asset) {
				files = append(files, filepath.Join(clipDir, filepath.FromSlash(asset)))
				if asset == m.SourceMaster.Path {
					// The master keeps a copy of the download's provenance beside it.
					files = append(files, tools.SidecarPathFor(files[len(files)-1]))
				}
			}
		}
	}
	return files
}

// OwnFiles is ownFiles for a caller outside this package that retires a clip itself and disposes of
// its files its own way: the files of the catalog clip clipRef (a clip path or hash), which the
// caller has already taken off the catalog. clipRef resolves through ClipPath, so the playback file
// and sidecar are inside clipDir; the master and evidence paths come from the sidecar, so the caller
// still checks where they point before disposing of them. referenced comes from ReferencedAssets
// and is decremented as assets are claimed. When referenced is incomplete and the sidecar names a
// master or evidence copy, it returns ErrReferencesUnknown and no files: the caller retires nothing
// it cannot fully account for.
func OwnFiles(clipDir, clipRef string, tags asset.SidecarTags, referenced *AssetRefs) ([]string, error) {
	full, err := cliplibrary.ClipPath(clipDir, clipRef, filepath.Ext(clipRef))
	if err != nil {
		return nil, err
	}
	if m := tags.MediaAssets; m != nil && (m.SourceMaster.Path != "" || asset.DerivativePath(m.Evidence) != "") {
		if hold := referenced.holdError(); hold != nil {
			return nil, hold
		}
	}
	return ownFiles(clipDir, full, tags, referenced), nil
}

// RemoveRetiredCopy is removeOwnFiles for a caller outside this package that retires a clip itself:
// it deletes the files of the catalog clip clipRef (a clip path or hash), which the caller has
// already taken off the catalog. clipRef resolves through ClipPath, so the playback file and
// sidecar it deletes are always inside clipDir's shard layout; the media assets named by tags are
// deleted only when referenced (from ReferencedAssets) shows this is their last clip. The count
// is decremented as assets are claimed. It reports each file it could not remove, an asset it kept
// because referenced is incomplete (ErrReferencesUnknown), and an unresolvable clipRef as a single
// failure with nothing deleted.
func RemoveRetiredCopy(clipDir, clipRef string, tags asset.SidecarTags, referenced *AssetRefs) map[string]error {
	full, err := cliplibrary.ClipPath(clipDir, clipRef, filepath.Ext(clipRef))
	if err != nil {
		return map[string]error{clipRef: err}
	}
	return removeOwnFiles(clipDir, full, tags, referenced)
}

// ErrReferencesUnknown means a media asset was not disposed of because a clip's sidecar could not
// be read: that sidecar might name the asset, so the count of clips using it is not known.
var ErrReferencesUnknown = errors.New("a clip's sidecar could not be read, so the clips sharing this asset are not known")

// AssetRefs is how many clips' sidecars name each media asset across the catalog, and which
// sidecars could not be read. An unreadable sidecar can name any asset, so while there is one no
// asset counts as unshared: disposal keeps every master and evidence copy rather than guess. The
// nil value counts nothing and deletes nothing.
type AssetRefs struct {
	counts     map[string]int
	unreadable []string
}

// Unreadable is the sidecars, or catalog paths with no resolvable sidecar, that ReferencedAssets
// could not read. A clip with no sidecar at all is not listed: it names nothing.
func (r *AssetRefs) Unreadable() []string {
	if r == nil {
		return nil
	}
	return r.unreadable
}

// holdError is nil when the count is complete, otherwise ErrReferencesUnknown naming the sidecars.
func (r *AssetRefs) holdError() error {
	if u := r.Unreadable(); len(u) > 0 {
		return fmt.Errorf("%w: %s", ErrReferencesUnknown, strings.Join(u, ", "))
	}
	return nil
}

// Claim reports whether the caller holds the last reference to assetPath, and counts the caller's
// reference as released either way, so the last of two copies removed in one pass takes it. It is
// false for every asset while a sidecar is unreadable.
func (r *AssetRefs) Claim(assetPath string) bool {
	if r == nil {
		return false
	}
	last := r.Sole(assetPath)
	r.counts[assetPath]--
	return last
}

// Sole reports what Claim would, without counting a reference released: for a caller whose
// disposal can still fail after it decides, and which calls Claim once it has succeeded.
func (r *AssetRefs) Sole(assetPath string) bool {
	return r != nil && r.counts[assetPath] == 1 && len(r.unreadable) == 0
}

// Named reports whether some clip's sidecar names assetPath, or might: an unreadable sidecar can name
// any asset, so while there is one every asset counts as named.
func (r *AssetRefs) Named(assetPath string) bool {
	return r == nil || r.counts[assetPath] > 0 || len(r.unreadable) > 0
}

// ReferencedAssets counts how many clips' sidecars name each media asset, across the whole catalog.
// paths are catalog clip paths, removed clips included; the result is the "referenced" argument of
// RemoveRetiredCopy. It only reads. A sidecar that exists but cannot be read (corrupt, malformed,
// or its directory cannot be listed), and a path that resolves to no sidecar location, make the
// count incomplete: each is recorded in Unreadable and logged to log, which may be nil.
func ReferencedAssets(clipDir string, paths []string, log *slog.Logger) *AssetRefs {
	out := &AssetRefs{counts: map[string]int{}}
	for _, path := range paths {
		full, err := cliplibrary.ClipPath(clipDir, path, filepath.Ext(path))
		if err != nil {
			out.unreadable = append(out.unreadable, path)
			continue
		}
		tags, state := asset.ReadSidecarTagsState(full)
		switch state {
		case asset.SidecarInvalid:
			out.unreadable = append(out.unreadable, tools.SidecarPathFor(full))
			continue
		case asset.SidecarAbsent:
			continue
		}
		if tags.MediaAssets == nil {
			continue
		}
		m := tags.MediaAssets
		for _, p := range []string{m.SourceMaster.Path, asset.DerivativePath(m.Evidence), asset.DerivativePath(m.Playback)} {
			if p != "" {
				out.counts[p]++
			}
		}
	}
	if len(out.unreadable) > 0 && log != nil {
		log.Warn("filler: a clip's sidecar could not be read, so shared source masters and evidence copies are kept until it can",
			"unreadable", len(out.unreadable), "sidecars", out.unreadable)
	}
	return out
}

func (ci *Job) warn(msg string, args ...any) {
	if ci.log != nil {
		ci.log.Warn(msg, args...)
	}
}

type unionFind []int

func newUnionFind(n int) unionFind {
	u := make(unionFind, n)
	for i := range u {
		u[i] = i
	}
	return u
}

func (u unionFind) find(i int) int {
	for u[i] != i {
		u[i] = u[u[i]]
		i = u[i]
	}
	return i
}

func (u unionFind) union(a, b int) { u[u.find(a)] = u.find(b) }
