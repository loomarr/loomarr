package librarystore

import (
	"context"
	"fmt"
	"strings"
)

// LibraryItemFacts is what a guide and a lineup read about a library item (#2151 step 15): the
// facts a media server's item metadata would give, read from the Library's own rows.
type LibraryItemFacts struct {
	Overview string
	Genres   []string
	Year     int
	// Rating is the item's own content rating, else its series'.
	Rating string
	// RuntimeMs is the playing file's own duration (the default edition's, when a movie plays one
	// in each), its parts' together for a movie in parts, else the catalog's runtime while any of
	// them is unread.
	RuntimeMs int64
}

// LibraryItemFactsReader reads library items' facts.
type LibraryItemFactsReader interface {
	// LibraryItemFacts answers each id that is a library item; any other id is absent. An episode
	// with no genres of its own takes its series'.
	LibraryItemFacts(ctx context.Context, ids []string) (map[string]LibraryItemFacts, error)
}

// SeriesEpisodes is how much of a series the library can play: its listed episodes and their
// catalog runtime together.
type SeriesEpisodes struct {
	Episodes  int
	RuntimeMs int64
}

// LibrarySeriesReader reads one fact about every series at once, for what a channel decides over its
// whole lineup: how much the library can play (#4333) and the networks it aired on (#4432).
type LibrarySeriesReader interface {
	// SeriesEpisodeTotals answers each series with at least one listed episode, by its item id.
	SeriesEpisodeTotals(ctx context.Context) (map[string]SeriesEpisodes, error)
	// LibrarySeriesNetworks lists every series the Library names a network for, with the ids a
	// channel's lineup knows it by.
	LibrarySeriesNetworks(ctx context.Context) ([]LibrarySeriesNetwork, error)
}

func (s *Store) SeriesEpisodeTotals(ctx context.Context) (map[string]SeriesEpisodes, error) {
	// An episode counts toward the series its present file names, the link a series is listed by.
	rows, err := s.h.QueryContext(ctx, `SELECT e.series, COUNT(*), COALESCE(SUM(i.runtime_ms), 0)
		FROM (SELECT DISTINCT f.inventory_series_id AS series, f.inventory_item_id AS item FROM library_files f
			WHERE f.inventory_series_id <> '' AND `+presentFile+`) e
		JOIN library_items i ON i.id = e.item AND i.kind = 'episode'
		GROUP BY e.series`)
	if err != nil {
		return nil, fmt.Errorf("series episode totals: %w", err)
	}
	out := map[string]SeriesEpisodes{}
	for rows.Next() {
		var id string
		var t SeriesEpisodes
		if err := rows.Scan(&id, &t.Episodes, &t.RuntimeMs); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("series episode totals: %w", err)
		}
		out[id] = t
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("series episode totals: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("series episode totals: %w", err)
	}
	return out, nil
}

// libraryFactsChunk bounds one IN list, under SQLite's variable limit.
const libraryFactsChunk = 500

func (s *Store) LibraryItemFacts(ctx context.Context, ids []string) (map[string]LibraryItemFacts, error) {
	out := make(map[string]LibraryItemFacts, len(ids))
	for start := 0; start < len(ids); start += libraryFactsChunk {
		chunk := ids[start:min(start+libraryFactsChunk, len(ids))]
		if err := s.libraryItemFacts(ctx, chunk, out); err != nil {
			return nil, fmt.Errorf("library item facts: %w", err)
		}
	}
	return out, nil
}

func (s *Store) libraryItemFacts(ctx context.Context, ids []string, out map[string]LibraryItemFacts) error {
	in := strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.h.QueryContext(ctx, s.ph(`SELECT i.id, COALESCE(i.series_id, ''), i.overview, i.year,
		COALESCE(NULLIF(i.rating, ''), sr.rating, ''),
		COALESCE(NULLIF((SELECT CAST(CASE WHEN MIN(src.duration_ms) > 0 THEN SUM(src.duration_ms) ELSE 0 END AS BIGINT)
			FROM library_sources src WHERE src.item_id = i.id AND src.plays AND src.edition = (SELECT e.edition
			FROM library_sources e WHERE e.item_id = i.id AND e.plays ORDER BY e.edition <> '', e.path LIMIT 1)), 0), i.runtime_ms)
		FROM library_items i LEFT JOIN library_items sr ON sr.id = i.series_id
		WHERE i.id IN (`+in+`)`), args...)
	if err != nil {
		return err
	}
	series := map[string]string{}
	for rows.Next() {
		var id, seriesID string
		var f LibraryItemFacts
		if err := rows.Scan(&id, &seriesID, &f.Overview, &f.Year, &f.Rating, &f.RuntimeMs); err != nil {
			_ = rows.Close()
			return err
		}
		out[id] = f
		if seriesID != "" {
			series[id] = seriesID
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	genreIDs := append([]any{}, args...)
	for _, sid := range series {
		genreIDs = append(genreIDs, sid)
	}
	gin := strings.TrimSuffix(strings.Repeat("?, ", len(genreIDs)), ", ")
	grows, err := s.h.QueryContext(ctx, s.ph(`SELECT item_id, name FROM library_genres WHERE item_id IN (`+gin+`)
		ORDER BY item_id, position`), genreIDs...)
	if err != nil {
		return err
	}
	defer func() { _ = grows.Close() }()
	genres := map[string][]string{}
	for grows.Next() {
		var id, name string
		if err := grows.Scan(&id, &name); err != nil {
			return err
		}
		genres[id] = append(genres[id], name)
	}
	if err := grows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		f, ok := out[id]
		if !ok {
			continue
		}
		f.Genres = genres[id]
		if len(f.Genres) == 0 {
			f.Genres = genres[series[id]]
		}
		out[id] = f
	}
	return nil
}
