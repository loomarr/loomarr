// Package upkeep is the standing job that lets filler go of what it no longer needs, so storage
// never fills with work that already failed (#3855, step 1 of #3838). Each pass:
//
//  1. empties quarantine batches that have waited a day;
//  2. lets go of every clip Loomarr fetched and rejected at least a week ago: the clip leaves the
//     catalog for good, its pipeline row keeps the reason, and its files go to quarantine;
//  3. sets aside the files of every copy merged into a better one, or retired by the defect floor, at
//     least a day ago (copies.go);
//  4. releases the original download of every Ready clip Loomarr fetched, once the library
//     re-encode no longer needs it: the airing copy stays, the sidecar keeps the digest;
//  5. removes leftover download staging whose run has ended;
//  6. once a day, sets aside the originals and evidence copies nothing leads back to (leftovers.go);
//  7. lets go of every fetched clip on air that has fitted no channel for a week, and of every one that
//     is worn and whose place a fresh clip has taken (idle.go);
//  8. when a fetch was refused for library_limit, or stopped at the catalog limit with an ad set short,
//     evicts clips in order until the room it asked for is on its way (evict.go).
//
// A clip added by hand (no acquisition) is never let go and keeps its original; a clip pinned by
// a channel, or on a Tunarr channel's filler list, is never let go. A reel is not looked for on the
// lists, since no channel airs one.
package upkeep

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/identity"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/logchange"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// RejectRest is how long a rejected clip Loomarr fetched keeps its files (decision 12 of #3838).
const RejectRest = 7 * 24 * time.Hour

// Store is what a pass reads and writes.
type Store interface {
	// ListClipPipelines reads pipeline rows; a pass asks for the rejected ones.
	ListClipPipelines(ctx context.Context, f pipelinestate.PipelineFilter) ([]pipelinestate.ClipPipeline, error)
	// RetireRejectedClip reaps a fetched, unpinned clip rejected no later than rejectedBy and marks
	// its row's files deleted; false when it no longer qualifies.
	RetireRejectedClip(ctx context.Context, hash string, rejectedBy, at time.Time) (bool, error)
	// GetClip reads one clip, removed and reaped ones included.
	GetClip(ctx context.Context, hash string) (clipstore.Clip, bool, error)
	// ListClipPaths is every clip's path, removed ones included, so an asset another clip's sidecar
	// names is never deleted with this one.
	ListClipPaths(ctx context.Context) ([]string, error)
	// ListReadyClips is every clip on air: unheld, not removed, not composite.
	ListReadyClips(ctx context.Context) ([]clipstore.Clip, error)
	// GetClipPipeline reads a clip's pipeline row; a clip with none was never on the conveyor.
	GetClipPipeline(ctx context.Context, hash string) (pipelinestate.ClipPipeline, bool, error)
	// AcquisitionArtifactForClip reads the download a fetched clip came from; its original is
	// released only once intake has consumed it.
	AcquisitionArtifactForClip(ctx context.Context, mediaPath, clipHash string) (acquisition.Artifact, bool, error)
	// AcquisitionHasArtifacts reports whether any artifact row records the acquisition; none means
	// it predates the artifact manifest.
	AcquisitionHasArtifacts(ctx context.Context, acquisitionID string) (bool, error)
	// RetireReadyClip removes and reaps a fetched, unpinned Ready clip and marks its row's files
	// deleted, so it can go once no channel uses it or a full budget needs its room; false when it no
	// longer qualifies.
	RetireReadyClip(ctx context.Context, hash string, at time.Time) (bool, error)
	// RetireWornClip is RetireReadyClip for a clip whose place the clip fresh has taken, and settles
	// fresh with it, so that one lets no other clip go; false when either no longer qualifies.
	RetireWornClip(ctx context.Context, hash, fresh string, at time.Time) (bool, error)
	// SettleClips records that fresh clips have filled places that stood empty, so none of them lets a
	// worn clip go.
	SettleClips(ctx context.Context, hashes []string) error
	// MarkListedClips records which clips are on a Tunarr channel's filler list. Each gains the time
	// since the last call that said so, unless that was more than gap ago.
	MarkListedClips(ctx context.Context, hashes []string, at time.Time, gap time.Duration) error
	// MarkIdleClips records which fetched, unpinned Ready clips fit no channel, with why by hash, and
	// returns every one marked, the longest idle first. A clip not in why is cleared, and one last
	// marked more than gap ago, or after at, starts over.
	MarkIdleClips(ctx context.Context, why map[string]string, at time.Time, gap time.Duration) ([]pipelinestate.IdleClip, error)
	// ListSettledReels lists the split reels Loomarr fetched whose every piece is settled (#4421).
	ListSettledReels(ctx context.Context) ([]string, error)
	// RetireSettledReel reaps a settled reel and marks its row's files deleted, in one transaction;
	// false when it no longer qualifies.
	RetireSettledReel(ctx context.Context, hash string, at time.Time) (bool, error)
	// RetireUncutReel drops the split proposal of a fetched reel whose split was given up on at
	// gaveUpAt and retires it as a settled reel, in one transaction; false when it no longer qualifies.
	RetireUncutReel(ctx context.Context, hash string, gaveUpAt, at time.Time) (bool, error)
	// MarkFilesMoved records that a let-go clip's files have all gone to quarantine, so no later pass
	// touches a file at its path.
	MarkFilesMoved(ctx context.Context, hash string, at time.Time) error
	// ListSplitSources is the file every waiting split proposal is cut from.
	ListSplitSources(ctx context.Context) ([]string, error)
	// ListRetiredCopies is the hash of every copy that was merged into a better one or retired by the
	// defect floor by then, whether or not its files have gone.
	ListRetiredCopies(ctx context.Context, by time.Time) ([]string, error)
}

