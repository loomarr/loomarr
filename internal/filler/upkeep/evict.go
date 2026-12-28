package upkeep

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/identity"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

// Standing is what the channels say about the clips on air, in the order they are let go
// (pod.Standing).
type Standing struct {
	// Idle is the clips that fit no channel, and the holiday clips past what their holiday needs.
	Idle []string
	// Why is the reason each idle clip has, by hash (pod.FitReason).
	Why map[string]string
	// Surplus is the clips some channel could air but no ad set or channel needs, most aired first.
	Surplus []string
	// Replaced is the surplus clips that are worn, each with the fresh clip that has its place, most
	// aired first.
	Replaced []Replacement
	// Placed is the fresh clips that have filled places that stood empty.
	Placed []string
}

// Replacement is a worn clip and the fresh one that has taken its place (pod.Replacement).
type Replacement struct{ Worn, Fresh string }

// Room is what a pass reads about clips on air: to let go of those no channel has been able to air
// for a week and those a fresh clip has replaced (idle.go), which needs Standing and InBreak, and to
// make room when a fetch was refused for library_limit (decision 13 of #3838), which needs all three.
// Without Standing and InBreak it still makes room from rejects and uncut reels.
type Room struct {
	// Shortfall is how many bytes the library budget is short of the room a refused reservation
	// asked for; 0 when none was refused or the budget has since made room.
	Shortfall func(ctx context.Context) (int64, error)
	// Standing reads how the channels stand toward the clips on air.
	Standing func(ctx context.Context) (Standing, error)
	// InBreak is the clips in a break inside the guide window: assembled for a channel's coming
	// breaks, or airing now. They are never evicted.
	InBreak func(ctx context.Context) (map[string]bool, error)
	// Listed is the clips on a Tunarr channel's filler list, held ones included. Their time there wears
	// them out (#5154), and Tunarr may pick any of them for its next break, so none is let go. Nil means
	// there are none.
	Listed func(ctx context.Context) (map[string]bool, error)
}

// held is how many bytes wait in quarantine, 0 when they cannot be measured.
func (j *Job) held() int64 {
	n, err := j.bin.Held()
	if err != nil {
		j.warn("upkeep: the quarantine could not be measured", "err", err)
		return 0
	}
	return n
}

// finishEvictions sets aside the files of clips on air that an earlier pass evicted and a crash
// left in place. The evict commits before any file moves, so what is left is only bytes.
func (j *Job) finishEvictions(ctx context.Context, res *Result) error {
	rows, err := j.store.ListClipPipelines(ctx, pipelinestate.PipelineFilter{
		Dispositions: []pipelinestate.Disposition{pipelinestate.DispositionReady},
	})
	if err != nil {
		return err
	}
	var referenced *identity.AssetRefs
	for _, row := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !row.OwesFileMove() {
			continue
		}
		if _, err := j.setAside(ctx, row.ClipHash, &referenced, res); err != nil {
			return err
		}
	}
	return nil
}

