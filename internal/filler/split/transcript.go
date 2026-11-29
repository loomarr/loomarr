package split

import (
	"strings"

	"github.com/loomarr/loomarr/internal/media/tools"
)

// TranscriptText renders a transcript as timestamped lines for the LLM prompt
// ("[01:23] …"). mm:ss is what the model reads most reliably, and it is what the
// rescue asks it to answer in.
func TranscriptText(segs []tools.TranscriptSegment) string {
	var b strings.Builder
	for _, s := range segs {
		text := strings.Join(strings.Fields(s.Text), " ")
		if text == "" {
			continue
		}
		b.WriteString("[" + formatMS(s.StartMs) + "] " + text + "\n")
	}
	return b.String()
}

// formatMS renders milliseconds as mm:ss for prompts and display.
func formatMS(ms int64) string {
	s := ms / 1000
	return pad2(s/60) + ":" + pad2(s%60)
}

func pad2(n int64) string {
	if n < 10 {
		return "0" + string(rune('0'+n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}
