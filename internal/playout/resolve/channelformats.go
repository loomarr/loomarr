package resolve

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
)

// channelFormatsTimeout bounds one derivation of a channel's formats. No viewer waits on it: it is
// long enough for the slowest lineup's cycle, so that lineup's answer is learned at all.
const channelFormatsTimeout = time.Minute

// channelFormatMemory remembers the formats each channel's lineup last warranted. Deriving them
// arranges the channel's whole cycle, which a tune must not wait for.
type channelFormatMemory struct {
	flight singleflight.Group
	known  sync.Map // channel ID → ffargs.ChannelFormats
}

// ChannelFormats is the formats the channel's lineup warrants, before any host drops one. It answers
// at once with the last derivation and starts a new one behind it, so a lineup change reaches the
// tune after next. A channel derived for the first time in this process waits for the answer, up to
// ctx; the derivation outlives ctx, so an answer that is too late for this caller is there for the
// next. A failed derivation leaves the last answer standing.
func (r *Resolver) ChannelFormats(ctx context.Context, channelID string) (ffargs.ChannelFormats, error) {
	last, known := r.formats.known.Load(channelID)
	derived := r.formats.flight.DoChan(channelID, func() (any, error) {
		return r.deriveChannelFormats(context.WithoutCancel(ctx), channelID)
	})
	if known {
		return last.(ffargs.ChannelFormats), nil
	}
	select {
	case got := <-derived:
		if got.Err != nil {
			return ffargs.ChannelFormats{}, got.Err
		}
		return got.Val.(ffargs.ChannelFormats), nil
	case <-ctx.Done():
		return ffargs.ChannelFormats{}, ctx.Err()
	}
}

// deriveChannelFormats reads the channel's lineup and remembers the formats it warrants.
func (r *Resolver) deriveChannelFormats(ctx context.Context, channelID string) (ffargs.ChannelFormats, error) {
	ctx, cancel := context.WithTimeout(ctx, channelFormatsTimeout)
	defer cancel()
	lineup, err := r.LineupFormats(ctx, channelID)
	if err == nil {
		// LineupFormats reads an item it cannot reach as unknown, so a lineup cut short by the
		// timeout looks like one with no 4K in it.
		err = ctx.Err()
	}
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			r.formats.known.Delete(channelID)
		}
		if r.log != nil {
			r.log.Warn("playout: lineup formats unavailable", "channel", channelID, "err", err)
		}
		return ffargs.ChannelFormats{}, err
	}
	formats := ffargs.DeriveChannelFormats(lineup)
	r.formats.known.Store(channelID, formats)
	return formats, nil
}
