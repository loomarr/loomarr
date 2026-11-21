package librarystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// LibraryTitle is a movie or series the Library holds with a file to play (#2151 step 15), by the
// external ids its record knows it by: what availability, presence and ratings read; the media
// server is never asked.
type LibraryTitle struct {
	ID string
	// Kind is movie or series.
	Kind string
	Name string
	// IDs are every external id the title is known by, by namespace then value.
	IDs    []LibraryID
	Rating string
	Genres []string
	// Studios are a series' networks or a movie's studios, in the source's order. Like Genres,
	// only the single-title lookup fills them.
	Studios []string
	// SizeBytes is a movie's playing file's size, its parts' together for a movie in parts; the
	// biggest edition's when it plays several; 0 for a series.
	SizeBytes int64
}

// LibraryTitleReader reads the Library's titles that have a file to play.
type LibraryTitleReader interface {
	// LibraryTitles lists the movies and series with a present file whose record changed at or
	// after since; the zero time lists them all.
	LibraryTitles(ctx context.Context, since time.Time) ([]LibraryTitle, error)
	// LibraryTitleByProviderID is the movie or series (kind) with a present file that the provider
	// id names (namespace tmdb or tvdb). ok is false when the Library holds none.
	LibraryTitleByProviderID(ctx context.Context, kind, namespace, value string) (title LibraryTitle, ok bool, err error)
}

// IDIn is the first of ids in namespace, by value; "" when none is. A caller that speaks one
// catalog's ids (acquisition, discovery) reads them by naming it.
func IDIn(ids []LibraryID, namespace string) string {
	for _, id := range ids {
		if id.Namespace == namespace {
			return id.Value
		}
	}
	return ""
}

// libraryIDsChunk bounds one IN list of item ids, well inside both dialects' parameter limits.
const libraryIDsChunk = 500

// libraryIDsOf is every external id of each item, by namespace then value.
func (s *Store) libraryIDsOf(ctx context.Context, itemIDs []string) (map[string][]LibraryID, error) {
	out := map[string][]LibraryID{}
	for start := 0; start < len(itemIDs); start += libraryIDsChunk {
		chunk := itemIDs[start:min(start+libraryIDsChunk, len(itemIDs))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.h.QueryContext(ctx, s.ph(`SELECT item_id, namespace, value FROM library_ids
			WHERE item_id IN (?`+strings.Repeat(`, ?`, len(chunk)-1)+`) ORDER BY item_id, namespace, value`), args...)
		if err != nil {
			return nil, fmt.Errorf("library ids: %w", err)
		}
		for rows.Next() {
			var item string
			var id LibraryID
			if err := rows.Scan(&item, &id.Namespace, &id.Value); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("library ids: %w", err)
			}
			out[item] = append(out[item], id)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, fmt.Errorf("library ids: %w", err)
		}
	}
	return out, nil
}

// withLibraryIDs fills each title's external ids.
func (s *Store) withLibraryIDs(ctx context.Context, titles []LibraryTitle) error {
	ids := make([]string, len(titles))
	for i, t := range titles {
		ids[i] = t.ID
	}
	byItem, err := s.libraryIDsOf(ctx, ids)
	if err != nil {
		return err
	}
	for i := range titles {
		titles[i].IDs = byItem[titles[i].ID]
	}
	return nil
}

const libraryTitleColumns = `i.id, i.kind, i.name, i.rating,
	CASE WHEN i.kind = 'movie' THEN COALESCE((SELECT MAX(e.size_bytes) FROM (SELECT SUM(s.size_bytes) AS size_bytes
		FROM library_sources s WHERE s.item_id = i.id AND s.plays GROUP BY s.edition) e), 0) ELSE 0 END
	FROM library_items i`

// MemberTitleReader hands out the Library's titles as a household member reads them.
type MemberTitleReader interface {
	// MemberTitles reads, lists and searches only the titles a member reads (memberReads): no
	// title waiting in Needs you, none ignored, so no name taken from a file or folder. A route
	// a member calls reads through it; the server's own readers (presence, grounding, growth)
	// read the Store's.
	MemberTitles() MemberTitles
}

// MemberTitles is the LibraryTitleReader and LibraryTitleSearcher over the identified titles.
type MemberTitles struct{ s *Store }

