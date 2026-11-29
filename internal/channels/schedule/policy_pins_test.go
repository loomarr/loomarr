package schedule

import (
	"encoding/json"
	"strings"
	"testing"
)

// A stored policy_json reads into typed pins and writes back byte for byte.
func TestPinnedFieldsRoundTripStoredPolicy(t *testing.T) {
	const stored = `{"scope":{},"audience":{},"separation":{},"seasonal":{},` +
		`"operatorSet":["audience","ordering","scope","seasonal","separation"]}`
	var policy ChannelPolicy
	if err := json.Unmarshal([]byte(stored), &policy); err != nil {
		t.Fatal(err)
	}
	written, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	var again ChannelPolicy
	if err := json.Unmarshal(written, &again); err != nil {
		t.Fatal(err)
	}
	rewritten, err := json.Marshal(again)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), `"operatorSet":["audience","ordering","scope","seasonal","separation"]`) ||
		string(rewritten) != string(written) {
		t.Fatalf("operatorSet did not round-trip:\n%s\n%s", written, rewritten)
	}
	want := []PinnedField{PinAudience, PinOrdering, PinScope, PinSeasonal, PinSeparation}
	if len(policy.OperatorSet) != len(want) {
		t.Fatalf("operatorSet = %v", policy.OperatorSet)
	}
	for i := range want {
		if policy.OperatorSet[i] != want[i] {
			t.Fatalf("operatorSet = %v, want %v", policy.OperatorSet, want)
		}
	}
	if err := policy.Validate(); err != nil {
		t.Fatalf("every pinnable field is valid: %v", err)
	}
}

func TestValidateRefusesUnknownPinnedField(t *testing.T) {
	err := ChannelPolicy{OperatorSet: []PinnedField{PinScope, "window"}}.Validate()
	if err == nil || !strings.Contains(err.Error(), `"window"`) {
		t.Fatalf("Validate = %v, want a refusal naming the unknown field", err)
	}
}
