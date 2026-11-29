// Package probestage is the pipeline's probe rung: it measures a clip's file and refuses the ones
// that are not clips.
package probestage

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// The PROBE stage (§10 V51b): measure the file, and refuse the ones that are not clips.
//
// This is the quality gate V40 put at the scan boundary, made a first-class rung so its verdict is
// recorded with a reason rather than expressed as a file quietly never becoming a row.
//
// ⚠ **Both gates stay, deliberately.** `ScanDir` still refuses a 33ms truncated download at the
// boundary — that must never become a catalog row at all — and this stage is the second line, for
// clips catalogued before a floor was configured and for anything that arrives another way. They
// are not redundant: one prevents a row, the other explains one.

// ClipStore is the slice of the store the probe stage writes through.
type ClipStore interface {
	UpsertClip(ctx context.Context, c clipstore.Clip) error
	// SetClipComposite marks a clip as a CONTAINER of adverts rather than one (§10 V45).
	SetClipComposite(ctx context.Context, hash string, composite bool, at time.Time) error
}

// Stage measures a clip and applies the hard rejects.
type Stage struct {
	probe   tools.Prober
	store   ClipStore
	clipDir string
	// minDurationMs is the floor below which a file is not a usable clip. A closure so a settings
	// change hot-applies.
	minDurationMs func() int64
	// compositeOver is `filler.autosplit.max_duration`: longer than one advert, so worth asking
	// whether it is many. Probe owns only this cheap duration decision; the split stage owns the
	// full-file boundary scan.
	compositeOver func() time.Duration
	now           func() time.Time
}

// New builds the stage. A nil prober defaults to the real ffprobe.
func New(probe tools.Prober, store ClipStore, clipDir string, minDurationMs func() int64, compositeOver func() time.Duration, now func() time.Time) *Stage {
	if probe == nil {
		probe = cliplibrary.FFprobe
	}
	if now == nil {
		now = time.Now
	}
	return &Stage{
		probe: probe, store: store, clipDir: clipDir, minDurationMs: minDurationMs,
		compositeOver: compositeOver, now: now,
	}
}

func (s *Stage) ID() pipelinestate.StageID { return pipelinestate.StageProbe }
func (s *Stage) Cost() filler.StageCost    { return filler.CostCheap }

// Applies: always. Every clip is measured, including one that already has a duration — the file
// may have been replaced under a stable path, and re-probing is one cheap exec.
func (s *Stage) Applies(context.Context, clipstore.Clip) (bool, string) { return true, "" }

// Run measures the clip and either updates it or refuses it.
func (s *Stage) Run(ctx context.Context, c clipstore.Clip) (filler.StageResult, error) {
	if c.Path == "" {
		return filler.StageResult{}, fmt.Errorf("clip %s has no location to probe", c.Hash)
	}
	file := filepath.Join(s.clipDir, c.Path)

	// ⚠ A probe FAILURE is an error, not a reject — it returns to the runner, which retries with
	// backoff and only rejects once the attempts are exhausted. ffprobe failing once on a file
	// still being copied is the common case, and tombstoning on the first attempt would refuse
	// clips that are merely mid-download.
	pr, err := s.probe(ctx, file)
	if err != nil {
		return filler.StageResult{}, fmt.Errorf("probe %s: %w", c.Path, err)
	}
	pipelinestate.ReportProgress(ctx, pipelinestate.StageProbe, 100)

	if v, reason, detail := s.verdict(pr); v == pipelinestate.VerdictReject {
		return filler.StageResult{Verdict: pipelinestate.VerdictReject, Reason: reason, Detail: detail}, nil
	}
	// A catalog rebuild loses pipeline state but not sidecar evidence. Re-apply a prior content
	// quality decision here so a near-total-black clip cannot become airable merely because the
	// database was recreated; first-time clips have no report yet and continue to transcode.
	if tags, ok := asset.ReadSidecarTags(file); ok && tags.MediaQuality != nil {
		// A reel's quality review is the split's to settle, so only a single clip is doubtful here.
		if v, reason, detail := filler.EvaluateMediaQuality(*tags.MediaQuality); v != pipelinestate.VerdictContinue {
			out := filler.StageResult{Verdict: v, Reason: reason, Detail: detail}
			if v == pipelinestate.VerdictReview {
				out.Note, out.Detail, out.Doubt = detail, "", !c.IsComposite
			}
			return out, nil
		}
	}

	// Persist what the probe learned. `UpsertClip` owns duration and quality (they are scan-derived
	// facts, in its DO UPDATE list by design), so this needs no new writer.
	updated := c
	updated.DurationMs = pr.DurationMs
	if q := cliplibrary.QualityFromHeight(pr.Height); q != "" {
		updated.Quality = q
	}
	updated.UpdatedAt = s.now().UTC()
	if s.store != nil && (c.DurationMs != updated.DurationMs || c.Quality != updated.Quality) {
		if err := s.store.UpsertClip(ctx, updated); err != nil {
			return filler.StageResult{}, err
		}
	}

	composite := s.looksComposite(updated)
	if composite && !updated.IsComposite {
		if s.store != nil {
			if err := s.store.SetClipComposite(ctx, updated.Hash, true, s.now().UTC()); err != nil {
				return filler.StageResult{}, err
			}
		}
		updated.IsComposite = true
		return filler.StageResult{Clip: updated, Verdict: pipelinestate.VerdictContinue,
			Note: "this is a recording of several adverts, not one"}, nil
	}
	return filler.StageResult{Clip: updated, Verdict: pipelinestate.VerdictContinue}, nil
}

