package guide

import (
	"testing"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/platform/holidayvocab"
)

// A save ignores the client's operatorSet, so a preview does not refuse a draft for it.
func TestProgrammingDraftIgnoresClientPins(t *testing.T) {
	draft := &schedule.ChannelPolicy{OperatorSet: []schedule.PinnedField{"window"}}
	if _, _, err := lowerProgrammingDraft(holidayvocab.Default(), schedule.ChannelPolicy{}, nil, draft); err != nil {
		t.Fatalf("lowerProgrammingDraft = %v", err)
	}
}