// Bin is the quarantine (quarantine.Bin).
type Bin interface {
	Put(files []string) map[string]error
	Empty() (int, error)
	Held() (int64, error)
}

// Cleaner removes leftover download staging (fetch.AcquisitionCleaner).
type Cleaner interface {
	Clean(ctx context.Context) (acquisition.StorageCleanupResult, error)
}

// Job is one upkeep pass.
type Job struct {
	store   Store
	bin     Bin
	cleaner Cleaner
	clipDir string
	now     func() time.Time
	log     *slog.Logger
	// started is when this process built the job. A reel whose split was given up on before it is
	// still owed the retry each start gives it.
	started time.Time
	// needsReencode reports a Ready clip the library re-encode still has to move onto the current
	// profile from its original (transcodestage.Stage.NeedsReencode); its original is kept until then.
	needsReencode  func(clipstore.Clip) bool
	encoderSettled func() bool
	// settled remembers Ready clips whose original is released or is kept for good (added by hand),
	// so a pass reads only new arrivals' sidecars. Per process.
	settled map[string]bool
	// lookedForUnnamed is when a pass last finished looking for files nothing names. Per process.
	lookedForUnnamed time.Time
	// loggedUnreadable is whether this pass has logged that some sidecar cannot be read.
	loggedUnreadable bool
	// moveFailed is whether quarantine has refused a file this pass.
	moveFailed bool
	// lists is the clips on Tunarr channels' lists as this pass began, or listsErr why they could not be
	// read. A clip rejected a week ago joins no list, so the answer holds for it all pass. Any other clip
	// may have joined one since, so it needs readLists.
	lists    map[string]bool
	listsErr error
	// loggedLists is whether this pass has logged that the lists cannot be read.
	loggedLists bool
	// shortage keeps a shortage nobody has acted on to one warning a day.
	shortage *logchange.Throttle
	room     Room
}

// WithRoom lets a pass let go of clips no channel uses, and evict clips for the room a refused fetch
// asked for.
func (j *Job) WithRoom(r Room) *Job {
	j.room = r
	return j
}

// WithReencode keeps a clip's original while the library re-encode still needs it. settled
// reports whether the encoder the re-encode targets is known; until it is, no original goes.
func (j *Job) WithReencode(needsReencode func(clipstore.Clip) bool, settled func() bool) *Job {
	j.needsReencode, j.encoderSettled = needsReencode, settled
	return j
}

