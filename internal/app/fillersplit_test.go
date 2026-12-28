package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	opsapi "github.com/loomarr/loomarr/internal/api/ops"
	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/operator"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/filler/storeadapter"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/events"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/platform/store/operationstore"
	"github.com/loomarr/loomarr/internal/testkit"
)

// splitFakeTools implements tools.MediaTools with chapter-only behaviour — the
// app-adapter tests exercise the WIRING (job id, SSE frames, store round-trip),
// not detection, which internal/filler's own suite covers.
type splitFakeTools struct {
	chapters []tools.Chapter
}

type blockingSplitTools struct {
	splitFakeTools
	started   chan struct{}
	cancelled chan struct{}
	release   chan struct{}
}

func (b blockingSplitTools) Chapters(ctx context.Context, _ string) ([]tools.Chapter, error) {
	close(b.started)
	select {
	case <-ctx.Done():
		close(b.cancelled)
		return nil, ctx.Err()
	case <-b.release:
		return nil, errors.New("released test split")
	}
}

type gatedSplitTools struct {
	splitFakeTools
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (f *gatedSplitTools) Cut(ctx context.Context, _ string, start, end int64, out string) error {
	f.calls.Add(1)
	if f.entered != nil {
		select {
		case f.entered <- struct{}{}:
		default:
		}
	}
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return os.WriteFile(out, []byte(fmt.Sprintf("cut %d-%d", start, end)), 0o644)
}

func (f splitFakeTools) Chapters(context.Context, string) ([]tools.Chapter, error) {
	return f.chapters, nil
}
func (f splitFakeTools) Boundaries(context.Context, string, int64, int64) ([]tools.Interval, []tools.Interval, error) {
	return nil, nil, nil
}
func (f splitFakeTools) Transcribe(context.Context, string, int64, int64) ([]tools.TranscriptSegment, error) {
	return nil, fmt.Errorf("no whisper in tests")
}
func (f splitFakeTools) Fingerprint(context.Context, string, int64, int64) (creative.Fingerprint, error) {
	return creative.Fingerprint{}, fmt.Errorf("no fingerprint in tests")
}
func (f splitFakeTools) KeyframesIn(context.Context, string, int64, int64, int) ([][]byte, error) {
	return nil, nil
}

func (f splitFakeTools) Keyframes(context.Context, string, int) ([][]byte, error) {
	return nil, fmt.Errorf("no keyframes in tests")
}

// ⚠ It must actually WRITE, and write something different per span. A segment's identity is the
// hash of its bytes (§10 V38c), so a `Cut` that wrote nothing leaves nothing to hash, and one that
// wrote identical bytes would make every segment of a reel the same clip — which is the correct
// outcome for identical content and therefore indistinguishable from the collapse bug this file
// now guards against. Returning a bare nil was safe only while nobody read the result.
func (f splitFakeTools) Cut(_ context.Context, _ string, start, end int64, out string) error {
	return os.WriteFile(out, []byte(fmt.Sprintf("cut %d-%d", start, end)), 0o644)
}

// compHash is the seeded compilation's IDENTITY, and compPath its LOCATION.
//
// ⚠ **They are deliberately different strings while the hash still honestly identifies the
// fixture bytes.** This fixture set `Hash` and `Path` to the same
// value, with a comment explaining that Split looks the clip up by id — which made the lookup
// appear to work no matter which of the two the code passed. Production hashes are 64 hex
// characters and never equal a path, so every key confusion in the split path was invisible here:
// `Confirm` looked the compilation up by path against a hash-keyed `GetClip` and could never
// commit a split at all (§10 V51a). Two distinct values is what makes that class visible.
const (
	compHash = "29cf23eb9e20e675b2ac2de1b2386d117a374be893842d7d4cb291931f0e55f1"
	compPath = "a3/f9/" + compHash + ".mp4"
)

func newSplitAdapter(t *testing.T, bus *events.Bus, withSplitter bool) (fillerServiceAdapter, records.Combined) {
	t.Helper()
	st := testkit.MigratedSQLiteStore(t)
	// A compilation to split.
	if err := st.UpsertClip(context.Background(), clipstore.Clip{Clip: clips.Clip{
		Hash: compHash,
		Path: compPath, Name: "1987.mp4", Role: clips.Commercial, DurationMs: 61_000,
	}, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	a := fillerServiceAdapter{
		bus: bus, newID: func() string { return "job-1" }, timeout: time.Minute,
		splitClips: storeadapter.NewSplit(st, nil),
		start:      testInteractiveOperationLauncher, operations: st,
	}
	if withSplitter {
		drop := t.TempDir()
		if err := os.MkdirAll(filepath.Join(drop, filepath.Dir(compPath)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(drop, compPath), []byte("compilation"), 0o644); err != nil {
			t.Fatal(err)
		}
		tools := splitFakeTools{chapters: []tools.Chapter{
			{StartMs: 0, EndMs: 30_000, Title: "Burger Barn"},
			{StartMs: 30_000, EndMs: 61_000, Title: "Brickle"},
		}}
		n := 0
		a.splitter = splitjob.NewSplitter(storeadapter.NewSplit(st, nil).Ports(), tools, nil, drop,
			func() time.Duration { return 10 * time.Second },
			func() string { n++; return fmt.Sprintf("sp_%d", n) }, time.Now, nil)
	}
	return a, st
}

func TestSplit_IsOwnedByApplicationGenerationNotRequest(t *testing.T) {
	st := testkit.MigratedSQLiteStore(t)
	if err := st.UpsertClip(t.Context(), clipstore.Clip{Clip: clips.Clip{
		Hash: compHash, Path: compPath, Name: "1987.mp4", DurationMs: 61_000,
	}, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	drop := t.TempDir()
	if err := os.MkdirAll(filepath.Join(drop, filepath.Dir(compPath)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(drop, compPath), []byte("compilation"), 0o644); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	cancelled := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	tools := blockingSplitTools{
		started: started, cancelled: cancelled, release: release,
	}
	splitter := splitjob.NewSplitter(storeadapter.NewSplit(st, nil).Ports(), tools, nil, drop,
		func() time.Duration { return 10 * time.Second }, func() string { return "sp-owned" }, time.Now, nil)
	lifecycle := newGenerationLifecycle(t.Context())
	application := &Application{lifecycle: lifecycle}
	a := fillerServiceAdapter{
		splitter: splitter, splitClips: storeadapter.NewSplit(st, nil),
		newID: func() string { return "split-owned" }, timeout: time.Minute,
		start: lifecycle.startInteractiveOperation, operations: st,
	}
	requestCtx, disconnect := context.WithCancel(t.Context())
	if _, err := a.Split(requestCtx, compHash); err != nil {
		t.Fatalf("Split: %v", err)
	}
	<-started
	disconnect()
	select {
	case <-cancelled:
		t.Fatal("request disconnect cancelled accepted split detection")
	default:
	}

	shutdown := make(chan error, 1)
	go func() { shutdown <- application.Shutdown(t.Context()) }()
	select {
	case err := <-shutdown:
		t.Fatalf("Shutdown returned before split detection stopped: %v", err)
	case <-cancelled:
	}
	if err := <-shutdown; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	operation, err := st.GetInteractiveOperation(t.Context(), "split-owned")
	if err != nil {
		t.Fatal(err)
	}
	if operation.Status != operationstore.InteractiveOperationError || operation.Error == "" || operation.CompletedAt.IsZero() {
		t.Fatalf("split operation = %+v, want durable cancellation outcome", operation)
	}
}

type markPipelineFiledFailureStore struct {
	records.Combined
	calls int
}

func (s *markPipelineFiledFailureStore) MarkPipelineComplete(context.Context, string, time.Time) error {
	s.calls++
	return errors.New("injected parent pipeline filing failure")
}

// Confirm is the operator's terminal decision for the remaining proposal. The composite row stays
// for lineage, but its pipeline row must leave Incoming's running/review conveyor; otherwise the UI
// claims the already-confirmed reel is still being prepared forever.
func TestConfirmSplit_FilesParentAfterOperatorAcceptsTheProposal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, st := newSplitAdapter(t, events.NewBus(), true)
	a.pipeline = filler.NewPipeline(st, storeadapter.NewPipelineClips(st), nil, filler.Budget{}, nil, time.Now, nil)
	if _, err := st.HoldClips(ctx, []string{compPath}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	proposal, err := a.splitter.Propose(ctx, compHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
		ClipHash: compHash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionReview, NextRun: time.Now().UTC(),
		EnrolledAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	if err := a.ConfirmSplit(ctx, proposal.ID, proposal.Segments); err != nil {
		t.Fatal(err)
	}
	parent, found, err := st.GetClipPipeline(ctx, compHash)
	if err != nil || !found {
		t.Fatalf("parent pipeline = (_, %v, %v), want row", found, err)
	}
	if parent.Disposition != pipelinestate.DispositionComplete {
		t.Fatalf("parent disposition = %q, want complete after the proposal was confirmed", parent.Disposition)
	}
	parentClip, err := st.GetClip(ctx, compHash)
	if err != nil {
		t.Fatal(err)
	}
	if parentClip.Held {
		t.Fatal("confirmed composite is still held, so its catalog group is invisible")
	}
	topLevel, err := st.ListClips(ctx, clipstore.ClipFilter{IncludeComposites: true, TopLevelOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(topLevel) != 1 || topLevel[0].Hash != compHash {
		t.Fatalf("top-level catalog = %+v, want the confirmed composite parent", topLevel)
	}
	conveyor, err := st.ListClipPipelines(ctx, pipelinestate.PipelineFilter{
		Dispositions: []pipelinestate.Disposition{pipelinestate.DispositionRunning, pipelinestate.DispositionReview},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range conveyor {
		if row.ClipHash == compHash {
			t.Fatal("confirmed composite still appears on the Incoming conveyor")
		}
	}
}

// The pieces of a reel are whoever's the reel is (#5136): cut by a person from one Loomarr fetched,
// they name its download, so they are let go like any downloaded ad. Cut again, a piece names one
// only if its reel still does and its own row did.
func TestConfirmSplit_PiecesNameTheReelsDownload(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		first, again string // the download the reel's row names at each cut
		theirs       bool   // whether one piece's row stops naming a download in between
	}{
		"a fetched reel":                             {first: "run-1", again: "run-1"},
		"a reel added by hand":                       {},
		"a fetched reel a person then added":         {first: "run-1"},
		"a fetched reel with a piece that is theirs": {first: "run-1", again: "run-1", theirs: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, now := context.Background(), time.Now().UTC()
			a, st := newSplitAdapter(t, events.NewBus(), true)
			if err := st.UpsertAcquisitionRun(ctx, acquisition.AcquisitionRun{
				ID: "run-1", Trigger: acquisition.TriggerSource, SourceID: "source", Status: acquisition.RunSuccess,
				Requested: 1, StartedAt: now, CompletedAt: now, UpdatedAt: now,
			}); err != nil {
				t.Fatal(err)
			}
			cut := func(download string) []pipelinestate.ClipPipeline {
				t.Helper()
				if _, err := st.HoldClips(ctx, []string{compPath}, now); err != nil {
					t.Fatal(err)
				}
				if err := st.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
					ClipHash: compHash, AcquisitionID: download, Stage: pipelinestate.StageSplit,
					Status: pipelinestate.StatusQueued, Disposition: pipelinestate.DispositionReview,
					EnrolledAt: now, UpdatedAt: now,
				}); err != nil {
					t.Fatal(err)
				}
				proposal, err := a.splitter.Propose(ctx, compHash)
				if err != nil {
					t.Fatal(err)
				}
				if err := a.ConfirmSplit(ctx, proposal.ID, proposal.Segments); err != nil {
					t.Fatal(err)
				}
				rows, err := st.ListClipPipelines(ctx, pipelinestate.PipelineFilter{})
				if err != nil {
					t.Fatal(err)
				}
				pieces := slices.DeleteFunc(rows, func(r pipelinestate.ClipPipeline) bool { return r.ClipHash == compHash })
				if len(pieces) != 2 {
					t.Fatalf("%d pieces have a row, want 2", len(pieces))
				}
				return pieces
			}

			pieces := cut(tc.first)
			for _, piece := range pieces {
				if piece.AcquisitionID != tc.first {
					t.Errorf("a piece names download %q, want its reel's %q", piece.AcquisitionID, tc.first)
				}
			}

			theirs := pieces[0]
			if tc.theirs {
				theirs.AcquisitionID = ""
				if err := st.UpsertClipPipeline(ctx, theirs); err != nil {
					t.Fatal(err)
				}
			}
			for _, piece := range cut(tc.again) {
				want := tc.again
				if tc.theirs && piece.ClipHash == theirs.ClipHash {
					want = ""
				}
				if piece.AcquisitionID != want {
					t.Errorf("after a second cut piece %s names download %q, want %q", piece.ClipHash, piece.AcquisitionID, want)
				}
			}
		})
	}
}

// A reel the pipeline is still working on, or has finished with, is refused before any cutting: the
// store would refuse the commit, after the whole reel had been cut.
func TestConfirmSplit_RefusesAReelThatIsNotWaitingBeforeCuttingIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		disposition pipelinestate.Disposition
		filed       bool
		want        error
	}{
		{name: "still running", disposition: pipelinestate.DispositionRunning, want: splitjob.ErrSplitParentNotWaiting},
		{name: "given up on", disposition: pipelinestate.DispositionComplete, want: splitjob.ErrSplitParentNotWaiting},
		{name: "not on the conveyor", want: splitjob.ErrSplitParentNotWaiting},
		{name: "already filed", disposition: pipelinestate.DispositionComplete, filed: true, want: splitjob.ErrSplitParentNotHeld},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			a, st := newSplitAdapter(t, events.NewBus(), false)
			drop := t.TempDir()
			if err := os.MkdirAll(filepath.Join(drop, filepath.Dir(compPath)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(drop, compPath), []byte("compilation"), 0o644); err != nil {
				t.Fatal(err)
			}
			cutter := &gatedSplitTools{splitFakeTools: splitFakeTools{chapters: []tools.Chapter{
				{StartMs: 0, EndMs: 30_000}, {StartMs: 30_000, EndMs: 61_000},
			}}}
			a.splitter = splitjob.NewSplitter(storeadapter.NewSplit(st, nil).Ports(), cutter, nil, drop,
				func() time.Duration { return 10 * time.Second }, func() string { return "sp_1" }, time.Now, nil)
			if !tc.filed {
				if _, err := st.HoldClips(ctx, []string{compPath}, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
			}
			proposal, err := a.splitter.Propose(ctx, compHash)
			if err != nil {
				t.Fatal(err)
			}
			if tc.disposition != "" {
				if err := st.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
					ClipHash: compHash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
					Disposition: tc.disposition, EnrolledAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
				}); err != nil {
					t.Fatal(err)
				}
			}

			if err := a.ConfirmSplit(ctx, proposal.ID, proposal.Segments); !errors.Is(err, tc.want) {
				t.Fatalf("ConfirmSplit = %v, want %v", err, tc.want)
			}
			if cuts := cutter.calls.Load(); cuts != 0 {
				t.Errorf("a refused confirm made %d cuts, want none", cuts)
			}
		})
	}
}

func TestConfirmSplit_CannotFailAfterTheReviewedGenerationCommits(t *testing.T) {
	ctx := context.Background()
	a, st := newSplitAdapter(t, events.NewBus(), true)
	if _, err := st.HoldClips(ctx, []string{compPath}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	proposal, err := a.splitter.Propose(ctx, compHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
		ClipHash: compHash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionReview, NextRun: time.Now().UTC(),
		EnrolledAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	failing := &markPipelineFiledFailureStore{Combined: st}
	a.splitClips = storeadapter.NewSplit(failing, nil)

	if err := a.ConfirmSplit(ctx, proposal.ID, proposal.Segments); err != nil {
		t.Fatalf("ConfirmSplit reported a failure after committing the generation: %v", err)
	}
	if failing.calls != 0 {
		t.Fatalf("outer post-commit parent filing calls = %d, want zero", failing.calls)
	}
	parent, found, err := st.GetClipPipeline(ctx, compHash)
	if err != nil || !found || parent.Disposition != pipelinestate.DispositionComplete {
		t.Fatalf("parent pipeline = %+v, found=%v, err=%v; want complete by the inner commit", parent, found, err)
	}
}

// No drop-folder ⇒ the typed unavailable error the API renders as a 409 naming
// the Settings remedy (§10, V34).
func TestSplit_NoDropFolderIsUnavailable(t *testing.T) {
	t.Parallel()
	a, _ := newSplitAdapter(t, events.NewBus(), false)
	if _, err := a.Split(context.Background(), compHash); !errors.Is(err, operator.ErrSplitUnavailable) {
		t.Errorf("Split without a splitter = %v, want ErrSplitUnavailable", err)
	}
	if err := a.ConfirmSplit(context.Background(), "sp_1", nil); !errors.Is(err, operator.ErrSplitUnavailable) {
		t.Errorf("ConfirmSplit without a splitter = %v, want ErrSplitUnavailable", err)
	}
}

// A reel upkeep let go (#4421) is refused before any job starts: its recording is gone, and the
// caller gets a 409 saying so rather than a missing-file error frame from a detection pass.
func TestSplit_ALetGoReelIsRefusedSynchronously(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, st := newSplitAdapter(t, events.NewBus(), true)
	now := time.Now().UTC()
	if err := st.UpsertAcquisitionRun(ctx, acquisition.AcquisitionRun{
		ID: "run-1", Trigger: acquisition.TriggerSource, Status: acquisition.RunSuccess,
		StartedAt: now, CompletedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
		ClipHash: compHash, AcquisitionID: "run-1", Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusDone,
		Disposition: pipelinestate.DispositionComplete, EnrolledAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetClipComposite(ctx, compHash, true, now); err != nil {
		t.Fatal(err)
	}
	if retired, err := st.RetireSettledReel(ctx, compHash, now); err != nil || !retired {
		t.Fatalf("RetireSettledReel = %v, %v; want the reel let go", retired, err)
	}
	if _, err := a.Split(ctx, compHash); !errors.Is(err, operator.ErrReelLetGo) {
		t.Errorf("Split of a let-go reel = %v, want ErrReelLetGo", err)
	}
}

// A missing clip is a SYNCHRONOUS not-found: the caller gets its 404 in the
// response, not as an SSE error frame seconds later.
func TestSplit_MissingClipFailsSynchronously(t *testing.T) {
	t.Parallel()
	a, _ := newSplitAdapter(t, events.NewBus(), true)
	if _, err := a.Split(context.Background(), "gone.mp4"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Split of a missing clip = %v, want store.ErrNotFound", err)
	}
}

// The job contract end to end: a job id immediately, then a running frame and a
// terminal frame carrying the proposal id — and the proposal itself persisted
// for the review to read back after a reconnect (§7, V34).
func TestSplit_ReportsOverTheBusAndPersistsTheProposal(t *testing.T) {
	t.Parallel()
	bus := events.NewBus()
	ch, unsub := bus.Subscribe()
	t.Cleanup(unsub)
	a, st := newSplitAdapter(t, bus, true)

	jobID, err := a.Split(context.Background(), compHash)
	if err != nil {
		t.Fatal(err)
	}
	if jobID == "" {
		t.Fatal("no job id returned")
	}

	var statuses []string
	var terminal *opsapi.FillerSplitEvent
	deadline := time.After(5 * time.Second)
	for terminal == nil {
		select {
		case ev := <-ch:
			if ev.Type != "filler_split" {
				continue
			}
			// ⚠ A TYPED payload. huma names an SSE frame after its payload's Go type, so a
			// frame published as anything but api.FillerSplitEvent goes out unnamed and the
			// review UI's listener never fires — see internal/api/events.go.
			p, ok := ev.Payload.(opsapi.FillerSplitEvent)
			if !ok {
				t.Fatalf("frame payload = %T, want api.FillerSplitEvent", ev.Payload)
			}
			if p.JobID != jobID {
				t.Errorf("frame for a different job: %v", p.JobID)
			}
			statuses = append(statuses, p.Status)
			if p.Status == "success" || p.Status == "error" {
				terminal = &p
			}
		case <-deadline:
			t.Fatalf("no terminal filler_split frame within 5s (statuses so far: %v)", statuses)
		}
	}
	if len(statuses) < 2 || statuses[0] != "running" {
		t.Errorf("frames = %v, want running first, then a terminal", statuses)
	}
	if terminal.Status != "success" {
		t.Fatalf("terminal = error %v", terminal.Error)
	}
	propID := terminal.ProposalID
	// ⚠ `terminal.Segments != 2` used to be `terminal["segments"] != 2` against an `any`.
	// That comparison is only correct while the boxed value happens to be an `int` — the
	// same literal against an int64 or a float64 is silently false, and the assertion
	// passes for the wrong reason. A typed field cannot be compared wrongly here.
	if propID == "" || terminal.Segments != 2 {
		t.Errorf("terminal frame missing the proposal: %+v", terminal)
	}
	// The proposal is readable afterwards — the review's reconnect truth.
	p, err := st.GetSplitProposal(context.Background(), propID)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Segments) != 2 || p.Segments[0].Name != "Burger Barn" {
		t.Errorf("persisted proposal = %+v", p.Segments)
	}
	operation, err := st.GetInteractiveOperation(context.Background(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	if operation.Status != operationstore.InteractiveOperationSuccess {
		t.Fatalf("durable split operation = %+v, want success", operation)
	}
}

// ⚠ **The confirm round trip against the REAL store — the coverage whose absence let split
// confirm ship broken (§10 V51a).**
//
// Every existing test above stops at Propose. Confirm was exercised only by `internal/filler`'s
// own suite, whose store keys clips by PATH — so it answered a lookup production does not
// perform, and the two defects underneath went unseen for two phases:
//
//  1. the proposal carried `clip.Path` while `Confirm` fed it to a hash-keyed `GetClip`, so every
//     confirm returned "compilation … no longer in the catalog" for a clip that was right there;
//  2. segments were upserted with an empty `Hash`, and `ON CONFLICT(hash)` made each one
//     overwrite the last — a 41-segment reel collapsing into a single row.
//
// This asserts the outcome an operator actually needs: N reviewed segments become N distinct,
// held and durably enrolled catalog rows, each pointing back at a parent that is still there.
func TestConfirmSplit_WritesEverySegmentWithRecoverableConditioningLineage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := testkit.MigratedSQLiteStore(t)

	// A real file at the sharded location the row claims, so the cut reads something.
	drop := t.TempDir()
	if err := os.MkdirAll(filepath.Join(drop, "a3", "f9"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(drop, compPath), []byte("compilation"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertClip(ctx, clipstore.Clip{Clip: clips.Clip{
		Hash: compHash, Path: compPath, Name: "1987.mp4",
		Role: clips.Commercial, DurationMs: 61_000, Source: "archive",
	}, UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}

	n := 0
	sp := splitjob.NewSplitter(storeadapter.NewSplit(st, nil).Ports(), splitFakeTools{chapters: []tools.Chapter{
		{StartMs: 0, EndMs: 30_000, Title: "Burger Barn"},
		{StartMs: 30_000, EndMs: 61_000, Title: "Brickle"},
	}}, nil, drop, func() time.Duration { return 10 * time.Second },
		func() string { n++; return fmt.Sprintf("sp_%d", n) }, time.Now, nil)

	prop, err := sp.Propose(ctx, compHash)
	if err != nil {
		t.Fatal(err)
	}
	// The proposal addresses the compilation by IDENTITY, not by location.
	if prop.ClipHash != compHash {
		t.Fatalf("proposal.ClipHash = %q, want the compilation's hash %q", prop.ClipHash, compHash)
	}
	if _, err := st.HoldClips(ctx, []string{compPath}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	if err := st.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
		ClipHash: compHash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionReview, NextRun: time.Now().UTC(),
		EnrolledAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	app := fillerServiceAdapter{
		splitter: sp, splitClips: storeadapter.NewSplit(st, nil),
		pipeline: filler.NewPipeline(st, storeadapter.NewPipelineClips(st), nil, filler.Budget{}, nil, time.Now, nil),
	}
	if err := app.ConfirmSplit(ctx, prop.ID, prop.Segments); err != nil {
		t.Fatalf("ConfirmSplit: %v — this is the failure that made split review a dead end", err)
	}

	clips, err := st.ListClips(ctx, clipstore.ClipFilter{IncludeComposites: true, IncludeHeld: true})
	if err != nil {
		t.Fatal(err)
	}
	var segments []clipstore.Clip
	var parent *clipstore.Clip
	for i, c := range clips {
		if c.Hash == compHash {
			parent = &clips[i]
			continue
		}
		segments = append(segments, c)
	}

	if len(segments) != 2 {
		t.Fatalf("catalog holds %d segments, want 2 — a reel collapsing into one row is the "+
			"empty-hash upsert bug (%+v)", len(segments), segments)
	}
	seen := map[string]bool{}
	intendedByName := make(map[string]split.Segment, len(prop.Segments))
	for _, intended := range prop.Segments {
		intendedByName[intended.Name] = intended
	}
	for _, s := range segments {
		if s.Hash == "" {
			t.Errorf("segment %q has no identity — UpsertClip keys on hash", s.Name)
		}
		if seen[s.Hash] {
			t.Errorf("two segments share the hash %q", s.Hash)
		}
		seen[s.Hash] = true
		if s.ParentHash != compHash {
			t.Errorf("segment %q parentHash = %q, want %q — lineage is the point of V45",
				s.Name, s.ParentHash, compHash)
		}
		if !s.Held {
			t.Errorf("segment %q became airable before conditioning", s.Name)
		}
		// Filed where its identity says it lives, and the bytes are actually there.
		if want := cliplibrary.ClipRelPath(s.Hash, ".mp4"); s.Path != want {
			t.Errorf("segment %q path = %q, want the sharded %q", s.Name, s.Path, want)
		}
		if _, err := os.Stat(filepath.Join(drop, s.Path)); err != nil {
			t.Errorf("segment %q has a catalog row but no file: %v", s.Name, err)
		}
		tags, ok := asset.ReadSidecarTags(filepath.Join(drop, s.Path))
		if !ok {
			t.Fatalf("segment %q has no durable sidecar", s.Name)
		}
		intended := intendedByName[s.Name]
		if tags.ConditioningLineage == nil {
			t.Fatalf("segment %q lost its conditioning lineage when the proposal was consumed", s.Name)
		}
		if tags.ConditioningLineage.ChildHash != s.Hash ||
			tags.ConditioningLineage.ParentHash != compHash ||
			tags.ConditioningLineage.IntendedStartMs != intended.StartMs ||
			tags.ConditioningLineage.IntendedEndMs != intended.EndMs {
			t.Errorf("segment %q lineage = %+v, want child %q parent %q interval [%d,%d)",
				s.Name, tags.ConditioningLineage, s.Hash, compHash, intended.StartMs, intended.EndMs)
		}
		if row, found, err := st.GetClipPipeline(ctx, s.Hash); err != nil || !found || row.Stage != pipelinestate.StageProbe {
			t.Errorf("segment %q pipeline = (%+v, %v, %v), want enrolled at probe",
				s.Name, row, found, err)
		}
	}

	// ⚠ V45: the parent is KEPT and marked a composite, not deleted.
	if parent == nil {
		t.Fatal("the parent was deleted on confirm — V45 keeps it as a composite")
	}
	if !parent.IsComposite {
		t.Error("the parent survived but is not marked composite — it would still be airable")
	}
}

func TestConfirmSplit_DurableClaimAllowsOnlyOnePublisher(t *testing.T) {
	ctx := context.Background()
	st := testkit.MigratedSQLiteStore(t)
	drop := t.TempDir()
	parentFull := filepath.Join(drop, compPath)
	if err := os.MkdirAll(filepath.Dir(parentFull), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parentFull, []byte("compilation"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_902_000_000, 0).UTC()
	parent := clipstore.Clip{Clip: clips.Clip{
		Hash: compHash, Path: compPath, Name: "reel", Role: clips.Commercial,
		DurationMs: 30_000, Held: true,
	}, UpdatedAt: now}
	if err := st.UpsertClip(ctx, parent); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
		ClipHash: compHash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionReview, EnrolledAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	proposal := splitjob.SplitProposal{
		ID: "proposal-concurrent", ClipHash: compHash, CreatedAt: now,
		Segments: []split.Segment{{StartMs: 0, EndMs: 30_000, Name: "one"}},
	}
	if err := st.UpsertSplitProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}

	firstTools := &gatedSplitTools{entered: make(chan struct{}, 1), release: make(chan struct{})}
	secondTools := &gatedSplitTools{}
	first := splitjob.NewSplitter(storeadapter.NewSplit(st, nil).Ports(), firstTools, nil, drop,
		func() time.Duration { return 10 * time.Second }, func() string { return "owner-a" }, func() time.Time { return now }, nil)
	second := splitjob.NewSplitter(storeadapter.NewSplit(st, nil).Ports(), secondTools, nil, drop,
		func() time.Duration { return 10 * time.Second }, func() string { return "owner-b" }, func() time.Time { return now }, nil)

	firstErr := make(chan error, 1)
	go func() {
		_, err := first.Confirm(ctx, proposal.ID, proposal.Segments)
		firstErr <- err
	}()
	select {
	case <-firstTools.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first confirmer did not reach its private cut")
	}
	if _, err := second.Confirm(ctx, proposal.ID, proposal.Segments); !errors.Is(err, splitjob.ErrProposalClaimed) {
		t.Fatalf("second confirm = %v, want ErrProposalClaimed", err)
	}
	if got := secondTools.calls.Load(); got != 0 {
		t.Fatalf("losing confirmer executed %d cuts, want none before filesystem work", got)
	}
	close(firstTools.release)
	if err := <-firstErr; err != nil {
		t.Fatalf("winning confirm: %v", err)
	}
	if _, err := st.GetSplitProposal(ctx, proposal.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("winning confirm retained proposal: %v", err)
	}
}

// --- V54a: a re-detect returns the reel to the belt ---------------------------

// parkReel puts the compilation in the state that was unreachable before V54a and returns a
// predicate reporting whether the pipeline can actually SEE it.
//
// ⚠ Claimability is asserted through `ListPipelineWork`, never by reading `Disposition` back. The
// defect was never "the column says review" — it was "nothing claims this row, ever", and a test
// that reads the field it just wrote passes against an un-park that leaves `next_run` in the
// future, which is the same dead end wearing a different value.
func parkReel(t *testing.T, st records.Combined) func() bool {
	t.Helper()
	ctx := context.Background()
	if err := st.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
		ClipHash: compHash, Stage: pipelinestate.StageSplit, Status: pipelinestate.StatusQueued,
		Disposition: pipelinestate.DispositionReview, Attempts: 3,
		NextRun:    time.Now().UTC().Add(24 * time.Hour), // parked rows are not due
		EnrolledAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	return func() bool {
		work, err := st.ListPipelineWork(ctx, time.Now().UTC(), 0)
		if err != nil {
			t.Fatalf("list pipeline work: %v", err)
		}
		for _, r := range work {
			if r.ClipHash == compHash {
				return true
			}
		}
		return false
	}
}

// awaitSplitTerminal drains the bus until this job's terminal frame lands, returning its status.
func awaitSplitTerminal(t *testing.T, ch <-chan events.Event, jobID string) string {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type != "filler_split" {
				continue
			}
			p, ok := ev.Payload.(opsapi.FillerSplitEvent)
			if !ok || p.JobID != jobID {
				continue
			}
			if p.Status == "success" || p.Status == "error" {
				return p.Status
			}
		case <-deadline:
			t.Fatal("no terminal filler_split frame within 5s")
		}
	}
}

// The fix: `POST /v1/filler/split` on a parked reel puts it back where the pipeline can see it.
// Without this the re-detect writes a freshly scored proposal that no rung will ever read.
func TestSplit_ReDetectReturnsTheParkedReelToTheBelt(t *testing.T) {
	t.Parallel()
	bus := events.NewBus()
	ch, unsub := bus.Subscribe()
	t.Cleanup(unsub)
	a, st := newSplitAdapter(t, bus, true)
	a.pipeline = filler.NewPipeline(st, storeadapter.NewPipelineClips(st), nil, filler.Budget{}, nil, time.Now, nil)
	onBelt := parkReel(t, st)

	if onBelt() {
		t.Fatal("precondition: a parked reel must not be claimable before the re-detect")
	}
	jobID, err := a.Split(context.Background(), compHash)
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitSplitTerminal(t, ch, jobID); got != "success" {
		t.Fatalf("detection status = %q, want success", got)
	}
	if !onBelt() {
		t.Fatal("the reel is still invisible to ListPipelineWork — the re-detect did not un-park it")
	}
	row, _, err := st.GetClipPipeline(context.Background(), compHash)
	if err != nil {
		t.Fatal(err)
	}
	if row.Stage != pipelinestate.StageSplit {
		t.Errorf("stage = %q, want the reel left at the split rung", row.Stage)
	}
	if row.Attempts != 0 {
		t.Errorf("attempts = %d, want 0 — retries spent losing to the old gate are given back", row.Attempts)
	}
}

// ⚠ The ORDERING guarantee, observable through its consequence. The un-park must run only after a
// SUCCESSFUL detection: un-parking first makes the row claimable while detection is still running,
// and the rung would then ground the outgoing segment list or re-Propose the same reel
// concurrently. A failed detection must therefore leave the reel exactly as it found it.
func TestSplit_FailedDetectionLeavesTheReelParked(t *testing.T) {
	t.Parallel()
	bus := events.NewBus()
	ch, unsub := bus.Subscribe()
	t.Cleanup(unsub)
	a, st := newSplitAdapter(t, bus, true)
	a.pipeline = filler.NewPipeline(st, storeadapter.NewPipelineClips(st), nil, filler.Budget{}, nil, time.Now, nil)
	onBelt := parkReel(t, st)

	// Detection refuses a clip with no probed duration — a failure raised INSIDE Propose, after
	// Split's synchronous existence check has already passed and the job is running.
	clip, err := st.GetClip(context.Background(), compHash)
	if err != nil {
		t.Fatal(err)
	}
	clip.DurationMs = 0
	clip.UpdatedAt = time.Now().UTC()
	if err := st.UpsertClip(context.Background(), clip); err != nil {
		t.Fatal(err)
	}

	jobID, err := a.Split(context.Background(), compHash)
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitSplitTerminal(t, ch, jobID); got != "error" {
		t.Fatalf("detection status = %q, want error", got)
	}
	if onBelt() {
		t.Fatal("a FAILED detection un-parked the reel — the un-park is running before Propose, or regardless of it")
	}
	row, _, err := st.GetClipPipeline(context.Background(), compHash)
	if err != nil {
		t.Fatal(err)
	}
	if row.Attempts != 3 {
		t.Errorf("attempts = %d, want 3 — a failed detection must not reset the retry budget", row.Attempts)
	}
}

func (f splitFakeTools) VisionKeyframesIn(context.Context, string, int64, int64, int) ([][]byte, error) {
	return nil, nil
}

func (f splitFakeTools) FrameHintsIn(context.Context, string, int64, int64, int) (tools.FrameHint, error) {
	return tools.FrameHint{}, nil
}
