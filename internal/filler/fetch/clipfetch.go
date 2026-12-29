// Package fetch downloads filler clips into the drop-folder (design §10, §16).
//
// It runs IN THE CORE, and the tooling it shells out to ships in the single image (§16) —
// so the `ingest` feature gate reports a DEGRADED install (a binary that will not run) rather
// than an opt-in an operator has to take. There is no ingest sidecar and no filler image variant;
// §10 records why each was reversed.
//
// ⚠ Named clipfetch, NOT ingest, because `ingest` is what §10 calls the CLIP pipeline in
// internal/filler, so a package named ingest here would collide with that one autocomplete apart.
//
// The orchestration here is testable with fake downloaders; the real yt-dlp exec +
// Archive HTTP live behind the Downloader interface, so unit tests never touch the
// network or the yt-dlp binary (AGENTS.md testing rules).
package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/source"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
)

// Kind is the provider a source belongs to — it selects the downloader.
type Kind = source.ID

// The providers whose media Loomarr downloads. Their IDs are the provider packages' own
// (internal/filler/source/youtube, internal/filler/source/archive), which this package cannot
// import: they import it. A test pins the two together.
const (
	YouTube Kind = "youtube" // a YouTube playlist/video (yt-dlp)
	Archive Kind = "archive" // an Archive.org collection/item (net/http)
)

// Downloaders are the download half of the providers, by provider ID. The Ingestor asks the map,
// so a provider's downloader is one registration rather than a branch here, and a provider with
// none (an installation without yt-dlp has no YouTube downloader) is reported per source instead
// of stopping the pass.
type Downloaders map[Kind]Downloader

// Source is one ingestion target the sidecar pulls into the drop-folder.
type Source struct {
	// ID is the registered source policy responsible for this acquisition. Empty means a manual
	// ingest whose arrivals use the folder admission policy.
	ID string
	// AcquisitionID ties every downloaded clip back to the durable run that requested it.
	// It is metadata only: admission continues to be governed by the registered source ID.
	AcquisitionID string
	Kind          Kind
	URL           string
	RemoteID      string
	// DurationMS and Height are what discovery already knew about the item (0 = unknown). They only
	// size the fallback reservation when the provider cannot report a size at download time.
	DurationMS int64
	Height     int
	// Gap is the channel coverage gap this item was selected for (acquisition.EraGapKey, #749). Metadata
	// only, like AcquisitionID: it is recorded on the artifact and never changes admission.
	Gap string
	// Again downloads the item although it has been downloaded before (source.Item.Again). One that
	// yields nothing then has gone from the provider, which counts as a failure.
	Again bool
	// Retry is an item from the failed-download record rather than a listing (source.Item.Retry).
	Retry bool
	// PublicationDir is set only by the Ingestor while downloading into hidden staging. It lets
	// adapters retain their provider-specific idempotency index without publishing into it.
	PublicationDir string
	archiveAttempt bool
	// writeCeilingBytes is governor-owned and reaches the provider adapter only
	// after a reservation is granted. It is deliberately not caller-settable.
	writeCeilingBytes int64
	storageLease      *storagegovernor.Lease
}

// Output is one exact file produced by a downloader. Provider adapters identify bytes; the
// Ingestor turns them into durable acquisition manifests and owns publication.
type Output struct {
	MediaPath   string
	SidecarPath string
	SHA256      string
	Bytes       int64
	ClipHash    string
	// ArchiveID is the provider identity reported by yt-dlp for this exact output. It is used
	// to bind the exact archive line emitted by the same invocation.
	ArchiveID string
	// ArchiveEntry is the exact provider deduplication line bound to this reported output.
	ArchiveEntry string
	Repair       string
}

type DownloadResult struct {
	Fetched int
	Skipped int
	Outputs []Output
}

