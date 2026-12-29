package filler

import (
	"context"
	"errors"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/loomarr/loomarr/internal/api/httpcore"
	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store"
)

type AcquisitionOutcomeDTO struct {
	Enrolled      int `json:"enrolled"`
	Preparing     int `json:"preparing"`
	NeedsDecision int `json:"needsDecision"`
	Ready         int `json:"ready"`
	Complete      int `json:"complete"`
	Rejected      int `json:"rejected"`
	Dismissed     int `json:"dismissed"`
}

type AcquisitionArtifactOutcomeDTO struct {
	Staged       int    `json:"staged"`
	Published    int    `json:"published"`
	Consumed     int    `json:"consumed"`
	Repair       int    `json:"repair"`
	RepairReason string `json:"repairReason,omitempty"`
}

type AcquisitionRepairSummaryDTO struct {
	Count        int    `json:"count"`
	LatestReason string `json:"latestReason,omitempty"`
}

type PipelineOverviewDTO struct {
	Runnable      int `json:"runnable"`
	InProgress    int `json:"inProgress"`
	Scheduled     int `json:"scheduled"`
	NeedsDecision int `json:"needsDecision"`
	AwaitingSplit int `json:"awaitingSplit" doc:"Reels held at the split, their cuts not confirmed; nobody needs to act"`
	Ready         int `json:"ready"`
	Complete      int `json:"complete"`
	Rejected      int `json:"rejected"`
	Dismissed     int `json:"dismissed"`
	Recoverable   int `json:"recoverable" doc:"Terminal failures with an explicit retry or restore action"`
}

type FillerAcquisitionRunDTO struct {
	ID       string `json:"id"`
	Trigger  string `json:"trigger" enum:"scheduled,source,pull,manual"`
	SourceID string `json:"sourceId,omitempty"`
	PullID   string `json:"pullId,omitempty"`
	Status   string `json:"status" enum:"queued,running,success,error"`

	Requested int    `json:"requested"`
	Fetched   int    `json:"fetched"`
	Skipped   int    `json:"skipped"`
	Failed    int    `json:"failed"`
	Empty     int    `json:"empty"`
	Error     string `json:"error,omitempty"`

	StartedAt   string                        `json:"startedAt" format:"date-time"`
	CompletedAt string                        `json:"completedAt,omitempty" format:"date-time"`
	UpdatedAt   string                        `json:"updatedAt" format:"date-time"`
	Outcome     AcquisitionOutcomeDTO         `json:"outcome"`
	Artifacts   AcquisitionArtifactOutcomeDTO `json:"artifacts"`
	GapYield    []AcquisitionGapYieldDTO      `json:"gapYield,omitempty" doc:"The outcome split by the channel coverage gap each download is for, by what its listing states; absent when no listing states one"`
}

// AcquisitionGapYieldDTO is what a run's downloads for one coverage gap became (#749).
type AcquisitionGapYieldDTO struct {
	Gap       string                `json:"gap" doc:"The coverage gap, e.g. era:1994, other:1994, role:bumper or station:WPIX"`
	Downloads int                   `json:"downloads"`
	Outcome   AcquisitionOutcomeDTO `json:"outcome" doc:"The clips those downloads enrolled, including the spots a compilation was split into"`
}

type FillerReadinessDTO struct {
	Ready       bool   `json:"ready"`
	NextAction  string `json:"nextAction" enum:"none,enable_fetch,free_catalog_capacity,free_disposable_space,choose_another_folder,change_storage_limit,retry_acquisition,retry_failed_work,review_incoming,add_filler,improve_channel_coverage"`
	ChannelID   string `json:"channelId,omitempty"`
	ActionCount int    `json:"actionCount,omitempty"`

	Fetch        FillerFetchStatusDTO        `json:"fetch"`
	Storage      FillerStorageStatusDTO      `json:"storage"`
	Pipeline     PipelineOverviewDTO         `json:"pipeline"`
	Pool         PoolDTO                     `json:"pool"`
	Acquisitions []FillerAcquisitionRunDTO   `json:"acquisitions"`
	Repairs      AcquisitionRepairSummaryDTO `json:"repairs"`
	Unused       []UnusedClipsDTO            `json:"unused" doc:"Clips Loomarr downloaded that no channel can air, or that are more than a holiday needs, by reason, the commonest first. Each is deleted once that has been so for seven days"`
}

