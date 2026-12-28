package acquisition_test

import (
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
)

func TestCompilationGate_Defers(t *testing.T) {
	gate := func(take bool) acquisition.CompilationGate {
		return acquisition.CompilationGate{
			Take: func() bool { return take },
			Over: func() time.Duration { return 2 * time.Minute },
		}
	}
	reel, spot := int64(30*60*1000), int64(45*1000)
	for _, tc := range []struct {
		name     string
		gate     acquisition.CompilationGate
		kind     string
		title    string
		duration int64
		want     bool
	}{
		{"off holds a reel back", gate(false), "archive", "", reel, true},
		{"on takes a reel", gate(true), "archive", "Commercial breaks 1994", reel, false},
		{"a single spot is never held", gate(false), "archive", "Soda commercials 1994", spot, false},
		{"exactly the ceiling is a single clip", gate(false), "archive", "", (2 * time.Minute).Milliseconds(), false},
		{"unknown length is judged by the title", gate(false), "youtube", "Commercial breaks 1994", 0, true},
		{"unknown length and no word of a reel", gate(false), "youtube", "Soda commercial 1994", 0, false},
		{"the drop folder is the operator's own media", gate(false), "folder", "Commercial breaks 1994", reel, false},
		{"the zero gate takes everything", acquisition.CompilationGate{}, "archive", "Commercial breaks 1994", reel, false},
	} {
		if got := tc.gate.Defers(tc.kind, tc.title, tc.duration); got != tc.want {
			t.Errorf("%s: Defers(%q, %q, %d) = %v, want %v", tc.name, tc.kind, tc.title, tc.duration, got, tc.want)
		}
	}
}