// KindForURL infers the source kind from a URL (youtube.com / youtu.be →
// youtube; archive.org → archive). Unknown hosts default to youtube (yt-dlp
// handles the widest set of sites).
func KindForURL(url string) Kind {
	l := strings.ToLower(url)
	switch {
	case strings.Contains(l, "archive.org"):
		return Archive
	default:
		return YouTube
	}
}

// Downloader pulls one source's media into a drop directory, returning how many
// items it fetched (new) vs skipped (already present). Implementations: the real
// yt-dlp exec + Archive HTTP; tests use fakes.
type Downloader interface {
	// Download fetches src into outputDir and returns the exact completed outputs. The caller owns
	// whether and when those files become visible to ordinary intake.
	Download(ctx context.Context, src Source, outputDir string) (DownloadResult, error)
}

type ArtifactWriter interface {
	UpsertAcquisitionArtifacts(context.Context, []acquisition.Artifact) error
}

// ArchiveCommitter advances provider deduplication only after the downloaded output has a
// durable acquisition manifest. It is intentionally optional so non-yt-dlp downloaders retain
// their existing contract.
type ArchiveCommitter interface {
	CommitArchive(dropDir, publicationDir string, outputs []Output) error
}

// Ingestor orchestrates a pass over all sources, dispatching each to its provider's
// downloader. Deliberately thin — the value is in "which downloader, into where",
// not in the download mechanics.
type Ingestor struct {
	downloaders Downloaders
	dropDir     string
	log         *slog.Logger
	writer      ArtifactWriter
	storage     *storagegovernor.Governor
	now         func() time.Time
	// ledger remembers each item that has not downloaded, so it retries on its own. Nil forgets.
	ledger acquisition.DownloadLedger
}

// WithLedger makes the Ingestor remember every item that fails or waits and forget every item that
// downloads, which is what lets a failed download retry on its own (#3855).
func (i *Ingestor) WithLedger(ledger acquisition.DownloadLedger) *Ingestor {
	i.ledger = ledger
	return i
}

// itemOf is the part of a source the ledger keeps.
func itemOf(src Source) acquisition.DownloadItem {
	return acquisition.DownloadItem{
		Kind: string(src.Kind), SourceID: src.ID, RemoteID: src.RemoteID, URL: src.URL,
		DurationMS: src.DurationMS, Height: src.Height, Gap: src.Gap,
	}
}

// failed counts a source that did not download and schedules its retry. A ledger that cannot be
// written is logged, never allowed to change what the pass reports.
func (i *Ingestor) failed(ctx context.Context, res *Result, src Source, cause error) {
	res.Failed++
	if i.ledger == nil {
		return
	}
	if _, err := i.ledger.RecordDownloadFailure(ctx, itemOf(src), cause.Error(), i.now()); err != nil {
		i.logf("remember failed download %s: %v", src.URL, err)
	}
}

// deferred counts a source that waits on a temporary cause (no room). It is not a failure: nothing
// is counted against the item, which is tried again after acquisition.DownloadWait.
func (i *Ingestor) deferred(ctx context.Context, res *Result, src Source, reason string) {
	res.Deferred++
	if i.ledger == nil {
		return
	}
	now := i.now()
	if err := i.ledger.DeferDownload(ctx, itemOf(src), reason, now.Add(acquisition.DownloadWait), now); err != nil {
		i.logf("remember waiting download %s: %v", src.URL, err)
	}
}

// succeeded forgets what an earlier failure of the source left behind.
func (i *Ingestor) succeeded(ctx context.Context, src Source) {
	if i.ledger == nil {
		return
	}
	if err := i.ledger.ClearDownload(ctx, itemOf(src).Key()); err != nil {
		i.logf("forget downloaded item %s: %v", src.URL, err)
	}
}

// New builds an Ingestor from the providers' (real or fake) downloaders, the drop dir and the
// writer that records each acquisition's artifacts. Every download stages into a hidden directory
// first and is published only after its manifest is durable, so the writer is required.
func New(downloaders Downloaders, dropDir string, writer ArtifactWriter, log *slog.Logger) *Ingestor {
	return &Ingestor{downloaders: downloaders, dropDir: dropDir, log: log, writer: writer, now: time.Now}
}

