package provider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

func styleObj(s client.IconStyle) types.Object { return iconStyleObjectOf(s) }

func TestIconStyleInput(t *testing.T) {
	def := styleObj(client.IconStyle{})
	red := styleObj(client.IconStyle{Color: "#ff0000", Rotate: 90})
	null := types.ObjectNull(iconStyleAttrTypes)
	cases := []struct {
		name        string
		plan, prior types.Object
		want        *client.IconStyle
	}{
		{"default on create sends nothing", def, null, nil},
		{"default over default state sends nothing", def, def, nil},
		{"set on create", red, null, &client.IconStyle{Color: "#ff0000", Rotate: 90}},
		{"update keeps sending", red, red, &client.IconStyle{Color: "#ff0000", Rotate: 90}},
		{"removal resets with an empty style", def, red, &client.IconStyle{}},
		{"drift revert resets", def, styleObj(client.IconStyle{HFlip: true}), &client.IconStyle{}},
	}
	for _, c := range cases {
		got := iconStyleInput(c.plan, c.prior)
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

// A config without icon_style must not put the property on the wire, which
// Orbit before v0.4.0 rejects.
func TestIconStyleOmittedFromRequest(t *testing.T) {
	for name, in := range map[string]any{
		"folder": client.FolderInput{Name: "f", IconStyle: iconStyleInput(styleObj(client.IconStyle{}), types.ObjectNull(iconStyleAttrTypes))},
		"view":   client.ViewInput{Name: "v", IconStyle: iconStyleInput(styleObj(client.IconStyle{}), types.ObjectNull(iconStyleAttrTypes))},
		"label":  client.LabelKeyInput{Key: "k", IconStyle: iconStyleInput(styleObj(client.IconStyle{}), types.ObjectNull(iconStyleAttrTypes))},
		"person": client.PersonInput{Handle: "p", IconStyle: iconStyleInput(styleObj(client.IconStyle{}), types.ObjectNull(iconStyleAttrTypes))},
	} {
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "icon_style") {
			t.Errorf("%s: request has icon_style: %s", name, b)
		}
	}
}

// A wholly unknown icon_style (for example from a module input that is not
// known yet) must convert, not fail with a value conversion error.
func TestIconStyleUnknownObjectConverts(t *testing.T) {
	typ := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"icon_style": iconStyleAttr().GetType().TerraformType(context.Background())}}
	s := schema.Schema{Attributes: map[string]schema.Attribute{"icon_style": iconStyleAttr()}}
	plan := tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(typ, map[string]tftypes.Value{
		"icon_style": tftypes.NewValue(typ.AttributeTypes["icon_style"], tftypes.UnknownValue)})}
	var m struct {
		IconStyle types.Object `tfsdk:"icon_style"`
	}
	if d := plan.Get(context.Background(), &m); d.HasError() {
		t.Fatal(d)
	}
	if !m.IconStyle.IsUnknown() {
		t.Fatal("want unknown")
	}
}
