package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
)

// A series' networks are read with its ids, the one it premiered on first. A movie's studios are not
// networks, and a series the Library names none for is left out (#4432).
func testLibrarySeriesNetworks(t *testing.T, newStore NewStoreFunc) {
	ctx := context.Background()
	st := newStore(t)
	if got, err := st.LibrarySeriesNetworks(ctx); err != nil || len(got) != 0 {
		t.Fatalf("an empty library = %+v, %v; want none", got, err)
	}
	if err := st.SaveLibraryItems(ctx, []librarystore.LibraryItem{
		{ID: "a", Kind: "series", Name: "Show", Studios: []string{"Nine Lanterns", "Harbour Eight"},
			IDs: []librarystore.LibraryID{{Namespace: "tvdb", Value: "90000002"}, {Namespace: "tmdb", Value: "90000003"}}},
		{ID: "b", Kind: "series", Name: "Unidentified", Studios: []string{"Harbour Eight"}},
		{ID: "c", Kind: "series", Name: "No details yet", IDs: []librarystore.LibraryID{{Namespace: "tvdb", Value: "90000004"}}},
		{ID: "d", Kind: "movie", Name: "Film", Studios: []string{"Tallow Pictures"}},
	}, time.UnixMilli(1_800_000_000_000)); err != nil {
		t.Fatal(err)
	}
	got, err := st.LibrarySeriesNetworks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []librarystore.LibrarySeriesNetwork{
		{IDs: []librarystore.LibraryID{{Namespace: "tmdb", Value: "90000003"}, {Namespace: "tvdb", Value: "90000002"}},
			Networks: []string{"Nine Lanterns", "Harbour Eight"}},
		{Networks: []string{"Harbour Eight"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("networks = %+v, want %+v", got, want)
	}
}
