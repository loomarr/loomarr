package transcodestage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/storagegovernor"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

const conditioningCancelledNote = "conditioning transcode was cancelled"

// halt ends a run early with the result and error Run returns. A step returns nil to go on.
type halt struct {
	result filler.StageResult
	err    error
}

func haltWith(result filler.StageResult, err error) *halt { return &halt{result: result, err: err} }

func haltErr(err error) *halt { return haltWith(filler.StageResult{}, err) }

func haltReview(c clipstore.Clip, note string) *halt {
	return haltWith(conditioningReview(c, note), nil)
}

// haltIfCancelled holds a conditioned child for review once the run's context is done.
func haltIfCancelled(ctx context.Context, job *conditioningJob, c clipstore.Clip) *halt {
	if job != nil && ctx.Err() != nil {
		return haltReview(c, conditioningCancelledNote)
	}
	return nil
}

// transcodeSource is the retained input a run encodes from.
type transcodeSource struct {
	oldRel, oldFull string
	enc             encodeTarget
	writes          *storagegovernor.WriteTracker
	master          asset.Identity
	masterFull      string
	inputFull       string
	lineage         *asset.ConditioningLineage
	// job is nil for every clip but a conditioned split child.
	job *conditioningJob
}

// probedInput is the measured input and the evidence derivative built from it.
type probedInput struct {
	in     tools.Probed
	ffmpeg string
	// targetLUFS is zero when there is no loudness target.
	targetLUFS float64
	// evidence is nil on the legacy single-derivative path.
	evidence *asset.DerivativeLineage
	tool     tools.MediaToolIdentity
}

// stagedEncode is the staged file's measurements before it takes an identity.
type stagedEncode struct {
	quality      tools.MediaQuality
	conditioning *asset.ConditioningEvidence
	out          tools.Probed
	playbackQC   tools.DerivativeQC
}

// replacement is the identity the staged bytes publish as.
type replacement struct {
	hash, rel, full string
	assets          asset.Manifest
	// publication is set only when a conditioned child changes identity.
	publication      *asset.ConditioningPublication
	alreadyPublished bool
}

// run is Run, and with swap set the re-encode of a clip that keeps airing (ReplaceAiring): the
// staged bytes must pass swap's checks before they publish, a refusal is ErrReplacementRefused,
// and the switch commits their defect record.
//
// The cleanups are deferred here, so each outlives every later step.
func (s *Stage) run(ctx context.Context, c clipstore.Clip, swap *airingSwap) (filler.StageResult, error) {
	if s.store == nil {
		return filler.StageResult{}, fmt.Errorf("transcode %s: no clip store is configured", c.Path)
	}
	oldFull := filepath.Join(s.clipDir, filepath.FromSlash(c.Path))
	storageLease, storageWrites, err := s.reserveStorage(ctx, c, oldFull)
	if err != nil {
		return filler.StageResult{}, err
	}
	if storageLease != nil {
		defer storageLease.Release()
	}
	src, stop := s.resolveSource(ctx, c, oldFull, storageWrites)
	if stop != nil {
		return stop.result, stop.err
	}
	if src.job != nil {
		defer func() { _ = os.RemoveAll(src.job.stageDir) }()
	}

	stageFull, err := s.openStaging(c, src.job)
	if err != nil {
		return filler.StageResult{}, err
	}
	defer func() {
		_ = os.Remove(stageFull)
		_ = os.Remove(tools.SidecarPathFor(stageFull))
	}()

	input, stop := s.probeInput(ctx, c, src)
	if stop != nil {
		return stop.result, stop.err
	}
	if swap != nil && input.evidence != nil {
		// The evidence encode is already filed under its own digest. Until the switch commits,
		// nothing names it, so a replacement that stops short takes it away again.
		defer swap.discardUncommitted(s.clipDir, input.evidence.Asset.Path)
	}

	staged, stop := s.encodeStaged(ctx, c, src, input, stageFull)
	if stop != nil {
		return stop.result, stop.err
	}
	if stop := s.verifyStaged(ctx, c, src, input, stageFull, swap != nil, &staged); stop != nil {
		return stop.result, stop.err
	}
	next, stop := s.identifyStaged(ctx, c, src, input, stageFull, staged)
	if stop != nil {
		return stop.result, stop.err
	}
	if stop := s.admitStaged(ctx, c, src, stageFull, swap, next, staged.quality); stop != nil {
		return stop.result, stop.err
	}
	if stop := s.publishStaged(ctx, c, src, stageFull, next, staged); stop != nil {
		return stop.result, stop.err
	}
	updated, stop := s.rekey(ctx, c, src, swap, next, staged.out)
	if stop != nil {
		return stop.result, stop.err
	}
	return s.retireOriginal(ctx, src, swap, next, updated, staged.quality)
}

