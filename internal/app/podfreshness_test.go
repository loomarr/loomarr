package app

import (
	"log/slog"
	"testing"

	"github.com/loomarr/loomarr/internal/platform/holidayvocab"
)

// filler.freshness reaches the pod assembler as the airings that wear an ad out (#5154), and an
// untouched install is normal.
func TestPodAdapter_FreshnessDecidesWhenAnAdWearsOut(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	holidays := func() holidayvocab.Vocabulary { return holidayvocab.Vocabulary{} }
	for freshness, want := range map[string]int{"": 5, "slow": 10, "normal": 5, "fast": 3} {
		saved := map[string]string{}
		if freshness != "" {
			saved["filler.freshness"] = freshness
		}
		set := visionSet(t, saved)
		pods := buildPodAdapter(podStores{}, set, householdCalendar(set, holidays, log), log)
		if got := pods.WearsAfter(); got != want {
			t.Errorf("freshness %q: an ad wears out after %d airings, want %d", freshness, got, want)
		}
	}
}
