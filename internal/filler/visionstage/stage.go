// Package visionstage is the filler pipeline's `vision` rung.
package visionstage

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/filler/research"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/filler/taxonomy"
	"github.com/loomarr/loomarr/internal/filler/visiongrounding"
	"github.com/loomarr/loomarr/internal/media/tools"
	"github.com/loomarr/loomarr/internal/platform/httpx"
	"github.com/loomarr/loomarr/internal/platform/llm"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// The VISION stage (§10 V51b) — the expensive last tier, unchanged from V44 except for what drives
// it.
//
// It reads keyframes and asks a multimodal model what is on them, and it earns its cost only where
// the cheaper tiers left a gap. The spot it exists for is the WORDLESS one: a silent visual advert
// whose only signal is an on-screen logo or a "1987" burned into the corner — no dialogue for
// Whisper, often no sidecar text either, so the frame is the only place its brand or era can be
// grounded.
//
// ⚠ **The grounding rule for brands and literal years holds.** `visiongrounding.Ground` keeps a
// brand or a literal era year ONLY when it appears in the on-screen text the model claims to have
// read. The one relaxation is the era estimate (#3838 decision 7): a high-confidence decade from
// picture and sound, recorded as an inference that every literal source replaces. A fabricated
// brand is never easier to persist.

// ClipStore is the slice of the store the vision stage needs.
type ClipStore interface {
	// ListTaxa is the vocabulary the vision tier grounds its category against (§10 V45a).
	ListTaxa(ctx context.Context) ([]taxonomy.Taxon, error)
	// ApplyClipVision records what the pass GROUNDED. Facts and taxonomy projections commit as one
	// semantic write. The rung's done record on the ladder, not the clip, says vision already read
	// it.
	ApplyClipVision(ctx context.Context, hash, path, brand, visibleText string, era int, leaves []string, at time.Time) error
	// RecordFillerEraObservation keeps an era the frames only suggest as an uncited Context
	// suggestion (#2323).
	RecordFillerEraObservation(ctx context.Context, clipHash string, era int, source research.ObservationSource, at time.Time) error
}

// Stage reads a clip's frames.
type Stage struct {
	tools    tools.MediaTools
	provider llm.VisionProvider
	store    ClipStore
	clipDir  string
	enabled  func() bool
	now      func() time.Time
}

// New builds the stage. A nil provider is the un-opted-in default — an install with no vision
// model (the common case) pays nothing, and its ladder says so on every clip.
func New(tools tools.MediaTools, provider llm.VisionProvider, store ClipStore, clipDir string, enabled func() bool, now func() time.Time) *Stage {
	if now == nil {
		now = time.Now
	}
	return &Stage{tools: tools, provider: provider, store: store, clipDir: clipDir, enabled: enabled, now: now}
}

func (s *Stage) ID() pipelinestate.StageID { return pipelinestate.StageVision }
func (s *Stage) Cost() filler.StageCost    { return filler.CostVision }

// Applies when vision is configured, on, and this clip still has a gap the frames might close.
//
// ⚠ The clip must still be short on tags after the cheaper tiers: a clip the text tiers already
// resolved has nothing for vision to add and a real cost to avoid. Nothing here asks whether vision
// already read it — the ladder does. A done rung is never re-run, and a Rewind that resets it is a
// deliberate request to look again.
func (s *Stage) Applies(_ context.Context, c clipstore.Clip) (bool, string) {
	if s.tools == nil || s.provider == nil {
		return false, "no vision model is configured"
	}
	if s.enabled == nil || !s.enabled() {
		return false, "vision tagging is off"
	}
	if c.Tagged() {
		return false, "the cheaper signals already tagged it"
	}
	return true, ""
}

// Observation is the exact grounded result of one bounded frame pass.
type Observation struct {
	Brand, VisibleText string
	Era, SuggestedEra  int
	// EstimatedDecade is the first year of the decade the model estimated from picture and sound,
	// kept only when it reported high confidence and no year was read literally (#3838 decision 7).
	// It is an estimate: literal evidence replaces it.
	EstimatedDecade int
	Tags            []string
}

