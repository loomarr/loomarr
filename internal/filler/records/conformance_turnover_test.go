package records

import (
	"maps"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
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
	// Thirty days apart, so most of the airing rows are past the age they are kept for.
	for i := range airings {
		at := f.t0.Add(time.Duration(i) * 30 * 24 * time.Hour)
		if _, err := f.RecordClipPlay(f.t.Context(), []string{"channel-a", "channel-b"}[i%2], c.Hash, at, at); err != nil {
			f.t.Fatal(err)
		}
	}
	return c.Hash
}

func (f turnoverFixture) want(airings int, worn, fresh []string) {
	f.t.Helper()
	got, err := f.ClipTurnover(f.t.Context(), airings)
	if err != nil {
		f.t.Fatal(err)
	}
	want := clips.Turnover{Worn: map[string]bool{}, Fresh: map[string]time.Time{}}
	for _, hash := range worn {
		want.Worn[hash] = true
	}
	for _, hash := range fresh {
		want.Fresh[hash] = f.t0
	}
	if !maps.Equal(got.Worn, want.Worn) || !maps.EqualFunc(got.Fresh, want.Fresh, time.Time.Equal) {
		f.t.Fatalf("after %d airings the turnover is %+v, want %+v", airings, got, want)
	}
}

// testClipTurnover pins which clips have aired enough to make way (#5154): the fetched ones on air, by
// every airing the household watched on any channel, long ago ones included. The rest are fresh from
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
	f.want(11, nil, []string{byHand, byHandOften, often})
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
