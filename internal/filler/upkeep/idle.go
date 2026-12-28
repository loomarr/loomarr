package upkeep

import (
	"context"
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
// no channel for IdleRest (#5135), and every one that has aired enough and whose place a fresh clip has
// taken (#5154). The mark of a clip that fits none is kept on its row, so the week runs through a
// restart, and it is cleared by the first look that finds a channel able to air the clip.
//
// Nothing is marked or let go when the channels cannot be read: a failed read is no evidence that a
// clip fits none. A clip in a coming break waits for a pass that finds it in none, and when the
// coming breaks cannot be read every clip waits. Without either read wired no clip can ever go, so no
// mark is kept to say it will.
func (j *Job) letGoOfUnneeded(ctx context.Context, res *Result) error {
	now := j.now().UTC()
	if j.room.Standing == nil || j.room.InBreak == nil {
		_, err := j.store.MarkIdleClips(ctx, nil, now, IdleGap)
		return err
	}
	due, worn, err := j.unneeded(ctx, now, res)
	if err != nil || len(due)+len(worn) == 0 {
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
	// set needs it again is no longer in worn.
	if due, worn, err = j.unneeded(ctx, now, res); err != nil {
		return err
	}
	letGo := func(hashes []string, count *int, bytes *int64) error {
		for _, hash := range hashes {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if inBreak[hash] {
				continue
			}
			retired, moved, err := j.takeOff(ctx, hash, &referenced, res, func() (bool, error) {
				return j.store.RetireReadyClip(ctx, hash, now)
			})
			if err != nil {
				return err
			}
			if retired {
				*count++
				*bytes += moved
			}
		}
		return nil
	}
	if err := letGo(due, &res.Idle, &res.IdleBytes); err != nil {
		return err
	}
	return letGo(worn, &res.Worn, &res.WornBytes)
}

// unneeded asks how the channels stand toward the clips on air, marks the clips that fit none and
// clears the rest. It returns the ones whose week is up, and the worn ones whose place is taken.
func (j *Job) unneeded(ctx context.Context, now time.Time, res *Result) (due, worn []string, err error) {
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
	return due, standing.Worn, nil
}
