package records

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

// testClipPipelineIdle pins the memory behind the 7-day rule (#5135): a clip that fits no channel
// keeps the time it was first found so for as long as it stays so, across a runner write and a
// re-key; it is forgotten the moment a channel can air it; and only a clip that may be let go is
// marked or counted.
func testClipPipelineIdle(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	t0 := time.Unix(1_900_000_000, 0).UTC()
	hour := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }
	saveAcquisitionRun(t, s, "run-1")
	rows := map[string]pipelinestate.ClipPipeline{}
	add := func(name, run string, d pipelinestate.Disposition) string {
		t.Helper()
		c := clipAt("idle/"+name+".mp4", name, clips.Commercial, 30_000)
		if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: t0}); err != nil {
			t.Fatal(err)
		}
		row := pipelinestate.ClipPipeline{
			ClipHash: c.Hash, AcquisitionID: run, Stage: pipelinestate.StageFinish,
			Status: pipelinestate.StatusDone, Disposition: d, EnrolledAt: t0, UpdatedAt: t0,
		}
		if err := s.UpsertClipPipeline(ctx, row); err != nil {
			t.Fatal(err)
		}
		rows[c.Hash] = row
		return c.Hash
	}
	first := add("first", "run-1", pipelinestate.DispositionReady)
	second := add("second", "run-1", pipelinestate.DispositionReady)
	byHand := add("by-hand", "", pipelinestate.DispositionReady)
	pinned := add("pinned", "run-1", pipelinestate.DispositionReady)
	rejected := add("rejected", "run-1", pipelinestate.DispositionRejected)
	channel := sampleChannel("pins-an-idle-clip", 714, t0)
	channel.Policy.Filler = &schedule.FillerSelection{Pinned: []string{pinned}}
	if _, err := s.SaveChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}

	mark := func(at time.Time, why map[string]string, want ...pipelinestate.IdleClip) {
		t.Helper()
		got, err := s.MarkIdleClips(ctx, why, at, 3*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("idle clips = %+v, want %+v", got, want)
		}
	}
	counts := func(want ...pipelinestate.IdleCount) {
		t.Helper()
		got, err := s.CountIdleClips(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("idle counts = %+v, want %+v", got, want)
		}
	}
	idle := func(hash, reason string, since time.Time) pipelinestate.IdleClip {
		return pipelinestate.IdleClip{Hash: hash, Reason: reason, Since: since}
	}

	counts()
	// Only the fetched, unpinned Ready clip is marked, whatever else fits no channel.
	mark(hour(0), map[string]string{first: "era", byHand: "era", pinned: "era", rejected: "era", "unknown": "era"},
		idle(first, "era", hour(0)))
	counts(pipelinestate.IdleCount{Reason: "era", Clips: 1})

	// The time stays through a runner write and another mark; the reason follows the channels. The
	// longest idle comes first.
	if err := s.UpsertClipPipeline(ctx, rows[first]); err != nil {
		t.Fatal(err)
	}
	mark(hour(1), map[string]string{first: "audience", second: "era"},
		idle(first, "audience", hour(0)), idle(second, "era", hour(1)))
	counts(pipelinestate.IdleCount{Reason: "audience", Clips: 1}, pipelinestate.IdleCount{Reason: "era", Clips: 1})

	// A channel can air it again: it is forgotten, and its time starts afresh if it falls idle later.
	mark(hour(2), map[string]string{second: "era"}, idle(second, "era", hour(1)))
	mark(hour(3), map[string]string{first: "era", second: "era"},
		idle(second, "era", hour(1)), idle(first, "era", hour(3)))
	counts(pipelinestate.IdleCount{Reason: "era", Clips: 2})

	// A clip that goes back for preparation is not on air, so its time does not run on meanwhile.
	again := rows[first]
	again.Disposition, again.Status = pipelinestate.DispositionRunning, pipelinestate.StatusQueued
	if err := s.UpsertClipPipeline(ctx, again); err != nil {
		t.Fatal(err)
	}
	mark(hour(4), map[string]string{first: "era", second: "era"}, idle(second, "era", hour(1)))
	if err := s.UpsertClipPipeline(ctx, rows[first]); err != nil {
		t.Fatal(err)
	}
	mark(hour(5), map[string]string{first: "era", second: "era"},
		idle(second, "era", hour(1)), idle(first, "era", hour(5)))

	// The time follows the clip through a re-key.
	old, err := s.GetClip(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	encoded := old
	encoded.Hash = clipAt("idle/second-encoded.mp4", "second", clips.Commercial, 30_000).Hash
	encoded.Path = "idle/second-encoded.mp4"
	if err := s.ReplaceClipIdentity(ctx, second, encoded); err != nil {
		t.Fatal(err)
	}
	mark(hour(6), map[string]string{first: "era", encoded.Hash: "era"},
		idle(encoded.Hash, "era", hour(1)), idle(first, "era", hour(5)))

	// A clip let go is neither marked nor counted. Taken back, it has no time behind it.
	if retired, err := s.RetireReadyClip(ctx, first, hour(7)); err != nil || !retired {
		t.Fatalf("RetireReadyClip = %v, %v; want it retired", retired, err)
	}
	counts(pipelinestate.IdleCount{Reason: "era", Clips: 1})
	mark(hour(7), map[string]string{first: "era", encoded.Hash: "era"}, idle(encoded.Hash, "era", hour(1)))
	if err := s.MarkFilesMoved(ctx, first, hour(7)); err != nil {
		t.Fatal(err)
	}
	if back, err := s.ReadmitClip(ctx, first, "run-1", hour(8)); err != nil || !back {
		t.Fatalf("ReadmitClip = %v, %v; want it taken back", back, err)
	}
	if err := s.UpsertClipPipeline(ctx, rows[first]); err != nil {
		t.Fatal(err)
	}
	mark(hour(9), map[string]string{first: "era"}, idle(first, "era", hour(9)))

	// A time nobody watched does not count: a gap up to the limit runs on, a longer one starts over,
	// and so does a clock that went back.
	mark(hour(12), map[string]string{first: "era"}, idle(first, "era", hour(9)))
	mark(hour(16), map[string]string{first: "era"}, idle(first, "era", hour(16)))
	mark(hour(2), map[string]string{first: "era"}, idle(first, "era", hour(2)))
	mark(hour(3), nil)
	counts()
}

