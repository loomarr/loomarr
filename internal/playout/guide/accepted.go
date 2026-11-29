package guide

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/playout/timeline"
)

// AcceptedCycle is the broadcast commit boundary: the cycle the channel airs at `at` and the
// instant it is walked from. Reconciliation owns the write; the encoder and the guide own reads.
// Keeping the seam here makes it impossible for a programme boundary to accidentally call the
// mutable authoring preview again. A nil turns airs Desired as is.
func AcceptedCycle(
	ctx context.Context, turns WindowTurner, channels ChannelReader, channelID string, at time.Time,
) ([]schedule.Slot, time.Time, error) {
	if channels == nil {
		return nil, time.Time{}, errors.New("read accepted channel schedule: channel reader is not configured")
	}
	ch, err := channels.GetChannel(ctx, channelID)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read accepted channel schedule %s: %w", channelID, err)
	}
	c, err := airingCycleOf(ctx, turns, ch, at)
	return c.slots, c.epoch, err
}

// acceptedCycle is AcceptedCycle over the guide's own readers.
func (r *Guide) acceptedCycle(ctx context.Context, channelID string, at time.Time) ([]schedule.Slot, time.Time, error) {
	return AcceptedCycle(ctx, r.engine, r.channels, channelID, at)
}

// airingCycle is one channel's accepted cycle as it airs at `at`, plus the rolling-window inputs
// the guide needs to walk past it.
type airingCycle struct {
	slots       []schedule.Slot
	epoch       time.Time
	window      time.Duration
	zone        *time.Location
	carriesOver bool
}

// airingCycle is airingCycleOf over the guide's own schedule.
func (r *Guide) airingCycle(ctx context.Context, ch channelstore.Channel, at time.Time) (airingCycle, error) {
	return airingCycleOf(ctx, r.engine, ch, at)
}

// airingCycleOf resolves what the channel airs at `at`: normally the persisted Desired cycle
// walked from the playout anchor.
//
// The one exception is the rolling-window turn (#1675). Once the programme crossing the window
// boundary has ended, the next window airs from that end whether or not reconcile has run yet to
// commit it. Until it does, the next window is arranged here with TurnedWindow, the computation
// reconcile commits, breaks planned included, so the handoff lands when the programme ends rather than at the next
// reconcile (up to its cooldown later), which would swap the slice in mid-programme. Reconcile
// applies the same rule (timeline.WindowTurn) and commits the same anchor, and from then on this
// reads Desired again.
func airingCycleOf(ctx context.Context, turns WindowTurner, ch channelstore.Channel, at time.Time) (airingCycle, error) {
	epoch, err := effectivePlayoutAnchor(ch)
	if err != nil {
		return airingCycle{}, err
	}
	c := airingCycle{slots: ch.Desired, epoch: epoch}
	if turns == nil { // no scheduler wired: nothing can turn the window, so Desired airs as is
		return c, nil
	}
	c.window, c.zone = turns.RollingWindow(ch.Policy, at)
	if c.carriesOver, err = turns.CarriesOver(ctx, ch.Policy); err != nil {
		return airingCycle{}, fmt.Errorf("read accepted channel schedule %s: %w", ch.ID, err)
	}
	if !c.carriesOver {
		return c, nil
	}
	_, turnEpoch, turned := timeline.WindowTurn(ch.Desired, epoch, c.window, c.zone, at)
	if !turned {
		return c, nil
	}
	slots, err := turns.TurnedWindow(ctx, ch.ID, at, turnEpoch)
	if err != nil {
		return airingCycle{}, fmt.Errorf("arrange channel %s's next window: %w", ch.ID, err)
	}
	c.slots, c.epoch = slots, turnEpoch
	return c, nil
}

// effectivePlayoutAnchor enforces the persisted timeline origin. A live channel without
// one is corrupt control-plane state; guessing would let the encoder and guide diverge.
func effectivePlayoutAnchor(ch channelstore.Channel) (time.Time, error) {
	if ch.PlayoutAnchor.IsZero() {
		return time.Time{}, fmt.Errorf("channel %s has no playout anchor", ch.ID)
	}
	return ch.PlayoutAnchor, nil
}
