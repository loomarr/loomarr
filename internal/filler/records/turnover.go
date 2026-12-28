package records

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

// ClipTurnover reads the clips on air that are worn or fresh (#5154). A worn one has been watched at
// least airings times and may be let go: Ready, fetched, its files kept. It counts by play_count, since
// filler_airings keeps only a clip's newest airings, less what the clip had aired before it was let go
// and came back. A fresh one has not taken a place in an ad set
// yet, nor aired enough to be worn; somebody may have added it by hand.
//
// ⚠ A clip is fresh only once the identity job has compared it with the others (MarkClipsCompared).
// Until then it may be another copy of an ad the library holds. The job would merge the two, and the
// worn ad it had let go would have been replaced by nothing. A fingerprint doesn't show it: the reel
// splitter stores one for each clip it checks a reel against, and the job stores them before it compares.
func (s *sqlStore) ClipTurnover(ctx context.Context, airings int) (clips.Turnover, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT c.hash, c.play_count - p.plays_before FROM clips c
		JOIN filler_clip_pipeline p ON p.clip_hash = c.hash
		WHERE c.removed_at = 0 AND p.disposition = ? AND p.files_deleted_at = 0
		  AND ((c.play_count - p.plays_before >= ? AND p.acquisition_id IS NOT NULL) OR (c.play_count - p.plays_before < ? AND p.fresh = ? AND p.compared = ?))`),
		string(pipelinestate.DispositionReady), airings, airings, true, true)
	if err != nil {
		return clips.Turnover{}, fmt.Errorf("list worn and fresh clips: %w", err)
	}
	defer func() { _ = rows.Close() }()
	t := clips.Turnover{Worn: map[string]bool{}, Fresh: map[string]bool{}}
	for rows.Next() {
		var hash string
		var plays int64
		if err := rows.Scan(&hash, &plays); err != nil {
			return clips.Turnover{}, fmt.Errorf("scan worn or fresh clip: %w", err)
		}
		if plays >= int64(airings) {
			t.Worn[hash] = true
		} else {
			t.Fresh[hash] = true
		}
	}
	if err := rows.Err(); err != nil {
		return clips.Turnover{}, fmt.Errorf("list worn and fresh clips: %w", err)
	}
	return t, nil
}

// CountUnplacedArrivals counts the downloads that arrived since then and took no place in an ad set, by
// the gap key they were recorded with (AcquisitionTarget.Gap): refused, waiting on a person, of a
// decade no set wanted, or one more of a category its set has enough of. One let go since counts too, and so does one on air
// until upkeep has settled it. A clip the pipeline still works on is on its way instead
// (ClipsOnTheWay), and a reel that is cut counts as its pieces.
//
// Two copies merged into one since then count as one such arrival, whichever of them came last: the
// library holds no more ads than before. It has the gap key of the copy that lost, and one that lost
// but was never a download of its own, as a piece of a reel, isn't counted.
func (s *sqlStore) CountUnplacedArrivals(ctx context.Context, since time.Time) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT gap, COUNT(*) FROM (
			SELECT `+clipGap+` AS gap
			FROM filler_clip_pipeline p JOIN clips c ON c.hash = p.clip_hash
			WHERE p.fresh = ? AND p.enrolled_at >= ? AND p.acquisition_id <> '' AND p.disposition IN (?, ?, ?, ?)
			UNION ALL
			SELECT MAX(a.gap) AS gap
			FROM filler_inferior_copies i JOIN filler_acquisition_artifacts a ON a.clip_hash = i.clip_hash
			WHERE i.decided_at >= ? GROUP BY i.clip_hash
		) unplaced GROUP BY gap`),
		true, epoch(since), string(pipelinestate.DispositionReady), string(pipelinestate.DispositionReview),
		string(pipelinestate.DispositionRejected), string(pipelinestate.DispositionDismissed), epoch(since))
	if err != nil {
		return nil, fmt.Errorf("count filler arrivals without a place: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var gap string
		var n int
		if err := rows.Scan(&gap, &n); err != nil {
			return nil, fmt.Errorf("scan filler arrivals without a place: %w", err)
		}
		out[gap] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count filler arrivals without a place: %w", err)
	}
	return out, nil
}

// SettleClips records that these clips have taken places in their ad sets that stood empty, so none
// of them is fresh and none lets a worn clip go.
func (s *sqlStore) SettleClips(ctx context.Context, hashes []string) error {
	return s.updatePipelineRows(ctx, "settle clips", hashes,
		`UPDATE filler_clip_pipeline SET fresh = ? WHERE clip_hash = ?`, false)
}

// MarkClipsCompared records that the identity job has compared these clips with the others and found
// each to be an ad of its own, so a fresh one may let a worn clip go. One marked already is left alone.
func (s *sqlStore) MarkClipsCompared(ctx context.Context, hashes []string) error {
	return s.updatePipelineRows(ctx, "mark clips compared", hashes,
		`UPDATE filler_clip_pipeline SET compared = ? WHERE clip_hash = ? AND compared = ?`, true, false)
}

// updatePipelineRows runs query for each clip in one transaction, with value, the clip's hash and then
// rest as its arguments. It goes by hash, the order a merge, a retire and MarkIdleClips lock rows in.
func (s *sqlStore) updatePipelineRows(ctx context.Context, what string, hashes []string, query string, value any, rest ...any) error {
	if len(hashes) == 0 {
		return nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin %s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, hash := range slices.Sorted(slices.Values(hashes)) {
		if _, err := tx.ExecContext(ctx, s.ph(query), append([]any{value, hash}, rest...)...); err != nil {
			return fmt.Errorf("%s: %s: %w", what, hash, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit %s: %w", what, err)
	}
	return nil
}

// RetireWornClip is RetireReadyClip for a clip that has aired enough and whose place in its ad set the
// clip fresh has taken (#5154). The same transaction settles fresh, so it lets no other clip go. With
// fresh off air or settled already nothing is written.
func (s *sqlStore) RetireWornClip(ctx context.Context, hash, fresh string, at time.Time) (bool, error) {
	if fresh == "" {
		return false, nil
	}
	return s.retireReadyClip(ctx, hash, fresh, at)
}
