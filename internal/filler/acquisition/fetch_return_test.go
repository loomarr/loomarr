package acquisition_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/listing"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/source"
)

const testRest = 180 * 24 * time.Hour

// rested is an ad of a year that was fetched from the retry fixture's source and let go.
func (fx *retryFixture) rested(id string, year int) acquisition.RestedAd {
	key := acquisition.RemoteIdentity{Provider: "archive", SourceID: "9000a1", RemoteID: id}.Key()
	fx.states[key] = acquisition.RemoteCatalogued
	return acquisition.RestedAd{DownloadItem: fx.item(id), Clip: "clip-" + id, Title: id,
		Facts: listing.Facts{Role: clips.Commercial, Era: pod.EraRange{From: year, To: year}}}
}

// returns gives the fixture's fetcher sets that are short of so many ads of the nineties, and the ads
// that have rested.
func (fx *retryFixture) returns(t *testing.T, short int, ads ...acquisition.RestedAd) {
	t.Helper()
	fx.fetcher.WithCoverageGaps(func(context.Context) (acquisition.CoverageGaps, error) {
		return gapsOf(ads90s(short)), nil
	}).WithReturns(func(_ context.Context, goneBefore time.Time) ([]acquisition.RestedAd, error) {
		if want := fx.now.Add(-testRest); !goneBefore.Equal(want) {
			t.Errorf("asked for the ads gone before %v, want %v", goneBefore, want)
		}
		return ads, nil
	}, func() time.Duration { return testRest })
}

func ads90s(short int) pod.Need { return ads(nineties, short) }

func dated(id string, year int) source.Item {
	return source.Item{ID: id, URL: "https://archive.org/details/" + id, Title: id + " commercial", ObservedYear: year}
}

// An ad the household has seen comes back only for what the sources cannot fill, the longest gone first,
// and only where it fits.
func TestFetch_RestedAdsFillWhatTheSourcesCannot(t *testing.T) {
	fx := newRetryFixture(t)
	fx.stub.offers = []source.Item{dated("new-1", 1994)}
	fx.returns(t, 3, fx.rested("eighties", 1985), fx.rested("gone-1", 1991), fx.rested("gone-2", 1995), fx.rested("gone-3", 1996))

	res := fx.run(t)
	if want := []string{"new-1", "gone-1", "gone-2"}; res.Queued != 3 || !slices.Equal(fx.stub.queuedNames(), want) {
		t.Fatalf("queued = %v (%+v), want %v", fx.stub.queuedNames(), res, want)
	}
	if fx.stub.queuedGaps[1] != "era:1991" || !slices.Equal(fx.stub.queuedAgain, []string{"gone-1", "gone-2"}) {
		t.Errorf("gaps %v, again %v; want each by its year, and only the returning two asked for again", fx.stub.queuedGaps, fx.stub.queuedAgain)
	}
}

// What a source still has waiting is new to the household, so it goes first although this check's cap
// left it for the next.
func TestFetch_NoAdReturnsWhileASourceHasNewOnesWaiting(t *testing.T) {
	fx := newRetryFixture(t)
	for _, id := range []string{"n1", "n2", "n3", "n4", "n5", "n6", "n7"} {
		fx.stub.offers = append(fx.stub.offers, dated(id, 1994))
	}
	fx.returns(t, 7, fx.rested("gone-1", 1991))
	fx.run(t) // five a check
	if len(fx.stub.queued) != 5 || len(fx.stub.queuedAgain) != 0 {
		t.Fatalf("queued = %v, want five new ones and none again", fx.stub.queuedNames())
	}
}

// A returning ad is claimed until its file arrives, so no later pass queues it twice, and one that fails
// is retried like any other download and then rests.
func TestFetch_AReturningAdIsQueuedOnceAndRetriedWhenItFails(t *testing.T) {
	fx := newRetryFixture(t)
	fx.returns(t, 3, fx.rested("gone-1", 1991))
	fx.run(t)
	fx.now = fx.now.Add(5 * time.Hour)
	fx.run(t)
	if !slices.Equal(fx.stub.queuedNames(), []string{"gone-1"}) {
		t.Fatalf("queued = %v, want it once while its download runs", fx.stub.queuedNames())
	}

	fx.fail(t, "gone-1")
	fx.now = fx.now.Add(7 * time.Hour)
	fx.run(t)
	if !slices.Equal(fx.stub.queuedAgain, []string{"gone-1", "gone-1"}) {
		t.Fatalf("asked again for %v, want the failed one retried as an item wanted again", fx.stub.queuedAgain)
	}
	fx.fail(t, "gone-1")
	fx.fail(t, "gone-1")
	fx.now = fx.now.Add(acquisition.DownloadRest - time.Hour)
	fx.run(t)
	if len(fx.stub.queued) != 2 {
		t.Fatalf("queued = %v, want it left to rest after three failures", fx.stub.queuedNames())
	}
}

