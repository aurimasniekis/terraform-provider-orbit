package provider

import (
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// TestAccIconifyIcons needs an Orbit server that accepts Iconify names
// (set:name). It is skipped unless ORBIT_ACC_ICONIFY=1: set that in the
// acceptance job once the go-orbit release with Iconify icons is the one it
// checks out. Until then the server rejects prefixed names and the test would
// fail.
func TestAccIconifyIcons(t *testing.T) {
	accOnly(t)
	if os.Getenv("ORBIT_ACC_ICONIFY") == "" {
		t.Skip("needs an Orbit server that accepts Iconify names; set ORBIT_ACC_ICONIFY=1")
	}
	cfg := func(icon string) string {
		return `
resource "orbit_view" "trips" {
  slug = "acc-trips"
  name = "Acc trips"
  icon = "` + icon + `"
}
`
	}
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		CheckDestroy:             gone(client.OpGetView, &id),
		Steps: []resource.TestStep{
			{
				Config: cfg("tabler:plane"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("orbit_view.trips", "id", regexp.MustCompile(`^viw_`)),
					resource.TestCheckResourceAttr("orbit_view.trips", "icon", "tabler:plane"),
					capture(&id, "orbit_view.trips", "id"),
				),
			},
			{
				// The server checks that the icon exists; an unknown name fails the apply.
				Config:      cfg("tabler:no-such-icon-acc"),
				ExpectError: regexp.MustCompile(`(?i)icon`),
			},
		},
	})
}
