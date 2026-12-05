package ffargs

import (
	"strings"
	"testing"
	"time"
)

// Seconds must never emit exponent notation — ffmpeg would parse "1e-06" as a token rather
// than a duration.
func TestSeconds_NeverUsesExponentNotation(t *testing.T) {
	for _, d := range []time.Duration{
		time.Microsecond, time.Millisecond, time.Second,
		90*time.Minute + 500*time.Millisecond, 0,
	} {
		got := Seconds(d)
		if strings.ContainsAny(got, "eE") {
			t.Errorf("Seconds(%v) = %q, which ffmpeg cannot parse", d, got)
		}
	}
}
