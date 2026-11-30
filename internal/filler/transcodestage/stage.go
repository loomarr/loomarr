// Package transcodestage is the pipeline's transcode rung: it retains a clip's source, produces
// the evidence and playback derivatives, and re-encodes airing clips onto the current profile.
package transcodestage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/media/measure"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/diagnostics"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// The TRANSCODE stage (§10 V66): retains the source and independently produces evidence and
// playback derivatives under measured recipes.
//
// See internal/media/tools/transcode.go for what the profile is and — more importantly — what it is
// NOT. This file is the rung: when it applies, what it writes, and how the clip's row follows the
// file.

// ClipStore is the slice of the store the transcode stage writes through.
type ClipStore interface {
	GetClip(ctx context.Context, hash string) (clipstore.Clip, bool, error)
	// ReplaceClipIdentity atomically re-keys the clip and everything that refers to it. A
	// transcode changes bytes, so keeping the intake hash would make the next scan discover a
	// second, metadata-empty clip under the transformed bytes' real identity.
	ReplaceClipIdentity(ctx context.Context, oldHash string, c clipstore.Clip) error
	// CommitConditioningPublication atomically classifies and commits the exact owner-bound
	// source/target catalog transition. It may adopt a held target reconstructed by Sync or
	// recognize an already committed target after process loss; every other state fails closed.
	CommitConditioningPublication(ctx context.Context, publication asset.ConditioningPublication, target clipstore.Clip) error
}

// Stage owns retained-source resolution and verified derivative publication.
type Stage struct {
	store   ClipStore
	probe   tools.Prober
	clipDir string
	profile tools.MezzanineProfile
	// host, when set, is this machine's hardware profile, read per clip (WithEncodeHost): the
	// derivatives encode on its measured family instead of the fixed profile.
	host func() encode.HostProfile
	// ffmpegPath is the operator's configured binary; empty falls back to PATH.
	ffmpegPath func() string
	// targetLUFS is the live `filler.target_lufs` playout corrects to. A clip no air-time gain can
	// bring to it is refused as too_quiet. A closure returning 0 means no target, and no floor.
	targetLUFS func() float64
	now        func() time.Time
	// transcode is a seam around the ffmpeg driver. Production always uses tools.Transcode;
	// tests replace it with a byte writer so the lifecycle can be exercised without a host binary.
	transcode func(context.Context, tools.TranscodeRequest, func(int)) (tools.MediaQuality, error)
	// evidenceTranscode and identifyFFmpeg are enabled together by WithMediaDerivatives. Keeping
	// this explicit lets legacy recovery tests exercise only the historical playback saga while
	// the production composition root always opts into the V66 two-derivative contract.
	evidenceTranscode func(context.Context, tools.TranscodeRequest, func(int)) (tools.MediaQuality, error)
	identifyFFmpeg    func(context.Context, string) (tools.MediaToolIdentity, error)
	verifyDerivative  func(context.Context, string, string, int64, int, bool, float64) (tools.DerivativeQC, error)
	condition         func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error)
	// removeSource is the local-filesystem boundary after durable re-key. Production uses
	// os.Remove; tests inject its failure to prove the explicit quarantine survives a restart.
	removeSource func(string) error
	diagnostics  *diagnostics.ProcessManager
	storage      *storagegovernor.Governor
	// airingStore and airingCheck back ReplaceAiring (WithAiringReplacement).
	airingStore AiringReplacementStore
	airingCheck ReplacementCheck
}

// WithMediaDerivatives enables the V66 evidence/playback recipe contract. Production composition
// always calls it; the method exists so media construction remains a testable boundary.
func (s *Stage) WithMediaDerivatives() *Stage {
	if s != nil {
		s.evidenceTranscode = tools.Transcode
		s.identifyFFmpeg = tools.IdentifyFFmpeg
		s.verifyDerivative = tools.VerifyDerivative
	}
	return s
}

// WithEncodeHost encodes the derivatives on the host's hardware family (#2121). It is read per
// clip, because the published encoder settles after startup detection and an operator may pin it.
func (s *Stage) WithEncodeHost(host func() encode.HostProfile) *Stage {
	if s != nil {
		s.host = host
	}
	return s
}

