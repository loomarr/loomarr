package records

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
)

// MarkIdleClips records which clips on air fit no channel (#5135, decision 4 of #3838) and returns
// every clip so marked, the longest idle first. why is the reason for each clip that fits none, by
// hash. A clip keeps the time it was first marked while it stays idle; one that is not in why is
// cleared, so its week starts over if it falls idle again. The week also starts over when the last
// mark is more than gap ago, or later than at: nobody looked in between, or the clock was moved, and
// neither is evidence that the clip was idle all along.
//
// Only a clip that may be let go is marked: Ready, fetched, its files kept, and pinned by no
// channel. One that stops being any of those is cleared as well.
func (s *sqlStore) MarkIdleClips(ctx context.Context, why map[string]string, at time.Time, gap time.Duration) ([]pipelinestate.IdleClip, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin mark idle clips: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// The pipeline rows are locked before the channels PinnedClips locks, in the order every retire
	// and re-key takes them.
	rows, err := tx.QueryContext(ctx, s.ph(storedb.LockRows(s.dialect, `SELECT clip_hash, idle_since, idle_seen, idle_reason,
		CASE WHEN disposition = ? AND acquisition_id IS NOT NULL THEN 1 ELSE 0 END
		FROM filler_clip_pipeline
		WHERE files_deleted_at = 0 AND (idle_since > 0 OR (disposition = ? AND acquisition_id IS NOT NULL))
		ORDER BY clip_hash`)),
		string(pipelinestate.DispositionReady), string(pipelinestate.DispositionReady))
	if err != nil {
		return nil, fmt.Errorf("read clips to mark idle: %w", err)
	}
	type current struct {
		pipelinestate.IdleClip
		seen     time.Time
		eligible bool
	}
	var clips []current
	for rows.Next() {
		var c current
		var since, seen int64
		var eligible int
		if err := rows.Scan(&c.Hash, &since, &seen, &c.Reason, &eligible); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan clip to mark idle: %w", err)
		}
		c.Since, c.seen, c.eligible = fromEpoch(since), fromEpoch(seen), eligible != 0
		clips = append(clips, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("read clips to mark idle: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close clips to mark idle: %w", err)
	}
	pinned, err := s.db.Clips(tx).PinnedClips(ctx)
	if err != nil {
		return nil, fmt.Errorf("mark idle clips: %w", err)
	}

	var idle []pipelinestate.IdleClip
	for _, c := range clips {
		want := pipelinestate.IdleClip{Hash: c.Hash}
		_, isPinned := pinned[c.Hash]
		if reason, ok := why[c.Hash]; ok && c.eligible && !isPinned {
			want.Reason, want.Since = reason, c.Since
			if since := at.Sub(c.seen); want.Since.IsZero() || since < 0 || since > gap {
				want.Since = at
			}
			idle = append(idle, want)
		}
		if want == c.IdleClip {
			continue
		}
		if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET idle_since = ?, idle_reason = ?, idle_seen = 0 WHERE clip_hash = ?`),
			epoch(want.Since), want.Reason, c.Hash); err != nil {
			return nil, fmt.Errorf("mark clip %s idle: %w", c.Hash, err)
		}
	}
	if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET idle_seen = ?
		WHERE idle_since > 0 AND files_deleted_at = 0`), epoch(at)); err != nil {
		return nil, fmt.Errorf("mark idle clips seen: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit mark idle clips: %w", err)
	}
	slices.SortFunc(idle, func(a, b pipelinestate.IdleClip) int {
		if c := a.Since.Compare(b.Since); c != 0 {
			return c
		}
		return strings.Compare(a.Hash, b.Hash)
	})
	return idle, nil
}

// CountIdleClips is how many clips wait out their week before they are let go, by reason, the
// commonest first (decision 20 of #3838).
func (s *sqlStore) CountIdleClips(ctx context.Context) ([]pipelinestate.IdleCount, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT idle_reason, COUNT(*) FROM filler_clip_pipeline
		WHERE idle_since > 0 AND files_deleted_at = 0 AND disposition = ?
		GROUP BY idle_reason ORDER BY COUNT(*) DESC, idle_reason`), string(pipelinestate.DispositionReady))
	if err != nil {
		return nil, fmt.Errorf("count idle clips: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []pipelinestate.IdleCount
	for rows.Next() {
		var c pipelinestate.IdleCount
		if err := rows.Scan(&c.Reason, &c.Clips); err != nil {
			return nil, fmt.Errorf("scan idle clip count: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count idle clips: %w", err)
	}
	return out, nil
}