// Observe extracts keyframes and grounds the answer without persisting it. Progressive catch-up
// uses this half so its raw signal, accepted axes, and completion identity commit atomically.
func (s *Stage) Observe(ctx context.Context, c clipstore.Clip) (filler.StageResult, Observation, error) {
	// ⚠ Loaded per clip rather than cached on the stage, and the vision BUDGET is what makes that
	// affordable: at most `MaxVision` clips reach this rung in a pass. The alternative — a forest
	// cached for the process — goes stale the moment an operator edits the taxonomy, and a
	// category silently failing to resolve is far more expensive to diagnose than a small query.
	taxa, err := s.store.ListTaxa(ctx)
	if err != nil {
		return filler.StageResult{}, Observation{}, err
	}
	forest := taxonomy.New(taxa)

	file := filepath.Join(s.clipDir, filepath.FromSlash(c.Path))
	frames, err := s.tools.VisionKeyframesIn(ctx, file, 0, c.DurationMs, split.VisionKeyframes)
	if err != nil {
		return filler.StageResult{}, Observation{}, fmt.Errorf("keyframes for %s: %w", c.Path, err)
	}
	if len(frames) == 0 {
		return filler.StageResult{}, Observation{}, fmt.Errorf("no keyframes could be extracted from %s", c.Path)
	}
	pipelinestate.ReportProgress(ctx, pipelinestate.StageVision, pipelinestate.NoMeasurement)

	resp, err := s.provider.AskAboutImages(llm.WithCallSite(ctx, "filler.vision"), visiongrounding.Prompt(forest), frames)
	if err != nil {
		return filler.StageResult{}, Observation{}, fmt.Errorf("vision model for %s: %w", c.Path, aiCallError(err))
	}
	var out visiongrounding.Output
	// ⚠ Unwrap a code fence before parsing (§10 V44, live-found): a vision model wraps its JSON in
	// ```json … ``` and json.Unmarshal rejects the leading backtick.
	if err := json.Unmarshal([]byte(llm.ExtractJSONObject(resp.Content)), &out); err != nil {
		// The model answered but not in JSON — we learned nothing we can trust, so this is a retry
		// rather than a stamp. Persisting garbage would be worse than paying for the frames twice.
		return filler.StageResult{}, Observation{}, fmt.Errorf("vision output for %s is not JSON: %w", c.Path, err)
	}

	v := visiongrounding.Ground(out, forest)

	// The free frame-heuristic tier: if the model grounded no era, read one off the same windows'
	// pixels. Only ever a SUGGESTION — a one-click-dismissible prompt on a clip that had no era
	// signal at all, never a fact. A failed measurement yields no suggestion rather than an error:
	// failing here would retry a vision call that already answered, to recover the weakest tier.
	suggestedEra := 0
	if v.Era == 0 {
		if hint, err := s.tools.FrameHintsIn(ctx, file, 0, c.DurationMs, split.VisionKeyframes); err == nil {
			suggestedEra = tools.SuggestedEraFrom(hint)
		}
	}

	pipelinestate.ReportProgress(ctx, pipelinestate.StageVision, 100)

	updated := c
	updated.VisibleText = v.VisibleText
	if v.Brand != "" {
		updated.Brand = v.Brand
	}
	if v.Era > 0 {
		updated.Era = v.Era
	}
	if len(v.Tags) > 0 {
		updated.AssertedTags = taxonomy.UnionLeaves(c.AssertedTags, v.Tags)
		updated.Tags = append([]string(nil), c.Tags...)
		for _, leaf := range v.Tags {
			updated.Tags = taxonomy.UnionLeaves(updated.Tags, []string{leaf})
			updated.Tags = taxonomy.UnionLeaves(updated.Tags, forest.Ancestors(leaf))
		}
		updated.Category = forest.PrimaryProductLeaf(updated.AssertedTags)
	}
	if v.Brand == "" && v.Era == 0 && v.EstimatedDecade == 0 && len(v.Tags) == 0 {
		// Read, but nothing the frames supported. Still stamped — the vision analogue of the
		// wordless transcript sentinel: an outcome recorded precisely so it is never re-paid-for.
		return filler.StageResult{Clip: updated, Verdict: pipelinestate.VerdictContinue, Note: "nothing on the frames could be grounded"},
			Observation{VisibleText: v.VisibleText, SuggestedEra: suggestedEra}, nil
	}
	return filler.StageResult{Clip: updated, Verdict: pipelinestate.VerdictContinue}, Observation{
		Brand: v.Brand, VisibleText: v.VisibleText, Era: v.Era, SuggestedEra: suggestedEra,
		EstimatedDecade: v.EstimatedDecade, Tags: append([]string(nil), v.Tags...),
	}, nil
}

// Run is the readiness-stage adapter around Observe.
func (s *Stage) Run(ctx context.Context, c clipstore.Clip) (filler.StageResult, error) {
	result, observation, err := s.Observe(ctx, c)
	if err != nil {
		return filler.StageResult{}, err
	}
	if s.store != nil && c.Path != "" {
		at := s.now().UTC()
		if err := s.store.ApplyClipVision(ctx, c.Hash, c.Path, observation.Brand, observation.VisibleText,
			observation.Era, observation.Tags, at); err != nil {
			return filler.StageResult{}, err
		}
		// An era the frames only suggest is a Context observation, never a clip fact. After the
		// visible text, so it binds to the revision that text produced; the store skips it when
		// the clip has a verified era.
		if observation.Era == 0 {
			if err := s.store.RecordFillerEraObservation(ctx, c.Hash, observation.SuggestedEra,
				research.ObservedByVision, at); err != nil {
				return filler.StageResult{}, err
			}
		}
	}
	return result, nil
}

// PromptVersion is the semantic identity progressive enrichment records for frame catch-up.
const PromptVersion = visiongrounding.PromptVersion

// aiCallError marks a failed call to an AI backend as filler.ErrAIUnavailable when the backend is
// the cause: unreachable, busy (429), failing (5xx) or past a call's time budget. Any other
// failure, such as a refused request, is returned as it is, since asking again cannot change the
// answer.
func aiCallError(err error) error {
	if httpx.Classify(err) == httpx.ClassTransient {
		return fmt.Errorf("%w: %w", filler.ErrAIUnavailable, err)
	}
	return err
}
