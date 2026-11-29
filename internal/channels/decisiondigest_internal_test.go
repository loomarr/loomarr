package channels

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/channels/schedule"
	"github.com/loomarr/loomarr/internal/library/provision"
)

func digestInputs() scheduleInputs {
	in := scheduleInputs{
		Lineup:   []schedule.LineupEntry{{Key: provision.Key("movie:tmdb:90000001"), Title: "A", DurationMs: 3_600_000}},
		Settings: scheduleSettings{BreakLength: time.Minute, Window: 4 * time.Hour},
	}
	in.Channel.Strategy = schedule.Sequential
	in.Channel.BreaksPerHour = 2
	return in
}

// What reconcile heals is not a decision, so it does not move the digest: otherwise every library
// change would read as an edit and re-deal the window on air (#4140). What reconcile finds lives in
// ReconcileFindings, which the digest's inputs do not carry.
func TestDecisionDigestIgnoresWhatReconcileHeals(t *testing.T) {
	want := decisionDigest(digestInputs())

	healed := digestInputs()
	healed.Lineup[0].OfficialRating = "PG"
	healed.Lineup[0].CollectionID = 90000010
	if got := decisionDigest(healed); got != want {
		t.Errorf("a healed rating and collection moved the digest: %s, want %s", got, want)
	}

	edited := digestInputs()
	edited.Channel.Strategy = schedule.Shuffle
	if decisionDigest(edited) == want {
		t.Error("a changed ordering strategy left the digest unchanged")
	}
}

// digestInput and notDigestInput classify a ChannelPolicy field for decisionDigest.
const (
	digestInput    = true  // an operator decision: changing it re-deals the channel
	notDigestInput = false // the digest never sees it
)

// policyDigestFields classifies every ChannelPolicy field, embedded structs flattened. A field
// classified digestInput is copied into decisionPolicy; a new field starts as notDigestInput
// unless re-dealing every channel that sets it is the intent.
var policyDigestFields = map[string]bool{
	"Scope": digestInput, "Audience": digestInput, "Separation": digestInput, "Ordering": digestInput,
	"Seasonal": digestInput, "Rules": digestInput,
	"Filler": digestInput, "BreaksPerHour": digestInput, "BreakDuration": digestInput,
	"CommercialSpacing": digestInput, "MidRoll": digestInput, "Window": digestInput,
	"AutoCurate": digestInput, "Growth": digestInput, "Playout": digestInput, "Watermark": digestInput,
	"OperatorSet": digestInput, "AutomaticUnrated": digestInput,
}

// policyFields lists ChannelPolicy's fields in JSON order, embedded structs flattened.
func policyFields() []reflect.StructField {
	var fields []reflect.StructField
	var walk func(t reflect.Type)
	walk = func(t reflect.Type) {
		for i := range t.NumField() {
			if f := t.Field(i); f.Anonymous {
				walk(f.Type)
			} else {
				fields = append(fields, f)
			}
		}
	}
	walk(reflect.TypeFor[schedule.ChannelPolicy]())
	return fields
}

func TestDecisionDigestClassifiesEveryPolicyField(t *testing.T) {
	var inputs []reflect.StructField
	for _, f := range policyFields() {
		class, known := policyDigestFields[f.Name]
		if !known {
			t.Errorf("ChannelPolicy.%s is not classified in policyDigestFields: decide whether it re-deals a channel", f.Name)
			continue
		}
		if class == digestInput {
			inputs = append(inputs, f)
		}
	}

	// decisionPolicy holds exactly the inputs, in ChannelPolicy's order, with its types and JSON
	// tags, so it encodes byte for byte as the policy's own JSON does.
	digestType := reflect.TypeFor[decisionPolicy]()
	if digestType.NumField() != len(inputs) {
		t.Errorf("decisionPolicy has %d fields, policyDigestFields classifies %d as inputs", digestType.NumField(), len(inputs))
	}
	for i := range min(digestType.NumField(), len(inputs)) {
		got, want := digestType.Field(i), inputs[i]
		if got.Name != want.Name || got.Type != want.Type || got.Tag.Get("json") != want.Tag.Get("json") {
			t.Errorf("decisionPolicy field %d is %s %s `json:%q`, want ChannelPolicy's %s %s `json:%q`",
				i, got.Name, got.Type, got.Tag.Get("json"), want.Name, want.Type, want.Tag.Get("json"))
		}
	}

	base := digestInputs()
	want := decisionDigest(base)
	for _, f := range policyFields() {
		class, known := policyDigestFields[f.Name]
		if !known {
			continue
		}
		in := digestInputs()
		if !perturbDigestField(reflect.ValueOf(&in.Policy).Elem().FieldByName(f.Name)) {
			t.Errorf("the test cannot change ChannelPolicy.%s (%s); add a case to perturbDigestField", f.Name, f.Type)
			continue
		}
		moved := decisionDigest(in) != want
		switch {
		case class == digestInput && !moved:
			t.Errorf("changing ChannelPolicy.%s leaves the digest unchanged; decisionPolicyOf does not copy it", f.Name)
		case class == notDigestInput && moved:
			t.Errorf("changing ChannelPolicy.%s moves the digest, but it is classified notDigestInput", f.Name)
		}
	}
}

// perturbDigestField changes v to a different value of its type, reporting false for a kind it
// cannot change.
func perturbDigestField(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.String:
		v.SetString(v.String() + "-changed")
	case reflect.Int, reflect.Int64, reflect.Int32:
		v.SetInt(v.Int() + 1)
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Slice:
		v.Set(reflect.Append(v, reflect.Zero(v.Type().Elem())))
	case reflect.Pointer:
		if !v.IsNil() {
			return perturbDigestField(v.Elem())
		}
		v.Set(reflect.New(v.Type().Elem()))
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() && perturbDigestField(v.Field(i)) {
				return true
			}
		}
		return false
	default:
		return false
	}
	return true
}

// Every classified field names a real ChannelPolicy field, so a rename cannot leave a stale entry.
func TestPolicyDigestFieldsNameRealFields(t *testing.T) {
	names := make([]string, 0, len(policyFields()))
	for _, f := range policyFields() {
		names = append(names, f.Name)
	}
	for name := range policyDigestFields {
		if !slices.Contains(names, name) {
			t.Errorf("policyDigestFields classifies %s, which ChannelPolicy does not have", name)
		}
	}
}