// encodeTarget is what one clip's derivatives encode to, read once per clip: the recipes it
// records must name the encoder that made the bytes, even when detection settles mid-encode.
type encodeTarget struct {
	profile tools.MezzanineProfile
	host    encode.HostProfile
}

// target is the host's family at its measured level, or the fixed profile when no host is wired.
func (s *Stage) target() encodeTarget {
	if s.host == nil {
		return encodeTarget{profile: s.profile}
	}
	host := s.host()
	return encodeTarget{profile: tools.FileMezzanine(host), host: host}
}

// WithConditioning joins the read-only conditioning inspector to this existing pipeline rung.
func (s *Stage) WithConditioning(measure func(context.Context, tools.ConditioningRequest) (tools.ConditioningMeasurement, error)) *Stage {
	if s != nil {
		s.condition = measure
	}
	return s
}

// WithDiagnostics observes ffmpeg without changing the stage's failure or retry contract.
func (s *Stage) WithDiagnostics(manager *diagnostics.ProcessManager) *Stage {
	if s != nil {
		s.diagnostics = manager
	}
	return s
}

// WithStorageGovernor makes the stage reserve its complete peak working set before it creates a
// retained master, evidence derivative, playback derivative, or conditioning snapshot. The
// governor owns the estimate and the host-reserve policy; the stage only supplies measured media
// facts and holds the returned lease across the atomic publication saga.
func (s *Stage) WithStorageGovernor(governor *storagegovernor.Governor) *Stage {
	if s != nil {
		s.storage = governor
	}
	return s
}

// New builds the stage.
func New(store ClipStore, probe tools.Prober, clipDir string, profile tools.MezzanineProfile, ffmpegPath func() string, targetLUFS func() float64, now func() time.Time) *Stage {
	if probe == nil {
		probe = cliplibrary.FFprobe
	}
	if now == nil {
		now = time.Now
	}
	if profile.VideoCodec == "" {
		profile = tools.DefaultMezzanine()
	}
	return &Stage{
		store: store, probe: probe, clipDir: clipDir, profile: profile,
		ffmpegPath: ffmpegPath, targetLUFS: targetLUFS, now: now,
		transcode:    tools.Transcode,
		removeSource: os.Remove,
	}
}

func (s *Stage) ID() pipelinestate.StageID { return pipelinestate.StageTranscode }
func (s *Stage) Cost() filler.StageCost    { return filler.CostTranscode }

// Applies unless this clip already carries this profile's mark.
//
// ⚠ **The sidecar marker is a SECOND line of defence, not the primary one.** The pipeline ladder
// is what normally stops a re-encode: the rung is `done` and is never revisited. The marker exists
// for the case the sibling table was built to survive — a `clips` rebuild that also loses the
// pipeline row — because a second generation of loss on a file whose original is gone is not
// recoverable, and re-reading a small JSON file is a cheap way never to risk it.
//
// It records the profile ID rather than a bare flag, so a future profile change re-encodes from
// the operator's own file rather than being silently skipped as "already done".
func (s *Stage) Applies(ctx context.Context, c clipstore.Clip) (bool, string) {
	if c.Path == "" {
		return false, "the clip has no file"
	}
	full := filepath.Join(s.clipDir, filepath.FromSlash(c.Path))
	// A rebuilt child must enter Run even when the mezzanine marker survived: Run resolves the
	// parent identity and revalidates the conditioning restart record before declaring it done.
	if c.ParentHash != "" {
		return true, ""
	}
	if tags, ok := asset.ReadSidecarTags(full); ok && tags.Mezzanine == s.target().profile.ID() && tags.MediaQuality != nil {
		// A clean report is finished work. An anomalous report must remain applicable so a
		// failed hold/tombstone write can cheaply re-emit the same safety verdict next pass.
		if verdict, _, _ := filler.EvaluateMediaQuality(*tags.MediaQuality); verdict == pipelinestate.VerdictContinue {
			if s.evidenceTranscode != nil && (tags.MediaAssets == nil || tags.MediaAssets.Evidence == nil) {
				return true, ""
			}
			if s.evidenceTranscode != nil && tags.MediaAssets.ValidateReuseFiles(ctx, s.clipDir, c.Path, c.Hash) != nil {
				return true, ""
			}
			return false, "already encoded to the ingest profile"
		}
	}
	return true, ""
}

