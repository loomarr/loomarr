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
	// limit, and rest whether none is to be let go for them yet (Places.Rest).
	places int
	rest   bool
	// noPlaces is whether upkeep found too few clips that may go for them, and heard when it last said
	// either way, or when the wait began.
	noPlaces bool
	heard    time.Time
}

// unheard is how long fetching waits for places without a word from upkeep before the limit is named.
// Upkeep runs every hour and says nothing when it can't tell which clips may go.
const unheard = 24 * time.Hour

// Places are the places in a full catalog that fetching waits for. The zero value is none.
type Places struct {
	// Leave is how many clips have to leave the catalog for all of them.
	Leave int
	// Over is how many of those only bring the catalog back to its limit, and make no place.
	Over int
	// Rest is set while most of the past week's downloads for what the sets lack took no place in them,
	// and there were as many such as a check takes. More of the same would come, so no clip is let go yet.
	Rest bool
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
	r.places, r.rest, r.noPlaces = 0, false, false
}

// setPlaces records that the catalog is at its limit with this many clips wanted, so that no source is
// asked and none waits for disk. Every pass asks again while it is full, so what upkeep found stands
// until one finds a place.
func (r *roomAsks) setPlaces(n int, rest bool, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.bySource)
	if n == 0 || r.places == 0 { // it waits for none, or begins to wait
		r.noPlaces, r.heard = false, now
	}
	r.places, r.rest = n, rest
}

// clearPlaces records that no source waits for a place in the catalog.
func (r *roomAsks) clearPlaces() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.places, r.rest, r.noPlaces = 0, false, false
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

// WaitingForPlaces is the places in the catalog the next check waits for, none while it waits for no
// place. They are worked out from the catalog as it stands, so once they are made there are none however
// often it is asked. Like WaitingForRoom it ends once no set is short.
func (f *Fetcher) WaitingForPlaces(ctx context.Context) (Places, error) {
	f.room.mu.Lock()
	wanted, rest := f.room.places, f.room.rest
	f.room.mu.Unlock()
	limit := f.limits.MaxCatalogClips()
	if wanted == 0 || limit <= 0 {
		return Places{}, nil
	}
	have, err := f.store.CatalogSize(ctx)
	if err != nil {
		return Places{}, fmt.Errorf("count catalog: %w", err)
	}
	if have+wanted <= limit {
		return Places{}, nil
	}
	return Places{Leave: have + wanted - limit, Over: max(have-limit, 0), Rest: rest}, nil
}

// PlacesMissing records how many of the places fetching waits for no clip may be let go for, 0 for none.
// Then the limit is too small for the channels, which Status reports.
func (f *Fetcher) PlacesMissing(n int) {
	f.room.mu.Lock()
	defer f.room.mu.Unlock()
	f.room.noPlaces, f.room.heard = f.room.places > 0 && n > 0, f.now()
}

// tooSmall reports whether fetching waits for places in the catalog that too few clips can make, or has
// waited for a day without upkeep being able to tell.
func (r *roomAsks) tooSmall(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.noPlaces || r.places > 0 && now.Sub(r.heard) >= unheard
}