// resolveSource retains the source master and settles what the encode reads. It halts for a clip
// already encoded to this profile and for a conditioned child that cannot go on.
func (s *Stage) resolveSource(ctx context.Context, c clipstore.Clip, oldFull string, writes *storagegovernor.WriteTracker) (transcodeSource, *halt) {
	src := transcodeSource{oldRel: c.Path, oldFull: oldFull, writes: writes, enc: s.target()}
	tags, hasTags := asset.ReadSidecarTags(oldFull)
	master, err := asset.RetainedSourceMaster(ctx, s.clipDir, oldFull, c.Hash, tags, writes)
	if err != nil {
		if c.ParentHash != "" {
			return src, haltReview(c, "source master could not be retained")
		}
		return src, haltErr(fmt.Errorf("transcode %s: %w", src.oldRel, err))
	}
	src.master = master
	src.masterFull = filepath.Join(s.clipDir, filepath.FromSlash(master.Path))
	src.inputFull = src.masterFull
	src.lineage = tags.ConditioningLineage
	if c.ParentHash != "" {
		job, done, err := s.prepareConditioning(ctx, c, oldFull, src.masterFull, master, src.enc.profile.ID(), writes)
		if err != nil {
			return src, haltErr(err)
		}
		if job == nil {
			return src, haltWith(done, nil)
		}
		src.job = job
		src.inputFull, src.lineage = job.req.Path, job.lineage
	} else if hasTags && tags.Mezzanine == src.enc.profile.ID() && tags.MediaQuality != nil {
		// The inspection report is also the retry record for the airability gate. Re-emit its
		// decision without decoding or encoding again if the previous pass could not hold the clip.
		return src, haltWith(s.reemitPersistedQuality(ctx, c, oldFull, src.inputFull, master, tags, src.enc, writes))
	}
	return src, nil
}

// openStaging names the staged file and clears anything an earlier attempt left there.
func (s *Stage) openStaging(c clipstore.Clip, job *conditioningJob) (string, error) {
	stageDir := filepath.Join(s.clipDir, transcodeStagingDir)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", fmt.Errorf("create transcode staging folder: %w", err)
	}
	if job != nil {
		stageDir = job.stageDir
	}
	stageFull := filepath.Join(stageDir, c.Hash+".mp4")
	_ = os.Remove(stageFull)
	_ = os.Remove(tools.SidecarPathFor(stageFull))
	return stageFull, nil
}

// probeStep measures path, holding a conditioned child for review on cancellation. when places the
// probe relative to the transcode in the error text.
func (s *Stage) probeStep(ctx context.Context, c clipstore.Clip, src transcodeSource, path, when string) (tools.Probed, *halt) {
	probed, err := s.probe(ctx, path)
	if err != nil {
		if src.job != nil && isConditioningCancellation(err) {
			return probed, haltReview(c, conditioningCancelledNote)
		}
		return probed, haltErr(fmt.Errorf("re-probe %s %s transcode: %w", src.oldRel, when, err))
	}
	return probed, haltIfCancelled(ctx, src.job, c)
}