const transcodeStagingDir = ".transcode"

// Run re-encodes the clip, hashes the transformed bytes, files them at that identity's canonical
// path, and atomically re-keys the catalog metadata. The original remains intact until the new
// file, sidecar and database references are all durable.
func (s *Stage) Run(ctx context.Context, c clipstore.Clip) (filler.StageResult, error) {
	return s.run(ctx, c, nil)
}

// reserveStorage leases the run's complete peak working set before anything is written. Both are
// nil without a governor; otherwise the caller releases the lease.
func (s *Stage) reserveStorage(ctx context.Context, c clipstore.Clip, oldFull string) (*storagegovernor.Lease, *storagegovernor.WriteTracker, error) {
	if s.storage == nil {
		return nil, nil, nil
	}
	info, err := os.Lstat(oldFull)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		if err == nil {
			err = errors.New("source is not a non-empty regular file")
		}
		return nil, nil, fmt.Errorf("estimate transcode storage for %s: %w", c.Path, err)
	}
	budget, ok := storagegovernor.EstimateMedia(storagegovernor.MediaEstimate{
		DeclaredBytes: info.Size(), DurationMS: c.DurationMs,
	})
	if !ok {
		return nil, nil, storagegovernor.Pause("estimate transcode storage", storagegovernor.Decision{
			Snapshot: storagegovernor.Snapshot{Domain: storagegovernor.DomainFiller, Reason: storagegovernor.ReasonEstimateUnknown},
		})
	}
	lease, decision := s.storage.Reserve(ctx, storagegovernor.Request{
		Path: oldFull, Domain: storagegovernor.DomainFiller,
		EstimatedBytes: budget.ReservationBytes, Mode: storagegovernor.Automatic,
	})
	if lease == nil {
		return nil, nil, storagegovernor.Pause("reserve transcode storage", decision)
	}
	if decision = lease.Revalidate(ctx, 0); !decision.Allowed {
		lease.Release()
		return nil, nil, storagegovernor.Pause("revalidate transcode storage", decision)
	}
	return lease, storagegovernor.NewWriteTracker(lease), nil
}

// reemitPersistedQuality answers for a clip this profile already encoded, from its inspection
// report, building only an evidence derivative the clip predates.
func (s *Stage) reemitPersistedQuality(ctx context.Context, c clipstore.Clip, oldFull, inputFull string, sourceMaster asset.Identity, tags asset.SidecarTags, enc encodeTarget, storageWrites *storagegovernor.WriteTracker) (filler.StageResult, error) {
	if s.evidenceTranscode == nil {
		return mediaQualityResult(c, *tags.MediaQuality), nil
	}
	if tags.MediaAssets != nil && tags.MediaAssets.Evidence != nil {
		if err := tags.MediaAssets.ValidateReuseFiles(ctx, s.clipDir, c.Path, c.Hash); err != nil {
			return filler.StageResult{}, fmt.Errorf("transcode %s: %w", c.Path, err)
		}
		return mediaQualityResult(c, *tags.MediaQuality), nil
	}
	input, err := s.probe(ctx, inputFull)
	if err != nil {
		return filler.StageResult{}, fmt.Errorf("probe retained source before evidence backfill: %w", err)
	}
	evidence, _, err := s.prepareEvidenceDerivative(ctx, sourceMaster, input, s.ffmpeg(), enc, storageWrites)
	if err != nil {
		return filler.StageResult{}, fmt.Errorf("build evidence derivative for existing playback: %w", err)
	}
	tags.MediaAssets = &asset.Manifest{Version: asset.ManifestVersion, SourceMaster: sourceMaster, Evidence: evidence}
	if err := tags.MediaAssets.Validate(); err != nil {
		return filler.StageResult{}, err
	}
	if err := asset.WriteSidecarTags(oldFull, tags, false); err != nil {
		return filler.StageResult{}, fmt.Errorf("persist evidence derivative for existing playback: %w", err)
	}
	return mediaQualityResult(c, *tags.MediaQuality), nil
}

