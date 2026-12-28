package upkeep

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/filler/identity"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

const (
	// IdleRest is how long a clip on air may fit no channel before it is let go (decision 4 of #3838).
	IdleRest = 7 * 24 * time.Hour
	// IdleGap is the longest the week runs on without a pass that found the clip idle. It is two days,
	// so a machine switched on once a day, at whatever hour, still gets through a week.
	IdleGap = 48 * time.Hour
)

// letGoOfIdle marks which clips on air fit no channel, then lets go of every one that has fitted none
// for IdleRest (#5135). The mark is kept on the clip's row, so the week runs through a restart, and
// it is cleared by the first look that finds a channel able to air the clip.
//
// Nothing is marked or let go when the channels cannot be read: a failed read is no evidence that a
// clip fits none. A clip in a coming break waits for a pass that finds it in none, and when the
// coming breaks cannot be read every clip waits. Without either read wired no clip can ever go, so no
// mark is kept to say it will.
func (j *Job) letGoOfIdle(ctx context.Context, res *Result) error {
	now := j.now().UTC()
	if j.room.Standing == nil || j.room.InBreak == nil {
		_, err := j.store.MarkIdleClips(ctx, nil, now, IdleGap)
		return err
	}
	due, err := j.markIdle(ctx, now, res)
	if err != nil || len(due) == 0 {
		return err
	}
	inBreak, err := j.room.InBreak(ctx)
	if err != nil {
		j.warn("upkeep: the clips in coming breaks could not be read, so no unused clip is let go; the next pass tries again", "err", err)
		return err
	}
	var referenced *identity.AssetRefs
	if referenced, err = j.referencedAssets(ctx); err != nil {
		return err
	}
	// Assembling the breaks and reading the sidecars takes a while on a large library, long enough for
	// somebody to change a channel or correct a clip, so the channels are asked again last. A clip one
	// can air after all loses its mark here, and its week starts over like any other's.
	if due, err = j.markIdle(ctx, now, res); err != nil {
		return err
	}
	for _, c := range due {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if inBreak[c.Hash] {
			continue
		}
		retired, moved, err := j.takeOff(ctx, c.Hash, &referenced, res, func() (bool, error) {
			return j.store.RetireReadyClip(ctx, c.Hash, now)
		})
		if err != nil {
			return err
		}
		if retired {
			res.Idle++
			res.IdleBytes += moved
		}
	}
	return nil
}

// markIdle asks how the channels stand toward the clips on air, marks the clips that fit none and
// clears the rest, and returns the ones whose week is up.
func (j *Job) markIdle(ctx context.Context, now time.Time, res *Result) ([]pipelinestate.IdleClip, error) {
	standing, err := j.room.Standing(ctx)
	if err != nil {
		j.warn("upkeep: how the channels stand could not be read, so no unused clip is let go; the next pass tries again", "err", err)
		return nil, err
	}
	why := make(map[string]string, len(standing.Idle))
	for _, hash := range standing.Idle {
		why[hash] = standing.Why[hash]
	}
	idle, err := j.store.MarkIdleClips(ctx, why, now, IdleGap)
	if err != nil {
		return nil, err
	}
	due := idle[:0]
	for _, c := range idle {
		if now.Sub(c.Since) >= IdleRest {
			due = append(due, c)
		}
	}
	res.IdleWaiting = len(idle) - len(due)
	return due, nil
}