// probeInput measures the input, so the output can be checked against it, and builds the evidence
// derivative.
func (s *Stage) probeInput(ctx context.Context, c clipstore.Clip, src transcodeSource) (probedInput, *halt) {
	// The probe rung has already run, but `HadAudio` is not on the clip row and re-probing one
	// file is cheap next to an encode.
	in, stop := s.probeStep(ctx, c, src, src.inputFull, "before")
	if stop != nil {
		return probedInput{}, stop
	}

	// The file is never levelled on disk (#2032): playout corrects every clip at air time by the one
	// rule in `loudness`. The target is needed here only to refuse a clip that rule cannot rescue.
	input := probedInput{in: in}
	if s.targetLUFS != nil {
		input.targetLUFS = s.targetLUFS()
	}
	input.ffmpeg = s.ffmpeg()
	evidence, tool, err := s.prepareEvidenceDerivative(ctx, src.master, in, input.ffmpeg, src.enc, src.writes)
	if err != nil {
		return probedInput{}, haltErr(fmt.Errorf("transcode %s: %w", src.oldRel, err))
	}
	input.evidence, input.tool = evidence, tool
	return input, nil
}

// encodeStaged writes the playback bytes into staging under the storage monitor, and measures a
// conditioned child's rewrite.
func (s *Stage) encodeStaged(ctx context.Context, c clipstore.Clip, src transcodeSource, input probedInput, stageFull string) (stagedEncode, *halt) {
	var staged stagedEncode
	evidence, job := input.evidence, src.job
	req := tools.TranscodeRequest{
		In: src.inputFull, Out: stageFull,
		DurationMs: input.in.DurationMs, HadAudio: !input.in.Silent,
		InputProbe: &input.in,
		Profile:    src.enc.profile, Host: src.enc.host,
		FFmpegPath: input.ffmpeg, Probe: s.probe,
		Diagnostics: s.diagnostics,
	}
	transcodeCtx, finishStorage := src.writes.Monitor(ctx, stageFull)
	var err error
	if evidence != nil && job == nil {
		// One encode, two roles (#2121). Evidence and playback share the recipe, so a top-level
		// clip's playback rendition is the evidence bytes: copied, never encoded twice. Its
		// detector findings are the evidence encode's, from the same picture. A conditioned child
		// still encodes, because its input is the conditioned cut, not the master.
		staged.quality = evidence.Quality
		err = asset.CopyFileWithStorage(transcodeCtx, filepath.Join(s.clipDir, filepath.FromSlash(evidence.Asset.Path)), stageFull, nil)
		pipelinestate.ReportProgress(ctx, pipelinestate.StageTranscode, 90)
	} else {
		staged.quality, err = s.transcode(transcodeCtx, req, func(pct int) {
			if evidence != nil {
				pipelinestate.ReportProgress(ctx, pipelinestate.StageTranscode, 40+pct*50/100)
				return
			}
			pipelinestate.ReportProgress(ctx, pipelinestate.StageTranscode, pct*90/100)
		})
	}
	if err != nil {
		if storageErr := finishStorage(); storageErr != nil {
			return staged, haltErr(storageErr)
		}
		if job != nil && isConditioningCancellation(err) {
			return staged, haltReview(c, conditioningCancelledNote)
		}
		return staged, haltErr(err)
	}
	if err := finishStorage(); err != nil {
		return staged, haltErr(err)
	}
	if err := src.writes.RecordFile(ctx, stageFull); err != nil {
		return staged, haltErr(err)
	}
	if stop := haltIfCancelled(ctx, job, c); stop != nil {
		return staged, stop
	}
	if job != nil {
		var note string
		if staged.conditioning, note = job.measureAfter(ctx, s.condition, c.Hash, stageFull); note != "" {
			return staged, haltReview(c, note)
		}
	}
	return staged, nil
}

