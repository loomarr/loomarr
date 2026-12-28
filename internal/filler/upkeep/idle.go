package upkeep

import (
	"context"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/identity"
)

const (
	// IdleRest is how long a clip on air may fit no channel before it is let go (decision 4 of #3838).
	IdleRest = 7 * 24 * time.Hour
	// IdleGap is the longest the week runs on without a pass that found the clip idle. It is a day, so
	// a machine that is off every night still gets through a week.
	IdleGap = 24 * time.Hour
)

// letGoOfIdle marks which clips on air fit no channel, then lets go of every one that has fitted none
// for IdleRest (#5135). The mark is kept on the clip's row, so the week runs through a restart, and
// it is cleared by the first pass that finds a channel able to air the clip.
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
	standing, err := j.idleStanding(ctx)
	if err != nil {
		return err
	}
	why := make(map[string]string, len(standing.Idle))
	for _, hash := range standing.Idle {
		why[hash] = standing.Why[hash]
	}
	idle, err := j.store.MarkIdleClips(ctx, why, now, IdleGap)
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
	if referenced, err = j.referencedAssets(ctx); err != nil {
		return err
	}
	// Assembling the breaks and reading the sidecars takes a while on a large library, long enough for
	// somebody to change a channel or correct a clip, so the channels are asked again last.
	if standing, err = j.idleStanding(ctx); err != nil {
		return err
	}
	for _, c := range due {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if inBreak[c.Hash] || !slices.Contains(standing.Idle, c.Hash) {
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

// idleStanding reads how the channels stand toward the clips on air.
func (j *Job) idleStanding(ctx context.Context) (Standing, error) {
	standing, err := j.room.Standing(ctx)
	if err != nil {
		j.warn("upkeep: how the channels stand could not be read, so no unused clip is let go; the next pass tries again", "err", err)
	}
	return standing, err
}