// testCreativeIdentityMergeIdle pins what a merge does to the 7-day rule (#5135): the losing copy's
// file goes for the survivor's, so the survivor must be as safe as the loser was. Its week starts
// over, and it is a person's if either copy was.
func testCreativeIdentityMergeIdle(t *testing.T, newStore NewStoreFunc) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1_900_000_000, 0).UTC()
	for name, tc := range map[string]struct {
		loserRun  string
		wantRetir bool // whether the survivor may be let go afterwards
	}{
		"the losing copy was fetched too":       {loserRun: "run-2", wantRetir: true},
		"the losing copy was added by a person": {loserRun: "", wantRetir: false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			saveAcquisitionRun(t, s, "run-1")
			saveAcquisitionRun(t, s, "run-2")
			add := func(name, run string) string {
				t.Helper()
				c := clipAt("merge-idle/"+name+".mp4", name, clips.Commercial, 30_000)
				if err := s.UpsertClip(ctx, Clip{Clip: c, UpdatedAt: now}); err != nil {
					t.Fatal(err)
				}
				if err := s.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{
					ClipHash: c.Hash, AcquisitionID: run, Stage: pipelinestate.StageFinish,
					Status: pipelinestate.StatusDone, Disposition: pipelinestate.DispositionReady,
					EnrolledAt: now, UpdatedAt: now,
				}); err != nil {
					t.Fatal(err)
				}
				return c.Hash
			}
			survivor, loser := add("survivor", "run-1"), add("loser", tc.loserRun)
			why := map[string]string{survivor: "facts"}
			if _, err := s.MarkIdleClips(ctx, why, now, time.Hour); err != nil {
				t.Fatal(err)
			}
			if err := s.MergeInferiorCopy(ctx, InferiorCopy{
				ClipHash: loser, SourceHash: loser, SurvivorHash: survivor, DecidedAt: now,
			}); err != nil {
				t.Fatal(err)
			}
			if counts, err := s.CountIdleClips(ctx); err != nil || len(counts) != 0 {
				t.Fatalf("idle counts after the merge = %+v, %v; want the week started over", counts, err)
			}
			later := now.Add(time.Minute)
			marked, err := s.MarkIdleClips(ctx, why, later, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantRetir != (len(marked) == 1 && marked[0].Since.Equal(later)) || (!tc.wantRetir && len(marked) != 0) {
				t.Fatalf("marked after the merge = %+v, want marked afresh = %v", marked, tc.wantRetir)
			}
			if retired, err := s.RetireReadyClip(ctx, survivor, later); err != nil || retired != tc.wantRetir {
				t.Fatalf("RetireReadyClip(survivor) = %v, %v; want %v", retired, err, tc.wantRetir)
			}
		})
	}
}