// Result counts one pass.
type Result struct {
	Emptied      int   // quarantine batches deleted
	LetGo        int   // rejected clips taken off the catalog this pass
	HeldBack     int   // fetched rejects past their rest that stayed: pinned, on a Tunarr channel's list, or the clip changed within the week
	Quarantined  int   // clips whose files went to quarantine this pass
	Copies       int   // of those, copies merged into a better one or retired by the defect floor (#5169)
	Originals    int   // Ready clips whose original download was released this pass
	Reels        int   // split reels let go this pass, every piece cut from them settled (#4421)
	Leftovers    int   // leftover staging folders removed
	LeftoverByte int64 // bytes those folders held
	Unnamed      int   // originals and evidence copies set aside because nothing leads back to them (#5126)
	UnnamedBytes int64 // bytes those files held
	Idle         int   // clips on air let go this pass because no channel could air them for a week (#5135)
	IdleBytes    int64 // bytes those clips' files put into quarantine
	IdleWaiting  int   // clips on air that fit no channel and are still inside their week
	Worn         int   // clips on air let go this pass because they were worn and fresh ones took their place (#5154)
	WornBytes    int64 // bytes those clips' files put into quarantine
	Evicted      int   // clips taken off the catalog for room this pass: rejects, uncut reels and clips on air together
	EvictedBytes int64 // bytes those clips' files put into quarantine
	StillShort   int64 // bytes a refused fetch still lacks after everything that may go has gone; 0 when a step could not run
	// PlacesMissing is how many places in the catalog fetching still lacks after everything that may go has
	// gone; 0 when a step could not run.
	PlacesMissing int
}

// New builds the upkeep job.
func New(store Store, bin Bin, cleaner Cleaner, clipDir string, now func() time.Time, log *slog.Logger) *Job {
	return &Job{store: store, bin: bin, cleaner: cleaner, clipDir: clipDir, now: now, log: log, started: now(),
		settled:  map[string]bool{},
		shortage: logchange.New(24*time.Hour, logchange.WithClock(now))}
}

