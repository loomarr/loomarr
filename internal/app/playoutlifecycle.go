package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/playout/backendtransition"
	"github.com/loomarr/loomarr/internal/playout/timeline"
)

func durableInternalTransportPlayable(
	ctx context.Context,
	st interface {
		GetChannel(context.Context, string) (channelstore.Channel, error)
	},
	checkpoint lifecycleCheckpoint,
	channelID string,
) (bool, error) {
	channel, err := st.GetChannel(ctx, channelID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read channel %s: %w", channelID, err)
	}
	snapshot, err := checkpoint.Snapshot(ctx)
	if err != nil {
		return false, fmt.Errorf("read backend checkpoint: %w", err)
	}
	return schedule.InternalTransportPlayable(
		channel.Status, channel.Policy, snapshot.PublishedInternal,
	), nil
}

type playoutAdmissionGate struct{ open atomic.Bool }

func (g *playoutAdmissionGate) Available() bool { return g != nil && g.open.Load() }

type lifecycleOrigin interface {
	StopChannel(string)
	StopAll()
}

type lifecycleCheckpoint interface {
	Snapshot(context.Context) (backendtransition.Snapshot, error)
}

// postgresPlayoutLifecycle keeps process-local delivery aligned with durable channel and backend
// publication state. Notifications are the commit latency path; fail-closed StopAll plus full
// reconciliation on every subscription is the notification-loss recovery path.
type postgresPlayoutLifecycle struct {
	store      store.ChannelStore
	handle     invalidationHandle // what listen subscribes through
	checkpoint lifecycleCheckpoint
	origin     lifecycleOrigin
	gate       *playoutAdmissionGate
	log        *slog.Logger
	listen     func(
		context.Context,
		invalidationHandle,
		func(context.Context) error,
		func(context.Context, store.Invalidation) error,
	) error
	schedulesMu sync.Mutex
	schedules   map[string]acceptedTimeline
	now         func() time.Time // nil is time.Now
}

