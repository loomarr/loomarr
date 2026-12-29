// Package acquisition is how filler decides what to fetch and keeps the record of it: the intent a
// source is searched with, the plan that selects candidates, the durable download manifests and
// their repair, the per-pass Fetcher, and the gates that keep a compilation or an unlisted source
// out. It depends on nothing of the filler pipeline; the root's Syncer and readiness read it.
package acquisition

import (
	"sort"
	"time"

	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
)

// Trigger says who started a filler download. It is intentionally about the
// initiating policy, not the transport: a scheduled source refresh and an operator's explicit
// fetch may both use the same downloader while remaining different operational stories.
type Trigger string

const (
	TriggerScheduled Trigger = "scheduled"
	TriggerSource    Trigger = "source"
	TriggerPull      Trigger = "pull"
	TriggerManual    Trigger = "manual"
)

// RunStatus is the durable execution state of one bounded download run.
type RunStatus string

const (
	RunQueued  RunStatus = "queued"
	RunRunning RunStatus = "running"
	RunSuccess RunStatus = "success"
	RunError   RunStatus = "error"
)

// AcquisitionRun connects a source/pull decision to downloader facts and the pipeline rows that
// resulted from it. Download counts and pipeline outcomes are deliberately separate: one fetched
// compilation may produce many clips, while a skipped remote item produces no pipeline row.
type AcquisitionRun struct {
	ID       string
	Trigger  Trigger
	SourceID string
	PullID   string
	Status   RunStatus

	Requested int
	Fetched   int
	Skipped   int
	Failed    int
	Empty     int
	Error     string
	// Planned counts the items the run was queued with by gap key (AcquisitionTarget.Gap). It is
	// fixed when the run is queued.
	Planned map[string]int

	StartedAt   time.Time
	CompletedAt time.Time
	UpdatedAt   time.Time

	Outcome   Outcome
	Artifacts ArtifactOutcome
	// GapYield splits Outcome by the gap key of each download (#749); nil when none has one.
	GapYield []GapYield
}

// AcquisitionTarget is one URL inside an approved acquisition plan. SourceID stays per-target
// because one approved pull may deliberately draw from several registered sources.
type AcquisitionTarget struct {
	SourceID string
	// RemoteID is the provider's stable item id for candidate-level pulls. Empty is allowed for
	// historical source-level pulls and deliberate one-off URLs.
	RemoteID string
	// Kind is the registered source provider. Empty is reserved for a one-off URL an admin typed,
	// where the ingest boundary must infer the downloader because no source policy exists.
	Kind string
	URL  string
	// DurationMS and Height are what discovery already knew about the item (0 = unknown). They
	// size the storage reservation when the provider cannot report a size at download time.
	DurationMS int64
	Height     int
	// Gap is the channel coverage gap this target is for, by what its listing states (EraGapKey,
	// #749), recorded on its downloaded artifact. "" for an undated commercial or a one-off URL.
	Gap string
	// Again is whether the item is to be downloaded although it has been before (source.Item.Again).
	Again bool
	// Retry is whether the item comes from the failed-download record (source.Item.Retry).
	Retry bool
}

// Outcome is the current lifecycle distribution of every clip enrolled from one run.
// Enrolled is the non-overlapping total; the remaining fields partition it by operator ownership.
type Outcome struct {
	Enrolled      int
	Preparing     int
	NeedsDecision int
	Ready         int
	Complete      int
	Rejected      int
	Dismissed     int
}

// ArtifactOutcome is the bounded operator-facing projection of manifest state. Only
// the newest repair reason is retained; the durable rows remain the full audit.
type ArtifactOutcome struct {
	Staged       int
	Published    int
	Consumed     int
	Repair       int
	RepairReason string
}

func ArtifactOutcomeFrom(artifacts []Artifact) ArtifactOutcome {
	var out ArtifactOutcome
	for _, artifact := range artifacts {
		switch artifact.State {
		case ArtifactStaged:
			out.Staged++
		case ArtifactPublished:
			out.Published++
		case ArtifactConsumed:
			out.Consumed++
		case ArtifactRepair:
			out.Repair++
			if out.RepairReason == "" {
				out.RepairReason = artifact.RepairReason
			}
		}
	}
	return out
}

// GapYield is what one run's downloads for one channel coverage gap became (#749):
// the files acquired for it and the lifecycle of every clip they enrolled.
type GapYield struct {
	Gap       string
	Downloads int
	Outcome   Outcome
}

// GapYieldFrom attributes a run's clips to the gap their download was for, sorted by
// gap. A clip is a download's when its hash is the artifact's clip hash or when it was split out
// of that clip (parents maps a split child's hash to its compilation's). Unsteered downloads and
// clips with no artifact (dropped by hand, pre-manifest) yield no row.
func GapYieldFrom(artifacts []Artifact, rows []pipelinestate.ClipPipeline, parents map[string]string, at time.Time) []GapYield {
	byGap := map[string]*GapYield{}
	gapOfClip := map[string]string{}
	for _, artifact := range artifacts {
		if artifact.Gap == "" {
			continue
		}
		y := byGap[artifact.Gap]
		if y == nil {
			y = &GapYield{Gap: artifact.Gap}
			byGap[artifact.Gap] = y
		}
		y.Downloads++
		if artifact.ClipHash != "" {
			gapOfClip[artifact.ClipHash] = artifact.Gap
		}
	}
	if len(byGap) == 0 {
		return nil
	}
	attributed := map[string][]pipelinestate.ClipPipeline{}
	for _, row := range rows {
		gap, ok := gapOfClip[row.ClipHash]
		if !ok {
			gap, ok = gapOfClip[parents[row.ClipHash]]
		}
		if ok {
			attributed[gap] = append(attributed[gap], row)
		}
	}
	out := make([]GapYield, 0, len(byGap))
	for gap, y := range byGap {
		y.Outcome = OutcomeFrom(attributed[gap], at)
		out = append(out, *y)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Gap < out[j].Gap })
	return out
}

// OutcomeFrom projects pipeline rows through the same Lifecycle classifier used by
// Incoming and run telemetry. This is the only ownership mapping for acquisition results.
func OutcomeFrom(rows []pipelinestate.ClipPipeline, at time.Time) Outcome {
	var out Outcome
	for _, row := range rows {
		out.Enrolled++
		switch row.Lifecycle(at).State {
		case pipelinestate.LifecycleRunnable, pipelinestate.LifecycleInProgress, pipelinestate.LifecycleScheduled,
			pipelinestate.LifecycleAwaitingSplit:
			out.Preparing++
		case pipelinestate.LifecycleNeedsDecision:
			out.NeedsDecision++
		case pipelinestate.LifecycleReady:
			out.Ready++
		case pipelinestate.LifecycleComplete:
			out.Complete++
		case pipelinestate.LifecycleRejected:
			out.Rejected++
		case pipelinestate.LifecycleDismissed:
			out.Dismissed++
		}
	}
	return out
}
