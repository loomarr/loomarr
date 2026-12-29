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
// let go for its years, role or language is matched against the set by them. No set counts a holiday
// clip, so one let go for its holiday fills none.
var idleForGood = []string{
	string(pod.FitFacts), string(pod.FitDuration), string(pod.FitQuality), string(pod.FitCategory),
	string(pod.FitAudience), string(pod.FitGeography), string(pod.FitExcluded), string(pod.FitSeason),
	string(pod.FitHoliday),
}

// ListRestedAds is the ads Loomarr let go before then that may be fetched again, the longest gone first
// (#5154), once for each source that brought the ad. Each had been Ready, and all its files are gone.
//
// An ad stays away while anything else fetched of its provider's item, by any source, is held, on air,
// on its way or refused: one item can have come in more than once, as different bytes. So does one a
// channel leaves out, since that choice names the clip's bytes and the ad may return as others. A
// network's own piece stays away whatever it was let go for: no set counts one, so none can want it
// (#4432). A reel, and a piece cut from one, don't return.
func (s *sqlStore) ListRestedAds(ctx context.Context, goneBefore time.Time) ([]acquisition.RestedAd, error) {
	ads, held, err := s.letGoAds(ctx, goneBefore)
	if err != nil || len(ads) == 0 {
		return nil, err
	}
	excluded, err := s.excludedClips(ctx)
	if err != nil {
		return nil, err
	}
	// One item can have been several clips, and one clip several items.
	away := map[string]bool{}
	for _, ad := range ads {
		if _, out := excluded[ad.Clip]; out {
			held[ad.Item()] = true
		}
	}
	for _, ad := range ads {
		if held[ad.Item()] {
			away[ad.Clip] = true
		}
	}
	listed := map[string]bool{}
	return slices.DeleteFunc(ads, func(ad acquisition.RestedAd) bool {
		if held[ad.Item()] || away[ad.Clip] || listed[ad.Key()] {
			return true
		}
		listed[ad.Key()] = true
		return false
	}), nil
}

// letGoAds reads every download of a provider's item. Those that became an ad let go before then are
// returned as ads, more than one for an item that has been several clips; the items of all the others
// are held.
func (s *sqlStore) letGoAds(ctx context.Context, goneBefore time.Time) (ads []acquisition.RestedAd, held map[string]bool, err error) {
	rows, err := s.db.QueryContext(ctx, s.ph(`SELECT a.provider, a.source_id, a.remote_id, a.source_url, a.gap, a.clip_hash,
			COALESCE(c.name, ''), COALESCE(c.role, ''), COALESCE(c.era, 0), COALESCE(c.country, ''),
			COALESCE(c.language, ''), COALESCE(c.duration_ms, 0), COALESCE(p.idle_reason, ''), COALESCE(c.network, ''),
			CASE WHEN a.state = ? AND c.is_composite = ? AND c.parent_hash = '' AND p.disposition = ?
			  AND p.files_moved_at > 0 AND p.files_deleted_at > 0 AND p.files_deleted_at <= ? THEN 1 ELSE 0 END
		FROM filler_acquisition_artifacts a
		LEFT JOIN clips c ON c.hash = a.clip_hash
		LEFT JOIN filler_clip_pipeline p ON p.clip_hash = a.clip_hash
		WHERE a.remote_id <> ''
		ORDER BY COALESCE(p.files_deleted_at, 0), a.id`),
		string(acquisition.ArtifactConsumed), false, string(pipelinestate.DispositionReady), epoch(goneBefore))
	if err != nil {
		return nil, nil, fmt.Errorf("list rested ads: %w", err)
	}
	defer func() { _ = rows.Close() }()
	held = map[string]bool{}
	for rows.Next() {
		var ad acquisition.RestedAd
		var role, spoken, idle, network string
		var era, rested int
		if err := rows.Scan(&ad.Kind, &ad.SourceID, &ad.RemoteID, &ad.URL, &ad.Gap, &ad.Clip, &ad.Title, &role, &era,
			&ad.Facts.Country, &spoken, &ad.DurationMS, &idle, &network, &rested); err != nil {
			return nil, nil, fmt.Errorf("scan rested ad: %w", err)
		}
		if rested == 0 || network != "" || slices.Contains(idleForGood, idle) {
			held[ad.Item()] = true
			continue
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
		return nil, nil, fmt.Errorf("list rested ads: %w", err)
	}
	return ads, held, nil
}

// excludedClips is every clip some channel leaves out.
func (s *sqlStore) excludedClips(ctx context.Context) (map[string]struct{}, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin reading excluded clips: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	return s.db.Clips(tx).ExcludedClips(ctx)
}