// WithStorageGovernor requires provider metadata and an atomic reservation
// before a planned production acquisition can be queued.
func (i *Ingestor) WithStorageGovernor(governor *storagegovernor.Governor) *Ingestor {
	i.storage = governor
	return i
}

// CapacityError retains the server-owned pause reason without making callers
// parse downloader or filesystem diagnostics.
type CapacityError struct {
	Decision storagegovernor.Decision
	// Fitting and Wanted are what a refused batch says of itself; see acquisition.NoRoom.
	Fitting int
	Wanted  int64
}

// Fits is how many sources of the batch, from its first, there was room for.
func (e *CapacityError) Fits() int { return e.Fitting }

// Wants is the room the others need of the library.
func (e *CapacityError) Wants() int64 { return e.Wanted }

func (e *CapacityError) Error() string {
	if e == nil {
		return "filler storage is unavailable"
	}
	if e.Decision.Err != nil {
		return fmt.Sprintf("filler storage paused (%s): %v", e.Decision.Snapshot.Reason, e.Decision.Err)
	}
	return fmt.Sprintf("filler storage paused (%s)", e.Decision.Snapshot.Reason)
}

type plannedSource struct {
	source Source
	lease  *storagegovernor.Lease
}

// Plan owns reservations acquired before durable queue mutation. Run consumes
// it at most once; Release is idempotent for every start/failure path.
type Plan struct {
	ingestor *Ingestor
	sources  []plannedSource
	// skipped counts items Prepare dropped (nothing to fetch, or their estimate failed). They are
	// reported through Result.Skipped so the run shows them instead of failing the batch.
	skipped int
	// lost are the items no listing vouches for that could not be sized. Run counts each as a failed download, and
	// not Prepare, since a batch refused for room is prepared once more in part.
	lost []lostSource
	once sync.Once
}

type lostSource struct {
	source Source
	cause  error
}

// AcquisitionPlan is the prepared, already-reserved unit the app may durably
// queue. Test adapters can implement this without filesystem or provider I/O.
type AcquisitionPlan interface {
	Run(context.Context) Result
	Release()
}

