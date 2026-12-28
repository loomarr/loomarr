package records

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/media/creative"
)

// turnoverFixture is a store of clips that air, arriving at t0 on the download run-1.
type turnoverFixture struct {
	Combined
	t  *testing.T
	t0 time.Time
}

func newTurnoverFixture(t *testing.T, newStore NewStoreFunc) turnoverFixture {
	t.Helper()
	f := turnoverFixture{t: t, Combined: newStore(t), t0: time.Unix(1_900_000_000, 0).UTC()}
	saveAcquisitionRun(t, f.Combined, "run-1")
	return f
}

func (f turnoverFixture) row(hash, run string, d pipelinestate.Disposition) {
	f.t.Helper()
	if err := f.UpsertClipPipeline(f.t.Context(), pipelinestate.ClipPipeline{
		ClipHash: hash, AcquisitionID: run, Stage: pipelinestate.StageFinish,
		Status: pipelinestate.StatusDone, Disposition: d, EnrolledAt: f.t0, UpdatedAt: f.t0,
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f turnoverFixture) add(name, run string, d pipelinestate.Disposition, airings int) string {
	f.t.Helper()
	c := clipAt("turnover/"+name+".mp4", name, clips.Commercial, 30_000)
	if err := f.UpsertClip(f.t.Context(), Clip{Clip: c, UpdatedAt: f.t0}); err != nil {
		f.t.Fatal(err)
	}
	f.row(c.Hash, run, d)
	f.compared(c.Hash)
	// Thirty days apart, so most of the airing rows are past the age they are kept for.
	for i := range airings {
		at := f.t0.Add(time.Duration(i) * 30 * 24 * time.Hour)
		if _, err := f.RecordClipPlay(f.t.Context(), []string{"channel-a", "channel-b"}[i%2], c.Hash, at, at); err != nil {
			f.t.Fatal(err)
		}
	}
	return c.Hash
}

// compared marks a clip as the identity job does once it has compared it with the others.
func (f turnoverFixture) compared(hash string) {
	f.t.Helper()
	if err := f.MarkClipsCompared(f.t.Context(), []string{hash}); err != nil {
		f.t.Fatal(err)
	}
}

func (f turnoverFixture) merge(loser, survivor string, at time.Time) {
	f.t.Helper()
	if err := f.MergeInferiorCopy(f.t.Context(), InferiorCopy{ClipHash: loser, SourceHash: loser, SurvivorHash: survivor, DecidedAt: at}); err != nil {
		f.t.Fatal(err)
	}
}

func (f turnoverFixture) want(airings int, worn, fresh []string) {
	f.t.Helper()
	f.wantWear(clips.Wear{Airings: airings}, worn, fresh)
}

func (f turnoverFixture) wantWear(wear clips.Wear, worn, fresh []string) {
	f.t.Helper()
	got, err := f.ClipTurnover(f.t.Context(), wear)
	if err != nil {
		f.t.Fatal(err)
	}
	want := clips.Turnover{Worn: map[string]bool{}, Fresh: map[string]bool{}}
	for _, hash := range worn {
		want.Worn[hash] = true
	}
	for _, hash := range fresh {
		want.Fresh[hash] = true
	}
	if !maps.Equal(got.Worn, want.Worn) || !maps.Equal(got.Fresh, want.Fresh) {
		f.t.Fatalf("worn by %+v the turnover is %+v, want %+v", wear, got, want)
	}
}

// testListedClipsWear pins that an ad also wears out by its time on a Tunarr channel's filler list
// (#5154): the time between two looks that both found it there, however often it leaves and returns, and
// none of it from before it was let go. Its airings still count on their own.
func testListedClipsWear(t *testing.T, newStore NewStoreFunc) {
	f := newTurnoverFixture(t, newStore)
	ready := pipelinestate.DispositionReady
	listed, other := f.add("listed", "run-1", ready, 0), f.add("other", "run-1", ready, 0)
	watched, byHand := f.add("watched", "run-1", ready, 5), f.add("by hand", "", ready, 0)
	now := f.t0
	look := func(after time.Duration, hashes ...string) {
		t.Helper()
		now = now.Add(after)
		if err := f.MarkListedClips(t.Context(), hashes, now, 2*time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	wear := func(d time.Duration) clips.Wear { return clips.Wear{Airings: 5, Listed: d} }

	look(0, listed, byHand, "no-such-clip")
	f.wantWear(wear(time.Second), []string{watched}, []string{listed, other, byHand}) // no time has passed
	look(time.Hour, listed, byHand)
	look(2*time.Hour, listed, byHand) // as long as may lie between two looks
	f.wantWear(wear(3*time.Hour), []string{watched, listed}, []string{other})
	f.wantWear(wear(3*time.Hour+time.Second), []string{watched}, []string{listed, other, byHand})
	f.wantWear(clips.Wear{Listed: 3 * time.Hour}, []string{listed}, []string{watched, other})
	f.wantWear(clips.Wear{}, nil, []string{listed, other, watched, byHand})

	// Nobody looked for too long, the clock went back, and it was off the lists for a while: none counts.
	look(2*time.Hour+time.Second, listed)
	look(-30*time.Minute, listed)
	look(time.Hour)
	look(time.Hour, listed)
	f.wantWear(wear(3*time.Hour+time.Second), []string{watched}, []string{listed, other, byHand})
	f.row(listed, "run-1", ready) // the pipeline writes its row
	look(time.Hour, listed, other)
	f.wantWear(wear(4*time.Hour), []string{watched, listed}, []string{other, byHand})

	// Two copies of an ad are one ad, and its time is theirs together.
	look(time.Hour, listed, other)
	f.merge(listed, other, now)
	f.wantWear(wear(6*time.Hour), []string{watched, other}, []string{byHand})
	f.wantWear(wear(6*time.Hour+time.Second), []string{watched}, []string{byHand, other})

	// Let go, it gains nothing, and it starts from none when it comes back.
	if retired, err := f.RetireReadyClip(t.Context(), other, now); err != nil || !retired {
		t.Fatalf("RetireReadyClip = %v, %v; want it retired", retired, err)
	}
	if err := f.MarkFilesMoved(t.Context(), other, now); err != nil {
		t.Fatal(err)
	}
	look(time.Hour, other)
	if back, err := f.ReadmitClip(t.Context(), other, "run-1", now); err != nil || !back {
		t.Fatalf("ReadmitClip = %v, %v; want it back", back, err)
	}
	f.row(other, "run-1", ready)
	f.compared(other)
	look(time.Hour, other)
	f.wantWear(wear(time.Second), []string{watched}, []string{other}) // the one added by hand had its time
	look(time.Hour, other)
	f.wantWear(wear(time.Hour), []string{watched, other}, nil)
}

// testClipTurnover pins which clips wear out by their airings (#5154): the fetched ones on air, by every
// airing the household watched on any channel, long ago ones included. The rest are fresh from
// the day they arrive until they are settled, whoever added them and whatever the pipeline writes.
func testClipTurnover(t *testing.T, newStore NewStoreFunc) {
	f := newTurnoverFixture(t, newStore)
	often := f.add("often", "run-1", pipelinestate.DispositionReady, 10)
	enough := f.add("enough", "run-1", pipelinestate.DispositionReady, 5)
	notYet := f.add("not yet", "run-1", pipelinestate.DispositionReady, 4)
	byHand := f.add("by hand", "", pipelinestate.DispositionReady, 1)
	byHandOften := f.add("by hand, often", "", pipelinestate.DispositionReady, 10)
	f.add("rejected", "run-1", pipelinestate.DispositionRejected, 10)
	f.add("rejected, new", "run-1", pipelinestate.DispositionRejected, 0)
	f.want(5, []string{often, enough}, []string{notYet, byHand})
	f.want(10, []string{often}, []string{enough, notYet, byHand})

	if err := f.SettleClips(t.Context(), []string{notYet, enough}); err != nil {
		t.Fatal(err)
	}
	f.row(notYet, "run-1", pipelinestate.DispositionReady)
	f.want(10, []string{often}, []string{byHand})

	if retired, err := f.RetireReadyClip(t.Context(), often, f.t0); err != nil || !retired {
		t.Fatalf("RetireReadyClip = %v, %v; want it retired", retired, err)
	}
	f.want(5, []string{enough}, []string{byHand})

	// A clip that comes back is an arrival like any other.
	if err := f.SettleClips(t.Context(), []string{often}); err != nil {
		t.Fatal(err)
	}
	if err := f.MarkFilesMoved(t.Context(), often, f.t0); err != nil {
		t.Fatal(err)
	}
	if back, err := f.ReadmitClip(t.Context(), often, "run-1", f.t0); err != nil || !back {
		t.Fatalf("ReadmitClip = %v, %v; want it back", back, err)
	}
	f.want(11, nil, []string{byHand, byHandOften}) // the pipeline has yet to pass it
	f.row(often, "run-1", pipelinestate.DispositionReady)
	f.want(11, nil, []string{byHand, byHandOften}) // the library may have come to hold another copy
	f.compared(often)
	f.want(11, nil, []string{byHand, byHandOften, often})
}

// testCopiesAreNotFresh pins that an ad the library already holds never counts as a fresh one (#5154).
// Whether it does is known once the clip has been compared with the others, and when two copies are
// merged the one that stays has the place of the one that goes.
func testCopiesAreNotFresh(t *testing.T, newStore NewStoreFunc) {
	f := newTurnoverFixture(t, newStore)
	ready := pipelinestate.DispositionReady
	c := clipAt("turnover/new.mp4", "new", clips.Commercial, 30_000)
	if err := f.UpsertClip(t.Context(), Clip{Clip: c, UpdatedAt: f.t0}); err != nil {
		t.Fatal(err)
	}
	f.row(c.Hash, "run-1", ready)
	f.want(5, nil, nil)
	// The reel splitter fingerprints the clips it checks a reel against, compared or not.
	if err := f.UpsertClipFingerprint(t.Context(), c.Hash, creative.Algorithm, frames(1, 2, 3)); err != nil {
		t.Fatal(err)
	}
	f.want(5, nil, nil)
	f.compared(c.Hash)
	f.row(c.Hash, "run-1", ready)
	f.want(5, nil, []string{c.Hash})

	held, better := f.add("held", "run-1", ready, 0), f.add("better", "run-1", ready, 0)
	if err := f.SettleClips(t.Context(), []string{held}); err != nil {
		t.Fatal(err)
	}
	f.merge(held, better, f.t0)
	f.want(5, nil, []string{c.Hash})

	repost := f.add("repost", "run-1", ready, 0)
	f.merge(repost, better, f.t0)
	f.want(5, nil, []string{c.Hash})

	// Of two that are both new, one is.
	twin := f.add("twin", "run-1", ready, 0)
	f.merge(twin, c.Hash, f.t0)
	f.want(5, nil, []string{c.Hash})
}

// testCountUnplacedArrivals pins which downloads hold off the next replacement (#5154): the recent ones
// that took no place in an ad set, whatever became of them. A clip added by hand is no download, one the
// pipeline still works on is on its way, and a reel that is cut counts as its pieces.
func testCountUnplacedArrivals(t *testing.T, newStore NewStoreFunc) {
	f := newTurnoverFixture(t, newStore)
	ctx := t.Context()
	want := func(when string, since time.Time, want map[string]int) {
		t.Helper()
		got, err := f.CountUnplacedArrivals(ctx, since)
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(got, want) {
			t.Fatalf("%s: arrivals = %v, want %v", when, got, want)
		}
	}
	kept := func(when string, since time.Time, wantPlaced, wantSpare map[string]int) {
		t.Helper()
		placed, spare, err := f.CountKeptArrivals(ctx, since)
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(placed, wantPlaced) || !maps.Equal(spare, wantSpare) {
			t.Fatalf("%s: kept arrivals = %v with a place and %v without, want %v and %v", when, placed, spare, wantPlaced, wantSpare)
		}
	}
	none := map[string]int{}
	want("an empty store", f.t0, none)
	kept("an empty store", f.t0, none, none)

	arrive := func(name, gap string, d pipelinestate.Disposition) string {
		t.Helper()
		hash := f.add(name, "run-1", d, 0)
		if err := f.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{{
			ID: name, AcquisitionID: "run-1", SourceID: "archive:classic", Provider: "archive", RemoteID: name,
			SourceURL: "https://archive.org/details/" + name, MediaPath: name + ".mp4", ClipHash: hash, Gap: gap,
			StagingPath: ".loomarr-acquisitions/run-1/" + name + ".mp4", SidecarPath: name + ".info.json",
			MediaSHA256: strings.Repeat("a", 64), MediaBytes: 1, State: acquisition.ArtifactConsumed, CompletedAt: f.t0, UpdatedAt: f.t0,
		}}); err != nil {
			t.Fatal(err)
		}
		return hash
	}
	ready := arrive("ready", "era:1994", pipelinestate.DispositionReady)
	gone := arrive("gone", "era:1994", pipelinestate.DispositionReady)
	arrive("rejected", "", pipelinestate.DispositionRejected)
	arrive("running", "era:1994", pipelinestate.DispositionRunning)
	reel := arrive("reel", "role:psa:1994", pipelinestate.DispositionComplete)
	piece := clipAt("turnover/piece.mp4", "piece", clips.PSA, 30_000)
	piece.ParentHash = reel
	if err := f.UpsertClip(ctx, Clip{Clip: piece, UpdatedAt: f.t0}); err != nil {
		t.Fatal(err)
	}
	f.row(piece.Hash, "run-1", pipelinestate.DispositionReady)
	f.add("by hand", "", pipelinestate.DispositionReady, 0)
	// Two that wait on a person: a clip, and a reel whose cuts do.
	arrive("asking", "era:1998", pipelinestate.DispositionReview)
	uncut := clipAt("turnover/uncut.mp4", "uncut", clips.Commercial, 600_000)
	uncut.IsComposite = true
	if err := f.UpsertClip(ctx, Clip{Clip: uncut, UpdatedAt: f.t0}); err != nil {
		t.Fatal(err)
	}
	f.row(uncut.Hash, "run-1", pipelinestate.DispositionReview)
	if retired, err := f.RetireReadyClip(ctx, gone, f.t0); err != nil || !retired {
		t.Fatalf("RetireReadyClip = %v, %v; want it retired", retired, err)
	}
	want("before any is settled", f.t0, map[string]int{"era:1994": 2, "era:1998": 1, "": 2, "role:psa:1994": 1})
	want("later", f.t0.Add(time.Second), map[string]int{})
	kept("before any is settled", f.t0, none, map[string]int{"era:1994": 2, "era:1998": 1, "role:psa:1994": 1})

	if err := f.SettleClips(ctx, []string{ready}); err != nil {
		t.Fatal(err)
	}
	want("with one in its place", f.t0, map[string]int{"era:1994": 1, "era:1998": 1, "": 2, "role:psa:1994": 1})
	kept("with one in its place", f.t0, map[string]int{"era:1994": 1}, map[string]int{"era:1994": 1, "era:1998": 1, "role:psa:1994": 1})
	kept("later", f.t0.Add(time.Second), none, none)

	// One that comes back arrives when it does, not when it first came.
	later := f.t0.Add(time.Hour)
	if err := f.MarkFilesMoved(ctx, gone, f.t0); err != nil {
		t.Fatal(err)
	}
	if back, err := f.ReadmitClip(ctx, gone, "run-1", later); err != nil || !back {
		t.Fatalf("ReadmitClip = %v, %v; want it back", back, err)
	}
	f.row(gone, "run-1", pipelinestate.DispositionReady)
	want("after one came back", later, map[string]int{"era:1994": 1})

	// Two copies of an ad are one ad, so one of the two downloads replaced nothing.
	later = later.Add(time.Hour)
	f.merge(arrive("repost", "era:1996", pipelinestate.DispositionReady), ready, later)
	f.merge(f.add("a copy without a download", "", pipelinestate.DispositionReady, 0), ready, later)
	want("after two were merged away", later, map[string]int{"era:1996": 1})
	kept("after two were merged away", later, none, none)
	want("after that", later.Add(time.Second), map[string]int{})
}

// testRetireWornClip pins that one fresh clip lets one worn clip go and no more, and that nothing is
// written when either has changed (#5154).
func testRetireWornClip(t *testing.T, newStore NewStoreFunc) {
	f := newTurnoverFixture(t, newStore)
	ready := pipelinestate.DispositionReady
	first, second := f.add("first", "run-1", ready, 5), f.add("second", "run-1", ready, 5)
	settled, fresh := f.add("settled", "run-1", ready, 0), f.add("fresh", "run-1", ready, 0)
	gone, rejected := f.add("gone", "run-1", ready, 0), f.add("rejected", "run-1", pipelinestate.DispositionRejected, 0)
	byHand := f.add("by hand", "", ready, 5)
	if err := f.SettleClips(t.Context(), []string{settled}); err != nil {
		t.Fatal(err)
	}
	if retired, err := f.RetireReadyClip(t.Context(), gone, f.t0); err != nil || !retired {
		t.Fatalf("RetireReadyClip = %v, %v; want it retired", retired, err)
	}
	retire := func(worn, by string, want bool) {
		t.Helper()
		got, err := f.RetireWornClip(t.Context(), worn, by, f.t0)
		if err != nil || got != want {
			t.Fatalf("RetireWornClip = %v, %v; want %v", got, err, want)
		}
	}
	for _, by := range []string{settled, gone, rejected, "no-such-clip"} {
		retire(first, by, false)
	}
	retire(byHand, fresh, false)
	f.want(5, []string{first, second}, []string{fresh})

	retire(first, fresh, true)
	f.want(5, []string{second}, nil)
	row, _, err := f.GetClipPipeline(t.Context(), first)
	if err != nil || !row.FilesDeletedAt.Equal(f.t0) {
		t.Fatalf("the worn clip's files were let go at %v, %v; want %v", row.FilesDeletedAt, err, f.t0)
	}
	retire(second, fresh, false)
	f.want(5, []string{second}, nil)
}
