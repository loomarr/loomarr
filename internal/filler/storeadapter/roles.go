package storeadapter

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/enrichment"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/filler/research"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/filler/taxonomy"
	"github.com/loomarr/loomarr/internal/media/creative"
	"github.com/loomarr/loomarr/internal/media/defects"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// The store roles below are what the adapters read and write. Each exported role is what one
// constructor takes, and names only the methods its adapter calls or promotes: an adapter embeds
// the roles a seam takes exactly as the store has them, and declares only the methods that differ.

type clipLister interface {
	ListClips(ctx context.Context, filter clipstore.ClipFilter) ([]clipstore.Clip, error)
}

type syncRows interface {
	UpsertClip(ctx context.Context, c clipstore.Clip) error
	LiveClipPaths(ctx context.Context) (map[string]string, error)
	DeleteClipsNotIn(ctx context.Context, keep []string) (int, error)
}

// SyncStore is what NewSync reaches.
type SyncStore interface {
	clipReader
	syncRows
}

type pipelineClipRows interface {
	UpsertClip(ctx context.Context, c clipstore.Clip) error
	ReplaceClipIdentity(ctx context.Context, oldHash string, c clipstore.Clip) error
	ReplaceAiringClip(ctx context.Context, oldHash string, c clipstore.Clip, rec defects.Record) error
	CommitConditioningPublication(ctx context.Context, publication asset.ConditioningPublication, c clipstore.Clip) error
	SetClipsRemoved(ctx context.Context, paths []string, at time.Time) (int, error)
	HoldClips(ctx context.Context, paths []string, at time.Time) (int, error)
	SetClipComposite(ctx context.Context, hash string, composite bool, at time.Time) error
	ClipsWithoutAirWindow(ctx context.Context) ([]clipstore.Clip, error)
	SetClipAirWindow(ctx context.Context, hash string, startMs, endMs int64, at time.Time) error
}

// PipelineClipStore is what NewPipelineClips reaches.
type PipelineClipStore interface {
	clipReader
	pipelineClipRows
}

// AiringStore is what NewAiringClips reaches.
type AiringStore interface {
	clipLister
}

type languageRows interface {
	SetClipLanguage(ctx context.Context, path, language string, at time.Time) error
	SetClipsRemoved(ctx context.Context, paths []string, at time.Time) (int, error)
}

// LanguageStore is what NewLanguage reaches.
type LanguageStore interface {
	clipLister
	languageRows
}

type transcribeRows interface {
	SetClipTranscript(ctx context.Context, path, transcript string, at time.Time) error
}

// TranscribeStore is what NewTranscribe reaches.
type TranscribeStore interface {
	clipLister
	transcribeRows
}

type visionRows interface {
	ApplyClipVision(ctx context.Context, hash, path, brand, visibleText string, era int, leaves []string, at time.Time) error
	RecordFillerEraObservation(ctx context.Context, clipHash string, era int, source research.ObservationSource, at time.Time) error
	// ListTaxa is the vocabulary the vision tier grounds its category against (§10 V45a).
	ListTaxa(ctx context.Context) ([]taxonomy.Taxon, error)
}

// VisionStore is what NewVision reaches.
type VisionStore interface {
	clipLister
	visionRows
}

type fingerprintRows interface {
	ListClipFingerprints(ctx context.Context, algorithm string) (map[string]creative.Fingerprint, error)
	UpsertClipFingerprint(ctx context.Context, clipHash, algorithm string, fp creative.Fingerprint) error
}

type defectRecordLister interface {
	ListClipDefects(ctx context.Context) (map[string]defects.Record, error)
}

// DefectStore is what NewDefects reaches.
type DefectStore interface {
	clipReader
	clipLister
	fingerprintRows
	defectRecordLister
	ListClipPipelines(ctx context.Context, f pipelinestate.PipelineFilter) ([]pipelinestate.ClipPipeline, error)
	RetireDefectiveCopy(ctx context.Context, hash string, at time.Time) error
	GetClipDefects(ctx context.Context, clipHash string) (defects.Record, bool, error)
	UpsertClipDefects(ctx context.Context, r defects.Record) error
	ListClipDefectLabels(ctx context.Context) (map[string]clipstore.ClipDefectLabel, error)
	SetClipDefectLabel(ctx context.Context, clipHash string, label defects.Label, at time.Time) error
}

type remoteStateReader interface {
	ListAcquisitionRemoteStates(ctx context.Context) (map[string]acquisition.ExistingRemoteState, error)
}

// FetchStore is what NewFetch reaches.
type FetchStore interface {
	CountClips(ctx context.Context, filter clipstore.ClipFilter) (int, error)
	remoteStateReader
	ListFillerSources(ctx context.Context) ([]records.FillerSource, error)
	MarkFillerSourceFetched(ctx context.Context, id string, at time.Time) error
	ClaimFillerSourceCheck(ctx context.Context, id string, observedLastCheck, now, leaseUntil time.Time) (bool, error)
	CompleteFillerSourceCheck(ctx context.Context, id string, leaseUntil time.Time, completion acquisition.SourceCheckCompletion) error
	ListFillerSourceWaiting(ctx context.Context, id string) ([]source.Item, error)
	FailFillerSourceCheck(ctx context.Context, id string, leaseUntil, retryAt time.Time) error
}

