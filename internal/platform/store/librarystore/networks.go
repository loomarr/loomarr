package librarystore

import (
	"context"
	"errors"
	"fmt"
)

// LibraryNetworkReader reads which broadcast networks the Library's series aired on.
type LibraryNetworkReader interface {
	// LibrarySeriesNetworks lists every series the Library names a network for, with the ids a
	// channel's lineup knows it by.
	LibrarySeriesNetworks(ctx context.Context) ([]LibrarySeriesNetwork, error)
}

// LibrarySeriesNetwork is one series and its broadcast networks.
type LibrarySeriesNetwork struct {
	// IDs are every external id the series is known by, by namespace then value.
	IDs []LibraryID
	// Networks are in the Library's order, the one it premiered on first.
	Networks []string
}

// LibrarySeriesNetworks reads a series' studios, which are its networks.
func (s *Store) LibrarySeriesNetworks(ctx context.Context) ([]LibrarySeriesNetwork, error) {
	rows, err := s.h.QueryContext(ctx, `SELECT i.id, n.name
		FROM library_studios n JOIN library_items i ON i.id = n.item_id
		WHERE i.kind = 'series' ORDER BY i.id, n.position`)
	if err != nil {
		return nil, fmt.Errorf("library series networks: %w", err)
	}
	var out []LibrarySeriesNetwork
	var items []string
	for rows.Next() {
		var item, name string
		if err := rows.Scan(&item, &name); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("library series networks: %w", err)
		}
		if len(items) == 0 || items[len(items)-1] != item {
			out, items = append(out, LibrarySeriesNetwork{}), append(items, item)
		}
		out[len(out)-1].Networks = append(out[len(out)-1].Networks, name)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("library series networks: %w", err)
	}
	byItem, err := s.libraryIDsOf(ctx, items)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].IDs = byItem[items[i]]
	}
	return out, nil
}
