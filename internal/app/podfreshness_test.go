package app

import (
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/platform/holidayvocab"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/testkit"
)

// The assembler reads which ads are worn from the store, so one that has been on a Tunarr channel's list
// for its four weeks gives its place there to another (#5154).
func TestPodAdapter_AWornAdLeavesTheTunarrList(t *testing.T) {
	ctx := t.Context()
	log := slog.New(slog.DiscardHandler)
	st := testkit.MigratedSQLiteStore(t)
	now := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	if err := st.UpsertAcquisitionRun(ctx, acquisition.AcquisitionRun{ID: "run-1", Trigger: acquisition.TriggerSource,
		Status: acquisition.RunSuccess, Requested: 6, StartedAt: now, UpdatedAt: now, CompletedAt: now}); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		var c clipstore.Clip
		c.Hash = strings.Repeat(strconv.Itoa(i), 64)
		c.Path, c.Name, c.TunarrProgramID = c.Hash+".mp4", c.Hash, c.Hash
		c.Role, c.Placement, c.Era, c.Audience = clips.Commercial, clips.PlacementBreakBody, 1994, clips.General
		c.Country, c.GeographicScope, c.DurationMs, c.UpdatedAt = "US", clips.GeographicNational, 60_000, now
		if err := st.UpsertClip(ctx, c); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertClipPipeline(ctx, pipelinestate.ClipPipeline{ClipHash: c.Hash, AcquisitionID: "run-1",
			Stage: pipelinestate.StageFinish, Status: pipelinestate.StatusDone, Disposition: pipelinestate.DispositionReady,
			EnrolledAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	set := visionSet(t, map[string]string{})
	pods := buildPodAdapter(newPodStores(st), set,
		householdCalendar(set, func() holidayvocab.Vocabulary { return holidayvocab.Vocabulary{} }, log), log)
	list := func() []string {
		t.Helper()
		ids, ok := pods.BuildFillerList(ctx, "ch-1", 7, pod.Selection{})
		if !ok {
			t.Fatal("no list was built")
		}
		return ids
	}
	first := list()
	const weeks = 28 * 24 * time.Hour
	for _, at := range []time.Time{now, now.Add(weeks)} {
		if err := st.MarkListedClips(ctx, first, at, weeks); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range list() {
		if slices.Contains(first, id) {
			t.Errorf("%s is on the list again after its four weeks, with others to be had", id)
		}
	}

	// One that any channel pins never wears out, so it has its old place back.
	pinning := channelstore.Channel{Channel: schedule.Channel{ID: "ch-2", Name: "Pinning", Number: 2,
		Strategy: schedule.Sequential, Status: schedule.StatusPaused}}
	pinning.Policy.Filler = &schedule.FillerSelection{Pinned: first[:1]}
	if _, err := st.SaveChannel(ctx, pinning); err != nil {
		t.Fatal(err)
	}
	if again := list(); again[0] != first[0] {
		t.Errorf("list = %v with %s pinned on another channel, want that one first as before it wore out", again, first[0])
	}
}

// filler.freshness reaches the pod assembler as what wears an ad out (#5154), and an untouched install
// is normal.
func TestPodAdapter_FreshnessDecidesWhenAnAdWearsOut(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	holidays := func() holidayvocab.Vocabulary { return holidayvocab.Vocabulary{} }
	for freshness, want := range map[string]pod.Freshness{
		"": pod.FreshnessNormal, "slow": pod.FreshnessSlow, "normal": pod.FreshnessNormal, "fast": pod.FreshnessFast,
	} {
		saved := map[string]string{}
		if freshness != "" {
			saved["filler.freshness"] = freshness
		}
		set := visionSet(t, saved)
		pods := buildPodAdapter(podStores{}, set, householdCalendar(set, holidays, log), log)
		if got := pods.WearsAfter(); got != want.WearsAfter() {
			t.Errorf("freshness %q: an ad wears out after %+v, want %+v", freshness, got, want.WearsAfter())
		}
	}
}