// ffmpeg is the operator's configured binary; empty falls back to PATH.
func (s *Stage) ffmpeg() string {
	if s.ffmpegPath == nil {
		return ""
	}
	return s.ffmpegPath()
}

// tooQuietToCorrect is the refusal for a clip no air-time gain can bring to target. ok is false
// when there is no target, nothing measured the clip, or the correction is reachable.
func tooQuietToCorrect(target float64, l tools.ConditioningLoudness) (filler.StageResult, bool) {
	if target == 0 || !l.Available {
		return filler.StageResult{}, false
	}
	measured := l.IntegratedLUFS
	if _, reachable := measure.LoudnessCorrection(target, measured, nil); reachable {
		return filler.StageResult{}, false
	}
	return filler.StageResult{
		Verdict: pipelinestate.VerdictReject, Reason: pipelinestate.ReasonTooQuiet,
		Note: "too quiet to correct",
		Detail: fmt.Sprintf("%.1f LUFS; reaching %.0f LUFS needs +%.1f dB, at most +%.0f dB",
			measured, target, target-measured, measure.MaxBoostDB),
	}, true
}

// stagedPlayback is the verified encode waiting in staging, under the identity it will publish as.
type stagedPlayback struct {
	path, hash, rel string
	in, out         tools.Probed
	quality         tools.MediaQuality
	// profile is the playback profile the bytes were encoded to.
	profile tools.MezzanineProfile
	// evidence is nil on the legacy single-derivative path, which records no playback lineage.
	evidence *asset.DerivativeLineage
	tool     tools.MediaToolIdentity
	qc       tools.DerivativeQC
}

// mediaAssets is the manifest the transformed clip publishes with: the retained master, and with
// media derivatives enabled, the evidence derivative and this playback encode's lineage.
func (s *Stage) mediaAssets(sourceMaster asset.Identity, p stagedPlayback) (asset.Manifest, error) {
	assets := asset.Manifest{Version: asset.ManifestVersion, SourceMaster: sourceMaster, Evidence: p.evidence}
	if p.evidence == nil {
		return assets, nil
	}
	recipe := tools.PlaybackDerivativeRecipe(p.profile, 0)
	recipeDigest, err := recipe.Digest()
	if err != nil {
		return asset.Manifest{}, err
	}
	digest, size, err := asset.FileSHA256(p.path)
	if err != nil {
		return asset.Manifest{}, fmt.Errorf("digest playback derivative: %w", err)
	}
	assets.Playback = &asset.DerivativeLineage{
		Asset:       asset.Identity{Role: asset.RolePlayback, SHA256: digest, Bytes: size, ClipHash: p.hash, Path: p.rel},
		InputSHA256: sourceMaster.SHA256, Recipe: recipe, RecipeSHA256: recipeDigest,
		Tool: p.tool, DurationMs: p.out.DurationMs, Quality: p.quality, QC: p.qc,
		InputProbe: p.in, OutputProbe: p.out,
	}
	if err := assets.Validate(); err != nil {
		return asset.Manifest{}, fmt.Errorf("build media asset manifest: %w", err)
	}
	return assets, nil
}

// replacementSidecar is the sidecar the transformed bytes publish with: the copied sidecar, the
// clip's catalog facts so a rescan restores them, and this encode's evidence. Split children
// historically had no sidecar; seeding OriginalName from the durable display name is what
// prevents their next scan from presenting the old hash as the title.
func (s *Stage) replacementSidecar(tags asset.SidecarTags, c clipstore.Clip, mezzanine string, assets *asset.Manifest, quality tools.MediaQuality, publication *asset.ConditioningPublication, conditioning *asset.ConditioningEvidence) asset.SidecarTags {
	// A viewer-visible name the sidecar cannot rebuild goes beside the new bytes with its
	// provenance, so the next scan does not demote it to the filename (#1988). A seeded
	// originalName of unrecorded origin is marked so; an arrival filename is left as one.
	seeded := tags.OriginalName == ""
	if seeded {
		tags.OriginalName = c.Name
	}
	if seeded || c.NameSource.ShownToViewers() {
		cliplibrary.CarryNameProvenance(&tags, c.Name, c.NameSource)
	}
	tags.Kind = string(c.Role)
	tags.Era = c.Era
	tags.Audience = string(c.Audience)
	tags.Brand = c.Brand
	tags.Transcript = c.Transcript
	tags.Mezzanine = mezzanine
	tags.MediaAssets = assets
	tags.SupersededByHash = ""
	tags.ConditioningPublication = publication
	tags.MediaQuality = &quality
	if conditioning != nil {
		tags.Conditioning = conditioning
	}
	return tags
}