// Run is one pass. A step that fails is logged and the next still runs, so one stuck file never
// stops the rest; the pass returns the first error.
func (j *Job) Run(ctx context.Context) (Result, error) {
	var res Result
	var errs []error
	j.loggedUnreadable, j.loggedLists, j.moveFailed = false, false, false
	heldBefore := j.held()
	n, err := j.bin.Empty()
	res.Emptied = n
	if err != nil {
		j.warn("upkeep: some quarantined files could not be deleted", "err", err)
		errs = append(errs, err)
	}
	// The governor counts what a quarantine batch held until its next measurement, so bytes this
	// pass just deleted are room that has not yet shown (see makeRoom).
	emptied := max(heldBefore-j.held(), 0)
	j.lists, j.listsErr = j.readLists(ctx)
	if err := j.letGoOfRejects(ctx, &res); err != nil {
		errs = append(errs, err)
	}
	if err := j.releaseCopies(ctx, &res); err != nil {
		if !errors.Is(err, j.listsErr) { // which readLists has logged
			j.warn("upkeep: the files of merged and defective copies could not be set aside; the next pass tries again", "err", err)
		}
		errs = append(errs, err)
	}
	if err := j.finishEvictions(ctx, &res); err != nil {
		errs = append(errs, err)
	}
	if err := j.releaseOriginals(ctx, &res); err != nil {
		errs = append(errs, err)
	}
	if err := j.releaseReels(ctx, &res); err != nil {
		j.warn("upkeep: split reels could not be let go; the next pass tries again", "err", err)
		errs = append(errs, err)
	}
	if j.cleaner != nil {
		cleaned, err := j.cleaner.Clean(ctx)
		res.Leftovers, res.LeftoverByte = cleaned.RemovedItems, cleaned.RemovedBytes
		if err != nil {
			j.warn("upkeep: leftover download staging could not be cleaned", "err", err)
			errs = append(errs, err)
		}
	}
	if err := j.releaseUnnamed(ctx, &res); err != nil {
		j.warn("upkeep: files nothing names could not be looked for; the next pass tries again", "err", err)
		errs = append(errs, err)
	}
	// Before room is made: what goes here is in quarantine, and counts toward the room asked for.
	if err := j.letGoOfUnneeded(ctx, &res); err != nil {
		errs = append(errs, err)
	}
	roomErr := j.makeRoom(ctx, &res, emptied)
	if roomErr != nil {
		errs = append(errs, roomErr)
	}
	if res.StillShort > 0 {
		j.shortage.Warn(j.log, "room", "short", "upkeep: downloads are waiting for room and nothing else may be let go; raise the filler storage limit or remove clips",
			"still_short_bytes", res.StillShort)
	} else if roomErr == nil {
		j.shortage.Forget("room")
	}
	if res.PlacesMissing > 0 {
		j.shortage.Warn(j.log, "places", "short", "upkeep: the catalog is at its clip limit, the channels are short of ads and nothing else may be let go for them; raise filler.fetch.max_catalog_clips or remove clips",
			"missing_places", res.PlacesMissing)
	} else if roomErr == nil {
		j.shortage.Forget("places")
	}
	// held_back is what to read when rejects pile up and none go: a clip row something keeps
	// rewriting is never "unchanged for a week".
	if j.log != nil && (res.Emptied > 0 || res.LetGo > 0 || res.HeldBack > 0 || res.Quarantined > 0 || res.Originals > 0 ||
		res.Reels > 0 || res.Leftovers > 0 || res.Unnamed > 0 || res.Idle > 0 || res.Worn > 0 || res.Evicted > 0) {
		j.log.Info("upkeep: filler let go of what it no longer needs", "rejects", res.LetGo, "held_back", res.HeldBack,
			"originals", res.Originals, "reels", res.Reels,
			"quarantined", res.Quarantined, "copies", res.Copies, "emptied", res.Emptied, "leftovers", res.Leftovers,
			"leftover_bytes", res.LeftoverByte, "unnamed", res.Unnamed, "unnamed_bytes", res.UnnamedBytes,
			"unused", res.Idle, "unused_bytes", res.IdleBytes, "unused_waiting", res.IdleWaiting,
			"worn", res.Worn, "worn_bytes", res.WornBytes,
			"evicted", res.Evicted, "evicted_bytes", res.EvictedBytes)
	}
	return res, errors.Join(errs...)
}

// letGoOfRejects retires every fetched reject past its rest, then moves the files of every retired
// reject still on disk into quarantine. The retire commits before any file moves, so a crash
// between the two leaves bytes on disk for the next pass, never a rejected clip back in play.
//
// A reject still on a Tunarr channel's list waits until reconcile has taken it off, and every reject
// waits while the lists cannot be read.
func (j *Job) letGoOfRejects(ctx context.Context, res *Result) error {
	rows, err := j.store.ListClipPipelines(ctx, pipelinestate.PipelineFilter{
		Dispositions: []pipelinestate.Disposition{pipelinestate.DispositionRejected},
	})
	if err != nil {
		return err
	}
	rejectedBy := j.now().UTC().Add(-RejectRest)
	var referenced *identity.AssetRefs
	var waits error
	for _, row := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if row.AcquisitionID == "" || !row.FilesMovedAt.IsZero() {
			continue
		}
		if !row.OwesFileMove() && row.UpdatedAt.After(rejectedBy) {
			continue
		}
		if row.FilesDeletedAt.IsZero() && (j.listsErr != nil || j.lists[row.ClipHash]) {
			res.HeldBack++
			waits = j.listsErr
			continue
		}
		retired, _, err := j.letGo(ctx, row, rejectedBy, &referenced, res)
		if err != nil {
			return err
		}
		if !row.FilesDeletedAt.IsZero() {
			continue
		}
		if !retired {
			res.HeldBack++
			continue
		}
		res.LetGo++
	}
	return waits
}

