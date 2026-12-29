package filler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"

	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/logchange"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// This file is the catalog sync (§10, revised by §9.1): loomarr scans FILLER_DIR
// itself and probes each clip with ffprobe. Path + name + DURATION come from that
// scan; loomarr owns the match metadata (era/audience/category) too, and PRESERVES
// it across syncs so a re-sync never clobbers hand-edited or AI-assigned tags.
// `/v1/filler/sync` triggers it; a periodic sync runs alongside the reconciler
// (FILLER_SYNC_EVERY, §15).
//
// Clip identity is the content hash, not a Tunarr program uuid: a uuid is not a playable input for
// internal playout, and a catalog that depends on Tunarr (no Tunarr ⇒ no catalog ⇒ no
// commercials) would make an optional service (§9.1) mandatory.

// Store is the slice of the store the sync needs.
type Store interface {
	UpsertClip(ctx context.Context, c clipstore.Clip) error
	GetClip(ctx context.Context, id string) (clipstore.Clip, bool, error)
	// LiveClipPaths is every clip the prune can delete, as identity to location. The prune guard
	// weighs a listing against it (#2673).
	LiveClipPaths(ctx context.Context) (map[string]string, error)
	DeleteClipsNotIn(ctx context.Context, keepIDs []string) (int, error)
}

// AcquisitionManifestStore resolves and advances durable download manifests. Filesystem
// validation stays in Syncer because it owns the applied clip root.
type AcquisitionManifestStore interface {
	AcquisitionArtifactForClip(ctx context.Context, mediaPath, clipHash string) (acquisition.Artifact, bool, error)
	UpsertAcquisitionArtifacts(ctx context.Context, artifacts []acquisition.Artifact) error
	// AcquiredBytes is the manifest of the file with this digest that an acquisition downloaded.
	AcquiredBytes(ctx context.Context, acquisitionID, mediaSHA256 string) (acquisition.Artifact, bool, error)
	// AcquisitionHasArtifacts reports whether any manifest records the acquisition.
	AcquisitionHasArtifacts(ctx context.Context, acquisitionID string) (bool, error)
}

// Syncer reconciles the clip catalog against the scanned clip folder and registered sources.
type Syncer struct {
	source cliplibrary.FillerSource
	store  Store
	layout cliplibrary.Layout
	dir    string // resolved local traversal root for this application generation
	watch  string // immutable arrival folder paired with dir for this application generation
	log    *slog.Logger
	now    func() time.Time
	// enabled reports whether the drop-folder source is switched on (§10 V35). Read on every
	// sync rather than captured, because the setting hot-applies (config-design §3) — an
	// operator switching the folder off expects the NEXT scheduled pass to stop, not a restart
	// to be required. nil means always on, which keeps every existing construction unchanged.
	enabled func() bool
	// scanSources lists the registered folders and libraries to drain (§10 V38c). nil ⇒ only the
	// configured clip folder is scanned, which is exactly the pre-V38c behaviour — so every
	// existing construction keeps working without opting in.
	scanSources cliplibrary.ScanSourceStore
	// libraries copies clips out of library folders. nil ⇒ library rows do no work.
	libraries    *cliplibrary.LibraryScanner
	acquisitions AcquisitionManifestStore
	storage      *storagegovernor.Governor
	// inferior names copies of an ad that lost to a better copy (#2033). nil ⇒ none.
	inferior InferiorCopyStore
	// letGo names the clips Loomarr has let go (#5129). nil ⇒ none.
	letGo LetGoStore
	// quarantined suppresses a warning that repeats every pass until its cause clears: one file's
	// "remains quarantined", and the held prune.
	quarantined *logchange.Throttle
}

// drainScanSources reads every registered folder and library into the watch folder (§10 V38c),
// leaving the actual filing to the one intake that runs immediately afterwards.
//
// ⚠ **Every source is isolated from every other one.** A media server that is down, a folder whose
// mount has gone, a library name that no longer exists — each is logged against the row an
// operator can see, and the loop continues. Returning an error from here would mean one
// unreachable source costs a channel every commercial it already had on disk, which is the
// dependency §9.1 removed reappearing one level down.
//
// ⚠ Nothing is returned at all, deliberately. There is no aggregate outcome worth reporting: the
// clips that arrived are counted by the intake that follows, and a per-source failure belongs on
// that source's row rather than in a number the caller would have to interpret.
func (s *Syncer) drainScanSources(ctx context.Context, leave map[string]bool) {
	if s.scanSources == nil {
		return // no per-source scanning wired (the single-folder path still runs)
	}
	srcs, err := s.scanSources.ListScanSources(ctx)
	if err != nil {
		if s.log != nil {
			s.log.Warn("filler: could not list scan sources; scanning the configured folder only",
				"err", err)
		}
		return
	}
	watch := s.watch
	if watch == "" {
		return
	}

	var catalogued func(clipID, ext string) bool // built on the first library source only
	for _, src := range srcs {
		select {
		case <-ctx.Done():
			return
		default:
		}
		switch src.Kind {
		case "folder":
			// ⚠ A registered folder is drained into the WATCH folder rather than scanned in
			// place, so its clips are hashed, deduplicated and filed exactly like everything
			// else. Scanning it in place would make it a second catalog location — the divergent
			// path §10 forbids — and two folders holding the same advert would be two clips.
			//
			// The configured clip folder is skipped: it is where clips already live, and draining
			// it into the watch folder would move the whole catalog back through intake.
			if src.URI == "" {
				continue
			}
			layout := s.layout
			if layout.ClipDir() == "" {
				layout, err = cliplibrary.NewLayout(s.dir, s.watch)
				if err != nil {
					s.warnSource("filler: could not validate a watched folder", src, err)
					continue
				}
			}
			sourceDir, err := layout.IntakeSource(src.URI)
			if err != nil {
				s.warnSource("filler: skipped a watched folder that overlaps the clip library", src, err)
				continue
			}
			if res, err := cliplibrary.TakeInFrom(ctx, sourceDir, s.dir, true, src.ID, s.logAttrs, nil, s.storage, leave); err != nil {
				s.warnSource("filler: could not drain a watched folder", src, err)
			} else if s.log != nil && res.Taken > 0 {
				s.log.Info("filler: filed clips from a watched folder",
					"source", src.ID, "folder", src.URI, "taken", res.Taken)
			}
		case "library":
			// A row still naming a media-server library rather than a folder is one the cutover
			// could not rewrite yet; it does no work.
			if s.libraries == nil || !filepath.IsAbs(src.URI) {
				continue
			}
			layout := s.layout
			if layout.ClipDir() == "" {
				layout, err = cliplibrary.NewLayout(s.dir, s.watch)
				if err != nil {
					s.warnSource("filler: could not validate a library folder", src, err)
					continue
				}
			}
			// The same guard as a watched folder: a library folder holding the clip folder would
			// copy the whole catalog back through intake on every pass.
			sourceDir, err := layout.IntakeSource(src.URI)
			if err != nil {
				s.warnSource("filler: skipped a library folder that overlaps the clip library", src, err)
				continue
			}
			if catalogued == nil {
				catalogued = cliplibrary.CataloguedClips(s.dir, leave)
			}
			res, err := s.libraries.Scan(ctx, sourceDir, watch, catalogued)
			if err != nil {
				// ⚠ ErrLibraryUnreachableStorage is logged like any other failure HERE, but it
				// stays a distinct error so the Sources row can say "mount the volume" rather
				// than "this library is empty" — the two look identical to an operator and have
				// completely different remedies.
				s.warnSource("filler: could not scan a library folder", src, err)
				continue
			}
			if s.log != nil && res.Copied > 0 {
				s.log.Info("filler: copied clips from a library folder",
					"source", src.ID, "folder", src.URI, "copied", res.Copied)
			}
			if res.Copied > 0 {
				if _, err := cliplibrary.TakeInFrom(ctx, watch, s.dir, true, src.ID, s.logAttrs, nil, s.storage, leave); err != nil {
					s.warnSource("filler: could not file library folder clips", src, err)
				}
			}
		}
	}
}