// verifyStaged re-measures the staged file and verifies the playback derivative, filling in
// staged's output facts. replacing turns a too-quiet rejection into a refused replacement.
func (s *Stage) verifyStaged(ctx context.Context, c clipstore.Clip, src transcodeSource, input probedInput, stageFull string, replacing bool, staged *stagedEncode) *halt {
	// The encode may legitimately shift the duration by a frame, and the row must describe what is
	// on disk.
	out, stop := s.probeStep(ctx, c, src, stageFull, "after")
	if stop != nil {
		return stop
	}
	staged.quality.DurationMs = out.DurationMs
	if src.job != nil {
		// A conditioned child's quality evidence is the staged file's own measurement, on the
		// file's container timeline. The transcode's detector pass watched the source on the
		// source's timeline; a mezzanine starts at the AAC priming offset, so the two cannot
		// agree interval for interval (#1719). The file's probed length must still be the
		// measured container's, since the sidecar pairs the two. Both read the same format.duration;
		// the probe truncates it to the millisecond and the evidence rounds it, so a 1 ms gap is
		// one length, and the file takes the evidence's.
		after := staged.conditioning.AfterRewrite
		if gap := after.ContainerDurationMs - out.DurationMs; gap < 0 || gap > 1 {
			return haltReview(c, "staged file duration does not match post-rewrite measurement")
		}
		out.DurationMs = after.ContainerDurationMs
		staged.quality = after.Quality
	}
	staged.out = out
	if input.evidence == nil {
		return nil
	}
	if s.verifyDerivative == nil {
		return haltErr(errors.New("playback derivative verification is unavailable"))
	}
	qc, err := s.verifyDerivative(ctx, input.ffmpeg, stageFull, out.DurationMs,
		src.enc.profile.KeyframeSeconds, !out.Silent, 0)
	if err != nil {
		return haltErr(fmt.Errorf("verify playback derivative: %w", err))
	}
	staged.playbackQC = qc
	// Verification has already refused audio without a valid measurement, so a clip with sound
	// always reaches here measured.
	if reject, ok := tooQuietToCorrect(input.targetLUFS, qc.Loudness); ok {
		if replacing {
			return haltErr(fmt.Errorf("%w: %s", filler.ErrReplacementRefused, reject.Detail))
		}
		return haltWith(reject, nil)
	}
	pipelinestate.ReportProgress(ctx, pipelinestate.StageTranscode, 95)
	return nil
}

// identifyStaged hashes the staged bytes and settles the identity, manifest and any pending
// publication they take.
func (s *Stage) identifyStaged(ctx context.Context, c clipstore.Clip, src transcodeSource, input probedInput, stageFull string, staged stagedEncode) (replacement, *halt) {
	var next replacement
	newHash, err := asset.ClipID(stageFull)
	if err != nil {
		return next, haltErr(fmt.Errorf("hash transformed clip %s: %w", src.oldRel, err))
	}
	next.hash = newHash
	next.rel = filepath.ToSlash(cliplibrary.ClipRelPath(newHash, ".mp4"))
	next.full = filepath.Join(s.clipDir, filepath.FromSlash(next.rel))
	next.assets, err = s.mediaAssets(src.master, stagedPlayback{
		profile: src.enc.profile, path: stageFull, hash: newHash, rel: next.rel, in: input.in, out: staged.out,
		quality: staged.quality, evidence: input.evidence, tool: input.tool, qc: staged.playbackQC,
	})
	if err != nil {
		return next, haltErr(err)
	}
	if staged.conditioning != nil {
		staged.conditioning.AfterRewriteHash = newHash
	}
	if src.job != nil && next.full != src.oldFull {
		next.publication = &asset.ConditioningPublication{
			State: "pending", SourceHash: c.Hash, TargetHash: newHash,
		}
		owner := make([]byte, 16)
		if _, err := rand.Read(owner); err != nil {
			return next, haltReview(c, "conditioning publication owner could not be created")
		}
		next.publication.Owner = hex.EncodeToString(owner)
	}
	if stop := s.recoverPublished(ctx, c, src, stageFull, staged, &next); stop != nil {
		return next, stop
	}
	return next, nil
}

