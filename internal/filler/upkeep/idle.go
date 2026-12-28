package upkeep

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/filler/identity"
)

// IdleRest is how long a clip on air may fit no channel before it is let go (decision 4 of #3838).
const IdleRest = 7 * 24 * time.Hour

// letGoOfIdle marks which clips on air fit no channel, then lets go of every one that has fitted none
// for IdleRest (#5135). The mark is kept on the clip's row, so the week runs through a restart, and
// it is cleared by the first pass that finds a channel able to air the clip.
//
// Nothing is marked or let go when the channels cannot be read: a failed read is no evidence that a
// clip fits none. A clip in a coming break waits for a pass that finds it in none, and when the
// coming breaks cannot be read every clip waits.
func (j *Job) letGoOfIdle(ctx context.Context, res *Result) error {
	if j.room.Standing == nil || j.room.InBreak == nil {
		return nil
	}
	standing, err := j.room.Standing(ctx)
	if err != nil {
		j.warn("upkeep: how the channels stand could not be read, so no unused clip is let go; the next pass tries again", "err", err)
		return err
	}
	now := j.now().UTC()
	why := make(map[string]string, len(standing.Idle))
	for _, hash := range standing.Idle {
		why[hash] = standing.Why[hash]
	}
	idle, err := j.store.MarkIdleClips(ctx, why, now)
	if err != nil {
		return err
	}
	due := idle[:0]
	for _, c := range idle {
		if now.Sub(c.Since) >= IdleRest {
			due = append(due, c)
		}
	}
	res.IdleWaiting = len(idle) - len(due)
	if len(due) == 0 {
		return nil
	}
	inBreak, err := j.room.InBreak(ctx)
	if err != nil {
		j.warn("upkeep: the clips in coming breaks could not be read, so no unused clip is let go; the next pass tries again", "err", err)
		return err
	}
	var referenced *identity.AssetRefs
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