func (s *Store) MemberTitles() MemberTitles { return MemberTitles{s: s} }

// memberTitle narrows a movie-or-series query to the titles a member reads: for those kinds,
// memberReads is titleIdentified.
var memberTitle = ` AND ` + titleIdentified("i")

func (m MemberTitles) LibraryTitles(ctx context.Context, since time.Time) ([]LibraryTitle, error) {
	return m.s.libraryTitles(ctx, since, memberTitle)
}

func (m MemberTitles) LibraryTitleByProviderID(ctx context.Context, kind, namespace, value string) (LibraryTitle, bool, error) {
	return m.s.libraryTitleByProviderID(ctx, kind, namespace, value, memberTitle)
}

func (m MemberTitles) SearchLibraryTitles(ctx context.Context, term string, limit int) ([]LibraryTitle, error) {
	return m.s.searchLibraryTitles(ctx, term, limit, memberTitle)
}

func (s *Store) LibraryTitles(ctx context.Context, since time.Time) ([]LibraryTitle, error) {
	return s.libraryTitles(ctx, since, "")
}

// libraryTitles lists the titles; narrow is "" or an AND clause over i.
func (s *Store) libraryTitles(ctx context.Context, since time.Time, narrow string) ([]LibraryTitle, error) {
	var sinceMs int64
	if !since.IsZero() {
		sinceMs = since.UnixMilli()
	}
	rows, err := s.h.QueryContext(ctx, s.ph(`SELECT `+libraryTitleColumns+`
		WHERE i.kind IN ('movie', 'series') AND i.updated_at_ms >= ? AND `+itemListed+narrow+`
		ORDER BY i.id`), sinceMs)
	if err != nil {
		return nil, fmt.Errorf("library titles: %w", err)
	}
	var out []LibraryTitle
	for rows.Next() {
		var t LibraryTitle
		if err := rows.Scan(&t.ID, &t.Kind, &t.Name, &t.Rating, &t.SizeBytes); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("library titles: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("library titles: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("library titles: %w", err)
	}
	if err := s.withLibraryIDs(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) LibraryTitleByProviderID(ctx context.Context, kind, namespace, value string) (LibraryTitle, bool, error) {
	return s.libraryTitleByProviderID(ctx, kind, namespace, value, "")
}

func (s *Store) libraryTitleByProviderID(ctx context.Context, kind, namespace, value, narrow string) (LibraryTitle, bool, error) {
	var t LibraryTitle
	err := s.h.QueryRowContext(ctx, s.ph(`SELECT `+libraryTitleColumns+`
		WHERE i.kind = ? AND i.id IN (SELECT item_id FROM library_ids WHERE namespace = ? AND value = ?)
		AND `+itemListed+narrow+` ORDER BY i.id LIMIT 1`), kind, namespace, value).Scan(
		&t.ID, &t.Kind, &t.Name, &t.Rating, &t.SizeBytes)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return LibraryTitle{}, false, nil
	case err != nil:
		return LibraryTitle{}, false, fmt.Errorf("library title by %s id: %w", namespace, err)
	}
	one := []LibraryTitle{t}
	if err := s.withLibraryIDs(ctx, one); err != nil {
		return LibraryTitle{}, false, err
	}
	t = one[0]
	if t.Genres, err = s.libraryItemNames(ctx, "library_genres", t.ID); err != nil {
		return LibraryTitle{}, false, err
	}
	if t.Studios, err = s.libraryItemNames(ctx, "library_studios", t.ID); err != nil {
		return LibraryTitle{}, false, err
	}
	return t, true, nil
}

// LibraryTitleSearcher finds the Library's titles by name: the library half of title search
// (#2151 step 15e); the media server's search is not asked.
type LibraryTitleSearcher interface {
	// SearchLibraryTitles is up to limit movies and series with a present file whose name holds
	// term (case-insensitive, LIKE's wildcards taken literally): an exact name first, then one
	// starting with it, then the rest, each by sort name. Genres are not filled.
	SearchLibraryTitles(ctx context.Context, term string, limit int) ([]LibraryTitle, error)
}

func (s *Store) SearchLibraryTitles(ctx context.Context, term string, limit int) ([]LibraryTitle, error) {
	return s.searchLibraryTitles(ctx, term, limit, "")
}

func (s *Store) searchLibraryTitles(ctx context.Context, term string, limit int, narrow string) ([]LibraryTitle, error) {
	term = strings.ToLower(strings.TrimSpace(term))
	if term == "" || limit <= 0 {
		return nil, nil
	}
	escaped := likeEscape(term)
	name := s.lower("i.name")
	rows, err := s.h.QueryContext(ctx, s.ph(`SELECT `+libraryTitleColumns+`
		WHERE i.kind IN ('movie', 'series') AND `+name+` LIKE ? ESCAPE '\' AND `+itemListed+narrow+`
		ORDER BY CASE WHEN `+name+` = ? THEN 0 WHEN `+name+` LIKE ? ESCAPE '\' THEN 1 ELSE 2 END,
			i.sort_name, i.id
		LIMIT ?`), "%"+escaped+"%", term, escaped+"%", limit)
	if err != nil {
		return nil, fmt.Errorf("search library titles: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []LibraryTitle
	for rows.Next() {
		var t LibraryTitle
		if err := rows.Scan(&t.ID, &t.Kind, &t.Name, &t.Rating, &t.SizeBytes); err != nil {
			return nil, fmt.Errorf("search library titles: %w", err)
		}
		out = append(out, t)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("search library titles: %w", err)
	}
	if err := s.withLibraryIDs(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// LibraryProviderID names a movie or series (Kind) by one provider id (Namespace tmdb or tvdb):
// how an airing's provisioning key names the title it plays.
type LibraryProviderID struct {
	Kind      string
	Namespace string
	Value     string
}

// LibraryTitleArt is a title's backdrop and clear logo, as image hashes; "" for one it lacks.
type LibraryTitleArt struct {
	Backdrop string
	Logo     string
}

// LibraryArtReader reads the art of the titles a guide's airings play (#2567).
type LibraryArtReader interface {
	// LibraryTitleArt is the backdrop and logo of each named movie or series the Library holds
	// with a file to play. An id the Library doesn't hold, or whose title has neither image, is
	// absent from the map.
	LibraryTitleArt(ctx context.Context, ids []LibraryProviderID) (map[LibraryProviderID]LibraryTitleArt, error)
}

func (s *Store) LibraryTitleArt(ctx context.Context, ids []LibraryProviderID) (map[LibraryProviderID]LibraryTitleArt, error) {
	out := map[LibraryProviderID]LibraryTitleArt{}
	if len(ids) == 0 {
		return out, nil
	}
	match := make([]string, 0, len(ids))
	args := make([]any, 0, 3*len(ids))
	for _, id := range ids {
		match = append(match, `(i.kind = ? AND d.namespace = ? AND d.value = ?)`)
		args = append(args, id.Kind, id.Namespace, id.Value)
	}
	// Ordered by item id so two titles sharing a provider id resolve as LibraryTitleByProviderID
	// does: the first one wins.
	rows, err := s.h.QueryContext(ctx, s.ph(`SELECT i.kind, d.namespace, d.value,
		`+itemImage("backdrop")+`, `+itemImage("logo")+`
		FROM library_items i JOIN library_ids d ON d.item_id = i.id
		WHERE (`+strings.Join(match, ` OR `)+`) AND `+itemListed+`
		ORDER BY i.id`), args...)
	if err != nil {
		return nil, fmt.Errorf("library title art: %w", err)
	}
	defer func() { _ = rows.Close() }()
	seen := map[LibraryProviderID]bool{}
	for rows.Next() {
		var id LibraryProviderID
		var art LibraryTitleArt
		if err := rows.Scan(&id.Kind, &id.Namespace, &id.Value, &art.Backdrop, &art.Logo); err != nil {
			return nil, fmt.Errorf("library title art: %w", err)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if art != (LibraryTitleArt{}) {
			out[id] = art
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("library title art: %w", err)
	}
	return out, nil
}

// libraryItemNames is an item's names in one of the ordered name tables (library_genres,
// library_studios), in the source's order. table is always one of those constants.
func (s *Store) libraryItemNames(ctx context.Context, table, itemID string) ([]string, error) {
	rows, err := s.h.QueryContext(ctx, s.ph(`SELECT name FROM `+table+` WHERE item_id = ? ORDER BY position`), itemID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("%s: %w", table, err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", table, err)
	}
	return out, nil
}
