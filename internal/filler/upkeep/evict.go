package upkeep

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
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
// make room when a fetch was refused for library_limit or stopped at the catalog limit (decision 13 of
// #3838), which needs all three. Without Standing and InBreak it still makes room from rejects and uncut
// reels.
type Room struct {
	// Shortfall is how many bytes the library budget is short of the room refused work asked for; zero
	// when none was refused or the budget has since made room.
	Shortfall func(ctx context.Context) (Shortfall, error)
	// Places is what fetching waits for in a catalog at its limit (#5152). Nil means there is no limit.
	Places func(ctx context.Context) (acquisition.Places, error)
	// PlacesMissing is told how many of those places too few clips may go for, by each pass that was asked
	// for some and could tell.
	PlacesMissing func(n int)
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

// Shortfall is the bytes a library budget is short of.
type Shortfall struct {
	// Bytes is all of them, which rejects and reels may go for.
	Bytes int64
	// OnAir is as many of them as clips on air may go for. It is less than Bytes while fetching rests, as
	// most of what it brings fits no ad set (#5172).
	OnAir int64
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

// makeRoom frees the disk a refused fetch asked for and the places in the catalog a stopped one waits
// for, in this order, and stops at the first that is enough:
//
//  1. leftover download staging, which every pass has already cleaned before this runs;
//  2. fetched rejects, oldest first, without waiting out their week;
//  3. fetched reels this process gave up on splitting, the longest given up on first (#5126);
//  4. clips that fit no channel, without waiting out their week;
//  5. surplus beyond what the ad sets and their channels need, most aired first.
//
// Only the last two make a place: a rejected clip and a reel don't count toward the catalog limit. They
// go for no room fetching waits for while it rests (Shortfall.OnAir), and what is still short is then
// what other work lacks.
//
// A clip an ad set or a channel needs, a clip in a break inside the guide window or on a Tunarr
// channel's list, a hand-added clip and a pinned clip are never evicted. What a pass sets aside stays
// in quarantine for a day and counts against the budget until then, so the room it asked for is the
// shortfall less what quarantine already holds or was emptied of this pass: asking again every hour
// would otherwise evict a second time for the same refusal. The files of a copy off the catalog for less
// than a day are on their way out too (copies.go).
func (j *Job) makeRoom(ctx context.Context, res *Result, emptied int64) error {
	if j.room.Shortfall == nil {
		return nil
	}
	short, err := j.room.Shortfall(ctx)
	if err != nil {
		j.warn("upkeep: what the library is short of could not be read, so nothing is evicted for room; the next pass tries again", "err", err)
		return err
	}
	places, err := j.placesWanted(ctx)
	if err != nil {
		return err
	}
	var need int64 // what clips on air may go for
	var referenced *identity.AssetRefs
	if short.Bytes > 0 {
		held, err := j.bin.Held()
		if err != nil {
			j.warn("upkeep: the quarantine could not be measured, so nothing is evicted for room; the next pass tries again", "err", err)
			return err
		}
		resting, err := j.restingCopies(ctx)
		if err != nil {
			j.warn("upkeep: the copies on their way out could not be measured, so nothing is evicted for room; the next pass tries again", "err", err)
			return err
		}
		held += resting
		all := max(short.Bytes-held-emptied, 0)
		left := all
		if all > 0 {
			if left, err = j.evictOffAir(ctx, res, all, &referenced); err != nil {
				return err
			}
		}
		need = max(short.OnAir-held-emptied-(all-left), 0)
	}
	missing := 0
	if need > 0 || places.Leave > 0 {
		if need, missing, err = j.evictOnAir(ctx, res, need, places, &referenced); err != nil {
			return err
		}
	}
	res.StillShort, res.PlacesMissing = need, missing
	if places.Leave > 0 && j.room.PlacesMissing != nil {
		j.room.PlacesMissing(missing)
	}
	return nil
}

// placesWanted is the places in a full catalog that fetching waits for.
func (j *Job) placesWanted(ctx context.Context) (acquisition.Places, error) {
	if j.room.Places == nil {
		return acquisition.Places{}, nil
	}
	places, err := j.room.Places(ctx)
	if err != nil {
		j.warn("upkeep: how full the catalog is could not be read, so nothing is evicted for room; the next pass tries again", "err", err)
	}
	return places, err
}

// evictOffAir frees need bytes from the rejects and then the uncut reels, and returns the bytes still
// needed.
func (j *Job) evictOffAir(ctx context.Context, res *Result, need int64, referenced **identity.AssetRefs) (int64, error) {
	evicted := func(moved int64) {
		need -= moved
		res.Evicted++
		res.EvictedBytes += moved
	}
	rejects, err := j.oldestFirst(ctx, pipelinestate.DispositionRejected)
	if err != nil {
		return need, err
	}
	// The lists after the rejects: a clip listed since the pass began may have been rejected since, and
	// one that is rejected already joins no list.
	lists, listsErr := j.readLists(ctx)
	now := j.now().UTC()
	rejectsWait := false
	for _, row := range rejects {
		if need <= 0 {
			return 0, nil
		}
		if ctx.Err() != nil {
			return need, ctx.Err()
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
		retired, moved, err := j.letGo(ctx, row, now, referenced, res)
		if err != nil {
			return need, err
		}
		if !retired {
			continue
		}
		res.LetGo++
		evicted(moved)
	}
	if need <= 0 {
		return 0, nil
	}

	finished, err := j.oldestFirst(ctx, pipelinestate.DispositionComplete)
	if err != nil {
		return need, err
	}
	for _, row := range finished {
		if need <= 0 {
			return 0, nil
		}
		if ctx.Err() != nil {
			return need, ctx.Err()
		}
		// One given up on before this process started is still owed the retry each start gives it.
		if !row.SplitGaveUp() || !row.UpdatedAt.After(j.started) {
			continue
		}
		retired, moved, err := j.takeOff(ctx, row.ClipHash, referenced, res, func() (bool, error) {
			return j.store.RetireUncutReel(ctx, row.ClipHash, row.UpdatedAt, now)
		})
		if err != nil {
			return need, err
		}
		if retired {
			evicted(moved)
		}
	}
	if need > 0 && rejectsWait {
		return need, listsErr // the next pass may still have rejects to take, so nothing on air goes before them
	}
	return max(need, 0), nil
}

// evictOnAir lets go of clips on air until need bytes and the places are free: those that fit no
// channel, then the surplus. It returns the bytes still needed, and how many places too few clips may go
// for.
//
// None goes for the places when all that may would only bring the catalog back to its limit: fetching
// would still be stopped, and they would be lost for nothing. None does while the places rest either, but
// whether enough could go is still told.
func (j *Job) evictOnAir(ctx context.Context, res *Result, need int64, places acquisition.Places, referenced **identity.AssetRefs) (short int64, missing int, err error) {
	if j.room.Standing == nil || j.room.InBreak == nil {
		return need, places.Leave, nil
	}
	fetched, err := j.fetchedOnAir(ctx)
	if err != nil {
		return need, 0, err
	}

	// The breaks and the sidecars first: they are the slow reads, and a channel changed meanwhile then
	// still counts.
	inBreak, err := j.room.InBreak(ctx)
	if err != nil {
		j.warn("upkeep: the clips in coming breaks could not be read, so no clip on air is evicted; the next pass tries again", "err", err)
		return need, 0, err
	}
	if *referenced == nil {
		if *referenced, err = j.referencedAssets(ctx); err != nil {
			return need, 0, err
		}
	}
	standing, err := j.room.Standing(ctx)
	if err != nil {
		j.warn("upkeep: how the channels stand could not be read, so no clip on air is evicted; the next pass tries again", "err", err)
		return need, 0, err
	}
	// The lists last of all, as in letGoOfUnneeded.
	lists, err := j.readLists(ctx)
	if err != nil {
		return need, 0, err
	}
	// A clip only a detached channel pins is counted here, and stays: RetireReadyClip refuses it.
	mayGo := slices.DeleteFunc(slices.Concat(standing.Idle, standing.Surplus), func(hash string) bool {
		return !fetched[hash] || inBreak[hash] || lists[hash]
	})
	leave, able := places.Leave, 0
	for _, hash := range mayGo {
		if able == places.Leave {
			break
		}
		if j.movable(ctx, hash, *referenced) {
			able++
		}
	}
	switch {
	case able <= places.Over:
		leave, missing = 0, places.Leave
	case places.Rest:
		leave, missing = 0, places.Leave-able
	}
	now := j.now().UTC()
	for _, hash := range mayGo {
		if need <= 0 && leave <= 0 {
			break
		}
		if ctx.Err() != nil {
			return need, 0, ctx.Err()
		}
		retired, moved, err := j.takeOff(ctx, hash, referenced, res, func() (bool, error) {
			return j.store.RetireReadyClip(ctx, hash, now)
		})
		if err != nil {
			return need, 0, err
		}
		if retired {
			need, leave = need-moved, leave-1
			res.Evicted++
			res.EvictedBytes += moved
		}
	}
	return max(need, 0), max(missing, leave), nil
}

// fetchedOnAir is the clips on air that Loomarr fetched, by hash: one added by hand is never let go.
func (j *Job) fetchedOnAir(ctx context.Context) (map[string]bool, error) {
	rows, err := j.store.ListClipPipelines(ctx, pipelinestate.PipelineFilter{
		Dispositions: []pipelinestate.Disposition{pipelinestate.DispositionReady},
	})
	if err != nil {
		return nil, err
	}
	fetched := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.AcquisitionID != "" && row.FilesDeletedAt.IsZero() {
			fetched[row.ClipHash] = true
		}
	}
	return fetched, nil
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
