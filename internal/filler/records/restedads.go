package records

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/language"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/pod"
)

// idleForGood are the reasons no channel could air a clip that a source's listing would not show, so
// bringing the clip back for a set it seems to suit would only fetch it to let it go once more. A clip
// let go for its years, role or language is matched against the set by them.
var idleForGood = []string{
	string(pod.FitFacts), string(pod.FitDuration), string(pod.FitQuality), string(pod.FitCategory),
	string(pod.FitAudience), string(pod.FitGeography), string(pod.FitExcluded),
}

// ListRestedAds is the ads Loomarr let go before then that may be fetched again, the longest gone first
// (#5154). Each had been Ready, all its files are gone, and nothing else was ever fetched of its
// provider's item, or is being fetched: one item can have come in more than once, as different bytes.
// A reel, and a piece cut from one, don't return.
func (s *sqlStore) ListRestedAds(ctx context.Context, goneBefore time.Time) ([]acquisition.RestedAd, error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT a.provider, a.source_id, a.remote_id, a.source_url, a.gap,
			COALESCE(c.name, ''), COALESCE(c.role, ''), COALESCE(c.era, 0), COALESCE(c.country, ''),
			COALESCE(c.language, ''), COALESCE(c.duration_ms, 0), COALESCE(p.files_deleted_at, 0), COALESCE(p.idle_reason, ''),
			CASE WHEN a.state = ? AND c.is_composite = ? AND c.parent_hash = '' AND p.disposition = ?
			  AND p.files_moved_at > 0 AND p.files_deleted_at > 0 AND p.files_deleted_at <= ? THEN 1 ELSE 0 END
		FROM filler_acquisition_artifacts a
		LEFT JOIN clips c ON c.hash = a.clip_hash
		LEFT JOIN filler_clip_pipeline p ON p.clip_hash = a.clip_hash
		WHERE a.remote_id <> ''
		ORDER BY COALESCE(p.files_deleted_at, 0), a.id`),
		string(acquisition.ArtifactConsumed), false, string(pipelinestate.DispositionReady), epoch(goneBefore))
	if err != nil {
		return nil, fmt.Errorf("list rested ads: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ads []acquisition.RestedAd
	held, listed := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var ad acquisition.RestedAd
		var role, spoken, idle string
		var era int
		var goneAt int64
		var rested bool
		if err := rows.Scan(&ad.Kind, &ad.SourceID, &ad.RemoteID, &ad.URL, &ad.Gap, &ad.Title, &role, &era,
			&ad.Facts.Country, &spoken, &ad.DurationMS, &goneAt, &idle, &rested); err != nil {
			return nil, fmt.Errorf("scan rested ad: %w", err)
		}
		if key := ad.Key(); !rested || slices.Contains(idleForGood, idle) {
			held[key] = true
			continue
		} else if listed[key] {
			continue
		} else {
			listed[key] = true
		}
		ad.Facts.Role = clips.Role(role)
		if era > 0 {
			ad.Facts.Era = pod.EraRange{From: era, To: era}
		}
		if spoken != "" && spoken != language.None {
			ad.Facts.Languages = [][]string{{spoken}}
		}
		ads = append(ads, ad)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list rested ads: %w", err)
	}
	return slices.DeleteFunc(ads, func(ad acquisition.RestedAd) bool { return held[ad.Key()] }), nil
}