// warnSource logs a per-source failure against the row an operator can see.
func (s *Syncer) warnSource(msg string, src cliplibrary.ScanSource, err error) {
	if s.log != nil {
		s.log.Warn(msg, "source", src.ID, "kind", src.Kind, "uri", src.URI, "err", err)
	}
}

// logAttrs adapts the Syncer's logger to the plain function intake takes. Every pass meets the same
// stuck file again, so an unchanged line is a warning once a day.
//
// ⚠ Intake deliberately does NOT take an *slog.Logger. It is filesystem plumbing with no other
// dependency, and a nil-able function keeps it callable from a test with one argument rather than
// a constructed logger.
func (s *Syncer) logAttrs(msg string, args ...any) {
	s.quarantined.Warn(s.log, msg+" "+fmt.Sprint(args...), "", msg, args...)
}

// NewSyncer builds a catalog syncer over one immutable storage layout. The clip root is
// registered with Tunarr as a `local` media source and the paired watch folder drains into it.
func NewSyncer(source cliplibrary.FillerSource, store Store, layout cliplibrary.Layout, now func() time.Time, log *slog.Logger) *Syncer {
	if now == nil {
		now = time.Now
	}
	return &Syncer{
		source: source, store: store,
		layout: layout, dir: layout.ClipDir(), watch: layout.WatchDir(),
		log: log, now: now,
		quarantined: logchange.New(logRepeatInterval),
	}
}

// WithEnabled gates the syncer on the drop-folder's on/off switch.
//
// ⚠ The gate lives HERE rather than at each caller, because there are three (the manual sync
// route, the Sources tab's "Fetch now", and the scheduled job) and a switch that only some of
// them honour is not a switch. A test asserts the disabled sync neither scans nor writes.
func (s *Syncer) WithEnabled(enabled func() bool) *Syncer {
	s.enabled = enabled
	return s
}

// WithScanSources gives the syncer the registered folders and libraries to drain (§10 V38c).
//
// ⚠ `libraries` may be nil on an install with no media server, and that is a supported
// configuration rather than a degraded one: folder rows still drain, and library rows simply do
// no work. This is the same rule EnsureLocalSource follows for Tunarr — an optional service is
// never allowed to become a precondition for having a catalog.
func (s *Syncer) WithScanSources(srcs cliplibrary.ScanSourceStore, libraries *cliplibrary.LibraryScanner) *Syncer {
	s.scanSources = srcs
	s.libraries = libraries
	return s
}

// WithAcquisitionManifests enables durable provenance repair for downloaded arrivals.
func (s *Syncer) WithAcquisitionManifests(manifests AcquisitionManifestStore) *Syncer {
	s.acquisitions = manifests
	return s
}

// WithStorageGovernor protects cross-filesystem intake copies. Same-filesystem
// filing remains an atomic rename and consumes no second copy.
func (s *Syncer) WithStorageGovernor(governor *storagegovernor.Governor) *Syncer {
	s.storage = governor
	return s
}

// InferiorCopyStore names every catalog and source identity of a copy that lost to a better copy
// of the same ad (#2033).
type InferiorCopyStore interface {
	InferiorCopyHashes(ctx context.Context) (map[string]bool, error)
	// ListRetiredCopies is every copy off the catalog for good by then, those the defect floor retired
	// included, whose files are upkeep's to set aside.
	ListRetiredCopies(ctx context.Context, by time.Time) ([]string, error)
}

// WithInferiorCopies keeps a copy that lost out of the catalog and out of intake. Its files may
// outlive the merge: an operator's file is never deleted, and a failed unlink leaves bytes behind.
func (s *Syncer) WithInferiorCopies(inferior InferiorCopyStore) *Syncer {
	s.inferior = inferior
	return s
}

