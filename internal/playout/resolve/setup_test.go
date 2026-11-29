package resolve

import (
	"context"
	"sync"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
)

// setSubtitles gives a hand-built resolver the subtitle readers New takes from Config.
func setSubtitles(r *Resolver, tracks LibrarySubtitleReader, cues SubtitleCues) {
	r.librarySubtitles, r.subtitleCues = tracks, cues
}

// countingCycle is stubCycle that counts the arrangements it computes, so a broadcast-path test
// can assert the resolver never asks for the mutable authoring preview.
type countingCycle struct {
	stubCycle
	mu    sync.Mutex
	calls int
}

func (c *countingCycle) CyclePreview(ctx context.Context, id string, at time.Time) (
	time.Time, []schedule.Slot, schedule.ActiveRuleAttribution, time.Duration, error,
) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return c.stubCycle.CyclePreview(ctx, id, at)
}

func (c *countingCycle) TurnedWindow(ctx context.Context, id string, at, _ time.Time) ([]schedule.Slot, error) {
	_, slots, _, _, err := c.CyclePreview(ctx, id, at)
	return slots, err
}

func (c *countingCycle) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// stubChannels serves one mutable channel, so a test can change a lineup or policy mid-run. It
// returns the row exactly as stored: a channel that has not gone live has a zero PlayoutAnchor,
// and a test that needs an anchored channel sets one (#1639).
type stubChannels struct {
	mu sync.Mutex
	ch channelstore.Channel
}

func (s *stubChannels) GetChannel(context.Context, string) (channelstore.Channel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ch, nil
}

func (s *stubChannels) set(mutate func(*channelstore.Channel)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mutate(&s.ch)
}