// makeRoom frees the room a refused fetch asked for, in this order, and stops at the first that is
// enough:
//
//  1. leftover download staging, which every pass has already cleaned before this runs;
//  2. fetched rejects, oldest first, without waiting out their week;
//  3. fetched reels this process gave up on splitting, the longest given up on first (#5126);
//  4. clips that fit no channel, without waiting out their week;
//  5. surplus beyond what the ad sets and their channels need, most aired first.
//
// A clip an ad set or a channel needs, a clip in a break inside the guide window or on a Tunarr
// channel's list, a hand-added clip and a pinned clip are never evicted. What a pass sets aside stays
// in quarantine for a day and counts against the budget until then, so the room it asked for is the
// shortfall less what quarantine already holds or was emptied of this pass: asking again every hour
// would otherwise evict a second time for the same refusal.
func (j *Job) makeRoom(ctx context.Context, res *Result, emptied int64) error {
	if j.room.Shortfall == nil {
		return nil
	}
	short, err := j.room.Shortfall(ctx)
	if err != nil {
		j.warn("upkeep: what the library is short of could not be read, so nothing is evicted for room; the next pass tries again", "err", err)
		return err
	}
	if short <= 0 {
		return nil
	}
	held, err := j.bin.Held()
	if err != nil {
		j.warn("upkeep: the quarantine could not be measured, so nothing is evicted for room; the next pass tries again", "err", err)
		return err
	}
	need := short - held - emptied
	if need <= 0 {
		return nil
	}
	var referenced *identity.AssetRefs
	evicted := func(moved int64) {
		need -= moved
		res.Evicted++
		res.EvictedBytes += moved
	}

	rejects, err := j.oldestFirst(ctx, pipelinestate.DispositionRejected)
	if err != nil {
		return err
	}
	// The lists after the rejects: a clip listed since the pass began may have been rejected since, and
	// one that is rejected already joins no list.
	lists, listsErr := j.readLists(ctx)
	now := j.now().UTC()
	rejectsWait := false
	for _, row := range rejects {
		if need <= 0 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if row.AcquisitionID == "" || !row.FilesDeletedAt.IsZero() {
			continue
		}
		if listsErr != nil {
			rejectsWait = true
			break
		}
		if lists[row.ClipHash] {
			continue
		}
		retired, moved, err := j.letGo(ctx, row, now, &referenced, res)
		if err != nil {
			return err
		}
		if !retired {
			continue
		}
		res.LetGo++
		evicted(moved)
	}
	if need <= 0 {
		return nil
	}

	evict := func(hash string, retire func() (bool, error)) error {
		retired, moved, err := j.takeOff(ctx, hash, &referenced, res, retire)
		if err != nil || !retired {
			return err
		}
		evicted(moved)
		return nil
	}

	finished, err := j.oldestFirst(ctx, pipelinestate.DispositionComplete)
	if err != nil {
		return err
	}
	for _, row := range finished {
		if need <= 0 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// One given up on before this process started is still owed the retry each start gives it.
		if !row.SplitGaveUp() || !row.UpdatedAt.After(j.started) {
			continue
		}
		if err := evict(row.ClipHash, func() (bool, error) {
			return j.store.RetireUncutReel(ctx, row.ClipHash, row.UpdatedAt, now)
		}); err != nil {
			return err
		}
	}
	if need <= 0 {
		return nil
	}
	if rejectsWait {
		return listsErr // the next pass may still have rejects to take, so nothing on air goes before them
	}
	if j.room.Standing == nil || j.room.InBreak == nil {
		res.StillShort = need
		return nil
	}

	// The breaks and the sidecars first: they are the slow reads, and a channel changed meanwhile then
	// still counts.
	inBreak, err := j.room.InBreak(ctx)
	if err != nil {
		j.warn("upkeep: the clips in coming breaks could not be read, so no clip on air is evicted; the next pass tries again", "err", err)
		return err
	}
	if referenced == nil {
		if referenced, err = j.referencedAssets(ctx); err != nil {
			return err
		}
	}
	standing, err := j.room.Standing(ctx)
	if err != nil {
		j.warn("upkeep: how the channels stand could not be read, so no clip on air is evicted; the next pass tries again", "err", err)
		return err
	}
	// The lists last of all, as in letGoOfUnneeded.
	if lists, err = j.readLists(ctx); err != nil {
		return err
	}
	for _, hash := range slices.Concat(standing.Idle, standing.Surplus) {
		if need <= 0 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if inBreak[hash] || lists[hash] {
			continue
		}
		if err := evict(hash, func() (bool, error) { return j.store.RetireReadyClip(ctx, hash, now) }); err != nil {
			return err
		}
	}
	res.StillShort = max(need, 0)
	return nil
}

// takeOff retires a clip and sets its files aside, reporting whether it retired the clip and how many
// bytes went. A clip is lost the moment it is retired, off the air or with its cut list gone, so one
// whose files would then stay where they are is kept. referenced is read once and shared across calls.
func (j *Job) takeOff(ctx context.Context, hash string, referenced **identity.AssetRefs, res *Result,
	retire func() (bool, error)) (retired bool, moved int64, err error) {
	// Quarantine that refused one file, a clip's let go earlier included, will refuse the next, and
	// each clip tried would be lost and free nothing.
	if j.moveFailed {
		return false, 0, errors.New("let go of clips: quarantine is not taking files, so no more are let go")
	}
	if *referenced == nil {
		refs, err := j.referencedAssets(ctx)
		if err != nil {
			return false, 0, err
		}
		*referenced = refs
	}
	if !j.movable(ctx, hash, *referenced) {
		return false, 0, nil
	}
	if retired, err := retire(); err != nil || !retired {
		return false, 0, err
	}
	moved, err = j.setAside(ctx, hash, referenced, res)
	return true, moved, err
}

// oldestFirst lists the pipeline rows in one state, the longest unchanged first.
func (j *Job) oldestFirst(ctx context.Context, d pipelinestate.Disposition) ([]pipelinestate.ClipPipeline, error) {
	rows, err := j.store.ListClipPipelines(ctx, pipelinestate.PipelineFilter{Dispositions: []pipelinestate.Disposition{d}})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b pipelinestate.ClipPipeline) int {
		if c := a.UpdatedAt.Compare(b.UpdatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ClipHash, b.ClipHash)
	})
	return rows, nil
}

// movable reports whether quarantine could account for all of a clip's files: its sidecar can be
// read, and when it names an original or evidence copy, so can every other clip's.
func (j *Job) movable(ctx context.Context, hash string, referenced *identity.AssetRefs) bool {
	clip, found, err := j.store.GetClip(ctx, hash)
	if err != nil || !found {
		return false
	}
	full, err := cliplibrary.ClipPath(j.clipDir, clip.Path, filepath.Ext(clip.Path))
	if err != nil {
		return false
	}
	tags, state := asset.ReadSidecarTagsState(full)
	if state == asset.SidecarInvalid {
		return false
	}
	shares := tags.MediaAssets != nil &&
		(tags.MediaAssets.SourceMaster.Path != "" || asset.DerivativePath(tags.MediaAssets.Evidence) != "")
	return !shares || len(referenced.Unreadable()) == 0
}
