package clipstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/media/defects"
)

// InferiorCopy is one copy of an ad that lost to a better copy of the same creative (#2033).
type InferiorCopy struct {
	// ClipHash is the losing copy's catalog identity.
	ClipHash string
	// SourceHash is the sparse identity of the bytes the copy was admitted from, so the same file
	// offered again is skipped at intake. Equal to ClipHash when nothing re-encoded it.
	SourceHash   string
	SurvivorHash string
	DecidedAt    time.Time
}

// ErrInferiorCopyMismatch refuses a merge that would not fold one live clip into another.
var ErrInferiorCopyMismatch = errors.New("store: inferior copy must name two different existing clips")

// MergeInferiorCopy folds a losing copy into the surviving copy of the same ad in one transaction:
// the survivor takes the loser's play count and household rotation history, its variant links,
// any copies that had lost to it, a name a person curated on it, and its channel pins and exclusions,
// and its week without a channel starts over. It stays fresh only if both copies were. The loser's catalog row and derived rows are deleted and
// it is remembered as an inferior copy. Sync then never catalogues its files again, and upkeep sets them
// aside (ListRetiredCopies).
func (s *Store) MergeInferiorCopy(ctx context.Context, c InferiorCopy) error {
	if c.ClipHash == "" || c.SurvivorHash == "" || c.SourceHash == "" || c.ClipHash == c.SurvivorHash {
		return ErrInferiorCopyMismatch
	}
	tx, err := s.h.Begin(ctx)
	if err != nil {
		return fmt.Errorf("merge inferior copy %s: %w", c.ClipHash, err)
	}
	defer func() { _ = tx.Rollback() }()

	// Both clips' rows, then their pipeline rows, before any write, in the order a retire takes them.
	if live, err := s.lockPairTx(ctx, tx, `SELECT hash FROM clips WHERE hash IN (?, ?) ORDER BY hash`, c.ClipHash, c.SurvivorHash); err != nil {
		return fmt.Errorf("merge inferior copy %s: %w", c.ClipHash, err)
	} else if live != 2 {
		return ErrInferiorCopyMismatch
	}
	if err := ClipsOn(s, tx).LockPipelineRows(ctx, c.ClipHash, c.SurvivorHash); err != nil {
		return fmt.Errorf("merge inferior copy %s: %w", c.ClipHash, err)
	}
	loser, survivor := c.ClipHash, c.SurvivorHash
	curated := string(clips.NameFromCurated)
	steps := []identityStep{
		// Every airing of either copy was an airing of the ad, and those from before it was let go and
		// came back still wear nothing out (#5154). So was the time of either on a Tunarr filler list.
		playCountsMove(loser, survivor),
		{`UPDATE filler_clip_pipeline SET plays_before = plays_before +
		    COALESCE((SELECT l.plays_before FROM filler_clip_pipeline l WHERE l.clip_hash = ?), 0),
		    listed_seconds = listed_seconds +
		    COALESCE((SELECT l.listed_seconds FROM filler_clip_pipeline l WHERE l.clip_hash = ?), 0)
		  WHERE clip_hash = ?`, []any{loser, loser, survivor}},
		// A name a person wrote outranks whatever the survivor was called.
		{`UPDATE clips SET name = (SELECT name FROM clips WHERE hash = ?), name_source = ?
		  WHERE hash = ? AND name_source <> ?
		    AND EXISTS (SELECT 1 FROM clips WHERE hash = ? AND name_source = ?)`,
			[]any{loser, curated, survivor, curated, loser, curated}},
	}
	steps = append(steps, identityHistoryMoves(loser, survivor)...)
	steps = append(steps, []identityStep{
		// A channel may have been airing the losing copy, so the ad's week without one starts afresh (#5135).
		{`UPDATE filler_clip_pipeline SET idle_since = 0, idle_seen = 0, idle_reason = ''
		  WHERE clip_hash = ? AND files_deleted_at = 0`, []any{survivor}},
		// The survivor has the place in its ad set that the loser had, so it lets no worn clip go (#5154).
		{`UPDATE filler_clip_pipeline SET fresh = ? WHERE clip_hash = ?
		    AND EXISTS (SELECT 1 FROM filler_clip_pipeline l WHERE l.clip_hash = ? AND l.fresh = ?)`,
			[]any{false, survivor, loser, false}},
		{`INSERT INTO filler_inferior_copies (clip_hash, source_hash, survivor_hash, decided_at)
		  VALUES (?, ?, ?, ?)
		  ON CONFLICT(clip_hash) DO UPDATE SET source_hash = excluded.source_hash,
		    survivor_hash = excluded.survivor_hash, decided_at = excluded.decided_at`,
			[]any{loser, c.SourceHash, survivor, epoch(c.DecidedAt)}},
		{`DELETE FROM clip_tags WHERE clip_hash = ?`, []any{loser}},
		{`DELETE FROM filler_clip_fingerprints WHERE clip_hash = ?`, []any{loser}},
		{`DELETE FROM filler_clip_defects WHERE clip_hash = ?`, []any{loser}},
		{`DELETE FROM filler_clip_pipeline WHERE clip_hash = ?`, []any{loser}},
		{`DELETE FROM clips WHERE hash = ?`, []any{loser}}, // its clip_images go with it (ON DELETE CASCADE)
	}...)
	for _, step := range steps {
		if _, err := tx.ExecContext(ctx, s.h.Rebind(step.query), step.args...); err != nil {
			return fmt.Errorf("merge inferior copy %s: %w", loser, err)
		}
	}
	if err := s.rekeyChannelClipRefs(ctx, tx, loser, survivor); err != nil {
		return fmt.Errorf("merge inferior copy %s channel references: %w", loser, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("merge inferior copy %s: %w", loser, err)
	}
	return nil
}

// identityStep is one statement of a multi-statement identity transaction.
type identityStep struct {
	query string
	args  []any
}

// playCountsMove adds one clip's airing totals to another's, before the first row is deleted.
func playCountsMove(from, to string) identityStep {
	return identityStep{`UPDATE clips SET
	    play_count = play_count + (SELECT play_count FROM clips WHERE hash = ?),
	    last_played_at = CASE WHEN (SELECT last_played_at FROM clips WHERE hash = ?) > last_played_at
	      THEN (SELECT last_played_at FROM clips WHERE hash = ?) ELSE last_played_at END
	  WHERE hash = ?`, []any{from, from, from, to}}
}

// identityHistoryMoves carries what belongs to the ad rather than to its bytes from one hash to
// another: household airings, variant links (kept smaller-hash first) and copies that lost to it.
// A merge and a re-key (a transform filing new bytes) both run it, so neither strands a break
// rule on a hash no clip has any more.
//
// ⚠ Nothing for from == to (no caller passes it today): each copy-then-delete pair below would
// otherwise delete the history it just failed to copy.
func identityHistoryMoves(from, to string) []identityStep {
	if from == to {
		return nil
	}
	return []identityStep{
		{`INSERT INTO filler_airings (channel_id, clip_hash, aired_at_ms, recorded_at_ms)
		  SELECT channel_id, ?, aired_at_ms, recorded_at_ms FROM filler_airings WHERE clip_hash = ?
		  ON CONFLICT DO NOTHING`, []any{to, from}},
		{`DELETE FROM filler_airings WHERE clip_hash = ?`, []any{from}},
		{`INSERT INTO filler_clip_variants (a_hash, b_hash)
		  SELECT CASE WHEN other < ? THEN other ELSE ? END, CASE WHEN other < ? THEN ? ELSE other END
		  FROM (SELECT CASE WHEN a_hash = ? THEN b_hash ELSE a_hash END AS other
		        FROM filler_clip_variants WHERE a_hash = ? OR b_hash = ?) linked
		  WHERE other <> ?
		  ON CONFLICT DO NOTHING`,
			[]any{to, to, to, to, from, from, from, to}},
		{`DELETE FROM filler_clip_variants WHERE a_hash = ? OR b_hash = ?`, []any{from, from}},
		{`UPDATE filler_inferior_copies SET survivor_hash = ? WHERE survivor_hash = ?`, []any{to, from}},
	}
}

// LinkClipVariants records that two clips are separate ads built from the same footage.
func (s *Store) LinkClipVariants(ctx context.Context, a, b string) error {
	if a == "" || b == "" || a == b {
		return fmt.Errorf("link clip variants: two different clips are required")
	}
	if b < a {
		a, b = b, a
	}
	if _, err := s.h.ExecContext(ctx, s.h.Rebind(
		`INSERT INTO filler_clip_variants (a_hash, b_hash) VALUES (?, ?) ON CONFLICT DO NOTHING`), a, b); err != nil {
		return fmt.Errorf("link clip variants %s/%s: %w", a, b, err)
	}
	return nil
}

// ListClipVariants maps every linked clip to the clips it is linked with.
func (s *Store) ListClipVariants(ctx context.Context) (map[string][]string, error) {
	rows, err := s.h.QueryContext(ctx, `SELECT a_hash, b_hash FROM filler_clip_variants`)
	if err != nil {
		return nil, fmt.Errorf("list clip variants: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]string{}
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return nil, fmt.Errorf("scan clip variants: %w", err)
		}
		out[a] = append(out[a], b)
		out[b] = append(out[b], a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list clip variants: %w", err)
	}
	return out, nil
}

// ListRetiredCopies is the hash of every copy that came off the catalog for good by then: merged into a
// better one, or retired by the defect floor. Its files are upkeep's to set aside. A merged copy with a
// catalog row is left out: an encode has filed the same bytes again, and they are that clip's until sync
// prunes it. So is a clip that was let go, whose own row says whether its files have gone, and a reel,
// whose file the split sweep deletes.
func (s *Store) ListRetiredCopies(ctx context.Context, by time.Time) ([]string, error) {
	rows, err := s.h.QueryContext(ctx, s.h.Rebind(
		`SELECT i.clip_hash AS hash FROM filler_inferior_copies i
		  WHERE i.decided_at <= ? AND NOT EXISTS (SELECT 1 FROM clips c WHERE c.hash = i.clip_hash)
		 UNION
		 SELECT c.hash FROM clips c JOIN filler_clip_defects d ON d.clip_hash = c.hash
		  WHERE c.reaped_at <= ? AND c.is_composite = ? AND d.verdict = ?
		    AND NOT EXISTS (SELECT 1 FROM filler_clip_pipeline p WHERE p.clip_hash = c.hash AND p.files_deleted_at > 0)
		  ORDER BY hash`), epoch(by), epoch(by), false, string(defects.VerdictFail))
	if err != nil {
		return nil, fmt.Errorf("list retired copies: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, fmt.Errorf("scan retired copies: %w", err)
		}
		out = append(out, hash)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list retired copies: %w", err)
	}
	return out, nil
}

// InferiorCopyHashes is every catalog and source identity of a known inferior copy. Intake skips
// a file whose identity is in it, and Sync never catalogues one, so a copy that lost stays gone
// even when its files outlive the merge.
func (s *Store) InferiorCopyHashes(ctx context.Context) (map[string]bool, error) {
	rows, err := s.h.QueryContext(ctx, `SELECT clip_hash, source_hash FROM filler_inferior_copies`)
	if err != nil {
		return nil, fmt.Errorf("list inferior copies: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var clipHash, sourceHash string
		if err := rows.Scan(&clipHash, &sourceHash); err != nil {
			return nil, fmt.Errorf("scan inferior copies: %w", err)
		}
		out[clipHash], out[sourceHash] = true, true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list inferior copies: %w", err)
	}
	return out, nil
}