// Prepare estimates and reserves the selected items. Capacity is atomic from the caller's
// perspective: any capacity refusal releases every earlier lease, and says how many items fit and how
// much room the rest want. An item's own size problem is NOT a capacity problem and never fails the
// batch (#1394):
//
//   - nothing to fetch (ErrNothingToFetch): dropped from the plan, counted as skipped, no reservation;
//   - size unknown (ErrEstimateUnavailable): planned with a bounded fallback — the discovery hints
//     when the caller supplied them, else storagegovernor.UnknownAcquisitionBudget — and the write
//     guard aborts the download if it outgrows that cap;
//   - estimate failed for another reason (provider unreachable): dropped and logged for this pass;
//   - an item wanted again (Source.Again) or retried (Source.Retry) that has nothing to fetch or fails
//     its estimate: the run counts it as a failed download. No listing vouches for it, so it may be
//     gone for good, and only a counted failure ever lets it rest. A provider that gives no answer
//     says nothing about the item, so that is dropped for this pass like any other estimate.
//
// Only when every item was dropped for a failure (not "nothing to fetch") does Prepare return an
// error, so a provider outage still backs the source off instead of queueing an empty run.
func (i *Ingestor) Prepare(ctx context.Context, sources []Source, mode storagegovernor.Mode) (AcquisitionPlan, error) {
	if i == nil || i.storage == nil {
		return nil, &CapacityError{Decision: storagegovernor.Decision{
			Snapshot: storagegovernor.Snapshot{Reason: storagegovernor.ReasonCapacityUnavailable},
			Err:      errors.New("storage governor is not configured"),
		}}
	}
	plan := &Plan{ingestor: i, sources: make([]plannedSource, 0, len(sources))}
	var estimateFailures error
	for index, source := range sources {
		if err := ctx.Err(); err != nil {
			plan.Release()
			return nil, err
		}
		budget, err := i.budgetFor(ctx, source)
		if err != nil && ctx.Err() != nil {
			plan.Release()
			return nil, ctx.Err()
		}
		if err != nil && (source.Again || source.Retry) && !unanswered(err) {
			plan.lost = append(plan.lost, lostSource{source: source, cause: err})
			continue
		}
		if errors.Is(err, ErrNothingToFetch) {
			i.logf("skipping %s: %v", source.URL, err)
			plan.skipped++
			continue
		}
		if err != nil {
			i.logf("skipping %s this pass: %v", source.URL, err)
			estimateFailures = errors.Join(estimateFailures, fmt.Errorf("estimate %s: %w", source.URL, err))
			plan.skipped++
			continue
		}
		lease, decision := i.storage.Reserve(ctx, storagegovernor.Request{
			Path: i.dropDir, Domain: storagegovernor.DomainFiller,
			EstimatedBytes: budget.ReservationBytes, Mode: mode,
		})
		if lease == nil {
			plan.Release()
			refusal := &CapacityError{Decision: decision}
			if len(plan.sources) > 0 {
				refusal.Fitting = index
			}
			if decision.Snapshot.Reason == storagegovernor.ReasonLibraryLimit {
				refusal.Wanted = wanted(budget.ReservationBytes, len(sources)-index)
			}
			return nil, refusal
		}
		source.writeCeilingBytes = budget.WriteCeilingBytes
		source.storageLease = lease
		plan.sources = append(plan.sources, plannedSource{source: source, lease: lease})
	}
	if len(plan.sources) == 0 && len(plan.lost) == 0 && estimateFailures != nil {
		return nil, estimateFailures
	}
	return plan, nil
}

// unanswered reports whether err is a request that got no answer: the connection, its name lookup or
// its TLS failed, or it timed out. yt-dlp reports a failed connection only as text, as it does a
// video that is gone, so one of its own reads as a refusal.
func unanswered(err error) bool {
	var n net.Error
	return errors.As(err, &n)
}

// wanted is the room for the items a batch has left, each taken to be as large as the one refused:
// sizing them costs a request to their provider each. It stops at what one item of unknown size
// reserves, so a batch of those does not ask for gigabytes it will not use.
func wanted(refusedBytes int64, items int) int64 {
	return max(refusedBytes, min(refusedBytes*int64(items), storagegovernor.UnknownAcquisitionCeilingBytes))
}

// budgetFor sizes one source. A provider that cannot size an item is not a storage fault, so the
// item is capped rather than refused; see Prepare.
func (i *Ingestor) budgetFor(ctx context.Context, source Source) (storagegovernor.MediaBudget, error) {
	estimator, ok := i.downloaderFor(source.Kind).(Estimator)
	if !ok {
		return fallbackBudget(source), nil
	}
	budget, err := estimator.Estimate(ctx, source)
	switch {
	case err == nil && budget.WriteCeilingBytes > 0 && budget.ReservationBytes > 0:
		return budget, nil
	case err == nil || errors.Is(err, ErrEstimateUnavailable):
		return fallbackBudget(source), nil
	default:
		return storagegovernor.MediaBudget{}, err
	}
}

// fallbackBudget prefers what discovery already knew about the item (duration and height), and
// only then the fixed cap.
func fallbackBudget(source Source) storagegovernor.MediaBudget {
	if budget, ok := storagegovernor.EstimateAcquisition(storagegovernor.MediaEstimate{
		DurationMS: source.DurationMS, Height: source.Height,
	}); ok {
		return budget
	}
	return storagegovernor.UnknownAcquisitionBudget()
}