// inferiorCopies reads the set once per pass. A failed read admits nothing extra for long: the
// identity job merges a re-catalogued copy into its survivor again.
func (s *Syncer) inferiorCopies(ctx context.Context) map[string]bool {
	if s.inferior == nil {
		return nil
	}
	hashes, err := s.inferior.InferiorCopyHashes(ctx)
	if err != nil {
		s.logAttrs("filler sync: inferior copies could not be read; any re-catalogued copy merges again", "err", err)
		return nil
	}
	return hashes
}

// retiredCopies reads the set once per pass. A failed read stops the pass, as in letGoClips.
func (s *Syncer) retiredCopies(ctx context.Context) ([]string, error) {
	if s.inferior == nil {
		return nil, nil
	}
	hashes, err := s.inferior.ListRetiredCopies(ctx, s.now().UTC())
	if err != nil {
		return nil, fmt.Errorf("read the retired copies: %w", err)
	}
	return hashes, nil
}

// LetGoStore tells a file somebody added back from one Loomarr has still to move, and takes the clip
// back (#5129).
type LetGoStore interface {
	// ListLetGoClips is where every clip let go stands, by hash.
	ListLetGoClips(ctx context.Context) (map[string]pipelinestate.LetGo, error)
	// ReadmitClip takes back a clip whose files had gone. An empty acquisitionID makes it a clip
	// added by hand. It reports false for one that is not let go, or whose files are still to move.
	ReadmitClip(ctx context.Context, hash, acquisitionID string, at time.Time) (bool, error)
}

// WithLetGoClips lets the sync take back a clip Loomarr let go when its file turns up again.
func (s *Syncer) WithLetGoClips(letGo LetGoStore) *Syncer {
	s.letGo = letGo
	return s
}

// letGoClips reads the set once per pass. A failed read stops the pass: without it an arrival could
// be filed where upkeep is about to clear a let-go clip's own files, and would go with them.
func (s *Syncer) letGoClips(ctx context.Context) (map[string]pipelinestate.LetGo, error) {
	if s.letGo == nil {
		return nil, nil
	}
	letGo, err := s.letGo.ListLetGoClips(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the clips let go: %w", err)
	}
	return letGo, nil
}

// leftInPlace is every identity intake must not file: known inferior copies, copies the defect floor
// retired, and clips let go whose own files upkeep has still to move. An arrival of the last waits where
// it is for a later pass. One of the others stays there for good: filed, it would be off the catalog all
// the same, and upkeep would take it for the retired copy's own file (#5169).
func leftInPlace(inferior map[string]bool, retired []string, letGo map[string]pipelinestate.LetGo) map[string]bool {
	leave := maps.Clone(inferior)
	if leave == nil {
		leave = map[string]bool{}
	}
	for _, hash := range retired {
		leave[hash] = true
	}
	for hash, standing := range letGo {
		if standing == pipelinestate.LetGoMoving {
			leave[hash] = true
		}
	}
	return leave
}

// downloadFor is the download that brought in the file at path with this identity. One whose files
// Loomarr has let go brings in nothing more: a file it matches is one somebody added, whose bytes
// need not be the download's (#5129).
func (s *Syncer) downloadFor(ctx context.Context, path, clipHash string) (acquisition.Artifact, bool, error) {
	artifact, found, err := s.acquisitions.AcquisitionArtifactForClip(ctx, path, clipHash)
	if err != nil || !found || !artifact.FilesGoneAt.IsZero() {
		return acquisition.Artifact{}, false, err
	}
	return artifact, true, nil
}

// borrowsItsSidecar reports whether a file no download claims came with a sidecar that names one all
// the same. That is a file somebody added with the sidecar an ad had before: enrolment reads the
// download from the sidecar, and would make the clip Loomarr's to let go. The download is found by the
// bytes of the original, which every encode's sidecar records, so an earlier encode is recognised too.
// While that download's files are kept, the file is one Loomarr made or left behind itself. A file
// that comes from nothing the download fetched is somebody's own, such as a copy they mended. A
// sidecar whose download has no manifest is trusted, because a rebuilt database holds none, and a
// piece's names the download of the reel it was cut from.
func (s *Syncer) borrowsItsSidecar(ctx context.Context, rc cliplibrary.RawClip) (bool, error) {
	if s.acquisitions == nil || rc.AcquisitionID == "" || rc.ParentHash != "" {
		return false, nil
	}
	path := filepath.Join(s.dir, filepath.FromSlash(rc.Path))
	var original string
	if tags, _ := asset.ReadSidecarTags(path); tags.MediaAssets != nil {
		original = tags.MediaAssets.SourceMaster.SHA256
	} else {
		var err error
		if original, _, err = asset.FileSHA256(path); err != nil {
			return false, fmt.Errorf("hash clip %s to find its download: %w", rc.ID, err)
		}
	}
	artifact, borrowed, err := s.acquisitions.AcquiredBytes(ctx, rc.AcquisitionID, original)
	if borrowed {
		borrowed = !artifact.FilesGoneAt.IsZero()
	} else if err == nil {
		borrowed, err = s.acquisitions.AcquisitionHasArtifacts(ctx, rc.AcquisitionID)
	}
	if err != nil {
		return false, fmt.Errorf("look up the download the sidecar of clip %s names: %w", rc.ID, err)
	}
	return borrowed, nil
}

// encodedFrom is the clip whose original the file at rc was encoded from, by its sidecar. It is empty
// for a file that is its own original or whose sidecar does not say.
func (s *Syncer) encodedFrom(rc cliplibrary.RawClip) string {
	tags, _ := asset.ReadSidecarTags(filepath.Join(s.dir, filepath.FromSlash(rc.Path)))
	if tags.MediaAssets == nil || tags.MediaAssets.SourceMaster.ClipHash == rc.ID {
		return ""
	}
	return tags.MediaAssets.SourceMaster.ClipHash
}

