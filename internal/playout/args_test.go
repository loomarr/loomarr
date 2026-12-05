package playout

import (
	"testing"

	"github.com/loomarr/loomarr/internal/media/encode"
)

// Every shipped ladder rung lands on a scaled rate-control budget (ffargs.Baseline scales the 1080p
// budget by pixel count), keeping its geometry, cadence and audio.
func TestChannelOutput_EveryLadderRungHasAScaledBudget(t *testing.T) {
	want := map[[2]int][2]int{
		{1920, 1080}: {8000, 12000},
		{1280, 720}:  {3600, 5300},
		{854, 480}:   {1600, 2400},
		{640, 360}:   {1000, 1500}, // floor
	}
	for tier, l := range ladders {
		for _, r := range l {
			out := ChannelOutput(Profile{Width: r.width, Height: r.height, Framerate: r.framerate, AudioBitrate: r.audioBitrate, Encoder: encode.EncoderNVENC})
			rate, ok := want[[2]int{r.width, r.height}]
			if !ok {
				t.Errorf("%s: rung %dx%d has no expected budget", tier, r.width, r.height)
				continue
			}
			if out.TargetKbps != rate[0] || out.MaxKbps != rate[1] || out.Quality != 22 {
				t.Errorf("%s %dx%d: rate q%d %d/%d, want q22 %d/%d", tier, r.width, r.height, out.Quality, out.TargetKbps, out.MaxKbps, rate[0], rate[1])
			}
			if out.Width != r.width || out.Height != r.height || out.FPS != r.framerate || out.AudioKbps != r.audioBitrate {
				t.Errorf("%s %dx%d: rung geometry/cadence/audio changed: %+v", tier, r.width, r.height, out)
			}
		}
	}
}
