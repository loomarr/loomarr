package resolve

import (
	"testing"

	"github.com/loomarr/loomarr/internal/media/encode"
	"github.com/loomarr/loomarr/internal/playout/capability"
	"github.com/loomarr/loomarr/internal/playout/ffargs"
	"github.com/loomarr/loomarr/internal/playout/media"
)

// Every format the packager encodes maps HDR with the live playout.tone_curve, the curve the
// capacity probe measured (ToneCurve), as the retired programme route did; not the default.
func TestPackagerSourceOutputCarriesTheToneCurve(t *testing.T) {
	s := PackagerSource{Res: New(Config{Encoders: capability.New(capability.Config{
		Encoder:   func() string { return string(encode.EncoderNVENC) },
		Tier:      func() string { return "balanced" },
		ToneCurve: func() string { return string(media.ToneCurveBT2390) },
	})})}
	for _, class := range []ffargs.FormatClass{ffargs.FormatBaseline, ffargs.FormatClass("unknown")} {
		if _, out := s.Output(t.Context(), "ch", class, 0); out.ToneCurve != media.ToneCurveBT2390 {
			t.Errorf("%s: output tone curve %q, want the live setting %q", class, out.ToneCurve, media.ToneCurveBT2390)
		}
	}
}
