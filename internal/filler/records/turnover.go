package records

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

// ClipTurnover reads the clips on air that are worn or fresh (#5154). A worn one has had all of wear and
// may be let go: Ready, fetched, its files kept. Its airings are counted by play_count, since
// filler_airings keeps only a clip's newest ones, less what the clip had aired before it was let go
// and came back. A fresh one has not taken a place in an ad set yet, nor is it worn; somebody may have
// added it by hand.
//
// ⚠ A clip is fresh only once the identity job has compared it with the others (MarkClipsCompared).
// Until then it may be another copy of an ad the library holds. The job would merge the two, and the
// worn ad it had let go would have been replaced by nothing. A fingerprint doesn't show it: the reel
// splitter stores one for each clip it checks a reel against, and the job stores them before it compares.
func (s *sqlStore) ClipTurnover(ctx context.Context, wear clips.Wear) (clips.Turnover, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT c.hash, c.play_count - p.plays_before, p.listed_seconds,
		  p.acquisition_id IS NOT NULL, p.fresh AND p.compared FROM clips c
		JOIN filler_clip_pipeline p ON p.clip_hash = c.hash
		WHERE c.removed_at = 0 AND p.disposition = ? AND p.files_deleted_at = 0`),
		string(pipelinestate.DispositionReady))
	if err != nil {
		return clips.Turnover{}, fmt.Errorf("list worn and fresh clips: %w", err)
	}
	defer func() { _ = rows.Close() }()
	t := clips.Turnover{Worn: map[string]bool{}, Fresh: map[string]bool{}}
	for rows.Next() {
		var hash string
		var plays, listed int64
		var fetched, fresh bool
		if err := rows.Scan(&hash, &plays, &listed, &fetched, &fresh); err != nil {
			return clips.Turnover{}, fmt.Errorf("scan worn or fresh clip: %w", err)
		}
		switch out := wear.Out(plays, time.Duration(listed)*time.Second); {
		case out && fetched:
			t.Worn[hash] = true
		case !out && fresh:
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
	return s.countByGap(ctx, `SELECT gap, COUNT(*) FROM (
			SELECT `+clipGap+` AS gap
			FROM filler_clip_pipeline p JOIN clips c ON c.hash = p.clip_hash
			WHERE p.fresh = ? AND p.enrolled_at >= ? AND p.acquisition_id <> '' AND p.disposition IN (?, ?, ?, ?)
			UNION ALL
			SELECT MAX(a.gap) AS gap
			FROM filler_inferior_copies i JOIN filler_acquisition_artifacts a ON a.clip_hash = i.clip_hash
			WHERE i.decided_at >= ? GROUP BY i.clip_hash
		) unplaced GROUP BY gap`,
		true, epoch(since), string(pipelinestate.DispositionReady), string(pipelinestate.DispositionReview),
		string(pipelinestate.DispositionRejected), string(pipelinestate.DispositionDismissed), epoch(since))
}

// CountKeptArrivals counts the downloads that arrived since then and that the catalog took in, by the gap
// key they were recorded with: placed took a place in an ad set, and spare took none, or none until upkeep
// has settled it. One let go since still counts. One that was refused or merged away counts as neither: it
// left the catalog as it came, so what made way for it makes way for the next. Nor does a reel, which is
// not in the catalog; the pieces cut from it are.
func (s *sqlStore) CountKeptArrivals(ctx context.Context, since time.Time) (placed, spare map[string]int, err error) {
	kept := func(fresh bool) (map[string]int, error) {
		return s.countByGap(ctx, `SELECT gap, COUNT(*) FROM (
				SELECT `+clipGap+` AS gap
				FROM filler_clip_pipeline p JOIN clips c ON c.hash = p.clip_hash
				WHERE p.fresh = ? AND p.enrolled_at >= ? AND p.acquisition_id <> '' AND p.disposition IN (?, ?)
				  AND c.is_composite = false
			) kept GROUP BY gap`,
			fresh, epoch(since), string(pipelinestate.DispositionReady), string(pipelinestate.DispositionReview))
	}
	if placed, err = kept(false); err != nil {
		return nil, nil, err
	}
	if spare, err = kept(true); err != nil {
		return nil, nil, err
	}
	return placed, spare, nil
}

// countByGap reads the counts a query gives for each gap key.
func (s *sqlStore) countByGap(ctx context.Context, query string, args ...any) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(query), args...)
	if err != nil {
		return nil, fmt.Errorf("count filler arrivals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var gap string
		var n int
		if err := rows.Scan(&gap, &n); err != nil {
			return nil, fmt.Errorf("scan filler arrivals: %w", err)
		}
		out[gap] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count filler arrivals: %w", err)
	}
	return out, nil
}

// MarkListedClips records that these clips are on a Tunarr channel's filler list at that time, and that
// no others are. Loomarr sees no airings there, so the time on a list is what wears an ad out (#5154).
// Each clip gains the time since the last mark that found it on one. Marks more than gap apart add
// nothing, nor does one from before the last: nobody looked in between, or the clock was moved. A clip
// that leaves the lists keeps its time.
func (s *sqlStore) MarkListedClips(ctx context.Context, hashes []string, at time.Time, gap time.Duration) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin mark listed clips: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	listed := map[string]bool{}
	rows, err := tx.QueryContext(ctx, s.ph(`SELECT clip_hash FROM filler_clip_pipeline WHERE listed_seen > 0 AND files_deleted_at = 0`))
	if err != nil {
		return fmt.Errorf("read listed clips: %w", err)
	}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan listed clip: %w", err)
		}
		listed[hash] = false
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("read listed clips: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close listed clips: %w", err)
	}
	for _, hash := range hashes {
		listed[hash] = true
	}
	// By hash, the order updatePipelineRows locks rows in. The time is worked out in the statement, from
	// the row as it is once locked, so two passes that overlap don't both add the same hour.
	now := epoch(at)
	for _, hash := range slices.Sorted(maps.Keys(listed)) {
		query, args := `UPDATE filler_clip_pipeline SET listed_seen = 0 WHERE clip_hash = ?`, []any{hash}
		if listed[hash] {
			query = `UPDATE filler_clip_pipeline SET listed_seconds = listed_seconds +
				CASE WHEN listed_seen BETWEEN ? AND ? THEN ? - listed_seen ELSE 0 END,
				listed_seen = ? WHERE clip_hash = ?`
			args = []any{now - int64(gap/time.Second), now, now, now, hash}
		}
		if _, err := tx.ExecContext(ctx, s.ph(query), args...); err != nil {
			return fmt.Errorf("mark clip %s listed: %w", hash, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit mark listed clips: %w", err)
	}
	return nil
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

// RetireWornClip is RetireReadyClip for a worn clip whose place in its ad set the clip fresh has taken
// (#5154). The same transaction settles fresh, so it lets no other clip go. With
// fresh off air or settled already nothing is written.
func (s *sqlStore) RetireWornClip(ctx context.Context, hash, fresh string, at time.Time) (bool, error) {
	if fresh == "" {
		return false, nil
	}
	return s.retireReadyClip(ctx, hash, fresh, at)
}
