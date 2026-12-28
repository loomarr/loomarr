package acquisition

import (
	"context"
	"errors"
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

// roomAsks is the library room each source's last check left unmet, for items an ad set is short of.
type roomAsks struct {
	mu       sync.Mutex
	bySource map[string]int64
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
