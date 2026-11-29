package splitstage

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/loomarr/loomarr/internal/filler/clips"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// capture returns a logger writing to a buffer, and the buffer.
func capture() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), &buf
}

// ⚠ **THE case this exists for, and it is not an error on any path.** The model answers every
// call, its JSON parses, `Looked` increments for every segment — and nothing is learned, because
// the category it returned is not readable on the frame. Measured 2026-08-13 with `llava:7b`,
// which echoed the prompt's own placeholder list back as its answer: 37 calls, 37 successes, one
// usable field, and the reel refused as untagged with no clue why.
func TestGround_WarnsWhenItReadEveryCutAndLearnedNothing(t *testing.T) {
	log, buf := capture()
	// ⚠ The MEASURED llava:7b answer, verbatim: it echoed the prompt's own option list back as the
	// category and its placeholder as the visibleText. Valid JSON, parses cleanly, and grounds to
	// nothing — the option list is not a taxon.
	//
	// This fixture used to rely on the category simply not appearing in the visibleText, which
	// V54b stopped being a reason to drop one. Using the real failure is both faithful and immune
	// to that: what makes it ground nothing is the taxonomy, which still refuses it.
	model := &fixedVision{answer: `{"visibleText":"<the on-screen text you can read, verbatim; empty if none>","brand":"","era":0,"category":"toys|cereal|cars|tech|fast_food|movie_trailer|candy|games|psa|ident|bumper|general"}`}
	s := New(nil, nil).WithLogger(log).WithSegmentVision(&SegmentVision{
		Tools:    &spanTools{frames: [][]byte{[]byte("\xff\xd8jpeg\xff\xd9")}},
		Provider: model, Taxa: seedTaxa{}, ClipDir: "/clips",
		Budget: func() int { return 10 },
	})

	segs := twoSegments()
	pass := s.ground(context.Background(), clipstore.Clip{Clip: clips.Clip{Path: "reel.mp4"}}, segs)

	if pass.Looked != 2 {
		t.Fatalf("looked = %d, want 2 — the premise is that every call SUCCEEDED", pass.Looked)
	}
	out := buf.String()
	if !strings.Contains(out, "learned nothing") {
		t.Errorf("a pass that read every cut and grounded none of them logged:\n%s", out)
	}
	if !strings.Contains(out, "learned=0") {
		t.Errorf("the log does not carry the learned count that distinguishes this case:\n%s", out)
	}
	if !strings.Contains(out, "level=WARN") {
		t.Errorf("reported below WARN, so it will not be noticed:\n%s", out)
	}
}

// The counterpart: a pass that DID learn something must not cry wolf, or the warning above stops
// meaning anything.
func TestGround_DoesNotWarnWhenItLearnedSomething(t *testing.T) {
	log, buf := capture()
	model := &fixedVision{answer: `{"category":"toys","visibleText":"TOYBURROW MEGA SALE"}`}
	s := New(nil, nil).WithLogger(log).WithSegmentVision(&SegmentVision{
		Tools:    &spanTools{frames: [][]byte{[]byte("\xff\xd8jpeg\xff\xd9")}},
		Provider: model, Taxa: seedTaxa{}, ClipDir: "/clips",
		Budget: func() int { return 10 },
	})

	s.ground(context.Background(), clipstore.Clip{Clip: clips.Clip{Path: "reel.mp4"}}, twoSegments())

	if out := buf.String(); strings.Contains(out, "learned nothing") {
		t.Errorf("warned about a pass that grounded both segments:\n%s", out)
	}
}

// Each way a pass can decline to start must be DISTINGUISHABLE. These were four identical silent
// early returns.
func TestGround_SaysWhyItDidNotRun(t *testing.T) {
	frames := &spanTools{frames: [][]byte{[]byte("\xff\xd8jpeg\xff\xd9")}}
	for _, tc := range []struct {
		name, want string
		stage      func(*slog.Logger) *Stage
	}{
		{"vision not wired", "not wired", func(l *slog.Logger) *Stage {
			return New(nil, nil).WithLogger(l)
		}},
		{"zero budget", "budget is zero", func(l *slog.Logger) *Stage {
			return New(nil, nil).WithLogger(l).WithSegmentVision(&SegmentVision{
				Tools: frames, Provider: &fixedVision{answer: "{}"}, Taxa: seedTaxa{},
				Budget: func() int { return 0 },
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, buf := capture()
			tc.stage(log).ground(context.Background(), clipstore.Clip{Clip: clips.Clip{Path: "reel.mp4"}}, twoSegments())
			if !strings.Contains(buf.String(), tc.want) {
				t.Errorf("log does not say %q:\n%s", tc.want, buf.String())
			}
		})
	}
}

// A provider outage is reported with its error, not swallowed by the `break`.
func TestGround_ReportsAProviderRefusal(t *testing.T) {
	log, buf := capture()
	s := New(nil, nil).WithLogger(log).WithSegmentVision(&SegmentVision{
		Tools:    &spanTools{frames: [][]byte{[]byte("\xff\xd8jpeg\xff\xd9")}},
		Provider: &fixedVision{err: context.DeadlineExceeded}, Taxa: seedTaxa{},
		Budget: func() int { return 10 },
	})

	s.ground(context.Background(), clipstore.Clip{Clip: clips.Clip{Path: "reel.mp4"}}, twoSegments())

	out := buf.String()
	if !strings.Contains(out, "provider refused") {
		t.Errorf("a provider outage was not reported:\n%s", out)
	}
	if !strings.Contains(out, "deadline exceeded") {
		t.Errorf("the provider's error is missing, so the cause is still unknown:\n%s", out)
	}
}