// disown settles what the sidecar of a file somebody added still says about the ad's first time in
// the catalog. It reports false for a sidecar that cannot be settled. The file then waits for a later
// pass, because a clip catalogued with that sidecar is Loomarr's to let go, or fails on an original
// that is gone.
func (s *Syncer) disown(ctx context.Context, rc cliplibrary.RawClip) bool {
	if err := asset.DisownSidecar(ctx, s.dir, rc.Path, rc.ID); err != nil {
		s.quarantined.Warn(s.log, rc.Path, err.Error(), "filler: a file added again waits, because its sidecar still describes the earlier copy",
			"clip", rc.Path, "err", err)
		return false
	}
	return true
}

// SyncResult reports what a sync did (for the API + logs).
type SyncResult struct {
	Total    int // clips in the Tunarr local filler source
	Added    int // new clips
	Updated  int // existing clips whose server-derived fields changed
	Repaired int // legacy stale-hash paths moved to the bytes' canonical identity
	Pruned   int // clips removed (gone from the source)
	// PruneHeld is how many clips the sync would have pruned but did not, because the listing
	// found no clips while the catalog holds some (#2673). Nothing was removed.
	PruneHeld int
	Inferior  int // files skipped as known inferior copies of an ad already in the catalog
	AddedBack int // clips Loomarr had let go that are in the catalog again because their file came back
}