type taxaLister interface {
	ListTaxa(ctx context.Context) ([]taxonomy.Taxon, error)
}

// EnrichmentStore is what NewEnrichment reaches.
type EnrichmentStore interface {
	taxaLister
	ListFillerEnrichment(ctx context.Context, clipHash string) ([]enrichment.State, error)
	ListFillerEnrichmentCandidates(ctx context.Context, producer, producerVersion, taxonomyVersion string, limit int) ([]clipstore.Clip, error)
	ListFillerEnrichmentCapabilityCandidates(ctx context.Context, producer, producerVersion, taxonomyVersion string, limit int) ([]clipstore.Clip, error)
	ApplyFillerEnrichmentPass(ctx context.Context, pass enrichment.Pass) (int, error)
}

// identityRows are the identity job's methods that the store has exactly as the seam takes them.
type identityRows interface {
	fingerprintRows
	ListClipVariants(ctx context.Context) (map[string][]string, error)
	LinkClipVariants(ctx context.Context, a, b string) error
	MarkClipsCompared(ctx context.Context, hashes []string) error
}

// IdentityStore is what NewIdentity reaches.
type IdentityStore interface {
	clipLister
	identityRows
	defectRecordLister
	ListClipPipelines(ctx context.Context, f pipelinestate.PipelineFilter) ([]pipelinestate.ClipPipeline, error)
	ListWantedCopies(ctx context.Context) ([]clipstore.WantedCopy, error)
	GetAcquisitionRun(ctx context.Context, id string, at time.Time) (acquisition.AcquisitionRun, error)
	MergeInferiorCopy(ctx context.Context, c clipstore.InferiorCopy) error
}

type rewindRows interface {
	SetClipLanguage(ctx context.Context, path, language string, at time.Time) error
	SetClipTranscript(ctx context.Context, path, transcript string, at time.Time) error
	ClearClipVisibleText(ctx context.Context, path string, at time.Time) error
}

// splitProposalDeleter drops a split proposal together with the artwork it holds.
type splitProposalDeleter interface {
	imageRefDeleter
	DeleteSplitProposal(ctx context.Context, id string) error
}

// RewindStore is what NewRewind reaches.
type RewindStore interface {
	filler.RewindStore
	imageRefDeleter
}

type sweepRows interface {
	MarkClipReaped(ctx context.Context, hash string, at time.Time) error
	MarkPipelineComplete(ctx context.Context, hash string, at time.Time) error
}

// SweepStore is what NewSweep reaches.
type SweepStore interface {
	sweepRows
	splitProposalDeleter
	ListSweepableSplitProposals(ctx context.Context, before time.Time) ([]records.SweepableProposal, error)
}

// SplitStore is what NewSplit reaches: the store's side of every port splitjob.SplitPorts names.
type SplitStore interface {
	splitRows
	splitjob.SplitProposals
	splitjob.SplitFingerprints
	splitjob.SplitChildMeta
	clipReader
	clipLister
	clipPathReader
	imageRefDeleter
	ReleaseCompositeHolds(ctx context.Context, paths []string, at time.Time) (int, error)
}

type upkeepRows interface {
	ListClipPipelines(ctx context.Context, f pipelinestate.PipelineFilter) ([]pipelinestate.ClipPipeline, error)
	GetClipPipeline(ctx context.Context, hash string) (pipelinestate.ClipPipeline, bool, error)
	RetireRejectedClip(ctx context.Context, hash string, rejectedBy, at time.Time) (bool, error)
	RetireReadyClip(ctx context.Context, hash string, at time.Time) (bool, error)
	RetireWornClip(ctx context.Context, hash, fresh string, at time.Time) (bool, error)
	SettleClips(ctx context.Context, hashes []string) error
	MarkListedClips(ctx context.Context, hashes []string, at time.Time, gap time.Duration) error
	MarkIdleClips(ctx context.Context, why map[string]string, at time.Time, gap time.Duration) ([]pipelinestate.IdleClip, error)
	ListSettledReels(ctx context.Context) ([]string, error)
	RetireSettledReel(ctx context.Context, hash string, at time.Time) (bool, error)
	MarkFilesMoved(ctx context.Context, hash string, at time.Time) error
	AcquisitionArtifactForClip(ctx context.Context, mediaPath, clipHash string) (acquisition.Artifact, bool, error)
	AcquisitionHasArtifacts(ctx context.Context, acquisitionID string) (bool, error)
	ListRetiredCopies(ctx context.Context, by time.Time) ([]string, error)
}

// UpkeepStore is what NewUpkeep reaches.
type UpkeepStore interface {
	clipReader
	clipLister
	upkeepRows
	imageRefDeleter
	ListSplitProposals(ctx context.Context) ([]splitjob.SplitProposal, error)
	RetireUncutReel(ctx context.Context, hash string, gaveUpAt, at time.Time) (string, error)
}

type catalogStore interface {
	clipLister
	ListClipVariants(ctx context.Context) (map[string][]string, error)
}

type clipPathReader interface {
	GetClipByPath(ctx context.Context, path string) (clipstore.Clip, error)
}

type imageRefDeleter interface {
	DeleteImageRefs(ctx context.Context, ownerKind, ownerID string) error
}