// UnusedClipsDTO is how many clips the channels have no use for, for one reason (#5135, #5154).
type UnusedClipsDTO struct {
	Reason string `json:"reason" enum:"facts,era,role,duration,quality,category,audience,geography,network,excluded,season,language,holiday" doc:"Why most channels cannot air them. For season it is for a holiday the household's country does not keep; for holiday, channels can air it, and have enough others for that holiday"`
	Clips  int    `json:"clips"`
}

type FillerStorageStatusDTO struct {
	TotalBytes              int64  `json:"totalBytes"`
	FreeBytes               int64  `json:"freeBytes"`
	ManagedBytes            int64  `json:"managedBytes"`
	ReservedBytes           int64  `json:"reservedBytes"`
	FilesystemReservedBytes int64  `json:"filesystemReservedBytes"`
	SoftBudgetBytes         int64  `json:"softBudgetBytes"`
	HardReserveBytes        int64  `json:"hardReserveBytes"`
	AvailableBytes          int64  `json:"availableBytes"`
	Automatic               bool   `json:"automatic"`
	State                   string `json:"state" enum:"healthy,approaching,paused,unknown"`
	PausedBy                string `json:"pausedBy,omitempty" enum:"library_limit,host_reserve,estimate_unknown,capacity_unavailable"`
}

type fillerReadinessOutput struct {
	Body FillerReadinessDTO
}

type FillerStorageCleanupPreviewDTO struct {
	Items int   `json:"items"`
	Bytes int64 `json:"bytes"`
}

type fillerStorageCleanupPreviewOutput struct {
	Body FillerStorageCleanupPreviewDTO
}

type FillerStorageCleanupResultDTO struct {
	RemovedItems int                            `json:"removedItems"`
	RemovedBytes int64                          `json:"removedBytes"`
	FailedItems  int                            `json:"failedItems"`
	Remaining    FillerStorageCleanupPreviewDTO `json:"remaining"`
}

type fillerStorageCleanupResultOutput struct {
	Body FillerStorageCleanupResultDTO
}

type getFillerAcquisitionInput struct {
	JobID string `path:"jobId" minLength:"1" maxLength:"256"`
}

type getFillerAcquisitionOutput struct {
	Body FillerAcquisitionRunDTO
}