// Sync registers the clip folder with Tunarr where one is configured (best-effort), then
// reconciles the catalog against the scan (§10):
//   - upsert every scanned clip, PRESERVING loomarr-owned tags (era/audience/category/ai) on
//     clips we already know — the scan only owns identity, location, name and duration;
//   - prune clips no longer on disk (identity = content hash), unless the listing was incomplete
//     (see guardPrune).
//
// Duration always comes from Loomarr's own ffprobe scan. Idempotent: a no-change re-sync makes no
// tag edits.
func (s *Syncer) Sync(ctx context.Context) (SyncResult, error) {
	// Checked BEFORE the FILLER_DIR check and before any filesystem work: a switched-off
	// source must not scan, and must not report a configuration problem it does not have.
	if s.enabled != nil && !s.enabled() {
		return SyncResult{}, cliplibrary.ErrSourceDisabled
	}
	if s.dir == "" {
		return SyncResult{}, fmt.Errorf("filler sync: no FILLER_DIR configured")
	}
	// Register the drop-folder with Tunarr, when there is one (idempotent, §10).
	//
	// BEST-EFFORT since §9.1, and the distinction is the whole point of that change: this
	// registration exists so TUNARR-backed channels can reference clips in a filler-list, and
	// it has nothing to do with discovering the files — Loomarr scans FILLER_DIR itself. An
	// install with no Tunarr, or one whose Tunarr is momentarily down, must still get a full
	// catalog; failing here would restore exactly the dependency §9.1 removed.
	if err := s.source.EnsureLocalSource(ctx, s.layout.ConfiguredClipDir()); err != nil && s.log != nil {
		s.log.Warn("filler: could not register the drop-folder with Tunarr; "+
			"scanning locally anyway (Tunarr-backed channels may lack filler until it returns)",
			"dir", s.dir, "err", err)
	}

	// A copy that lost to a better copy of its ad is never filed or catalogued again (#2033).
	inferior := s.inferiorCopies(ctx)
	letGo, err := s.letGoClips(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	retired, err := s.retiredCopies(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	leave := leftInPlace(inferior, retired, letGo)

	// Every registered folder and library drains into the watch folder FIRST, so the intake below
	// files what they brought in on this same pass (§10 V38c).
	s.drainScanSources(ctx, leave)

	// ⚠ INTAKE RUNS BEFORE THE LISTING, and the order is the whole difference between "I dropped
	// a file in and it appeared" and "I dropped a file in and nothing happened". Draining after
	// the scan would file clips that this pass has already finished looking for, so every arrival
	// would wait a full sync interval — up to 15 minutes by default — to be catalogued.
	//
	// Failures are logged, not returned: a watch folder that cannot be drained (a permissions
	// problem, a full disk) must not take the catalog down with it. The clips already filed are
	// still there, and the arrivals stay put for the next pass.
	if taken, err := cliplibrary.TakeInFrom(ctx, s.watch, s.dir, false, "", s.logAttrs, s.bindAcquisitionArtifact(ctx), s.storage, leave); err != nil {
		if s.log != nil {
			s.log.Warn("filler: could not drain the watch folder; scanning what is already filed",
				"watch", s.watch, "err", err)
		}
	} else if s.log != nil && (taken.Taken > 0 || taken.Duplicates > 0) {
		s.log.Info("filler: filed new clips from the watch folder",
			"taken", taken.Taken, "duplicates", taken.Duplicates, "skipped", taken.Skipped)
	}

	var scan cliplibrary.LocalScan
	if scanning, ok := s.source.(cliplibrary.ScanningSource); ok {
		scan, err = scanning.ScanLocalClips(ctx)
	} else {
		scan.Clips, err = s.source.ListLocalClips(ctx)
	}
	if err != nil {
		return SyncResult{}, fmt.Errorf("list filler clips: %w", err)
	}
	raw, shadowed := s.withoutLookalikes(ctx, scan.Clips)

	rawByID := make(map[string]int, len(raw))
	for i := range raw {
		rawByID[raw[i].ID] = i
	}
	for i := range raw {
		rc := &raw[i]
		if rc.ParentHash == "" || rc.LineageInvalid {
			continue
		}
		parentIndex, found := rawByID[rc.ParentHash]
		if !found || rc.ParentHash == rc.ID {
			rc.ConditioningHold = true
			continue
		}
		parent := &raw[parentIndex]
		if parent.ParentHash != "" || parent.LineageInvalid || parent.ConditioningHold || parent.SidecarInvalid {
			rc.ConditioningHold = true
			continue
		}
		// A clean retained top-level parent is expected to arrive as non-composite in an empty
		// catalog. The valid child lineage is the durable authority that derives this marker;
		// requiring it beforehand would make reconstruction impossible.
		parent.IsComposite = true
	}

	res := SyncResult{Total: len(raw)}
	keep := append(make([]string, 0, len(raw)+len(shadowed)), shadowed...)
	for _, rc := range raw {
		// ⚠ IDENTITY IS rc.ID (the content hash), NOT rc.Path (§10 V38c). Keying on the path
		// here is easy to miss, because `DirSource` fills both and they agree for every clip under
		// one folder. The moment two watched folders each hold `ads/coke.mp4`
		// the path stops being unique, one clip overwrites the other, and `keep` prunes a live
		// row — which is the exact failure V38c moved identity off the path to prevent.
		if inferior[rc.ID] {
			// Not kept, so a row a failed merge left behind is pruned too.
			res.Inferior++
			continue
		}
		existing, found, err := s.store.GetClip(ctx, rc.ID)
		if err != nil {
			return res, fmt.Errorf("get clip %s: %w", rc.ID, err)
		}
		standing := letGo[rc.ID]
		if standing == pipelinestate.LetGoMoving {
			// Its own file, which upkeep has still to move. A download of the same ad waits for its own.
			keep = append(keep, rc.ID)
			continue
		}
		if standing == pipelinestate.LetGoGone {
			if _, encoding := rawByID[s.encodedFrom(rc)]; encoding {
				// Nobody added this one: the clip it was encoded from is about to take its identity.
				keep = append(keep, rc.ID)
				continue
			}
		}
		artifact, acquired, err := s.authorizeAcquisition(ctx, rc)
		if err != nil {
			// A claimed file whose exact bytes or portable provenance cannot be proved stays out
			// of the catalog. Preserve an existing row so repair cannot look like deletion.
			if found {
				keep = append(keep, rc.ID)
			}
			s.warnQuarantined(rc.Path, err)
			continue
		}
		if !acquired {
			added := standing == pipelinestate.LetGoGone
			if !found && !added {
				if added, err = s.borrowsItsSidecar(ctx, rc); err != nil {
					s.quarantined.Warn(s.log, rc.Path, err.Error(), "filler: a new file waits, because what fetched it is not known",
						"clip", rc.Path, "err", err)
					continue
				}
			}
			if added && !s.disown(ctx, rc) {
				if found {
					keep = append(keep, rc.ID)
				}
				continue
			}
		}
		readmitted := false
		if standing == pipelinestate.LetGoGone {
			// Loomarr's own files for this clip are gone, so somebody added this one, unless a
			// download on its way in did (#5129).
			readmitted, err = s.letGo.ReadmitClip(ctx, rc.ID, artifact.AcquisitionID, s.now().UTC())
			if err != nil {
				return res, err
			}
			if readmitted {
				res.AddedBack++
				if s.log != nil {
					s.log.Info("filler: a clip that was let go is back because its file was added again",
						"clip", rc.ID, "added_by_hand", !acquired)
				}
			}
			if existing, found, err = s.store.GetClip(ctx, rc.ID); err != nil {
				return res, fmt.Errorf("get clip %s: %w", rc.ID, err)
			}
		}
		if acquired && strings.TrimSpace(rc.Source) == "" {
			rc.Source = artifact.SourceID
		}
		rc, nameRepaired, err := s.repairOpaqueDisplayName(rc, existing, found)
		if err != nil {
			return res, fmt.Errorf("repair clip %s name: %w", rc.ID, err)
		}
		rc, pathRepaired, err := s.repairLegacyContentPath(ctx, rc, existing, found)
		if err != nil {
			return res, fmt.Errorf("repair clip %s path: %w", rc.ID, err)
		}
		rc, named, err := s.repairPlaceholderDisplayName(rc, existing, found)
		if err != nil {
			return res, fmt.Errorf("name clip %s from its evidence: %w", rc.ID, err)
		}
		if nameRepaired || pathRepaired || named {
			res.Repaired++
		}
		keep = append(keep, rc.ID)

		merged := clipstore.Clip{UpdatedAt: s.now()}
		merged.Hash = rc.ID
		merged.Path = rc.Path
		merged.ParentHash = rc.ParentHash
		merged.IsComposite = rc.IsComposite
		// Scan-owned fields (always taken fresh — the filesystem is source of truth).
		merged.Name, merged.NameSource = rc.Name, rc.NameSource
		merged.DurationMs = rc.DurationMs
		merged.Role = rc.Role
		merged.GeographicScope = rc.GeographicScope
		merged.Country = rc.Country
		merged.Network, merged.Station, merged.AirDate, merged.GeoEvidence = rc.Network, rc.Station, rc.AirDate, rc.GeoEvidence
		// Quality is scan-owned like duration: it is a property of the FILE, so a re-encode
		// that changes the resolution should be reflected, and there is no hand-edited value
		// to protect. (Contrast the match tags below, which a human or the AI may have set.)
		merged.Quality = rc.Quality
		// Thumbnail is scan-owned for the same reason: it is derived from the FILE, and the
		// generator adopts an existing image rather than re-extracting, so this is already
		// the previous value whenever one exists.
		merged.Thumbnail = rc.Thumbnail
		// Preview, identically: derived from the FILE, and GeneratePreviews adopts an existing
		// animation rather than re-rendering, so this is already the previous value whenever one
		// exists (V39).
		merged.Preview = rc.Preview
		// Licence is scan-owned (it comes from the source's sidecar, never from a human), but
		// ⚠ a BLANK scan value must not erase a known one. The sidecar can go missing for
		// reasons that say nothing about the licence — an operator tidying `.info.json` files
		// out of the drop-folder, or a clip moved in by hand beside one that has one — and
		// "we stopped being able to see it" is not "it became unknown". Losing the record
		// silently is the failure worth preventing; a re-fetch restores it either way.
		merged.License = rc.License
		if merged.License == "" {
			merged.License = existing.License
		}
		// Carry the Tunarr uuid when the scan found one. Taken fresh rather than preserved:
		// a re-registered Tunarr local source mints new program ids, and a stale uuid would
		// build a filler-list referencing programs Tunarr no longer has.
		merged.TunarrProgramID = rc.TunarrProgramID
		if found {
			// A filename with no explicit role token cannot erase a concrete kind from an already
			// Ready row. Existing descriptive metadata remains the stronger fact.
			if rc.Role == clips.Unclassified && !existing.Held && existing.Role.ValidConcrete() {
				merged.Role = existing.Role
			}
			// PRESERVE loomarr-owned match tags across syncs (§10) — never clobber a
			// hand-edited or AI-assigned era/audience. Category is derived from the taxonomy tags.
			merged.Era = existing.Era
			merged.Audience = existing.Audience
			merged.GeographicScope = existing.GeographicScope
			merged.Country = existing.Country
			merged.Network, merged.Station, merged.AirDate, merged.GeoEvidence = existing.Network, existing.Station, existing.AirDate, existing.GeoEvidence
			merged.Source = existing.Source
			// ⚠ The lifecycle fields (§10 V38) are loomarr-owned and a scan knows nothing about
			// any of them. `Held` is the sharpest: this scan sets it false for every file it
			// finds on disk, so without this line a single pass would FILE every held clip —
			// emptying the review queue into live channels with no operator action.
			//
			// Belt and braces with UpsertClip's ON CONFLICT list, which omits all three. Either
			// alone would do; the file's own comment about the play counters argues for both,
			// because a future edit to one that forgot the other fails silently.
			merged.Held = existing.Held
			merged.Placement = existing.Placement
			merged.IsComposite = existing.IsComposite || rc.IsComposite
			// ⚠ Play counters are PRESERVED, not re-derived: a scan knows nothing about what
			// aired. Belt and braces with UpsertClip's ON CONFLICT list, which also omits them
			// — either one alone would be enough, but a future edit to either that forgot the
			// other would silently reset every counter, and "usage never goes up" is a bug
			// nobody reports.
			merged.PlayCount = existing.PlayCount
			merged.LastPlayedAt = existing.LastPlayedAt
			if existing.TunarrProgramID != "" && rc.TunarrProgramID == "" {
				// Keep a known uuid when THIS scan could not see Tunarr (it is offline, or
				// this install has none). Losing it would silently strip filler from a
				// Tunarr-backed channel on the next reconcile.
				merged.TunarrProgramID = existing.TunarrProgramID
			}
			if serverFieldsUnchanged(existing.Clip, merged.Clip) {
				// Idempotent: nothing changed, skip the write. The download can still be a new one, of
				// an ad that is in the catalog already.
				if acquired {
					if err := s.consume(ctx, rc, artifact); err != nil {
						return res, err
					}
				}
				continue
			}
			res.Updated++
		} else {
			// New clip: seed era from the filename hint; leave audience/category
			// untagged for AI/manual tagging.
			merged.Era = rc.Era
			merged.Source = strings.TrimSpace(rc.Source)
			if merged.Source == "" {
				merged.Source = "filler-dir"
			}
			// Every new non-composite arrival starts held. The opted-in folder/source supplies
			// Enrollment authority, while terminal readiness still owns the publication write.
			// Existing rows preserve their settled state above, so a routine re-scan cannot
			// withdraw Ready media.
			merged.Held = true
			res.Added++
		}
		if rc.LineageInvalid || rc.ConditioningHold {
			merged.Held = true
		}
		if err := s.store.UpsertClip(ctx, merged); err != nil {
			return res, fmt.Errorf("upsert clip %s: %w", rc.ID, err)
		}
		if acquired {
			if err := s.consume(ctx, rc, artifact); err != nil {
				return res, err
			}
		}
	}

	keep, held, err := s.guardPrune(ctx, keep, scan.Unread)
	if err != nil {
		return res, err
	}
	if held > 0 {
		res.PruneHeld = held
	} else {
		pruned, err := s.store.DeleteClipsNotIn(ctx, keep)
		if err != nil {
			return res, fmt.Errorf("prune clips: %w", err)
		}
		res.Pruned = pruned
	}
	if s.log != nil {
		s.log.Info("filler catalog synced", "total", res.Total, "added", res.Added, "updated", res.Updated, "repaired", res.Repaired, "added_back", res.AddedBack, "pruned", res.Pruned, "prune_held", res.PruneHeld)
	}
	return res, nil
}

// pruneHeldKey is the log throttle's key for the held-prune warning.
const pruneHeldKey = "prune-held"

// guardPrune decides what this pass may prune (#2673). It returns keep widened by every catalog
// clip under a subtree the scan could not read, and how many clips the prune would remove if it
// ran. held > 0 means it must not run.
//
// ⚠ Two different absences. A clip under an unreadable subtree was never looked at, so nothing is
// known about its file and it stays, whatever the rest of the listing says. A clip the readable
// part of the scan did not list is gone, unless the listing found no clips at all while the
// catalog holds some: an existing but empty folder (a share that is not mounted) lists nothing
// without an error, and pruning on it deletes every clip's review state, play counters and
// placement. They come back as new held clips, not as the old ones.
//
// ⚠ Only an EMPTY listing is held, not a partial drop. Filler has no surface where an operator
// confirms a held prune, so a share threshold like the library scanner's would keep a deliberate
// deletion in the catalog forever.
//
// The held prune is a warning and a count on the result, not an error: the sync's other work
// (new clips, updated rows) already happened and is not undone by it.
func (s *Syncer) guardPrune(ctx context.Context, keep, unread []string) (kept []string, held int, err error) {
	catalog, err := s.store.LiveClipPaths(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("read the catalog before pruning: %w", err)
	}
	listed := make(map[string]bool, len(keep))
	for _, id := range keep {
		listed[id] = true
	}
	kept = keep
	unseen := 0
	for id, path := range catalog {
		if listed[id] {
			continue
		}
		if underAny(path, unread) {
			kept = append(kept, id)
			continue
		}
		unseen++
	}
	if len(unread) > 0 && s.log != nil {
		s.log.Warn("filler: some folders could not be read; their clips are kept",
			"unreadable", len(unread), "kept", len(kept)-len(keep))
	}
	if len(keep) > 0 || unseen == 0 {
		s.quarantined.Forget(pruneHeldKey)
		return kept, 0, nil
	}
	s.quarantined.Warn(s.log, pruneHeldKey, strconv.Itoa(unseen),
		"filler: the clip folder lists no clips but the catalog holds some; no clips were pruned",
		"catalog", len(catalog), "would_prune", unseen,
		"hint", "check the clip folder is mounted and readable; it prunes again once it lists a clip")
	return kept, unseen, nil
}

// underAny reports whether path (slash-separated, relative) is one of the subtrees or inside one.
func underAny(path string, subtrees []string) bool {
	for _, sub := range subtrees {
		if path == sub || strings.HasPrefix(path, sub+"/") {
			return true
		}
	}
	return false
}

func (s *Syncer) bindAcquisitionArtifact(ctx context.Context) func(sourcePath, destinationPath, previousPath, filedPath, clipHash string) error {
	if s.acquisitions == nil {
		return nil
	}
	return func(sourcePath, destinationPath, previousPath, filedPath, clipHash string) error {
		artifact, found, err := s.downloadFor(ctx, previousPath, clipHash)
		if err != nil || !found {
			return err
		}
		fail := func(reason string) error {
			artifact.State = acquisition.ArtifactRepair
			artifact.RepairReason = reason
			artifact.UpdatedAt = s.now().UTC()
			if persistErr := s.acquisitions.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{artifact}); persistErr != nil {
				return fmt.Errorf("%s; record repair: %w", reason, persistErr)
			}
			return errors.New(reason)
		}
		if artifact.State == acquisition.ArtifactRepair {
			return errors.New(artifact.RepairReason)
		}
		verify := func(path, observedHash string) error {
			info, statErr := os.Lstat(path)
			if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return errors.New(acquisition.ArtifactMediaMissing)
			}
			digest, size, digestErr := asset.FileSHA256(path)
			if digestErr != nil {
				return errors.New("manifested media cannot be hashed: " + digestErr.Error())
			}
			if observedHash == "" {
				observedHash, digestErr = asset.ClipID(path)
				if digestErr != nil {
					return errors.New("manifested media cannot be identified: " + digestErr.Error())
				}
			}
			if digest != artifact.MediaSHA256 || size != artifact.MediaBytes || observedHash != artifact.ClipHash {
				return errors.New(acquisition.ArtifactIdentityMismatch)
			}
			return nil
		}
		if verifyErr := verify(sourcePath, clipHash); verifyErr != nil {
			return fail(verifyErr.Error())
		}
		if _, statErr := os.Lstat(destinationPath); statErr == nil {
			if verifyErr := verify(destinationPath, ""); verifyErr != nil {
				return fail(verifyErr.Error())
			}
		} else if !os.IsNotExist(statErr) {
			return fmt.Errorf("inspect manifested destination: %w", statErr)
		}
		if artifact.MediaPath == filedPath {
			return nil
		}
		artifact.MediaPath = filedPath
		artifact.UpdatedAt = s.now().UTC()
		if err := s.acquisitions.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{artifact}); err != nil {
			return fmt.Errorf("bind manifested watch arrival: %w", err)
		}
		return nil
	}
}

