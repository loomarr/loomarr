package resolve

import (
	"context"
	"log/slog"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/hls"
	"github.com/loomarr/loomarr/internal/playout/timeline"
)

// PackagerSource is the channel packager's view of the schedule and the host (#1512). It
// resolves an item (airing, stream URL, audio track, stream facts, and a programme's watermark)
// straight from the playout resolver.
type PackagerSource struct {
	Res     *Resolver
	Tonemap func() bool
	GPU     func() encode.GPUFilters
	// TargetLUFS reads filler.target_lufs live, so a changed target applies at the next clip.
	TargetLUFS func() string
	// Watermark is the channel's bug for an output at an airing's start (channelbug.Service.For);
	// nil draws none.
	Watermark func(ctx context.Context, channelID string, enc encode.Encoder, width, height int, at time.Time) *ffargs.Watermark
	Log       *slog.Logger
}

// WatermarkFor is an item's bug resolver: a library programme's only, never a break's commercial, a
// filler clip (Source), a bumper or an ID.
func (s PackagerSource) WatermarkFor(channelID string, airing timeline.Airing) hls.WatermarkFor {
	if s.Watermark == nil || airing.Kind != schedule.SlotProgram || airing.Source != "" {
		return nil
	}
	return func(ctx context.Context, enc encode.Encoder, width, height int) *ffargs.Watermark {
		return s.Watermark(ctx, channelID, enc, width, height, airing.StartedAt)
	}
}

func (s PackagerSource) ItemAt(ctx context.Context, channelID string, at time.Time) (hls.PackagerItem, error) {
	t0 := time.Now()
	airing, streamURL, err := s.Res.AiringAt(ctx, channelID, at)
	if err != nil {
		return hls.PackagerItem{}, err
	}
	item := hls.PackagerItem{Label: string(airing.Kind) + ":" + airing.Identity, Remaining: airing.Remaining}
	if !airing.Playable() || streamURL == "" {
		return item, nil // a card slot: the packager slates it
	}
	item.Input, item.Seek = streamURL, airing.Seek()
	item.Watermark = s.WatermarkFor(channelID, airing)
	item.Subtitles = s.Res.BurnSubtitlesFor(ctx, channelID, airing, at, streamURL)
	item.RecordAiringServed = func(ctx context.Context) { s.Res.RecordAiringServed(ctx, channelID, airing, at) }
	if airing.Source != "" {
		// A filler clip that keeps failing to encode is fed back to the catalog; the identity of a
		// filler airing is its clip's hash.
		hash := airing.Identity
		item.Faulted = func(err error) { s.Res.Faults.Faulted(hash, err) }
		item.Healthy = func() { s.Res.Faults.Healthy(hash) }
	}
	t1 := time.Now()
	item.AudioTrack = s.Res.AudioTrackFor(ctx, channelID, airing.LibraryItemID, streamURL)
	t2 := time.Now()
	item.Format = s.Res.FormatOf(ctx, airing.LibraryItemID, streamURL)
	t3 := time.Now()
	// A tune-in seeks from here rather than decoding up to a source GOP to reach the offset (#1595).
	item.Keyframe, item.KeyframeIndexed = s.Res.indexedKeyframe(ctx, streamURL, airing.Seek())
	if s.Log != nil {
		// The tune-in (G2) split's resolution half; the packager logs the encoder half.
		s.Log.Info("packager: item resolved", "channel", channelID, "item", item.Label,
			"airing_ms", t1.Sub(t0).Milliseconds(), "audio_track_ms", t2.Sub(t1).Milliseconds(),
			"stream_facts_ms", t3.Sub(t2).Milliseconds(), "keyframe_ms", time.Since(t3).Milliseconds())
	}
	if s.TargetLUFS != nil {
		var note string
		if item.GainDB, note = playout.FillerGain(airing, s.TargetLUFS()); note != "" && s.Log != nil {
			s.Log.Info("packager: "+note+" — airing filler at 0 dB", "channel", channelID, "title", airing.Title)
		}
	}
	return item, nil
}

// Premium is the premium format the channel's lineup warrants, as this host airs it (#1512 G10):
// GET /v1/channels/{id}/formats' derivation, on the host the packager encodes with. The lineup's half
// is Resolver.ChannelFormats' remembered answer; the host's half is read now, so a changed encoder
// applies at once. A lineup that has never been read airs none.
func (s PackagerSource) Premium(ctx context.Context, channelID string) ffargs.FormatClass {
	formats, err := s.Res.ChannelFormats(ctx, channelID)
	if err != nil {
		return "" // logged by the derivation, or by the master that stopped waiting for it
	}
	host, _ := s.Output(ctx, channelID, ffargs.FormatBaseline, 0)
	aired, _ := formats.OnHost(host)
	return aired.Premium
}

// Output is the host and the output profile a channel's format encodes with at the lease's output
// ladder rung (#1520). The packager asks only for formats it serves; an unknown class gets the
// baseline, logged.
func (s PackagerSource) Output(ctx context.Context, channelID string, class ffargs.FormatClass, rung int) (encode.HostProfile, ffargs.OutputProfile) {
	profile := s.Res.Profile(ctx, rung)
	var gpu encode.GPUFilters
	if s.GPU != nil {
		gpu = s.GPU()
	}
	out, ok := playout.FormatOutput(class, profile)
	if !ok {
		if s.Log != nil {
			s.Log.Warn("packager: unknown output format; encoding the baseline", "channel", channelID, "format", string(class))
		}
		out, _ = playout.FormatOutput(ffargs.FormatBaseline, profile)
	}
	// The live playout.tone_curve, the curve the capacity probe measured HDR with.
	out.ToneCurve = s.Res.ToneCurve()
	return encode.HostFor(profile.Encoder, s.Tonemap != nil && s.Tonemap(), gpu), out
}
