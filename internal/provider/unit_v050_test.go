package provider

import (
	"slices"
	"testing"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

func TestItemKindAndRepeat(t *testing.T) {
	// Orbit before v0.5.0 sends neither.
	old := itemDSOf(&client.Item{})
	if !old.Kind.IsNull() || old.Repeat != nil {
		t.Errorf("kind %v, repeat %v: want both null", old.Kind, old.Repeat)
	}
	v := itemDSOf(&client.Item{Kind: "task", Repeat: &client.ItemRepeat{Every: 7, Unit: "day", Basis: "completion_time"}})
	if v.Kind.ValueString() != "task" {
		t.Errorf("kind = %v", v.Kind)
	}
	r := v.Repeat
	if r == nil || r.Every != 7 || r.Unit != "day" || r.Basis != "completion_time" || !r.Until.IsNull() ||
		!slices.Equal(r.Weekdays, []string{}) || r.Weekdays == nil {
		t.Errorf("repeat = %+v", r)
	}
}

func TestRuleFieldNamesKindAndRepeat(t *testing.T) {
	for _, f := range []string{"kind", "repeat"} {
		if !slices.Contains(ruleFieldNames, f) {
			t.Errorf("%s is not a rule field", f)
		}
	}
}