// letGo retires a fetched reject untouched since rejectedBy, unless an earlier pass already did, and
// moves its files into quarantine. It reports whether it retired the clip now and how many bytes it
// set aside. referenced is read once and shared across calls.
func (j *Job) letGo(ctx context.Context, row pipelinestate.ClipPipeline, rejectedBy time.Time, referenced **identity.AssetRefs, res *Result) (retired bool, moved int64, err error) {
	if row.FilesDeletedAt.IsZero() {
		retired, err = j.store.RetireRejectedClip(ctx, row.ClipHash, rejectedBy, j.now().UTC())
		if err != nil || !retired {
			return false, 0, err
		}
	}
	moved, err = j.setAside(ctx, row.ClipHash, referenced, res)
	return retired, moved, err
}

// setAside moves a retired clip's files into quarantine and marks its row, so no later pass, in this
// process or another, takes a file somebody puts back at its path (#5129). A clip that could not be
// set aside whole is tried again. Only a clip with files left to move is counted: a crash after the
// move and before the mark brings one back with nothing on disk.
func (j *Job) setAside(ctx context.Context, hash string, referenced **identity.AssetRefs, res *Result) (int64, error) {
	if *referenced == nil {
		refs, err := j.referencedAssets(ctx)
		if err != nil {
			return 0, err
		}
		*referenced = refs
	}
	moved, ok := j.quarantine(ctx, hash, *referenced)
	if ok {
		if moved > 0 {
			res.Quarantined++
		}
		if err := j.store.MarkFilesMoved(ctx, hash, j.now().UTC()); err != nil {
			return moved, err
		}
		// The same ad can come back under this hash with an original of its own.
		delete(j.settled, hash)
	}
	return moved, nil
}

// referencedAssets reads which files the clips' sidecars name: the catalog's clips, and any in the
// clip folder it does not list, as after a database restore, until the next sync. Each step of a pass
// reads them afresh, since the one before may have moved some, but an unreadable sidecar is logged
// once a pass.
func (j *Job) referencedAssets(ctx context.Context) (*identity.AssetRefs, error) {
	paths, err := j.store.ListClipPaths(ctx)
	if err != nil {
		return nil, err
	}
	filed, err := j.filedClips(ctx)
	if err != nil {
		return nil, err
	}
	// A clip is counted once: a file two clips name is shared, and stays when one of them goes.
	listed := make(map[string]bool, len(paths))
	for _, p := range paths {
		listed[strings.TrimSuffix(path.Base(p), path.Ext(p))] = true
	}
	for _, id := range filed {
		if !listed[id] {
			paths = append(paths, id)
		}
	}
	log := j.log
	if j.loggedUnreadable {
		log = nil
	}
	refs := identity.ReferencedAssets(j.clipDir, paths, log)
	j.loggedUnreadable = j.loggedUnreadable || len(refs.Unreadable()) > 0
	return refs, nil
}

// quarantine moves a retired clip's own files aside and reports how many bytes went and whether all
// of them did. The sidecar goes last: it names the master and evidence copy, so while any of those
// is left the next pass can still find them.
func (j *Job) quarantine(ctx context.Context, hash string, referenced *identity.AssetRefs) (int64, bool) {
	clip, found, err := j.store.GetClip(ctx, hash)
	if err != nil {
		j.warn("upkeep: a retired clip could not be read; the next pass tries again", "clip", hash, "err", err)
		return 0, false
	}
	if !found {
		j.warn("upkeep: a retired clip has no catalog row, so its files cannot be found; the next pass looks again", "clip", hash)
		return 0, false
	}
	full, err := cliplibrary.ClipPath(j.clipDir, clip.Path, filepath.Ext(clip.Path))
	if err != nil {
		j.warn("upkeep: a retired clip has no usable path", "clip", hash, "err", err)
		return 0, false
	}
	return j.putAside(hash, clip.Path, full, referenced)
}

