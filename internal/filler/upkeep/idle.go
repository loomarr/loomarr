package upkeep

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/identity"
)

const (
	// IdleRest is how long a clip on air may fit no channel before it is let go (decision 4 of #3838).
	IdleRest = 7 * 24 * time.Hour
	// IdleGap is the longest the week runs on without a pass that found the clip idle. It is two days,
	// so a machine switched on once a day, at whatever hour, still gets through a week.
	IdleGap = 48 * time.Hour
)

// letGoOfUnneeded lets go of the clips on air the channels can do without: every one that has fitted
// no channel for IdleRest (#5135), and every one that is worn and whose place a fresh clip has taken
// (#5154). The mark of a clip that fits none is kept on its row, so the week runs through a restart,
// and it is cleared by the first look that finds a channel able to air the clip.
//
// Nothing is marked or let go when the channels cannot be read: a failed read is no evidence that a
// clip fits none. A clip in a coming break or on a Tunarr channel's list waits for a pass that finds it
// in none, and when the coming breaks or the lists cannot be read every clip waits. Without the
// channels or the breaks wired no clip can ever go, so no mark is kept to say it will.
func (j *Job) letGoOfUnneeded(ctx context.Context, res *Result) error {
	now := j.now().UTC()
	if err := j.countListed(ctx, now); err != nil {
		return err
	}
	if j.room.Standing == nil || j.room.InBreak == nil {
		_, err := j.store.MarkIdleClips(ctx, nil, now, IdleGap)
		return err
	}
	due, replaced, err := j.unneeded(ctx, now, res)
	if err != nil || len(due)+len(replaced) == 0 {
		return err
	}
	inBreak, err := j.room.InBreak(ctx)
	if err != nil {
		j.warn("upkeep: the clips in coming breaks could not be read, so no unused or worn clip is let go; the next pass tries again", "err", err)
		return err
	}
	var referenced *identity.AssetRefs
	if referenced, err = j.referencedAssets(ctx); err != nil {
		return err
	}
	// Assembling the breaks and reading the sidecars takes a while on a large library, long enough for
	// somebody to change a channel or correct a clip, so the channels are asked again last. A clip one
	// can air after all loses its mark here, and its week starts over like any other's. A worn clip whose
	// set needs it again is not in replaced.
	if due, replaced, err = j.unneeded(ctx, now, res); err != nil {
		return err
	}
	// The lists last of all: reconcile may have put one of these clips on a list while the rest was read.
	lists, err := j.readLists(ctx)
	if err != nil {
		return err
	}
	letGo := func(hash string, retire func() (bool, error), count *int, bytes *int64) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if inBreak[hash] || lists[hash] {
			return nil
		}
		retired, moved, err := j.takeOff(ctx, hash, &referenced, res, retire)
		if retired {
			*count++
			*bytes += moved
		}
		return err
	}
	for _, hash := range due {
		if err := letGo(hash, func() (bool, error) { return j.store.RetireReadyClip(ctx, hash, now) }, &res.Idle, &res.IdleBytes); err != nil {
			return err
		}
	}
	for _, r := range replaced {
		if err := letGo(r.Worn, func() (bool, error) { return j.store.RetireWornClip(ctx, r.Worn, r.Fresh, now) }, &res.Worn, &res.WornBytes); err != nil {
			return err
		}
	}
	return nil
}

// countListed adds the time since the last pass to the clips on Tunarr channels' lists (#5154). While
// Tunarr cannot be read nothing is added or cleared, and the first pass that reads it again adds the
// time in between, unless that is more than IdleGap.
func (j *Job) countListed(ctx context.Context, now time.Time) error {
	if j.room.Listed == nil || j.listsErr != nil {
		return nil
	}
	return j.store.MarkListedClips(ctx, slices.Collect(maps.Keys(j.lists)), now, IdleGap)
}

// readLists reads the clips on Tunarr channels' lists, any of which Tunarr may air next. The caller lets
// no clip go when that fails.
//
// ⚠ A list reconcile has assembled and not sent yet is not in the answer, so a clip on it can still go.
// Its files stay in quarantine for a day, and the next reconcile takes it off the list.
func (j *Job) readLists(ctx context.Context) (map[string]bool, error) {
	if j.room.Listed == nil {
		return nil, nil
	}
	lists, err := j.room.Listed(ctx)
	if err != nil && !j.loggedLists {
		j.loggedLists = true
		j.warn("upkeep: the filler lists in Tunarr could not be read, so no clip that may be on one is let go and the time clips spend on them is not counted; the next pass tries again", "err", err)
	}
	return lists, err
}

// unneeded asks how the channels stand toward the clips on air. It marks the clips that fit none and
// clears the rest, and records which fresh clips have filled an empty place. It returns the clips
// whose week is up, and the worn ones whose place is taken.
func (j *Job) unneeded(ctx context.Context, now time.Time, res *Result) (due []string, replaced []Replacement, err error) {
	standing, err := j.room.Standing(ctx)
	if err != nil {
		j.warn("upkeep: how the channels stand could not be read, so no unused or worn clip is let go; the next pass tries again", "err", err)
		return nil, nil, err
	}
	why := make(map[string]string, len(standing.Idle))
	for _, hash := range standing.Idle {
		why[hash] = standing.Why[hash]
	}
	idle, err := j.store.MarkIdleClips(ctx, why, now, IdleGap)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range idle {
		if now.Sub(c.Since) >= IdleRest {
			due = append(due, c.Hash)
		}
	}
	res.IdleWaiting = len(idle) - len(due)
	if err := j.store.SettleClips(ctx, standing.Placed); err != nil {
		return nil, nil, err
	}
	return due, standing.Replaced, nil
}
