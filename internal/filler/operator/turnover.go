package operator

import (
	"context"

	"github.com/loomarr/loomarr/internal/channels"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
)

// TurnoverStore is what Turnover reads from the store.
type TurnoverStore interface {
	ListChannels(ctx context.Context) ([]channelstore.Channel, error)
	ClipTurnover(ctx context.Context, wear clips.Wear) (clips.Turnover, error)
}

// Turnover reads the clips the household has had enough of, and the fresh ones to take their places
// (#5154). Fetching, upkeep and the Tunarr channels' lists all ask it, so they agree on what is worn. A
// clip some channel pins never wears out, whatever that channel's status: a pin keeps the clip, so a
// replacement fetched for it would replace nothing.
type Turnover struct{ store TurnoverStore }

// NewTurnover returns the turnover reader over the store.
func NewTurnover(store TurnoverStore) Turnover { return Turnover{store: store} }

// ClipTurnover is the worn clips by this limit, and the fresh ones. With no limit it reads neither.
func (t Turnover) ClipTurnover(ctx context.Context, wear clips.Wear) (clips.Turnover, error) {
	if wear == (clips.Wear{}) {
		return clips.Turnover{}, nil
	}
	turnover, err := t.store.ClipTurnover(ctx, wear)
	if err != nil {
		return clips.Turnover{}, err
	}
	chans, err := t.store.ListChannels(ctx)
	if err != nil {
		return clips.Turnover{}, err
	}
	for _, ch := range chans {
		for _, hash := range channels.SelectionForChannel(ch).Pinned {
			delete(turnover.Worn, hash)
		}
	}
	return turnover, nil
}
