package records

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
)

// ClipTurnover reads the clips on air that are worn or fresh (#5154). A worn one has been watched at
// least airings times and may be let go: Ready, fetched, its files kept. It counts by play_count, since
// filler_airings keeps only a clip's newest airings. A fresh one has not taken a place in an ad set
// yet, nor aired enough to be worn; somebody may have added it by hand.
func (s *sqlStore) ClipTurnover(ctx context.Context, airings int) (clips.Turnover, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT c.hash, c.play_count, p.enrolled_at FROM clips c
		JOIN filler_clip_pipeline p ON p.clip_hash = c.hash
		WHERE c.removed_at = 0 AND p.disposition = ? AND p.files_deleted_at = 0
		  AND ((c.play_count >= ? AND p.acquisition_id IS NOT NULL) OR (c.play_count < ? AND p.fresh = ?))`),
		string(pipelinestate.DispositionReady), airings, airings, true)
	if err != nil {
		return clips.Turnover{}, fmt.Errorf("list worn and fresh clips: %w", err)
	}
	defer func() { _ = rows.Close() }()
	t := clips.Turnover{Worn: map[string]bool{}, Fresh: map[string]time.Time{}}
	for rows.Next() {
		var hash string
		var plays, enrolled int64
		if err := rows.Scan(&hash, &plays, &enrolled); err != nil {
			return clips.Turnover{}, fmt.Errorf("scan worn or fresh clip: %w", err)
		}
		if plays >= int64(airings) {
			t.Worn[hash] = true
		} else {
			t.Fresh[hash] = fromEpoch(enrolled)
		}
	}
	if err := rows.Err(); err != nil {
		return clips.Turnover{}, fmt.Errorf("list worn and fresh clips: %w", err)
	}
	return t, nil
}

// SettleClips records that these clips have taken places in their ad sets that stood empty, so none
// of them is fresh and none lets a worn clip go.
func (s *sqlStore) SettleClips(ctx context.Context, hashes []string) error {
	if len(hashes) == 0 {
		return nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin settle clips: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// By hash, the order every other writer of several rows locks them in.
	for _, hash := range slices.Sorted(slices.Values(hashes)) {
		if _, err := tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET fresh = ? WHERE clip_hash = ?`), false, hash); err != nil {
			return fmt.Errorf("settle clip %s: %w", hash, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit settle clips: %w", err)
	}
	return nil
}

// RetireWornClip is RetireReadyClip for a clip that has aired enough and whose place in its ad set the
// clip fresh has taken (#5154). The same transaction settles fresh, so it lets no other clip go. With
// fresh off air or settled already nothing is written.
func (s *sqlStore) RetireWornClip(ctx context.Context, hash, fresh string, at time.Time) (bool, error) {
	return s.retireReadyClip(ctx, hash, at, func(tx storedb.Tx) (bool, error) {
		return affectedOne(tx.ExecContext(ctx, s.ph(`UPDATE filler_clip_pipeline SET fresh = ?
			WHERE clip_hash = ? AND fresh = ? AND disposition = ? AND files_deleted_at = 0
			  AND EXISTS (SELECT 1 FROM clips c WHERE c.hash = filler_clip_pipeline.clip_hash AND c.removed_at = 0)`),
			false, fresh, true, string(pipelinestate.DispositionReady)))
	})
}
