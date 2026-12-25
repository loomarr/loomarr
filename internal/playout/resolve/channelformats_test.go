package resolve

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// lineup is a channel of one programme. Arranging its cycle waits for held, ignoring its context as
// real arranging does; reading its programme's video fails with videoErr, or with its context's error.
type lineup struct {
	stubCycle
	item               string
	cycleErr, videoErr error
	held               chan struct{} // nil arranges at once
}

func (l *lineup) CyclePreview(context.Context, string, time.Time) (
	time.Time, []schedule.Slot, schedule.ActiveRuleAttribution, time.Duration, error,
) {
	if l.held != nil {
		<-l.held
	}
	return time.Time{}, []schedule.Slot{{Kind: schedule.SlotProgram, LibraryItemID: l.item}},
		schedule.ActiveRuleAttribution{}, 0, l.cycleErr
}

func (l *lineup) LibraryPlayingVideo(ctx context.Context, itemID string) (librarystore.LibraryStream, bool, error) {
	if err := errors.Join(ctx.Err(), l.videoErr); err != nil {
		return librarystore.LibraryStream{}, false, err
	}
	if itemID == "uhd" {
		return librarystore.LibraryStream{Codec: "hevc", Width: 3840, Height: 2160}, true, nil
	}
	return librarystore.LibraryStream{Codec: "h264", Width: 1920, Height: 1080}, true, nil
}

// gpuHost encodes on a GPU that airs every premium format.
type gpuHost struct{}

func (gpuHost) Profile(context.Context, int) playout.Profile {
	return playout.Profile{Width: 1920, Height: 1080, Framerate: 25, Encoder: encode.EncoderNVENC}
}
func (gpuHost) ToneCurve() media.ToneCurve { return media.DefaultToneCurve }

func lineupSource(l *lineup, owner func(func(context.Context)) bool) PackagerSource {
	return PackagerSource{Res: New(Config{Engine: l, Now: time.Now, LibraryVideo: l, Encoders: gpuHost{}, Go: owner})}
}

// wantPremium asks as a tune does, prepared to wait five seconds, and checks the answer and how long
// it took. It returns once the derivation the ask started has finished or is held.
func wantPremium(t *testing.T, s PackagerSource, step string, want ffargs.FormatClass, wait time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	began := time.Now()
	if got := s.Premium(ctx, "ch"); got != want || time.Since(began) != wait {
		t.Fatalf("%s: premium = %q after %v; want %q after %v", step, got, time.Since(began), want, wait)
	}
	synctest.Wait()
}

// A tune that gives up on a slow lineup still teaches the next one: the derivation finishes behind
// it, and the next tune has the answer with no wait, even while another derivation is held up.
func TestPremiumAnswerTooLateForOneTuneServesTheNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &lineup{item: "uhd", held: make(chan struct{})}
		s := lineupSource(l, nil)
		wantPremium(t, s, "first tune", "", 5*time.Second)
		l.held <- struct{}{}
		synctest.Wait()
		wantPremium(t, s, "next tune", ffargs.Format4KSDR, 0)
		close(l.held)
	})
}

// A lineup that changes is served from the last answer once, and from the new one after that.
func TestPremiumFollowsTheLineupBehindTheTune(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &lineup{item: "hd"}
		s := lineupSource(l, nil)
		wantPremium(t, s, "first tune", "", 0)
		l.item = "uhd"
		wantPremium(t, s, "tune that finds the 4K", "", 0)
		wantPremium(t, s, "tune after it", ffargs.Format4KSDR, 0)
		l.item = "hd"
		wantPremium(t, s, "tune that finds it gone", ffargs.Format4KSDR, 0)
		wantPremium(t, s, "tune after that", "", 0)
	})
}

// A derivation that fails leaves the last answer standing, whichever read failed: a programme whose
// video cannot be read may be the one that warrants the 4K. A channel that is gone is forgotten.
func TestPremiumKeepsTheLastAnswerThroughAFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &lineup{item: "uhd"}
		s := lineupSource(l, nil)
		wantPremium(t, s, "first tune", ffargs.Format4KSDR, 0)

		l.cycleErr = errors.New("store is busy")
		wantPremium(t, s, "cycle unreadable", ffargs.Format4KSDR, 0)
		wantPremium(t, s, "after it", ffargs.Format4KSDR, 0)
		l.cycleErr, l.videoErr = nil, errors.New("store is busy")
		wantPremium(t, s, "video unreadable", ffargs.Format4KSDR, 0)
		wantPremium(t, s, "after it", ffargs.Format4KSDR, 0)

		l.cycleErr, l.videoErr = store.ErrNotFound, nil
		wantPremium(t, s, "channel deleted", ffargs.Format4KSDR, 0)
		wantPremium(t, s, "after it", "", 0)
	})
}

// A derivation is its owner's work: it ends with the owner's context, not the tune's, and none
// starts once the owner is closing.
func TestPremiumDerivationBelongsToItsOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		life, end := context.WithCancel(t.Context())
		running := 0
		l := &lineup{item: "uhd", held: make(chan struct{})}
		s := lineupSource(l, func(run func(context.Context)) bool {
			if life.Err() != nil {
				return false
			}
			running++
			go run(life)
			return true
		})
		wantPremium(t, s, "tune before closing", "", 5*time.Second)
		end()
		close(l.held)
		synctest.Wait()
		wantPremium(t, s, "tune while closing", "", 0)
		if running != 1 {
			t.Fatalf("%d derivations started, want only the one before closing", running)
		}
	})
}