// recoverPublished recognises the pair an earlier attempt published before losing the database
// commit, so the durable re-key is retried without overwriting either file.
func (s *Stage) recoverPublished(ctx context.Context, c clipstore.Clip, src transcodeSource, stageFull string, staged stagedEncode, next *replacement) *halt {
	if next.full == src.oldFull {
		return nil
	}
	if _, err := os.Stat(next.full); err != nil {
		if !os.IsNotExist(err) {
			return haltErr(fmt.Errorf("transcode %s: inspect transformed identity: %w", src.oldRel, err))
		}
		return nil
	}
	// The marker distinguishes that recoverable saga state from an unrelated sparse-hash collision.
	if err := validateRecoveredTranscode(ctx, stageFull, next.full, next.hash, src.enc.profile.ID(),
		src.lineage, staged.conditioning, staged.quality, &next.assets); err != nil {
		if staged.conditioning != nil {
			return haltReview(c, err.Error())
		}
		return haltErr(fmt.Errorf("transcode %s: %w", src.oldRel, err))
	}
	if next.publication != nil {
		existingTags, ok := asset.ReadSidecarTags(next.full)
		if !ok || !validConditioningPublication(existingTags.ConditioningPublication, c.Hash, next.hash) {
			return haltReview(c, "existing transformed artifact has no owned pending publication")
		}
		next.publication = existingTags.ConditioningPublication
	}
	next.alreadyPublished = true
	return nil
}

// admitStaged confirms the sources are still the bytes the encode read, and asks swap to admit
// the replacement.
func (s *Stage) admitStaged(ctx context.Context, c clipstore.Clip, src transcodeSource, stageFull string, swap *airingSwap, next replacement, quality tools.MediaQuality) *halt {
	job := src.job
	if job != nil {
		sourceEqual, sourceErr := asset.ExactFileBytesEqual(ctx, src.masterFull, src.inputFull, tools.ConditioningMaxSnapshotBytes)
		parentEqual, parentErr := asset.ExactFileBytesEqual(ctx, job.parentFull, job.req.ParentPath, tools.ConditioningMaxSnapshotBytes)
		if sourceErr != nil || parentErr != nil || !sourceEqual || !parentEqual {
			return haltReview(c, "conditioning source or parent changed while evidence was prepared")
		}
		if stop := haltIfCancelled(ctx, job, c); stop != nil {
			return stop
		}
	}
	// Retaining a master stabilizes the recipe input; it does not grant ownership of whatever path
	// now occupies the catalog name. Re-open the visible source before publication so a replacement
	// cannot be re-keyed and then deleted as if it were the bytes we preserved.
	if src.master.ClipHash == c.Hash {
		sourceStillOwned, sourceErr := asset.ExactFileBytesEqual(ctx, src.oldFull, src.masterFull, tools.ConditioningMaxSnapshotBytes)
		if sourceErr != nil || !sourceStillOwned {
			if job != nil {
				return haltReview(c, "conditioning source changed while evidence was prepared")
			}
			return haltErr(fmt.Errorf("transcode %s: source changed while derivatives were prepared", src.oldRel))
		}
	}

	if swap != nil {
		if err := swap.admit(ctx, c, stageFull, next.hash, quality); err != nil {
			return haltErr(err)
		}
	}
	return nil
}

// publishStaged writes the replacement sidecar and publishes the staged pair.
func (s *Stage) publishStaged(ctx context.Context, c clipstore.Clip, src transcodeSource, stageFull string, next replacement, staged stagedEncode) *halt {
	// Build the replacement sidecar while the media is still hidden from the catalog scan.
	if err := copySidecarForTransform(src.oldFull, stageFull); err != nil {
		return haltErr(fmt.Errorf("transcode %s: copy sidecar: %w", src.oldRel, err))
	}
	copied, _ := asset.ReadSidecarTags(stageFull)
	tags := s.replacementSidecar(copied, c, src.enc.profile.ID(), &next.assets, staged.quality, next.publication, staged.conditioning)
	if err := asset.WriteSidecarTags(stageFull, tags, false); err != nil {
		return haltErr(fmt.Errorf("transcode %s: write replacement sidecar: %w", src.oldRel, err))
	}
	if stop := haltIfCancelled(ctx, src.job, c); stop != nil {
		return stop
	}

	// Sidecar first: the scan ignores it without media. Hard links publish without replacement,
	// so a race or sparse-hash collision can never overwrite an existing content-addressed clip.
	// When the transformed bytes already have the input identity AND canonical path, the media is
	// already published by definition. Install only the newly measured sidecar; trying to link the
	// staged bytes onto that same existing path turns an idempotent transform into EEXIST.
	if err := publishTranscodeReplacement(stageFull, next.full, src.oldFull, tags, next.alreadyPublished); err != nil {
		return haltErr(fmt.Errorf("transcode %s: publish transformed media: %w", src.oldRel, err))
	}
	return nil
}