// Run consumes the plan and releases all reservations on return.
func (p *Plan) Run(ctx context.Context) Result {
	if p == nil || p.ingestor == nil {
		return Result{Failed: 1}
	}
	var result Result
	p.once.Do(func() {
		defer p.release()
		result = p.ingestor.run(ctx, p.sources)
		result.Skipped += p.skipped
		for _, item := range p.lost {
			p.ingestor.logf("ingest %s failed: %v", item.source.URL, item.cause)
			p.ingestor.failed(ctx, &result, item.source, item.cause)
		}
	})
	return result
}

// Release abandons a prepared batch that could not be queued or started.
func (p *Plan) Release() {
	if p == nil {
		return
	}
	p.once.Do(p.release)
}

func (p *Plan) release() {
	for _, source := range p.sources {
		source.lease.Release()
	}
}

// Result aggregates one pass.
type Result struct {
	Fetched int
	Skipped int
	Failed  int
	// Deferred counts sources that waited on a temporary cause, no room in the library, and so were
	// not tried. They are not failures; each is tried again by itself.
	Deferred int
	// Empty counts sources that returned no clips and no error — a
	// nonexistent/typo'd id or empty source (surfaced so it isn't silent).
	Empty     int
	Artifacts []acquisition.Artifact
}

// Run ingests every source once. A failed source is logged and counted, never
// fatal — one bad playlist must not stop the rest (§6 resilience spirit).
func (i *Ingestor) Run(ctx context.Context, sources []Source) Result {
	planned := make([]plannedSource, len(sources))
	for index := range sources {
		planned[index].source = sources[index]
	}
	return i.run(ctx, planned)
}

func (i *Ingestor) run(ctx context.Context, sources []plannedSource) Result {
	var res Result
	for sourceIndex, planned := range sources {
		src := planned.source
		if sourceIndex > 0 {
			// The previous item is finished on every path (success, failure, or `continue`), so
			// its budget goes back now rather than when the whole batch ends. Release is
			// idempotent and nil-safe; the plan's deferred release covers the final item.
			sources[sourceIndex-1].lease.Release()
		}
		select {
		case <-ctx.Done():
			return res
		default:
		}
		dl := i.downloaderFor(src.Kind)
		if dl == nil {
			i.logf("no downloader for kind %q (%s)", src.Kind, src.URL)
			i.failed(ctx, &res, src, fmt.Errorf("no downloader for kind %q", src.Kind))
			continue
		}
		if planned.lease != nil {
			decision := planned.lease.Revalidate(ctx, 0)
			if !decision.Allowed {
				i.logf("storage reservation for %s is no longer safe: %s", src.URL, decision.Snapshot.Reason)
				i.deferred(ctx, &res, src, "waiting for room: "+string(decision.Snapshot.Reason))
				continue
			}
		}
		outputDir := filepath.Join(i.dropDir, ".loomarr-acquisitions", src.AcquisitionID, fmt.Sprintf("%03d", sourceIndex))
		if err := os.MkdirAll(outputDir, 0o750); err != nil {
			i.logf("prepare quarantine for %s: %v", src.URL, err)
			i.failed(ctx, &res, src, err)
			continue
		}
		src.PublicationDir = i.dropDir
		src.archiveAttempt = true
		download, err := dl.Download(ctx, src, outputDir)
		var capacityErr *CapacityError
		if errors.Is(err, ErrWriteCeilingExceeded) || errors.As(err, &capacityErr) {
			if cleanupErr := os.RemoveAll(outputDir); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("clean unsafe acquisition staging: %w", cleanupErr))
			}
			download = DownloadResult{}
		}
		manifests := i.manifests(src, outputDir, download.Outputs)
		if len(manifests) > 0 {
			if persistErr := i.writer.UpsertAcquisitionArtifacts(ctx, manifests); persistErr != nil {
				i.logf("record acquisition outputs for %s: %v", src.URL, persistErr)
				i.failed(ctx, &res, src, persistErr)
				continue
			}
			if committer, ok := dl.(ArchiveCommitter); ok {
				if commitErr := committer.CommitArchive(outputDir, i.dropDir, download.Outputs); commitErr != nil {
					i.logf("commit provider archive for %s: %v", src.URL, commitErr)
					i.failed(ctx, &res, src, commitErr)
					continue
				}
				archiveUpdated := false
				for index := range manifests {
					if manifests[index].ProviderArchiveEntry == "" {
						continue
					}
					manifests[index].ProviderArchiveCommitted = true
					manifests[index].UpdatedAt = i.now().UTC()
					archiveUpdated = true
				}
				if archiveUpdated {
					if persistErr := i.writer.UpsertAcquisitionArtifacts(ctx, manifests); persistErr != nil {
						i.logf("acknowledge provider archive for %s: %v", src.URL, persistErr)
						i.failed(ctx, &res, src, persistErr)
						continue
					}
				}
			}
			published, publishErr := i.publish(ctx, manifests, download.Outputs)
			manifests = published
			if publishErr != nil {
				i.logf("publish acquisition outputs for %s: %v", src.URL, publishErr)
				err = errors.Join(err, publishErr)
			}
		}
		res.Artifacts = append(res.Artifacts, manifests...)
		if err != nil {
			i.logf("ingest %s failed: %v", src.URL, err)
			if capacityErr != nil {
				// The governor refused the room: the item is fine and waits for space.
				i.deferred(ctx, &res, src, "waiting for room: "+err.Error())
				continue
			}
			i.failed(ctx, &res, src, err)
			continue
		}
		if src.Again && download.Fetched == 0 {
			i.logf("ingest %s yielded no clip, though it did before", src.URL)
			i.failed(ctx, &res, src, errors.New("the source no longer has it"))
			continue
		}
		i.succeeded(ctx, src)
		if download.Fetched == 0 && download.Skipped == 0 {
			// A source that yielded no clips AND no error is almost always operator
			// error — a typo'd/nonexistent Archive id (Archive returns 200 {} for an
			// unknown item, so it's not a download failure), an empty collection, or a
			// YouTube source with no downloadable video. Without this the operator sees
			// "fetched:0 failed:0" and no reason why. Warn + count it so it's not silent.
			i.logf("ingest %s yielded no clips (nonexistent id / empty source?)", src.URL)
			res.Empty++
		}
		res.Fetched += download.Fetched
		res.Skipped += download.Skipped
	}
	return res
}

