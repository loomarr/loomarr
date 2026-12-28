package records

import (
	"context"
	"fmt"

	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

// WornClips is the clips on air the household has watched at least airings times and that may be let
// go (#5154): Ready, fetched, their files kept. It counts by play_count, since filler_airings keeps
// only a clip's newest airings.
func (s *sqlStore) WornClips(ctx context.Context, airings int) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT c.hash FROM clips c
		JOIN filler_clip_pipeline p ON p.clip_hash = c.hash
		WHERE c.play_count >= ? AND c.removed_at = 0
		  AND p.disposition = ? AND p.acquisition_id IS NOT NULL AND p.files_deleted_at = 0`),
		airings, string(pipelinestate.DispositionReady))
	if err != nil {
		return nil, fmt.Errorf("list worn clips: %w", err)
	}
	defer func() { _ = rows.Close() }()
	worn := map[string]bool{}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, fmt.Errorf("scan worn clip: %w", err)
		}
		worn[hash] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list worn clips: %w", err)
	}
	return worn, nil
}