// rekey points the catalog at the published identity and returns the updated clip.
func (s *Stage) rekey(ctx context.Context, c clipstore.Clip, src transcodeSource, swap *airingSwap, next replacement, out tools.Probed) (clipstore.Clip, *halt) {
	updated := c
	updated.Hash = next.hash
	updated.Path = next.rel
	updated.TunarrProgramID = "" // the registered program named the old path; the next scan refreshes it
	updated.DurationMs = out.DurationMs
	if q := cliplibrary.QualityFromHeight(out.Height); q != "" {
		updated.Quality = q
	}
	updated.UpdatedAt = s.now().UTC()
	if src.job != nil && next.full != src.oldFull {
		if stop := quarantineSourceSidecar(ctx, c, src.oldFull, next.hash); stop != nil {
			return updated, stop
		}
	}
	var commitErr error
	switch {
	case next.publication != nil:
		commitErr = s.store.CommitConditioningPublication(ctx, *next.publication, updated)
	case swap != nil:
		commitErr = swap.commit(ctx, c.Hash, updated, next.full)
	default:
		commitErr = s.store.ReplaceClipIdentity(ctx, c.Hash, updated)
	}
	if commitErr != nil {
		if src.job != nil {
			return updated, haltWith(conditioningCommitOutcome(c, commitErr))
		}
		return updated, haltErr(commitErr)
	}
	if next.publication != nil {
		if err := clearConditioningPublication(next.full, next.publication); err != nil {
			return updated, haltWith(conditioningCommitOutcome(updated, err))
		}
	}
	return updated, nil
}

// quarantineSourceSidecar marks a conditioned child's old file superseded before the re-key.
func quarantineSourceSidecar(ctx context.Context, c clipstore.Clip, oldFull, newHash string) *halt {
	if ctx.Err() != nil {
		return haltReview(c, conditioningCancelledNote)
	}
	sourceTags, ok, readErr := readConditioningSidecar(oldFull)
	if readErr != nil {
		return haltErr(readErr)
	}
	if !ok {
		return haltReview(c, "conditioning source sidecar is unavailable before re-key")
	}
	sourceTags.SupersededByHash = newHash
	if err := asset.WriteSidecarTags(oldFull, sourceTags, false); err != nil {
		return haltErr(fmt.Errorf("quarantine conditioning source sidecar: %w", err))
	}
	return nil
}

// retireOriginal removes the old file and answers for the re-keyed clip.
func (s *Stage) retireOriginal(ctx context.Context, src transcodeSource, swap *airingSwap, next replacement, updated clipstore.Clip, quality tools.MediaQuality) (filler.StageResult, error) {
	// The old file goes only AFTER every database reference points at the new identity. Its durable
	// supersededByHash marker keeps a cleanup failure preserved but quarantined across a restart.
	if next.full != src.oldFull {
		if src.job != nil && ctx.Err() != nil {
			return conditioningReview(updated, "conditioning transcode was cancelled after durable re-key"), nil
		}
		removeSource := s.removeSource
		if removeSource == nil {
			removeSource = os.Remove
		}
		if err := removeSource(src.oldFull); err != nil && !os.IsNotExist(err) {
			return filler.StageResult{Clip: updated, Verdict: pipelinestate.VerdictContinue,
				Note: "re-encoded, but the original file could not be deleted"}, nil
		}
		_ = os.Remove(tools.SidecarPathFor(src.oldFull))
	}
	if swap != nil {
		swap.removeOldEvidence(s.clipDir, next.assets)
	}

	return mediaQualityResult(updated, quality), nil
}