func validConditioningPublication(p *asset.ConditioningPublication, sourceHash, targetHash string) bool {
	return p != nil && p.State == "pending" && len(p.Owner) == 32 &&
		split.IsContentHash(p.SourceHash) && split.IsContentHash(p.TargetHash) &&
		p.SourceHash == sourceHash && p.TargetHash == targetHash
}

// readConditioningSidecar distinguishes absent/corrupt ownership evidence from filesystem
// failures. The former is a safe review outcome; the latter must escape so pipeline retry logic
// does not mistake an unavailable filesystem for completed work.
func readConditioningSidecar(path string) (asset.SidecarTags, bool, error) {
	raw, err := os.ReadFile(tools.SidecarPathFor(path))
	if err != nil {
		if os.IsNotExist(err) {
			return asset.SidecarTags{}, false, nil
		}
		return asset.SidecarTags{}, false, fmt.Errorf("read conditioning sidecar %s: %w", path, err)
	}
	tags, state, _ := asset.DecodeSidecarTags(raw)
	if state != asset.SidecarValid {
		return asset.SidecarTags{}, false, nil
	}
	return tags, true, nil
}

func clearConditioningPublication(targetFull string, publication *asset.ConditioningPublication) error {
	path := tools.SidecarPathFor(targetFull)
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read conditioned publication sidecar: %w", err)
	}
	committedTags, state, _ := asset.DecodeSidecarTags(raw)
	if state != asset.SidecarValid || !reflect.DeepEqual(committedTags.ConditioningPublication, publication) {
		return filler.ErrConditioningOwnershipMismatch
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return filler.ErrConditioningOwnershipMismatch
	}
	ours, ok := doc[asset.SidecarLoomarrKey()].(map[string]any)
	if !ok {
		return filler.ErrConditioningOwnershipMismatch
	}
	delete(ours, "conditioningPublication")
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("conditioned publication could not be cleared after re-key")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil { //nolint:gosec // metadata beside operator-owned media
		return fmt.Errorf("conditioned publication could not be cleared after re-key")
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("conditioned publication could not be cleared after re-key")
	}
	return nil
}

func conditioningReview(c clipstore.Clip, note string) filler.StageResult {
	return filler.StageResult{Clip: c, Verdict: pipelinestate.VerdictReview, Note: note}
}

func conditioningCommitOutcome(c clipstore.Clip, err error) (filler.StageResult, error) {
	if errors.Is(err, filler.ErrConditioningOwnershipMismatch) {
		return conditioningReview(c, "conditioned replacement could not be committed"), nil
	}
	return filler.StageResult{}, err
}

func isConditioningCancellation(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func mediaQualityResult(c clipstore.Clip, quality tools.MediaQuality) filler.StageResult {
	verdict, reason, detail := filler.EvaluateMediaQuality(quality)
	result := filler.StageResult{Clip: c, Verdict: verdict}
	switch verdict {
	case pipelinestate.VerdictReject:
		result.Reason, result.Detail = reason, detail
	case pipelinestate.VerdictReview:
		result.Note, result.Doubt = detail, true
	}
	return result
}

func copySidecarForTransform(oldMedia, stagedMedia string) error {
	from := tools.SidecarPathFor(oldMedia)
	if _, err := os.Stat(from); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return asset.CopyFile(from, tools.SidecarPathFor(stagedMedia))
}
