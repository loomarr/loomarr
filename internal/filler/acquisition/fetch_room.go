package acquisition

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/loomarr/loomarr/internal/filler/source"
)

// NoRoom is the refusal of a batch the disk had no room for all of. Nothing of the batch is queued.
type NoRoom interface {
	error
	// Fits is how many targets, from the first, there was room for.
	Fits() int
	// Wants is the room the others need of the library, 0 when it is not the library's allowance
	// that ran out.
	Wants() int64
}

// ingestWhatFits queues a source's items and returns how many it queued, from the first, and the
// library room the rest want. A batch the disk has room for only part of is cut to that part, so a
// nearly full library goes on taking what it can while room is made for the rest.
func (f *Fetcher) ingestWhatFits(ctx context.Context, sourceID, kind string, items []source.Item) (fit int, wants int64, err error) {
	_, err = f.ingest.Ingest(ctx, NewSourceIngest(sourceID, kind, items))
	var refused NoRoom
	if errors.As(err, &refused) {
		wants, fit = refused.Wants(), refused.Fits()
		if fit > 0 && fit < len(items) {
			f.log.Info("filler auto-fetch: the filler disk has room for only part of a batch; the rest waits",
				"source", sourceID, "queued", fit, "waiting", len(items)-fit)
			_, err = f.ingest.Ingest(ctx, NewSourceIngest(sourceID, kind, items[:fit]))
		}
	} else {
		fit = len(items)
	}
	if err != nil {
		return 0, wants, err
	}
	return fit, wants, nil
}

// roomAsks is what fetching waits for before it can bring in more of what an ad set is short of.
type roomAsks struct {
	mu sync.Mutex
	// bySource is the library room each source's last check left unmet.
	bySource map[string]int64
	// places is how many clips an unattended pass would have asked for had the catalog not been at its
	// limit, and noPlaces whether upkeep found too few clips to let go for them.
	places   int
	noPlaces bool
}

// set replaces what a source asks for; 0 is nothing.
func (r *roomAsks) set(sourceID string, bytes int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if bytes <= 0 {
		delete(r.bySource, sourceID)
		return
	}
	if r.bySource == nil {
		r.bySource = map[string]int64{}
	}
	r.bySource[sourceID] = bytes
}

// clear forgets every ask.
func (r *roomAsks) clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.bySource)
	r.places, r.noPlaces = 0, false
}

// setPlaces records that the catalog is at its limit with this many clips wanted, so that no source is
// asked and none waits for disk; 0 is a catalog with a place. Every pass asks again while it is full, so
// what upkeep found stands until there is a place.
func (r *roomAsks) setPlaces(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.places = n; n == 0 {
		r.noPlaces = false
		return
	}
	clear(r.bySource)
}

// keep forgets the asks of sources that have no automatic check to come, which nothing would replace.
// Open search is no source of its own and goes with the last of them.
func (r *roomAsks) keep(srcs []FetchSource, now time.Time) {
	on := map[string]bool{}
	for _, src := range srcs {
		if _, automatic := src.NextAutomaticCheck(now); automatic {
			on[src.ID], on[OpenSearchSourceID] = true, true
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	maps.DeleteFunc(r.bySource, func(id string, _ int64) bool { return !on[id] })
	if len(on) == 0 {
		r.places, r.noPlaces = 0, false
	}
}

// WaitingForRoom is the library room that ads the channels' sets are short of are waiting for, 0 when
// none are. Each source's next check replaces what it asked for, and all of it ends once no set is
// short, so whoever makes the room makes it only for work still wanted. It is the largest ask rather
// than the sum: sources asked on the same day are asked for the same shortage.
func (f *Fetcher) WaitingForRoom() int64 {
	f.room.mu.Lock()
	defer f.room.mu.Unlock()
	var most int64
	for _, bytes := range f.room.bySource {
		most = max(most, bytes)
	}
	return most
}

// WaitingForPlaces is how many clips have to leave the catalog before the next check fits under its
// limit, 0 while no check waits for that. It is worked out from the catalog as it stands, so once the
// places are made it is 0 however often it is asked. Like WaitingForRoom it ends once no set is short.
func (f *Fetcher) WaitingForPlaces(ctx context.Context) (int, error) {
	f.room.mu.Lock()
	wanted := f.room.places
	f.room.mu.Unlock()
	limit := f.limits.MaxCatalogClips()
	if wanted == 0 || limit <= 0 {
		return 0, nil
	}
	have, err := f.store.CatalogSize(ctx)
	if err != nil {
		return 0, fmt.Errorf("count catalog: %w", err)
	}
	return max(have+wanted-limit, 0), nil
}

// PlacesMissing records how many of the places fetching waits for could not be made, 0 for none. Then
// the limit is too small for the channels, which Status reports.
func (f *Fetcher) PlacesMissing(n int) {
	f.room.mu.Lock()
	defer f.room.mu.Unlock()
	f.room.noPlaces = f.room.places > 0 && n > 0
}

// tooSmall reports whether fetching waits for a place in the catalog that no clip can make.
func (r *roomAsks) tooSmall() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.noPlaces
}