// putAside is quarantine for a clip whose files are known: full is where clipRef, its path in the clip
// folder, leads.
func (j *Job) putAside(hash, clipRef, full string, referenced *identity.AssetRefs) (int64, bool) {
	// The sidecar names the master and the evidence copy, so a clip's files are only set aside when
	// it can be read: moving the sidecar of a clip whose sidecar could not be parsed would leave
	// those copies where nothing points. No sidecar at all, or a valid one with nothing of Loomarr's
	// in it, names nothing and is ordinary.
	tags, state := asset.ReadSidecarTagsState(full)
	if state == asset.SidecarInvalid {
		j.warn("upkeep: a retired clip's sidecar could not be read, so its files are left where they are; the next pass tries again",
			"clip", hash, "sidecar", tools.SidecarPathFor(full))
		return 0, false
	}
	files, err := identity.OwnFiles(j.clipDir, clipRef, tags, referenced)
	if err != nil {
		j.warn("upkeep: a retired clip's files could not be listed; the next pass tries again", "clip", hash, "err", err)
		return 0, false
	}
	return j.moveAside(hash, full, files)
}

// moveAside moves the files of the clip at full to quarantine, its sidecar last.
func (j *Job) moveAside(hash, full string, files []string) (int64, bool) {
	sidecar := tools.SidecarPathFor(full)
	var media []string
	var size int64
	for _, f := range files {
		if info, err := os.Stat(f); err == nil {
			size += info.Size()
		}
		if f != sidecar {
			media = append(media, f)
		}
	}
	if j.report(hash, "a retired clip", j.bin.Put(media)) {
		return 0, false
	}
	if j.report(hash, "a retired clip", j.bin.Put([]string{sidecar})) {
		return 0, false
	}
	return size, true
}

// releaseOriginals releases the original download of every Ready clip Loomarr fetched (decision 14
// of #3838): only the airing copy stays, and the sidecar keeps the original's digest and size. A
// clip added by hand keeps its original, as does one the library re-encode still has to encode
// from, one whose airing copy is missing or not the bytes its sidecar records, and one whose
// acquisition intake has not consumed (sync marks it in repair when a file stops matching). The
// file goes to quarantine before the sidecar stops naming it, so a crash between the
// two leaves a sidecar naming a missing file, which the next pass finishes, never an unnamed file
// nothing would find again. An original another clip's sidecar still names stays until the last
// of them is released.
func (j *Job) releaseOriginals(ctx context.Context, res *Result) error {
	if j.encoderSettled != nil && !j.encoderSettled() {
		// Until encoder detection settles every host reads as software, where the library
		// re-encode needs nothing; releasing then would lose the originals it is about to need.
		return nil
	}
	ready, err := j.store.ListReadyClips(ctx)
	if err != nil {
		return err
	}
	var referenced *identity.AssetRefs
	for _, c := range ready {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if j.settled[c.Hash] {
			continue
		}
		row, found, err := j.store.GetClipPipeline(ctx, c.Hash)
		if err != nil {
			return err
		}
		if !found || row.AcquisitionID == "" {
			j.settled[c.Hash] = true // added by hand, or never on the conveyor: its original stays
			continue
		}
		if j.needsReencode != nil && j.needsReencode(c) {
			continue
		}
		full, err := cliplibrary.ClipPath(j.clipDir, c.Path, filepath.Ext(c.Path))
		if err != nil {
			continue
		}
		tags, ok := asset.ReadSidecarTags(full)
		if !ok || tags.MediaAssets == nil || tags.MediaAssets.SourceMaster.Released() {
			j.settled[c.Hash] = true
			continue
		}
		if referenced == nil {
			if referenced, err = j.referencedAssets(ctx); err != nil {
				return err
			}
		}
		// An unreadable sidecar might name an original too. Dropping this clip's path to one it
		// shares would leave the file named by nothing anyone can read; the release waits.
		if len(referenced.Unreadable()) > 0 {
			return nil
		}
		master, released := j.release(ctx, c, row.AcquisitionID, full, referenced)
		if !released {
			continue
		}
		referenced.Claim(master)
		j.settled[c.Hash] = true
		res.Originals++
	}
	return nil
}

