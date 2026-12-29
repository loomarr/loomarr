package fetch_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/fetch"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/testkit"
)

// openLedgerStore is the real, migrated store, so the ledger's behaviour is the shipped one.
func openLedgerStore(t *testing.T) records.Combined {
	t.Helper()
	db, err := records.Open(t.Context(), testkit.MigratedSQLiteDSN(t), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func ledgerItem(src fetch.Source) acquisition.DownloadItem {
	return acquisition.DownloadItem{Kind: string(src.Kind), SourceID: src.ID, RemoteID: src.RemoteID, URL: src.URL,
		DurationMS: src.DurationMS, Height: src.Height, Gap: src.Gap}
}

// resting reads what the ledger holds for an item, and when it is next tried.
func resting(t *testing.T, ledger acquisition.DownloadLedger, item acquisition.DownloadItem) (time.Time, bool) {
	t.Helper()
	all, err := ledger.RestingDownloads(t.Context(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	at, ok := all[item.Key()]
	return at, ok
}

// An item that was downloaded before and yields nothing now has gone from its provider. It counts as a
// failure, so it rests rather than being asked for at every check.
func TestRun_AnItemWantedAgainThatIsGoneIsRemembered(t *testing.T) {
	ledger := openLedgerStore(t)
	src := fetch.Source{ID: "9000a1", Kind: fetch.Archive, URL: "https://archive.org/details/item-1", RemoteID: "item-1", Again: true}
	ing := fetch.New(fetch.Downloaders{fetch.Archive: downloaderFunc(func(context.Context, fetch.Source, string) (fetch.DownloadResult, error) {
		return fetch.DownloadResult{}, nil
	})}, t.TempDir(), &testkit.ArtifactWriter{}, discardLog()).WithLedger(ledger)
	if res := ing.Run(t.Context(), []fetch.Source{src}); res.Failed != 1 || res.Empty != 0 {
		t.Fatalf("result = %+v, want one failure", res)
	}
	if _, ok := resting(t, ledger, ledgerItem(src)); !ok {
		t.Fatal("the item was not remembered")
	}
}

// One that cannot even be sized, as a deleted item cannot, counts as a failure too, so it comes to rest.
// It does not stop its neighbours, and a batch refused for room counts nothing, since it is tried again.
// The same holds for one the failed-download record retries (#5160), and not for one a listing has just
// offered.
func TestPrepare_AnItemNoListingOffersThatCannotBeSizedIsRemembered(t *testing.T) {
	const gone, there = "https://archive.org/details/gone", "https://archive.org/details/there"
	refused := errors.New("video unavailable")
	for name, c := range map[string]struct {
		cause        error
		again, retry bool
	}{
		"wanted again, nothing to fetch":     {cause: fetch.ErrNothingToFetch, again: true},
		"wanted again, the provider refuses": {cause: refused, again: true},
		"retried, nothing to fetch":          {cause: fetch.ErrNothingToFetch, retry: true},
		"retried, the provider refuses":      {cause: refused, retry: true},
	} {
		t.Run(name, func(t *testing.T) {
			ledger := openLedgerStore(t)
			meter := &capacityMeter{measurement: storagegovernor.Measurement{
				ID: "disk", TotalBytes: 600 * storagegovernor.GiB, FreeBytes: 400 * storagegovernor.GiB,
			}}
			budget := int64(20 * storagegovernor.GiB)
			ing := fetch.New(fetch.Downloaders{fetch.Archive: perSourceDownloader{
				budgets:  map[string]storagegovernor.MediaBudget{there: {WriteCeilingBytes: storagegovernor.GiB, ReservationBytes: storagegovernor.GiB}},
				estimate: map[string]error{gone: c.cause},
				download: func(context.Context, fetch.Source, string) (fetch.DownloadResult, error) {
					return fetch.DownloadResult{Fetched: 1}, nil
				},
			}}, t.TempDir(), &testkit.ArtifactWriter{}, discardLog()).WithLedger(ledger).
				WithStorageGovernor(storagegovernor.New(meter, func(storagegovernor.Domain) storagegovernor.Policy {
					return storagegovernor.Policy{SoftBudgetBytes: budget}
				}))
			lost := fetch.Source{ID: "9000a1", Kind: fetch.Archive, URL: gone, RemoteID: "gone", Again: c.again, Retry: c.retry}
			neighbour := fetch.Source{ID: "9000a1", Kind: fetch.Archive, URL: there, RemoteID: "there", Again: c.again, Retry: c.retry}

			budget = 1
			if _, err := ing.Prepare(t.Context(), []fetch.Source{lost, neighbour}, storagegovernor.Automatic); err == nil {
				t.Fatal("Prepare found room, want a refusal")
			}
			if _, ok := resting(t, ledger, ledgerItem(lost)); ok {
				t.Fatal("a batch with no room counted a failure")
			}

			budget = 20 * storagegovernor.GiB
			unseen := fetch.Source{ID: "9000a1", Kind: fetch.Archive, URL: gone, RemoteID: "unseen"}
			for attempt, batch := range []struct {
				sources          []fetch.Source
				fetched, skipped int
			}{
				{sources: []fetch.Source{lost, neighbour}, fetched: 1},
				{sources: []fetch.Source{lost}},
				{sources: []fetch.Source{lost, unseen}, skipped: 1},
			} {
				plan, err := ing.Prepare(t.Context(), batch.sources, storagegovernor.Automatic)
				if err != nil {
					t.Fatal(err)
				}
				if res := plan.Run(t.Context()); res.Failed != 1 || res.Fetched != batch.fetched || res.Skipped != batch.skipped {
					t.Fatalf("result = %+v, want one failure, %d fetched and %d skipped", res, batch.fetched, batch.skipped)
				}
				due, err := ledger.ClaimDueDownloads(t.Context(), time.Now().Add(100*24*time.Hour), time.Now(), 5)
				if err != nil || len(due) != 1 || due[0].DownloadItem != ledgerItem(lost) || due[0].Failures != attempt+1 {
					t.Fatalf("remembered = %+v, %v; want the lost item with %d failures", due, err, attempt+1)
				}
			}
		})
	}
}

// A provider that does not answer says nothing about the item, so an outage counts no failure: a batch
// of nothing else is refused, and beside an item that can be fetched the unanswered one is skipped.
func TestPrepare_AnUnansweredEstimateCountsNoFailure(t *testing.T) {
	const silent, there = "https://archive.org/details/silent", "https://archive.org/details/there"
	outage := &url.Error{Op: "Get", URL: silent, Err: &net.DNSError{Err: "no such host", Name: "archive.invalid"}}
	ledger := openLedgerStore(t)
	ing := fetch.New(fetch.Downloaders{fetch.Archive: perSourceDownloader{
		budgets:  map[string]storagegovernor.MediaBudget{there: {WriteCeilingBytes: storagegovernor.GiB, ReservationBytes: storagegovernor.GiB}},
		estimate: map[string]error{silent: fmt.Errorf("archive: metadata: %w", outage)},
		download: func(context.Context, fetch.Source, string) (fetch.DownloadResult, error) {
			return fetch.DownloadResult{Fetched: 1}, nil
		},
	}}, t.TempDir(), &testkit.ArtifactWriter{}, discardLog()).WithLedger(ledger).
		WithStorageGovernor(storagegovernor.New(&capacityMeter{measurement: storagegovernor.Measurement{
			ID: "disk", TotalBytes: 600 * storagegovernor.GiB, FreeBytes: 400 * storagegovernor.GiB,
		}}, func(storagegovernor.Domain) storagegovernor.Policy {
			return storagegovernor.Policy{SoftBudgetBytes: 20 * storagegovernor.GiB}
		}))
	retried := fetch.Source{ID: "9000a1", Kind: fetch.Archive, URL: silent, RemoteID: "silent", Retry: true}
	wantedAgain := fetch.Source{ID: "9000a1", Kind: fetch.Archive, URL: silent, RemoteID: "silent-2", Again: true}
	neighbour := fetch.Source{ID: "9000a1", Kind: fetch.Archive, URL: there, RemoteID: "there", Retry: true}

	if _, err := ing.Prepare(t.Context(), []fetch.Source{retried, wantedAgain}, storagegovernor.Automatic); !errors.Is(err, outage) {
		t.Fatalf("Prepare in an outage = %v, want its cause, so the batch waits", err)
	}
	plan, err := ing.Prepare(t.Context(), []fetch.Source{retried, wantedAgain, neighbour}, storagegovernor.Automatic)
	if err != nil {
		t.Fatal(err)
	}
	if res := plan.Run(t.Context()); res.Failed != 0 || res.Fetched != 1 || res.Skipped != 2 {
		t.Fatalf("result = %+v, want the neighbour fetched and the two unanswered skipped", res)
	}
	if due, err := ledger.ClaimDueDownloads(t.Context(), time.Now().Add(100*24*time.Hour), time.Now(), 5); err != nil || len(due) != 0 {
		t.Fatalf("remembered = %+v, %v; want no failure counted", due, err)
	}
}

// A download that fails is remembered with its next attempt, and the pass counts it as a failure.
func TestRun_FailedItemIsRememberedForARetry(t *testing.T) {
	ledger := openLedgerStore(t)
	src := fetch.Source{ID: "9000a1", Kind: fetch.YouTube, URL: "https://example.invalid/watch/1", RemoteID: "item-1", DurationMS: 30_000, Height: 480}
	ing := fetch.New(fetch.Downloaders{fetch.YouTube: downloaderFunc(func(context.Context, fetch.Source, string) (fetch.DownloadResult, error) {
		return fetch.DownloadResult{}, errors.New("video unavailable")
	})}, t.TempDir(), &testkit.ArtifactWriter{}, discardLog()).WithLedger(ledger)

	res := ing.Run(t.Context(), []fetch.Source{src})
	if res.Failed != 1 || res.Deferred != 0 {
		t.Fatalf("result = %+v, want one failure", res)
	}
	retryAt, ok := resting(t, ledger, ledgerItem(src))
	if !ok {
		t.Fatal("the failed item was not remembered")
	}
	if wait := time.Until(retryAt); wait < 5*time.Hour || wait > 7*time.Hour {
		t.Fatalf("first retry in %v, want the first delay (about 6h)", wait)
	}

	// The retry carries what the item was; a second failure counts and waits longer.
	due, err := ledger.ClaimDueDownloads(t.Context(), time.Now().Add(7*time.Hour), time.Now().Add(8*time.Hour), 5)
	if err != nil || len(due) != 1 || due[0].DownloadItem != ledgerItem(src) || due[0].Failures != 1 {
		t.Fatalf("due = %+v %v, want the item with one failure", due, err)
	}
	if res = ing.Run(t.Context(), []fetch.Source{src}); res.Failed != 1 {
		t.Fatalf("second result = %+v", res)
	}
	all, _ := ledger.ClaimDueDownloads(t.Context(), time.Now().Add(100*24*time.Hour), time.Now().Add(101*24*time.Hour), 5)
	if len(all) != 1 || all[0].Failures != 2 {
		t.Fatalf("after the second failure = %+v, want two counted", all)
	}
}

// A download that works clears whatever the item's failures had built up.
func TestRun_SuccessForgetsEarlierFailures(t *testing.T) {
	ledger := openLedgerStore(t)
	src := fetch.Source{ID: "9000a1", Kind: fetch.YouTube, URL: "https://example.invalid/watch/2", RemoteID: "item-2"}
	if _, err := ledger.RecordDownloadFailure(t.Context(), ledgerItem(src), "earlier", time.Now()); err != nil {
		t.Fatal(err)
	}
	ing := fetch.New(fetch.Downloaders{fetch.YouTube: downloaderFunc(func(context.Context, fetch.Source, string) (fetch.DownloadResult, error) {
		return fetch.DownloadResult{Fetched: 1}, nil
	})}, t.TempDir(), &testkit.ArtifactWriter{}, discardLog()).WithLedger(ledger)

	if res := ing.Run(t.Context(), []fetch.Source{src}); res.Fetched != 1 || res.Failed != 0 {
		t.Fatalf("result = %+v", res)
	}
	if _, ok := resting(t, ledger, ledgerItem(src)); ok {
		t.Fatal("a downloaded item is still remembered as failed")
	}
}

// No room is a temporary cause: the item waits, the pass reports it deferred and not failed, and no
// failure is counted against the item however often the room is missing.
func TestRun_NoRoomDefersWithoutCountingAFailure(t *testing.T) {
	ledger := openLedgerStore(t)
	meter := &capacityMeter{measurement: storagegovernor.Measurement{
		ID: "disk", TotalBytes: 64 * storagegovernor.GiB, FreeBytes: 20 * storagegovernor.GiB,
	}}
	governor := storagegovernor.New(meter, func(storagegovernor.Domain) storagegovernor.Policy {
		return storagegovernor.Policy{SoftBudgetBytes: 10 * storagegovernor.GiB}
	})
	downloader := estimatingDownloader{
		budget: storagegovernor.MediaBudget{WriteCeilingBytes: storagegovernor.GiB, ReservationBytes: 4 * storagegovernor.GiB},
		download: func(context.Context, fetch.Source, string) (fetch.DownloadResult, error) {
			t.Fatal("downloaded with no room")
			return fetch.DownloadResult{}, nil
		},
	}
	src := fetch.Source{ID: "9000a1", Kind: fetch.YouTube, URL: "https://example.invalid/watch/3", RemoteID: "item-3"}
	ing := fetch.New(fetch.Downloaders{fetch.YouTube: downloader}, t.TempDir(), &testkit.ArtifactWriter{}, discardLog()).
		WithStorageGovernor(governor).WithLedger(ledger)

	for range 3 {
		meter.measurement.FreeBytes = 20 * storagegovernor.GiB
		plan, err := ing.Prepare(t.Context(), []fetch.Source{src}, storagegovernor.Automatic)
		if err != nil {
			t.Fatal(err)
		}
		meter.measurement.FreeBytes = 7 * storagegovernor.GiB // the room goes after the run was queued
		res := plan.Run(t.Context())
		if res.Failed != 0 || res.Deferred != 1 {
			t.Fatalf("result = %+v, want the item deferred and no failure", res)
		}
	}
	retryAt, ok := resting(t, ledger, ledgerItem(src))
	if !ok {
		t.Fatal("the deferred item was not remembered, so nothing would try it again")
	}
	if wait := time.Until(retryAt); wait <= 0 || wait > 2*acquisition.DownloadWait {
		t.Fatalf("deferred item is tried again in %v, want about %v", wait, acquisition.DownloadWait)
	}
	due, err := ledger.ClaimDueDownloads(t.Context(), time.Now().Add(3*acquisition.DownloadWait), time.Now().Add(4*acquisition.DownloadWait), 5)
	if err != nil || len(due) != 1 || due[0].Failures != 0 {
		t.Fatalf("due = %+v %v, want the item with no failures counted", due, err)
	}
}

// A downloader that reports the storage governor refused it mid-run is the same temporary cause.
func TestRun_CapacityRefusalFromTheDownloaderDefers(t *testing.T) {
	ledger := openLedgerStore(t)
	src := fetch.Source{ID: "9000a1", Kind: fetch.YouTube, URL: "https://example.invalid/watch/4", RemoteID: "item-4"}
	ing := fetch.New(fetch.Downloaders{fetch.YouTube: downloaderFunc(func(context.Context, fetch.Source, string) (fetch.DownloadResult, error) {
		return fetch.DownloadResult{}, &fetch.CapacityError{Decision: storagegovernor.Decision{
			Snapshot: storagegovernor.Snapshot{Reason: storagegovernor.ReasonLibraryLimit},
		}}
	})}, t.TempDir(), &testkit.ArtifactWriter{}, discardLog()).WithLedger(ledger)

	res := ing.Run(t.Context(), []fetch.Source{src})
	if res.Failed != 0 || res.Deferred != 1 {
		t.Fatalf("result = %+v, want deferred and no failure", res)
	}
}
