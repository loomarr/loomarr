package channels_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels"
	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/playout/tunarr/tunarrtest"
)

// A lineup title that cannot air is recorded on the channel with why, so the channel page can say
// so (#4140): on the install four lineup titles never aired in six days and nothing said why. The
// record follows the library: once the title arrives it is gone, and its arrival is a library fact,
// so the window on air does not move.
func TestReconcile_RecordsTheTitlesThatCannotAir(t *testing.T) {
	const show = provision.Key("series:tvdb:90000601")
	const missing = provision.Key("movie:tmdb:90000699")
	entries, avail := twoRotatingShows(show)
	entries = append(entries, schedule.LineupEntry{Key: missing, Title: "Missing Film"})
	avail.movies = map[provision.Key]schedule.ResolvedProgram{}
	st := newStore(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	e := recencyEngine(t, st, avail, &now)
	seedShuffleChannel(t, st, "ua", entries)

	before := reconcileDesired(t, e, st, "ua")
	want := []schedule.UnairableTitle{{Key: missing, Title: "Missing Film", Reason: schedule.UnairableNotInLibrary}}
	if !slices.Equal(before.Findings.Unairable, want) {
		t.Fatalf("stored unairable %+v, want %+v", before.Findings.Unairable, want)
	}

	avail.movies[missing] = schedule.ResolvedProgram{LibraryItemID: "film-99", DurationMs: (95 * time.Minute).Milliseconds()}
	now = now.Add(2 * time.Hour)
	after := reconcileDesired(t, e, st, "ua")
	if len(after.Findings.Unairable) != 0 {
		t.Fatalf("the film arrived, still recorded as unairable: %+v", after.Findings.Unairable)
	}
	end := before.PlayoutAnchor.Add(24 * time.Hour)
	if was, is := programmes(before.Desired, before.PlayoutAnchor, end), programmes(after.Desired, after.PlayoutAnchor, end); fmt.Sprint(was) != fmt.Sprint(is) {
		t.Errorf("the film's arrival moved the window on air:\n before %v\n after  %v", was, is)
	}
}

// After an upgrade every title was still marked downloaded, but Loomarr had found none of their
// files, so the channels went off air and nothing said why (#3357). A downloaded title without a
// file is recorded apart from one that never arrived, for a film and a show alike.
func TestReconcile_TellsALostFileFromATitleThatNeverArrived(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	const film, show, coming, unknown = provision.Key("movie:tmdb:90000001"), provision.Key("series:tvdb:90000002"),
		provision.Key("movie:tmdb:90000003"), provision.Key("movie:tmdb:90000004")
	for _, rec := range []provision.Record{
		{Key: film, Title: provision.Title{MediaType: provision.Movie, TMDBID: 90000001}, State: provision.Available},
		{Key: show, Title: provision.Title{MediaType: provision.Series, TVDBID: 90000002}, State: provision.Available},
		{Key: coming, Title: provision.Title{MediaType: provision.Movie, TMDBID: 90000003}, State: provision.Downloading},
	} {
		if err := st.UpsertTitle(ctx, rec); err != nil {
			t.Fatalf("seed title %s: %v", rec.Key, err)
		}
	}
	seedChannel(t, st, "lost", 5, entry(string(film), "Lantern Road"), entry(string(show), "Harbour Nine"),
		entry(string(coming), "On Its Way"), entry(string(unknown), "Never Asked For"))

	ch := reconcileDesired(t, newEngine(st, tunarrtest.NewTunarr(), channels.NewStoreAvailability(ctx, st, nil, nil), nil), st, "lost")

	want := []schedule.UnairableTitle{
		{Key: film, Title: "Lantern Road", Reason: schedule.UnairableFileNotFound},
		{Key: show, Title: "Harbour Nine", Reason: schedule.UnairableFileNotFound},
		{Key: coming, Title: "On Its Way", Reason: schedule.UnairableNotInLibrary},
		{Key: unknown, Title: "Never Asked For", Reason: schedule.UnairableNotInLibrary},
	}
	if !slices.Equal(ch.Findings.Unairable, want) {
		t.Fatalf("stored unairable\n got %+v\nwant %+v", ch.Findings.Unairable, want)
	}
	why := schedule.WhyNothingToPlay(ch.Status, ch.Desired, ch.Findings)
	if why == nil || *why != (schedule.NothingToPlay{Reason: schedule.NothingToPlayFilesNotFound, Titles: 2}) {
		t.Fatalf("the channel says %+v, want two titles whose files are not found", why)
	}
}

// A title that finishes downloading without its file being found changes why the channel is off, but
// neither its lineup nor its status. Open screens hear of it anyway, and of nothing when nothing
// changed (#3357).
func TestReconcile_AnnouncesAChangeInWhyAChannelIsOff(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	const film = provision.Key("movie:tmdb:90000001")
	record := func(state provision.State) {
		t.Helper()
		rec := provision.Record{Key: film, Title: provision.Title{MediaType: provision.Movie, TMDBID: 90000001}, State: state}
		if err := st.UpsertTitle(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	record(provision.Downloading)
	seedChannel(t, st, "off", 5, entry(string(film), "Lantern Road"))
	notifier := &recordingChannelNotifier{}
	tun := tunarrtest.NewTunarr()
	// Each reconcile reads the title afresh, as one does a sweep later: an availability remembers a
	// title for a short while.
	reconcile := func() {
		t.Helper()
		avail := channels.NewStoreAvailability(ctx, st, nil, nil)
		reconcileDesired(t, newEngineWith(st, tun, avail, nil, channels.Config{Notifier: notifier}), st, "off")
	}
	reconcile()
	reconcile()
	settled := len(notifier.changes)

	reconcile()
	if got := len(notifier.changes); got != settled {
		t.Fatalf("a reconcile that found nothing new announced %d changes", got-settled)
	}

	record(provision.Available)
	reconcile()
	if got := len(notifier.changes); got != settled+1 {
		t.Fatalf("the reason changed, announced %d times, want once", got-settled)
	}
}