// release moves one Ready clip's original (and the provenance sidecar beside it) to quarantine
// and rewrites the clip's sidecar without its path. It holds the sidecar lock from the read to the
// write, which the defect floor and a rewind share: neither puts back what this removed, and a
// rewind either holds the clip first, which the re-read here sees, or finds the original gone.
func (j *Job) release(ctx context.Context, c clipstore.Clip, acquisitionID, full string, referenced *identity.AssetRefs) (string, bool) {
	hash := c.Hash
	unlock := asset.LockSidecar(full)
	defer unlock()
	tags, ok := asset.ReadSidecarTags(full)
	if !ok || tags.MediaAssets == nil || tags.MediaAssets.SourceMaster.Released() {
		return "", false
	}
	if now, found, err := j.store.GetClip(ctx, hash); err != nil || !found || now.Held || !now.RemovedAt.IsZero() {
		return "", false
	}
	if err := j.sound(ctx, c, acquisitionID, *tags.MediaAssets); err != nil {
		j.warn("upkeep: a Ready clip keeps its original; the next pass looks again", "clip", hash, "reason", err)
		return "", false
	}
	master := tags.MediaAssets.SourceMaster.Path
	if referenced.Sole(master) {
		masterFull := filepath.Join(j.clipDir, filepath.FromSlash(master))
		// The media first: a crash after it leaves the provenance sidecar, which the clip's
		// sidecar still leads the next pass to.
		if j.report(hash, "a Ready clip's original", j.bin.Put([]string{masterFull})) ||
			j.report(hash, "a Ready clip's original", j.bin.Put([]string{tools.SidecarPathFor(masterFull)})) {
			return "", false
		}
	}
	tags.MediaAssets.SourceMaster.Path = ""
	if err := asset.WriteSidecarTags(full, tags, false); err != nil {
		j.warn("upkeep: a Ready clip's original was set aside but its sidecar could not be updated; the next pass tries again",
			"clip", hash, "err", err)
		return "", false
	}
	return master, true
}

// sound is nil when c's original is no longer the only way back to it: intake has consumed its
// acquisition (sync marks one in repair when a file stops matching it), and the file c airs is the
// one its sidecar records, byte for byte. That is the playback copy, or for a clip with no separate
// playback copy, the visible file, which holds the master's bytes.
//
// An acquisition with no artifact rows at all predates the artifact manifest: its intake finished
// long ago and nothing can mark it in repair, so the airing copy's check alone decides. One that
// has rows but none for this clip is a lookup that missed, and the original stays. A piece cut from a
// reel has none of its own, since the download delivered the reel, so its airing copy decides too.
func (j *Job) sound(ctx context.Context, c clipstore.Clip, acquisitionID string, m asset.Manifest) error {
	artifact, found, err := j.store.AcquisitionArtifactForClip(ctx, c.Path, c.Hash)
	switch {
	case err != nil:
		return err
	case !found && !c.IsSegment():
		recorded, err := j.store.AcquisitionHasArtifacts(ctx, acquisitionID)
		if err != nil {
			return err
		}
		if recorded {
			return errors.New("its acquisition has no record of this clip")
		}
	case found && artifact.State != acquisition.ArtifactConsumed:
		return fmt.Errorf("its acquisition is %s, not consumed", artifact.State)
	}
	airing := m.SourceMaster
	airing.Role, airing.Path = asset.RolePlayback, c.Path
	if m.Playback != nil {
		airing = m.Playback.Asset
	}
	if filepath.Clean(filepath.FromSlash(airing.Path)) != filepath.Clean(filepath.FromSlash(c.Path)) {
		return errors.New("its sidecar records a playback copy other than the file it airs")
	}
	return asset.ValidateFile(ctx, j.clipDir, airing, asset.RolePlayback, "")
}

// report logs each file of what that could not go to quarantine and reports whether any failed.
func (j *Job) report(hash, what string, failed map[string]error) bool {
	for f, err := range failed {
		j.warn("upkeep: a file could not be moved to quarantine; the next pass tries again",
			"clip", hash, "of", what, "file", f, "err", err)
		j.moveFailed = true
	}
	return len(failed) > 0
}

func (j *Job) warn(msg string, args ...any) {
	if j.log != nil {
		j.log.Warn(msg, args...)
	}
}