// With room for only part of them the rest wait an hour, and a source that is off gets none back.
func TestFetch_ReturningAdsWaitForRoomAndForTheirSource(t *testing.T) {
	fx := newRetryFixture(t)
	other := fx.rested("elsewhere", 1990)
	other.SourceID = "9000a9"
	fx.returns(t, 3, other, fx.rested("gone-1", 1991), fx.rested("gone-2", 1992))
	fx.stub.room = 1
	fx.run(t)
	if !slices.Equal(fx.stub.queuedNames(), []string{"gone-1"}) {
		t.Fatalf("queued = %v, want the one there was room for", fx.stub.queuedNames())
	}
	if fx.stub.asks || fx.fetcher.WaitingForRoom().Bytes != 0 {
		t.Fatal("fetching asks for the returning ad's room, want it left to the storage governor")
	}
	fx.stub.room = 0
	fx.now = fx.now.Add(acquisition.DownloadWait + time.Minute)
	fx.run(t)
	if !slices.Equal(fx.stub.queuedNames(), []string{"gone-1", "gone-2"}) {
		t.Fatalf("queued = %v, want the other an hour later", fx.stub.queuedNames())
	}
}

// An item that came by two sources, and two items with the same bytes, are one ad: it fills one place, and
// one claim holds for all of them.
func TestFetch_AnAdSeveralSourcesBroughtReturnsOnce(t *testing.T) {
	fx := newRetryFixture(t)
	second := fx.stub.sources[0]
	second.ID = "9000a2"
	fx.stub.sources = append(fx.stub.sources, second)
	first := fx.rested("gone-1", 1991)
	elsewhere, twin := first, fx.rested("gone-1-twin", 1991)
	elsewhere.SourceID, elsewhere.Clip, twin.Clip = second.ID, "other-bytes", first.Clip
	fx.returns(t, 3, first, elsewhere, twin)

	fx.run(t)
	fx.now = fx.now.Add(5 * time.Hour)
	fx.run(t)
	if !slices.Equal(fx.stub.queuedNames(), []string{"gone-1"}) {
		t.Fatalf("queued = %v, want the ad once", fx.stub.queuedNames())
	}
}

// A source that could not be checked may have new ads, and is asked again soon.
func TestFetch_NoAdReturnsInAPassWhoseCheckFailed(t *testing.T) {
	fx := newRetryFixture(t)
	fx.returns(t, 3, fx.rested("gone-1", 1991))
	fx.stub.enumErr = errors.New("unavailable")
	fx.run(t)
	if len(fx.stub.queued) != 0 {
		t.Fatalf("queued = %v, want none", fx.stub.queuedNames())
	}
	fx.stub.enumErr = nil
	fx.run(t)
	if !slices.Equal(fx.stub.queuedNames(), []string{"gone-1"}) {
		t.Fatalf("queued = %v, want it once the source was checked", fx.stub.queuedNames())
	}
}

// What a source that is not due has waiting is left to it, except an item whose download failed: that one
// rests, so it holds no place for itself.
func TestFetch_AWaitingItemKeepsAnAdAwayUnlessItRests(t *testing.T) {
	fx := newRetryFixture(t)
	due := fx.stub.sources[0]
	due.ID = "9000a2"
	fx.stub.sources[0].LastCheckedAt, fx.stub.sources[0].Every = fx.now, 24*time.Hour
	fx.stub.sources = append(fx.stub.sources, due)
	fx.stub.waiting = map[string]map[string]source.Item{"9000a1": {"new-1": dated("new-1", 1994)}}
	fx.returns(t, 1, fx.rested("gone-1", 1991))
	fx.run(t)
	if len(fx.stub.queued) != 0 {
		t.Fatalf("queued = %v, want the place left to the new ad", fx.stub.queuedNames())
	}
	fx.fail(t, "new-1")
	fx.run(t)
	if !slices.Equal(fx.stub.queuedNames(), []string{"gone-1"}) {
		t.Fatalf("queued = %v, want the rested ad", fx.stub.queuedNames())
	}
}

// A returning ad is not retried while its source is checked by hand only.
func TestFetch_AReturningAdWaitsForItsSourceToBeAutomatic(t *testing.T) {
	fx := newRetryFixture(t)
	fx.returns(t, 3, fx.rested("gone-1", 1991))
	fx.run(t)
	fx.fail(t, "gone-1")
	fx.stub.sources[0].NeverFetch = true
	fx.now = fx.now.Add(7 * time.Hour)
	fx.run(t)
	if len(fx.stub.queued) != 1 {
		t.Fatalf("queued = %v, want no retry", fx.stub.queuedNames())
	}
	fx.stub.sources[0].NeverFetch = false
	fx.now = fx.now.Add(7 * time.Hour)
	fx.run(t)
	if len(fx.stub.queued) != 2 {
		t.Fatalf("queued = %v, want the retry", fx.stub.queuedNames())
	}
}

// A person asking one source for new clips gets new ones, and an unreadable list stops the pass.
func TestFetch_OnlyAnUnattendedPassBringsAdsBack(t *testing.T) {
	fx := newRetryFixture(t)
	fx.returns(t, 3, fx.rested("gone-1", 1991))
	if _, err := fx.fetcher.RunSource(t.Context(), "9000a1"); err != nil || len(fx.stub.queued) != 0 {
		t.Fatalf("queued = %v, %v; want none", fx.stub.queuedNames(), err)
	}
	broken := errors.New("broken")
	fx.fetcher.WithReturns(func(context.Context, time.Time) ([]acquisition.RestedAd, error) { return nil, broken },
		func() time.Duration { return testRest })
	if _, err := fx.fetcher.Run(t.Context()); !errors.Is(err, broken) {
		t.Fatalf("err = %v, want the failed read reported", err)
	}
}
