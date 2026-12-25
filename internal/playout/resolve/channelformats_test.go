package resolve

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
)

// slowLineup is a channel whose cycle takes `takes` to arrange, airing item, or failing with err. It
// ignores its context until it is done, as arranging a cycle does.
type slowLineup struct {
	stubCycle
	takes time.Duration
	item  string
	err   error
}

func (c *slowLineup) CyclePreview(context.Context, string, time.Time) (
	time.Time, []schedule.Slot, schedule.ActiveRuleAttribution, time.Duration, error,
) {
	item, err := c.item, c.err
	time.Sleep(c.takes)
	return time.Time{}, []schedule.Slot{{Kind: schedule.SlotProgram, LibraryItemID: item}},
		schedule.ActiveRuleAttribution{}, 0, err
}

func formatsResolver(c *slowLineup) *Resolver {
	return New(Config{Engine: c, Now: time.Now, LibraryVideo: libraryVideoFake{
		"uhd": librarystore.LibraryStream{Codec: "hevc", Width: 3840, Height: 2160},
		"hd":  librarystore.LibraryStream{Codec: "h264", Width: 1920, Height: 1080},
	}})
}

// ask returns the channel's premium and how long the answer took.
func ask(t *testing.T, r *Resolver, patience time.Duration) (ffargs.FormatClass, time.Duration, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	began := time.Now()
	formats, err := r.ChannelFormats(ctx, "ch")
	return formats.Premium, time.Since(began), err
}

// A tune that gives up on a slow lineup still teaches the next one: the derivation finishes behind
// it, and the next tune has the answer with no wait at all.
func TestChannelFormatsAnswerTooLateForOneTuneServesTheNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := formatsResolver(&slowLineup{takes: 30 * time.Second, item: "uhd"})
		if _, waited, err := ask(t, r, 5*time.Second); !errors.Is(err, context.DeadlineExceeded) || waited != 5*time.Second {
			t.Fatalf("first ask: err %v after %v, want its own deadline at 5s", err, waited)
		}
		time.Sleep(26 * time.Second)
		if got, waited, err := ask(t, r, 5*time.Second); err != nil || got != ffargs.Format4KSDR || waited != 0 {
			t.Fatalf("next ask = %q, %v after %v; want the 4K format at once", got, err, waited)
		}
		time.Sleep(time.Minute)
	})
}

// A lineup that changes is served from the last answer once, and from the new one after that.
func TestChannelFormatsFollowTheLineupBehindTheTune(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lineup := &slowLineup{takes: time.Second, item: "hd"}
		r := formatsResolver(lineup)
		for i, want := range []struct {
			item    string
			premium ffargs.FormatClass
			waited  time.Duration
		}{
			{"hd", "", time.Second},
			{"uhd", "", 0},
			{"uhd", ffargs.Format4KSDR, 0},
			{"hd", ffargs.Format4KSDR, 0},
			{"hd", "", 0},
		} {
			lineup.item = want.item
			got, waited, err := ask(t, r, 5*time.Second)
			if err != nil || got != want.premium || waited != want.waited {
				t.Fatalf("ask %d = %q, %v after %v; want %q after %v", i, got, err, waited, want.premium, want.waited)
			}
			time.Sleep(2 * time.Second)
			synctest.Wait()
		}
	})
}

// A derivation that fails, or is cut short by its own bound, leaves the last answer standing; one
// for a channel that is gone forgets it.
func TestChannelFormatsKeepTheLastAnswerThroughAFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lineup := &slowLineup{item: "uhd"}
		r := formatsResolver(lineup)
		if got, _, err := ask(t, r, time.Second); err != nil || got != ffargs.Format4KSDR {
			t.Fatalf("first ask = %q, %v", got, err)
		}
		fail := func(name string, takes time.Duration, item string, err error) {
			t.Helper()
			synctest.Wait()
			lineup.takes, lineup.item, lineup.err = takes, item, err
			for range 2 {
				if got, waited, err := ask(t, r, time.Second); err != nil || got != ffargs.Format4KSDR || waited != 0 {
					t.Fatalf("%s: ask = %q, %v after %v; want the last answer at once", name, got, err, waited)
				}
				time.Sleep(3 * time.Minute)
			}
		}
		fail("unreadable lineup", 0, "uhd", errors.New("store is busy"))
		fail("overlong derivation", 2*time.Minute, "hd", nil)

		synctest.Wait()
		lineup.takes, lineup.err = 0, store.ErrNotFound
		_, _, _ = ask(t, r, time.Second)
		synctest.Wait()
		if got, _, err := ask(t, r, time.Second); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("a deleted channel still answers %q, %v", got, err)
		}
	})
}