// consume records that a download's file is the catalogued clip rc. One already consumed is left as
// it is.
func (s *Syncer) consume(ctx context.Context, rc cliplibrary.RawClip, artifact acquisition.Artifact) error {
	if artifact.State == acquisition.ArtifactConsumed {
		return nil
	}
	artifact.State = acquisition.ArtifactConsumed
	artifact.MediaPath = rc.Path
	artifact.SidecarPath = strings.TrimSuffix(rc.Path, filepath.Ext(rc.Path)) + ".info.json"
	artifact.ClipHash = rc.ID
	artifact.RepairReason = ""
	artifact.UpdatedAt = s.now().UTC()
	if err := s.acquisitions.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{artifact}); err != nil {
		return fmt.Errorf("consume acquisition artifact %s: %w", artifact.ID, err)
	}
	return nil
}

// warnQuarantined reports a claimed file that stays out of the catalog. Sync revisits the same
// file every pass, so the warning is logged when the file first lands here or its reason changes,
// not on every pass — one stuck artifact would otherwise write the same line every two minutes.
func (s *Syncer) warnQuarantined(clipPath string, err error) {
	s.quarantined.Warn(s.log, clipPath, err.Error(), "filler acquisition artifact remains quarantined",
		"clip", clipPath, "err", err)
}

