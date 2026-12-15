package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccIconStyle covers icon_style on every object with an icon: set,
// update, removing the block (the server keeps the style when it is omitted,
// so the provider sends the default to reset it) and import. It needs an
// Orbit server of v0.4.0 or later.
func TestAccIconStyle(t *testing.T) {
	accOnly(t)
	objects := []struct{ name, addr, resource, body string }{
		{"view", "orbit_view.styled", "orbit_view", `slug = "acc-styled"
  name = "Acc styled"`},
		{"folder", "orbit_view_folder.styled", "orbit_view_folder", `name = "Acc styled"`},
		{"label_key", "orbit_label_key.styled", "orbit_label_key", `key  = "acc_styled"
  name = "Acc styled"
  type = "text"`},
		{"person", "orbit_person.styled", "orbit_person", `handle = "acc-styled"
  url    = "https://hooks.example.com/orbit"`},
	}
	for _, o := range objects {
		t.Run(o.name, func(t *testing.T) {
			cfg := func(style string) string {
				return "resource \"" + o.resource + "\" \"styled\" {\n  " + o.body + "\n  icon = \"flame\"\n" + style + "}\n"
			}
			a := o.addr
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6,
				Steps: []resource.TestStep{
					// Invalid values fail at plan time, before anything is created.
					{Config: cfg(`  icon_style = { color = "red" }` + "\n"), ExpectError: regexp.MustCompile(`#rrggbb`)},
					{Config: cfg(`  icon_style = { rotate = 45 }` + "\n"), ExpectError: regexp.MustCompile(`(?s)rotate.*one of`)},
					{ // set
						Config: cfg(`  icon_style = { color = "urgent", rotate = 90, h_flip = true }` + "\n"),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(a, "icon_style.color", "urgent"),
							resource.TestCheckResourceAttr(a, "icon_style.rotate", "90"),
							resource.TestCheckResourceAttr(a, "icon_style.h_flip", "true"),
							resource.TestCheckResourceAttr(a, "icon_style.v_flip", "false"),
						),
					},
					{ResourceName: a, ImportState: true, ImportStateVerify: true,
						ImportStateVerifyIgnore: []string{"secret", "rotate", "headers_wo_version", "options"}},
					{ // update: a custom colour and the other flip
						Config: cfg(`  icon_style = { color = "#1a2b3c", rotate = 270, v_flip = true }` + "\n"),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(a, "icon_style.color", "#1a2b3c"),
							resource.TestCheckResourceAttr(a, "icon_style.rotate", "270"),
							resource.TestCheckResourceAttr(a, "icon_style.h_flip", "false"),
							resource.TestCheckResourceAttr(a, "icon_style.v_flip", "true"),
						),
					},
					{ // remove the block: the style is reset, not kept
						Config: cfg(""),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(a, "icon_style.color", ""),
							resource.TestCheckResourceAttr(a, "icon_style.rotate", "0"),
							resource.TestCheckResourceAttr(a, "icon_style.h_flip", "false"),
							resource.TestCheckResourceAttr(a, "icon_style.v_flip", "false"),
						),
					},
					{Config: cfg(""), PlanOnly: true}, // no drift after the reset
				},
			})
		})
	}
}
