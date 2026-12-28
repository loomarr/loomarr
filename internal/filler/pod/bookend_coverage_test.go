package pod_test

import (
	"testing"

	"github.com/loomarr/loomarr/internal/filler/pod"
)

// A bookend above the channel's ceiling, or one missing a fact, is no candidate, and the fit says why.
func TestFitForABookendNamesWhyItDoesNotAir(t *testing.T) {
	w := pod.Window{ChannelID: "c", Era: pod.Year(1992), Audience: pod.Kids}
	late := pod.Clip{Hash: "late", Path: "late", Role: pod.StationID, Era: 1992, Audience: pod.LateNight, DurationMs: 5_000}
	if got := pod.FitFor(late, w, pod.Policy{}).Reason; got != pod.FitAudience {
		t.Errorf("late-night ident on a kids channel: reason = %q, want audience", got)
	}
	undated := pod.Clip{Hash: "undated", Path: "undated", Role: pod.Bumper, Audience: pod.Kids, DurationMs: 5_000}
	if got := pod.FitFor(undated, w, pod.Policy{}).Reason; got != pod.FitFacts {
		t.Errorf("undated bumper: reason = %q, want facts", got)
	}
	family := pod.Clip{Hash: "family", Path: "family", Role: pod.Bumper, Era: 1992, Audience: pod.Family, DurationMs: 5_000}
	general := pod.Window{ChannelID: "c", Era: pod.Year(1992), Audience: pod.General}
	if got := pod.FitFor(family, general, pod.Policy{}).Reason; got != "" {
		t.Errorf("family bumper on a general channel: reason = %q, want none", got)
	}
}