func (s *Syncer) authorizeAcquisition(ctx context.Context, rc cliplibrary.RawClip) (acquisition.Artifact, bool, error) {
	if s.acquisitions == nil {
		return acquisition.Artifact{}, false, nil
	}
	artifact, found, err := s.downloadFor(ctx, rc.Path, rc.ID)
	if err != nil || !found {
		return artifact, found, err
	}
	fail := func(reason string) (acquisition.Artifact, bool, error) {
		artifact.State = acquisition.ArtifactRepair
		artifact.RepairReason = reason
		artifact.UpdatedAt = s.now().UTC()
		if persistErr := s.acquisitions.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{artifact}); persistErr != nil {
			return artifact, true, fmt.Errorf("%s; record repair: %w", reason, persistErr)
		}
		return artifact, true, errors.New(reason)
	}
	if artifact.State == acquisition.ArtifactRepair && !acquisition.RetryableRepair(artifact.RepairReason) {
		return artifact, true, errors.New(artifact.RepairReason)
	}
	path := filepath.Join(s.dir, filepath.FromSlash(rc.Path))
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fail(acquisition.ArtifactMediaMissing)
	}
	tags, state := asset.ReadSidecarTagsState(path)
	if state == asset.SidecarInvalid {
		return fail("manifested media has malformed portable provenance")
	}
	normalizeConsumedManifest := false
	if tags.MediaAssets != nil && tags.MediaAssets.Playback != nil &&
		(artifact.State == acquisition.ArtifactConsumed || acquisition.RetryableRepair(artifact.RepairReason)) {
		// V66 deliberately gives the acquired source and the playable catalog entry different
		// identities. The acquisition manifest continues to bind the immutable source-master
		// SHA/size while clip_hash follows the current playback derivative. Comparing all three
		// fields to the visible playback file therefore quarantines every correctly transcoded
		// acquisition on its next scan. Re-open the two roles named by the closed portable
		// manifest instead: source bytes must match the acquisition, and playback bytes/path/hash
		// must match the current catalog row.
		assets := tags.MediaAssets
		playback := assets.Playback.Asset
		if assets.SourceMaster.SHA256 != artifact.MediaSHA256 || assets.SourceMaster.Bytes != artifact.MediaBytes {
			return fail("manifested source master does not match the recorded acquisition bytes")
		}
		if artifact.ClipHash != rc.ID || playback.ClipHash != rc.ID ||
			filepath.Clean(filepath.FromSlash(playback.Path)) != filepath.Clean(filepath.FromSlash(rc.Path)) {
			return fail(acquisition.ArtifactIdentityMismatch)
		}
		if err := asset.ValidateFile(ctx, s.dir, playback, asset.RolePlayback, ""); err != nil {
			return fail("manifested playback derivative does not match the portable media manifest")
		}
		// Verify the retained source on first normalization and while repairing the historical
		// false-positive. Once media_path names the immutable master, ordinary scans keep their
		// former one-full-file-hash cost; any later stage that reuses the master re-verifies it.
		//
		// A released master (#3855) has no file left to verify: the digest and size compared above
		// are the whole record, and the acquisition row keeps the last path it named.
		released := assets.SourceMaster.Released()
		if !released && (artifact.State == acquisition.ArtifactRepair || artifact.MediaPath != assets.SourceMaster.Path) {
			if err := asset.ValidateFile(ctx, s.dir, assets.SourceMaster, asset.RoleSourceMaster, asset.MasterDirName); err != nil {
				return fail("manifested source master does not match the portable media manifest")
			}
		}
		normalizeConsumedManifest = artifact.State != acquisition.ArtifactConsumed || artifact.RepairReason != "" ||
			!released && (artifact.MediaPath != assets.SourceMaster.Path ||
				artifact.SidecarPath != tools.SidecarPathFor(assets.SourceMaster.Path))
		artifact.State = acquisition.ArtifactConsumed
		if !released {
			artifact.MediaPath = assets.SourceMaster.Path
			artifact.SidecarPath = tools.SidecarPathFor(assets.SourceMaster.Path)
		}
		artifact.RepairReason = ""
	} else {
		if artifact.State == acquisition.ArtifactRepair && artifact.RepairReason != acquisition.ArtifactMediaMissing {
			return artifact, true, errors.New(artifact.RepairReason)
		}
		digest, size, err := asset.FileSHA256(path)
		if err != nil {
			return fail("manifested media cannot be hashed: " + err.Error())
		}
		if digest != artifact.MediaSHA256 || size != artifact.MediaBytes || rc.ID != artifact.ClipHash {
			return fail(acquisition.ArtifactIdentityMismatch)
		}
	}
	if state == asset.SidecarAbsent || tags.SourceID != artifact.SourceID || tags.AcquisitionID != artifact.AcquisitionID || !asset.SidecarFetchedByUs(path) {
		if err := asset.WriteSidecarTags(path, asset.SidecarTags{
			SourceID: artifact.SourceID, AcquisitionID: artifact.AcquisitionID,
		}, true); err != nil {
			return fail("manifested media portable provenance cannot be repaired: " + err.Error())
		}
	}
	if normalizeConsumedManifest {
		artifact.UpdatedAt = s.now().UTC()
		if err := s.acquisitions.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{artifact}); err != nil {
			return artifact, true, fmt.Errorf("normalize consumed acquisition artifact: %w", err)
		}
	}
	return artifact, true, nil
}

