package resolvers

import (
	"context"
	"sync"
	"time"

	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/library/provisionbackstop"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
)

// SeriesNetworks is the Library's series and the networks they aired on.
type SeriesNetworks interface {
	LibrarySeriesNetworks(ctx context.Context) ([]librarystore.LibrarySeriesNetwork, error)
}

// Networks answers "which networks did this series air on?" for the reconcile-time stamp a channel's
// own network is read from (#4432). Like BoxSets it reads the whole index in one go, under every key
// form a lineup entry can have, and caches it for ttl.
type Networks struct {
	series SeriesNetworks
	ttl    time.Duration

	mu      sync.Mutex
	index   map[provision.Key][]string
	fetched time.Time
}

// NewNetworks returns the network resolver over the Library's series, refreshing its index every ttl.
func NewNetworks(series SeriesNetworks, ttl time.Duration) *Networks {
	return &Networks{series: series, ttl: ttl}
}

// Networks returns the series' networks, the one it premiered on first; none when the Library names
// none.
func (n *Networks) Networks(ctx context.Context, key provision.Key) ([]string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if now := time.Now(); n.index == nil || now.Sub(n.fetched) >= n.ttl {
		series, err := n.series.LibrarySeriesNetworks(ctx)
		if err != nil {
			return nil, err
		}
		index := make(map[provision.Key][]string)
		for _, s := range series {
			for _, k := range provisionbackstop.ScanItemKeys(ownMember(librarystore.LibraryCollectionMember{Kind: "series", IDs: s.IDs})) {
				if len(index[k]) == 0 {
					index[k] = s.Networks
				}
			}
		}
		n.index, n.fetched = index, now
	}
	return n.index[key], nil
}