func (i *Ingestor) manifests(src Source, outputDir string, outputs []Output) []acquisition.Artifact {
	now := i.now().UTC()
	manifests := make([]acquisition.Artifact, 0, len(outputs))
	for _, output := range outputs {
		outputRelative, outputErr := filepath.Rel(outputDir, output.MediaPath)
		stagingPath, stageErr := filepath.Rel(i.dropDir, output.MediaPath)
		mediaPath := filepath.Base(output.MediaPath)
		if outputErr != nil || !withinDir(outputRelative) || stageErr != nil || !withinDir(stagingPath) {
			output.Repair = "downloader returned a path outside its quarantine"
			stagingPath = filepath.Join(".loomarr-acquisitions", src.AcquisitionID, filepath.Base(output.MediaPath))
		}
		sidecarPath := ""
		if output.SidecarPath != "" {
			expectedSidecar := strings.TrimSuffix(output.MediaPath, filepath.Ext(output.MediaPath)) + ".info.json"
			sidecarRelative, sidecarErr := filepath.Rel(outputDir, output.SidecarPath)
			if sidecarErr != nil || !withinDir(sidecarRelative) || filepath.Clean(output.SidecarPath) != filepath.Clean(expectedSidecar) {
				output.Repair = "downloader returned a sidecar outside its exact media pair"
			} else {
				sidecarPath = strings.TrimSuffix(mediaPath, filepath.Ext(mediaPath)) + ".info.json"
			}
		}
		state := acquisition.ArtifactStaged
		if src.Kind == YouTube && output.ArchiveEntry == "" && output.Repair == "" {
			output.Repair = "yt-dlp output has no exact provider archive entry"
		}
		if output.Repair != "" {
			state = acquisition.ArtifactRepair
		}
		identity := sha256.Sum256([]byte(src.AcquisitionID + "\x00" + src.URL + "\x00" + mediaPath + "\x00" + output.SHA256))
		manifests = append(manifests, acquisition.Artifact{
			ID: hex.EncodeToString(identity[:]), AcquisitionID: src.AcquisitionID, SourceID: src.ID,
			Provider: string(src.Kind), SourceURL: src.URL, RemoteID: src.RemoteID, StagingPath: stagingPath,
			MediaPath: mediaPath, SidecarPath: sidecarPath, MediaSHA256: output.SHA256,
			MediaBytes: output.Bytes, ClipHash: output.ClipHash, State: state,
			ProviderArchiveEntry: output.ArchiveEntry, Gap: src.Gap,
			RepairReason: output.Repair, CompletedAt: now, UpdatedAt: now,
		})
	}
	return manifests
}