// serverFieldsUnchanged reports whether the SCAN-owned fields match (so a re-sync is a no-op
// write). Tags aren't compared — they're loomarr-owned and preserved, not synced.
//
// ⚠ **Every scan-owned field must be listed here, or it can never reach the database.** This
// gates the write: a field the scan freshly computed but that this function ignores makes the
// sync decide "nothing changed" and skip the row entirely, so the merge assigning it runs and is
// then thrown away.
//
// Found live (V39): artwork rendered to disk for all 13 clips, `merged.Preview = rc.Preview` ran,
// and the column stayed empty on every row — sync reported `updated: 0` because Name, DurationMs
// and Kind were identical. `Thumbnail` had the same latent bug and had simply never been exercised,
// because a clip's still was always generated on the same pass that first inserted it.
//
// The rule for anything added later: if `Sync` assigns it from `rc`, compare it here.
func serverFieldsUnchanged(a, b clips.Clip) bool {
	// ⚠ NameSource is compared with Name: an unchanged name whose provenance the scan has just
	// learned (a row migration 00134 left 'unknown') must still be written, or it stays unknown.
	// "" and 'unknown' are one state, so neither spelling forces a write on every pass.
	sameNameSource := a.NameSource == b.NameSource || !a.NameSource.Known() && !b.NameSource.Known()
	return a.Path == b.Path && a.TunarrProgramID == b.TunarrProgramID &&
		a.Name == b.Name && sameNameSource && a.DurationMs == b.DurationMs && a.Role == b.Role &&
		a.Quality == b.Quality && a.License == b.License &&
		a.Thumbnail == b.Thumbnail && a.Preview == b.Preview
}
