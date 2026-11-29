// Package guide is internal playout's read side (§9.1): what a channel airs when, as the XMLTV
// guide, Loomarr's own time grid and the stored upcoming airings list it.
//
//	channelstore.Channel.Desired → the accepted cycle reconciliation committed for broadcast
//	CyclePreview                 → the forecast of every rolling window not yet on air
//	timeline.BroadcastsBetween   → the shared walk that turns either into wall-clock programmes
//
// Every port it holds is a read. The accepted cycle is read here (AcceptedCycle) and nowhere else,
// so the encoder, which airs it through internal/playout/resolve, and the guide, which lists it,
// cannot disagree about the window on air. Only resolve and the composition root import it.
package guide

import (
	"context"
	"log/slog"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
)

// CyclePreviewer is the scheduling surface playout reads, satisfied by *channels.Engine.
//
// Narrowed to reads deliberately: neither the guide nor the encoder may reconcile, push to Tunarr,
// or mutate anything. Playout is a READ of the schedule, and a narrow interface makes that
// structural rather than a rule someone has to remember.
type CyclePreviewer interface {
	CyclePreview(ctx context.Context, channelID string, at time.Time) (
		resolvedAt time.Time, slots []schedule.Slot, active schedule.ActiveRuleAttribution,
		window time.Duration, err error)
	WindowTurner
	// ForecastKey is the guide cache's key: a hash of every input CyclePreview reads from the
	// channel row and the install settings at `at`. ok=false means compute instead.
	ForecastKey(ctx context.Context, ch channelstore.Channel, at time.Time) (uint64, bool)
	// WithPlannedBreaks is TurnedWindow's second half over an arrangement already in hand: the
	// slots walked from turnAnchor with each break at its planned length, as a new slice. The
	// guide applies it to its cached forecast of the next window so it lists that window as it
	// airs.
	WithPlannedBreaks(ctx context.Context, channelID string, turnAnchor time.Time, slots []schedule.Slot) []schedule.Slot
	// Calendar is the holiday calendar the arrangement reads, so the cycle cache keys on it.
	Calendar() schedule.Calendar
}

// WindowTurner is the slice of the schedule the accepted cycle reads to turn a rolling window
// before reconcile commits the next one (#1675).
type WindowTurner interface {
	// RollingWindow and CarriesOver are the inputs of the rolling-window turn (#1675), resolved
	// exactly as reconcile resolves them, so playout turns the window where reconcile will.
	RollingWindow(policy schedule.ChannelPolicy, at time.Time) (time.Duration, *time.Location)
	CarriesOver(ctx context.Context, policy schedule.ChannelPolicy) (bool, error)
	// TurnedWindow is the next window as it airs before reconcile commits it: CyclePreview's
	// cycle with each break at the length reconcile planned for it ahead of the turn (#3838 step
	// 2). A read like the rest: reconcile is the only writer of the break plans.
	TurnedWindow(ctx context.Context, channelID string, at, turnAnchor time.Time) ([]schedule.Slot, error)
}

// TitleReader is the one store method provenance needs.
//
// Narrowed to a single method deliberately, the same way CyclePreviewer is: the guide READS
// acquisition state and must not be able to mutate it. A structural guarantee beats a rule
// someone has to remember.
type TitleReader interface {
	GetTitle(ctx context.Context, key provision.Key) (provision.Record, error)
}

// ChannelReader is the one store method both broadcast and guide need. Broadcast reads Desired,
// the accepted cycle reconciliation committed; guide also keys its forecast cache on the row
// through Engine.ForecastKey when it forecasts a future rolling window (see cyclecache.go).
// Narrowed like the readers above: both are reads, and neither path may mutate the channel it
// observes.
type ChannelReader interface {
	GetChannel(ctx context.Context, id string) (channelstore.Channel, error)
}

// Guide answers "what does this channel air across [from, to)". Build one with New; the zero value
// is not wired to anything.
type Guide struct {
	engine CyclePreviewer
	now    func() time.Time
	// titles resolves a block's acquisition record for the grid's provenance line. Nil ⇒ the
	// line is simply absent, which is the right degradation: a guide without provenance is
	// still a guide.
	titles TitleReader
	// itemFacts answers the guide's metadata for a library item id from the Library's tables; nil
	// leaves the guide without descriptions, and any other id has none.
	itemFacts librarystore.LibraryItemFactsReader
	log       *slog.Logger
	// channels reads the accepted cycle and the channel the arranged-cycle cache fingerprints, and
	// cycles is that cache (cyclecache.go). Without cycles the guide computes every forecast live,
	// so tests and any install that skips the wiring still get correct (merely slower) listings.
	channels ChannelReader
	cycles   *cycleCache
}

// Config is what New wires a Guide from. Every reader but Engine and Channels is optional and
// degrades the way its Guide field documents.
type Config struct {
	// Engine is the schedule the guide reads.
	Engine CyclePreviewer
	// Channels reads the accepted cycle and the channel the arranged-cycle cache fingerprints.
	Channels ChannelReader
	// Titles resolves a block's acquisition record for the grid's provenance line.
	Titles TitleReader
	// ItemFacts answers the guide's metadata for a library item id.
	ItemFacts librarystore.LibraryItemFactsReader
	// Now is the clock.
	Now func() time.Time
	// Log is the structured logger; nil logs nothing.
	Log *slog.Logger
}

// New returns a Guide wired from cfg, with its arranged-cycle cache.
func New(cfg Config) *Guide {
	return &Guide{
		engine:    cfg.Engine,
		now:       cfg.Now,
		titles:    cfg.Titles,
		itemFacts: cfg.ItemFacts,
		log:       cfg.Log,
		channels:  cfg.Channels,
		cycles:    newCycleCache(time.Now),
	}
}