// Start runs the lifecycle as a worker of owner and returns once the first durable catch-up opens
// admission (or fails).
func (l *postgresPlayoutLifecycle) Start(ctx context.Context, owner *generationLifecycle) error {
	if l == nil || l.store == nil || l.checkpoint == nil || l.origin == nil || l.gate == nil || owner == nil {
		return fmt.Errorf("postgres playout lifecycle is incomplete")
	}
	first := make(chan error, 1)
	owner.goRun(func(context.Context) { l.run(ctx, first) })
	select {
	case err := <-first:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *postgresPlayoutLifecycle) run(ctx context.Context, first chan<- error) {
	initial := true
	backoff := 100 * time.Millisecond
	for {
		l.closeAdmission()
		becameReady := false
		listen := l.listen
		if listen == nil {
			listen = store.ListenInvalidations
		}
		err := listen(ctx, l.handle, func(readyCtx context.Context) error {
			if err := l.reconcileAll(readyCtx); err != nil {
				return err
			}
			l.gate.open.Store(true)
			becameReady = true
			if initial {
				first <- nil
				initial = false
			}
			return nil
		}, l.apply)
		l.closeAdmission()
		if ctx.Err() != nil {
			if initial {
				first <- ctx.Err()
			}
			return
		}
		if initial && !becameReady {
			first <- err
			return
		}
		if l.log != nil {
			l.log.Warn("playout lifecycle: durable listener lost; local playout closed",
				"err", err, "retry_in", backoff)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 5*time.Second {
			backoff *= 2
			if backoff > 5*time.Second {
				backoff = 5 * time.Second
			}
		}
	}
}

func (l *postgresPlayoutLifecycle) closeAdmission() {
	l.gate.open.Store(false)
	l.origin.StopAll()
}

func (l *postgresPlayoutLifecycle) reconcileAll(ctx context.Context) error {
	snapshot, err := l.checkpoint.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("read backend checkpoint: %w", err)
	}
	channels, err := l.store.ListChannels(ctx)
	if err != nil {
		return fmt.Errorf("list channels: %w", err)
	}
	for _, channel := range channels {
		l.rememberSchedule(channel)
		if !schedule.InternalTransportPlayable(
			channel.Status, channel.Policy, snapshot.PublishedInternal,
		) {
			l.origin.StopChannel(channel.ID)
		}
	}
	return nil
}

func (l *postgresPlayoutLifecycle) apply(ctx context.Context, event store.Invalidation) error {
	switch event.Kind {
	case store.InvalidationChannel:
		if event.ChannelID == "" {
			return fmt.Errorf("channel invalidation has no channel id")
		}
		scheduleChanged := l.onAirMoved(ctx, event.ChannelID, event.ScheduleVersion)
		// Payload state preserves an off-air transition even if a later resume is already
		// durable by the time this notification is handled.
		if !event.Status.Reconcilable() || event.Status == schedule.StatusEmpty ||
			schedule.IsTunarrBackend(event.Backend) {
			l.origin.StopChannel(event.ChannelID)
			return nil
		}
		if schedule.IsInternalBackend(event.Backend) {
			if scheduleChanged {
				l.origin.StopChannel(event.ChannelID)
			}
			return nil
		}
		snapshot, err := l.checkpoint.Snapshot(ctx)
		if err != nil {
			return fmt.Errorf("read backend checkpoint for channel %s: %w", event.ChannelID, err)
		}
		if !snapshot.PublishedInternal || scheduleChanged {
			l.origin.StopChannel(event.ChannelID)
		}
		return nil

	case store.InvalidationSetting:
		if event.Key != backendtransition.CheckpointSettingKey {
			return nil
		}
		snapshot, err := backendtransition.ParseSnapshot(event.Value)
		if err != nil {
			return fmt.Errorf("decode committed backend checkpoint: %w", err)
		}
		if snapshot.PublishedInternal {
			return nil
		}
		channels, err := l.store.ListChannels(ctx)
		if err != nil {
			return fmt.Errorf("list channels for backend cutover: %w", err)
		}
		for _, channel := range channels {
			if channel.Status.Reconcilable() && channel.Status != schedule.StatusEmpty &&
				!schedule.HasExplicitPlayoutBackend(channel.Policy) {
				l.origin.StopChannel(channel.ID)
			}
		}
		return nil

	default:
		return fmt.Errorf("unknown durable invalidation kind %q", event.Kind)
	}
}

// acceptedTimeline is a channel's committed cycle as this replica last saw it: its fingerprint,
// and the cycle and anchor the encoder walks, so a new version can be judged by what it airs.
type acceptedTimeline struct {
	version string
	slots   []schedule.Slot
	anchor  time.Time
}

// rememberSchedule records a channel's latest committed cycle. Initial catch-up primes the map
// from the rows it lists.
func (l *postgresPlayoutLifecycle) rememberSchedule(ch channelstore.Channel) {
	l.schedulesMu.Lock()
	defer l.schedulesMu.Unlock()
	if l.schedules == nil {
		l.schedules = make(map[string]acceptedTimeline)
	}
	l.schedules[ch.ID] = acceptedTimeline{store.ChannelScheduleVersion(ch), ch.Desired, ch.PlayoutAnchor}
}

// onAirMoved applies reconcile's stop rule on this replica (timeline.OnAirChanged): a committed
// cycle with a new fingerprint stops the channel only when it changes what is on air now. A
// re-size or an edit later in the cycle reaches the packager at its next lookup. A change is
// reported only when an earlier version is known; an empty version from an older sender is not
// evidence of a changed cycle. A row that cannot be read fails closed, as a stop.
func (l *postgresPlayoutLifecycle) onAirMoved(ctx context.Context, channelID, version string) bool {
	if channelID == "" || version == "" {
		return false
	}
	l.schedulesMu.Lock()
	previous, known := l.schedules[channelID]
	l.schedulesMu.Unlock()
	if known && previous.version == version {
		return false
	}
	var ch channelstore.Channel
	var err error
	if l.store != nil {
		ch, err = l.store.GetChannel(ctx, channelID)
	}
	if l.store == nil || err != nil {
		l.schedulesMu.Lock()
		if l.schedules == nil {
			l.schedules = make(map[string]acceptedTimeline)
		}
		l.schedules[channelID] = acceptedTimeline{version: version}
		l.schedulesMu.Unlock()
		return known
	}
	l.rememberSchedule(ch)
	if !known {
		return false
	}
	now := l.clock()
	return timeline.OnAirChanged(previous.slots, previous.anchor, ch.Desired, ch.PlayoutAnchor,
		now, now.Add(timeline.OnAirLookahead))
}

func (l *postgresPlayoutLifecycle) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}
