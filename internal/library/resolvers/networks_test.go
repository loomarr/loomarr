package resolvers

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
)

type seriesNetworksFake struct {
	series []librarystore.LibrarySeriesNetwork
	err    error
	reads  int
}

func (f *seriesNetworksFake) LibrarySeriesNetworks(context.Context) ([]librarystore.LibrarySeriesNetwork, error) {
	f.reads++
	return f.series, f.err
}

// A series' networks are found under each key it can be known by, from one read of the Library (#4432).
func TestNetworksIndexesTheLibrarysSeries(t *testing.T) {
	library := &seriesNetworksFake{series: []librarystore.LibrarySeriesNetwork{
		{Networks: []string{"Nine Lanterns", "Harbour Eight"}, IDs: []librarystore.LibraryID{
			{Namespace: "tmdb", Value: "90000003"}, {Namespace: "tvdb", Value: "90000002"}}},
		{Networks: []string{"Harbour Eight"}},
	}}
	networks := NewNetworks(library, time.Hour)
	for key, want := range map[provision.Key][]string{
		"series:tvdb:90000002": {"Nine Lanterns", "Harbour Eight"},
		"series:tmdb:90000003": {"Nine Lanterns", "Harbour Eight"},
		"series:tvdb:90000009": nil,
		"movie:tmdb:90000003":  nil,
	} {
		if got, err := networks.Networks(context.Background(), key); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s = %v, %v; want %v", key, got, err, want)
		}
	}
	if library.reads != 1 {
		t.Errorf("read the Library %d times for 4 titles, want once", library.reads)
	}
}

// A read that fails is an error, not "no networks", and the next question reads again.
func TestNetworksReportsAFailedRead(t *testing.T) {
	library := &seriesNetworksFake{err: errors.New("library unreadable")}
	networks := NewNetworks(library, time.Hour)
	if _, err := networks.Networks(context.Background(), "series:tvdb:90000002"); err == nil {
		t.Fatal("a failed read reported no error")
	}
	library.err = nil
	if _, err := networks.Networks(context.Background(), "series:tvdb:90000002"); err != nil || library.reads != 2 {
		t.Errorf("after a failure: %v with %d reads, want it read again", err, library.reads)
	}
}