// looksComposite decides whether a clip is a CONTAINER of adverts (§10 V45).
//
// ⚠ Duration is the ONLY question probe owns. The previous version also ran BlackSilence here,
// fully decoding a long recording before the split stage fully decoded it again. Besides doubling
// work, an hour-scale capture could exhaust the pass while merely deciding whether the stage that
// owns boundary detection should run. Over the configured maximum is enough to prove the file is
// not a normally airable advert; split determines whether it contains many adverts or one long
// infomercial.
//
// ⚠ **`is_composite` is set here, at measurement time, and that is deliberate.** Setting it only
// when split `Confirm` runs would leave a 16-minute recording AIRABLE until somebody split it —
// the exact bug §10 V45 describes. At probe time the default-off `IncludeComposites` filter
// excludes it immediately, so the worst case is a long recording sitting out of rotation until
// its cuts are reviewed, rather than sixteen minutes of unrelated adverts airing as one break.
func (s *Stage) looksComposite(c clipstore.Clip) bool {
	if c.IsComposite {
		return true // already marked; nothing to re-measure
	}
	if s.compositeOver == nil {
		return false
	}
	over := s.compositeOver()
	return over > 0 && time.Duration(c.DurationMs)*time.Millisecond > over
}

// verdict applies the hard gates. Each carries the MEASURED fact, not just a code — "8.2s; floor
// is 10s" is arguable, "too short" is an assertion.
//
// ⚠ All three are hard rejects with no override, because none of them is a judgement call: a
// video-only file plays as dead air mid-break (which reads as the stream dropping), and a file
// with no video stream is not something a channel can show. Offering a human a button here would
// be offering a control that cannot work.
func (s *Stage) verdict(pr tools.Probed) (pipelinestate.Verdict, pipelinestate.RejectReason, string) {
	floor := int64(0)
	if s.minDurationMs != nil {
		floor = s.minDurationMs()
	}
	switch {
	case pr.DurationMs <= 0:
		return pipelinestate.VerdictReject, pipelinestate.ReasonUnprobeable, "ffprobe reported no usable duration"
	case floor > 0 && pr.DurationMs < floor:
		return pipelinestate.VerdictReject, pipelinestate.ReasonTooShort,
			fmt.Sprintf("%.1fs; the floor is %.1fs", float64(pr.DurationMs)/1000, float64(floor)/1000)
	case pr.Silent:
		return pipelinestate.VerdictReject, pipelinestate.ReasonNoAudio, "the file carries no audio stream at all"
	case pr.NoVideo:
		return pipelinestate.VerdictReject, pipelinestate.ReasonNoVideo, "the file carries no video stream"
	default:
		return pipelinestate.VerdictContinue, "", ""
	}
}