func (i *Ingestor) publish(ctx context.Context, manifests []acquisition.Artifact, outputs []Output) ([]acquisition.Artifact, error) {
	updated := append([]acquisition.Artifact(nil), manifests...)
	for index := range updated {
		if updated[index].State == acquisition.ArtifactRepair {
			continue
		}
		// Publish portable provenance first. A sidecar without media is inert; media without its
		// sidecar creates a race with intake even though the durable manifest remains authoritative.
		if outputs[index].SidecarPath != "" {
			if err := publishSidecar(outputs[index].SidecarPath, filepath.Join(i.dropDir, updated[index].SidecarPath), updated[index]); err != nil {
				return updated, errors.Join(err, i.markRepair(ctx, &updated[index], "publish sidecar: "+err.Error()))
			}
		}
		target := filepath.Join(i.dropDir, updated[index].MediaPath)
		if err := publishFile(outputs[index].MediaPath, target); err != nil {
			return updated, errors.Join(err, i.markRepair(ctx, &updated[index], "publish media: "+err.Error()))
		}
		updated[index].State = acquisition.ArtifactPublished
		updated[index].UpdatedAt = i.now().UTC()
	}
	if err := i.writer.UpsertAcquisitionArtifacts(ctx, updated); err != nil {
		return updated, fmt.Errorf("acknowledge published acquisition outputs: %w", err)
	}
	return updated, nil
}

// markRepair records that publishing an artifact failed, so recovery finds it. A marker that cannot
// be written leaves the artifact reading as staged, so the failure is returned (the caller joins it
// to the publish error) and logged, never dropped.
func (i *Ingestor) markRepair(ctx context.Context, artifact *acquisition.Artifact, reason string) error {
	artifact.State = acquisition.ArtifactRepair
	artifact.RepairReason = reason
	artifact.UpdatedAt = i.now().UTC()
	if err := i.writer.UpsertAcquisitionArtifacts(ctx, []acquisition.Artifact{*artifact}); err != nil {
		i.logf("repair marker for %s could not be saved; recovery may not find it: %v", artifact.MediaPath, err)
		return fmt.Errorf("save repair marker: %w", err)
	}
	return nil
}

// publishSidecar publishes the provenance sidecar idempotently: an existing target that is this
// artifact's own earlier attempt counts as published, while one belonging to another item is a
// conflict and is left untouched.
func publishSidecar(source, target string, artifact acquisition.Artifact) error {
	if _, err := os.Lstat(target); err == nil {
		return acceptExistingSidecar(source, target, artifact)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(source, target)
}

func publishFile(source, target string) error {
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("target %s already exists", target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(source, target)
}

// downloaderFor is the provider's downloader, or nil when none is registered for it.
func (i *Ingestor) downloaderFor(k Kind) Downloader {
	return i.downloaders[k]
}

func (i *Ingestor) logf(format string, args ...any) {
	if i.log != nil {
		i.log.Warn(fmt.Sprintf(format, args...))
	}
}