func (s *Handlers) getFillerAcquisition(ctx context.Context, in *getFillerAcquisitionInput) (*getFillerAcquisitionOutput, error) {
	run, err := s.store.GetAcquisitionRun(ctx, in.JobID, time.Now().UTC())
	if errors.Is(err, store.ErrNotFound) {
		return nil, huma.Error404NotFound("Filler acquisition not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("read filler acquisition", err)
	}
	return &getFillerAcquisitionOutput{Body: acquisitionRunDTO(run)}, nil
}

func (s *Handlers) fillerReadiness(ctx context.Context, _ *struct{}) (*fillerReadinessOutput, error) {
	if s.roles.Readiness == nil {
		return nil, httpcore.NotImplemented("Filler isn't set up", "Set up commercials and filler before checking readiness.")
	}
	readiness, err := s.roles.Readiness.Readiness(ctx)
	if err != nil {
		return nil, err
	}
	return &fillerReadinessOutput{Body: fillerReadinessDTO(readiness)}, nil
}

func (s *Handlers) previewFillerStorageCleanup(ctx context.Context, _ *struct{}) (*fillerStorageCleanupPreviewOutput, error) {
	if s.roles.Readiness == nil {
		return nil, httpcore.NotImplemented("Filler isn't set up", "Set up commercials and filler before checking storage.")
	}
	preview, err := s.roles.Readiness.PreviewStorageCleanup(ctx)
	if err != nil {
		return nil, err
	}
	return &fillerStorageCleanupPreviewOutput{Body: fillerStorageCleanupPreviewDTO(preview)}, nil
}

func (s *Handlers) cleanupFillerStorage(ctx context.Context, _ *struct{}) (*fillerStorageCleanupResultOutput, error) {
	if s.roles.Readiness == nil {
		return nil, httpcore.NotImplemented("Filler isn't set up", "Set up commercials and filler before cleaning storage.")
	}
	result, err := s.roles.Readiness.CleanupStorage(ctx)
	if err != nil {
		return nil, err
	}
	return &fillerStorageCleanupResultOutput{Body: FillerStorageCleanupResultDTO{
		RemovedItems: result.RemovedItems,
		RemovedBytes: result.RemovedBytes,
		FailedItems:  result.FailedItems,
		Remaining:    fillerStorageCleanupPreviewDTO(result.Remaining),
	}}, nil
}

func fillerStorageCleanupPreviewDTO(preview acquisition.StorageCleanupPreview) FillerStorageCleanupPreviewDTO {
	return FillerStorageCleanupPreviewDTO{Items: preview.Items, Bytes: preview.Bytes}
}

func fillerReadinessDTO(readiness filler.Readiness) FillerReadinessDTO {
	runs := make([]FillerAcquisitionRunDTO, 0, len(readiness.Runs))
	for _, run := range readiness.Runs {
		runs = append(runs, acquisitionRunDTO(run))
	}
	unused := make([]UnusedClipsDTO, 0, len(readiness.Unused))
	for _, u := range readiness.Unused {
		unused = append(unused, UnusedClipsDTO{Reason: u.Reason, Clips: u.Clips})
	}
	return FillerReadinessDTO{
		Ready: readiness.Ready, NextAction: string(readiness.Next),
		ChannelID: readiness.ChannelID, ActionCount: readiness.Count,
		Fetch: FillerFetchStatusDTO{
			Enabled: readiness.Fetch.Enabled, StoppedBy: readiness.Fetch.StoppedBy,
			CatalogClips: readiness.Fetch.CatalogClips, MaxCatalog: readiness.Fetch.MaxCatalog,
		},
		Storage: FillerStorageStatusDTO{
			TotalBytes: readiness.Storage.TotalBytes, FreeBytes: readiness.Storage.FreeBytes,
			ManagedBytes: readiness.Storage.ManagedBytes, ReservedBytes: readiness.Storage.ReservedBytes,
			FilesystemReservedBytes: readiness.Storage.FilesystemReservedBytes,
			SoftBudgetBytes:         readiness.Storage.SoftBudgetBytes, HardReserveBytes: readiness.Storage.HardReserveBytes,
			AvailableBytes: readiness.Storage.AvailableBytes, Automatic: readiness.Storage.Automatic,
			State:    readiness.Storage.State,
			PausedBy: readiness.Storage.PausedBy,
		},
		Pipeline: pipelineOverviewDTO(readiness.Pipeline), Pool: poolDTO(readiness.Pool),
		Acquisitions: runs,
		Repairs:      AcquisitionRepairSummaryDTO{Count: readiness.Repairs.Count, LatestReason: readiness.Repairs.LatestReason},
		Unused:       unused,
	}
}

func pipelineOverviewDTO(overview pipelinestate.PipelineOverview) PipelineOverviewDTO {
	return PipelineOverviewDTO{
		Runnable: overview.Runnable, InProgress: overview.InProgress, Scheduled: overview.Scheduled,
		NeedsDecision: overview.NeedsDecision, AwaitingSplit: overview.AwaitingSplit, Ready: overview.Ready, Complete: overview.Complete,
		Rejected: overview.Rejected, Dismissed: overview.Dismissed, Recoverable: overview.Recoverable,
	}
}

func acquisitionRunDTO(run acquisition.AcquisitionRun) FillerAcquisitionRunDTO {
	var gapYield []AcquisitionGapYieldDTO
	for _, y := range run.GapYield {
		gapYield = append(gapYield, AcquisitionGapYieldDTO{Gap: y.Gap, Downloads: y.Downloads, Outcome: acquisitionOutcomeDTO(y.Outcome)})
	}
	return FillerAcquisitionRunDTO{
		ID: run.ID, Trigger: string(run.Trigger), SourceID: run.SourceID, PullID: run.PullID,
		Status: string(run.Status), Requested: run.Requested, Fetched: run.Fetched,
		Skipped: run.Skipped, Failed: run.Failed, Empty: run.Empty, Error: run.Error,
		StartedAt: formatAcquisitionTime(run.StartedAt), CompletedAt: formatAcquisitionTime(run.CompletedAt),
		UpdatedAt: formatAcquisitionTime(run.UpdatedAt),
		Outcome:   acquisitionOutcomeDTO(run.Outcome),
		Artifacts: AcquisitionArtifactOutcomeDTO{
			Staged: run.Artifacts.Staged, Published: run.Artifacts.Published,
			Consumed: run.Artifacts.Consumed, Repair: run.Artifacts.Repair,
			RepairReason: run.Artifacts.RepairReason,
		},
		GapYield: gapYield,
	}
}

func acquisitionOutcomeDTO(o acquisition.Outcome) AcquisitionOutcomeDTO {
	return AcquisitionOutcomeDTO{
		Enrolled: o.Enrolled, Preparing: o.Preparing, NeedsDecision: o.NeedsDecision,
		Ready: o.Ready, Complete: o.Complete, Rejected: o.Rejected, Dismissed: o.Dismissed,
	}
}

func formatAcquisitionTime(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}
