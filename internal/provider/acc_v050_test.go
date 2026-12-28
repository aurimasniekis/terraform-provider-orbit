package provider

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// The tests in this file cover item kinds and repeating items. They need an
// Orbit server of v0.5.0 or later.

// TestAccKindRepeatRule sets the kind and repeat fields of rules, imports them
// and removes them again. The framework fails a step whose second plan is not
// empty.
func TestAccKindRepeatRule(t *testing.T) {
	accOnly(t)
	cfg := func(noteFields, taskFields string) string {
		return fmt.Sprintf(`
resource "orbit_pulse_rule" "note" {
  name    = "Acc bookmarks"
  subject = "evt.web.bookmark.added"
  fields = {
    title = "payload.url"
    %s
  }
}

resource "orbit_pulse_rule" "task" {
  name    = "Acc renewals"
  subject = "evt.shop.subscription.started"
  fields = {
    title  = "payload.name"
    due_at = "time"
    %s
  }
}
`, noteFields, taskFields)
	}
	const (
		kindExpr   = `"note"`
		repeatExpr = `{"every": 7, "unit": "day", "basis": "completion_time"}`
	)
	with := cfg(`kind  = "\"note\""`,
		`kind   = "\"task\""
    repeat = "{\"every\": 7, \"unit\": \"day\", \"basis\": \"completion_time\"}"`)
	var note, task string
	// fields checks what the server stores, not only what is in state.
	fields := func(id *string, want map[string]string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			v, err := client.Get[client.Rule](context.Background(), srv.Client, client.OpGetPulseRule, *id)
			if err != nil {
				return err
			}
			for _, k := range []string{"kind", "repeat"} {
				if v.Fields[k] != want[k] {
					return fmt.Errorf("fields.%s = %q, want %q", k, v.Fields[k], want[k])
				}
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(gone(client.OpGetPulseRule, &note), gone(client.OpGetPulseRule, &task)),
		Steps: []resource.TestStep{
			{
				Config: with,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("orbit_pulse_rule.note", "fields.kind", kindExpr),
					resource.TestCheckResourceAttr("orbit_pulse_rule.task", "fields.repeat", repeatExpr),
					capture(&note, "orbit_pulse_rule.note", "id"),
					capture(&task, "orbit_pulse_rule.task", "id"),
					fields(&note, map[string]string{"kind": kindExpr}),
					fields(&task, map[string]string{"kind": `"task"`, "repeat": repeatExpr}),
				),
			},
			{Config: with, PlanOnly: true},
			{ResourceName: "orbit_pulse_rule.note", ImportState: true, ImportStateVerify: true},
			{ResourceName: "orbit_pulse_rule.task", ImportState: true, ImportStateVerify: true},
			{
				Config: cfg("", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("orbit_pulse_rule.note", "fields.kind"),
					resource.TestCheckNoResourceAttr("orbit_pulse_rule.task", "fields.kind"),
					resource.TestCheckNoResourceAttr("orbit_pulse_rule.task", "fields.repeat"),
					fields(&note, nil),
					fields(&task, nil),
				),
			},
			{Config: cfg("", ""), PlanOnly: true},
		},
	})
}

// TestAccKindRepeatItems reads kind and repeat through orbit_items, before and
// after they are taken off the items.
func TestAccKindRepeatItems(t *testing.T) {
	accOnly(t)
	ctx := context.Background()
	create := func(in map[string]any) client.Item {
		in["tags"] = []string{"acckind"}
		var out client.Item
		if err := srv.Client.Do(ctx, http.MethodPost, "/items", in, &out, 0); err != nil {
			t.Fatal(err)
		}
		return out
	}
	note := create(map[string]any{"title": "Acc kind link", "kind": "note"})
	task := create(map[string]any{"title": "Acc kind resign", "due_at": "2027-01-09T16:50:00Z",
		"repeat": map[string]any{"every": 1, "unit": "week", "weekdays": []string{"sat"}, "until": "2027-12-31"}})
	patch := func(v client.Item, in map[string]any) {
		if err := srv.Client.Do(ctx, http.MethodPatch, "/items/"+v.ID, in, nil, v.Revision); err != nil {
			t.Fatal(err)
		}
	}
	const cfg = `
data "orbit_items" "all" {
  filter  = "\"acckind\" in tags"
  sort_by = "title:asc"
}

data "orbit_items" "notes" {
  filter = "\"acckind\" in tags && kind == \"note\""
}
`
	const all = "data.orbit_items.all"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(all, "items.0.kind", "note"),
					resource.TestCheckNoResourceAttr(all, "items.0.repeat.every"),
					resource.TestCheckResourceAttr(all, "items.1.kind", "task"),
					resource.TestCheckResourceAttr(all, "items.1.repeat.every", "1"),
					resource.TestCheckResourceAttr(all, "items.1.repeat.unit", "week"),
					resource.TestCheckResourceAttr(all, "items.1.repeat.basis", "schedule"),
					resource.TestCheckResourceAttr(all, "items.1.repeat.weekdays.0", "sat"),
					resource.TestCheckResourceAttr(all, "items.1.repeat.until", "2027-12-31"),
					resource.TestCheckResourceAttr("data.orbit_items.notes", "result_count", "1"),
				),
			},
			{
				PreConfig: func() {
					patch(note, map[string]any{"kind": "task"})
					patch(task, map[string]any{"repeat": nil})
				},
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(all, "items.0.kind", "task"),
					resource.TestCheckNoResourceAttr(all, "items.1.repeat.every"),
					resource.TestCheckResourceAttr("data.orbit_items.notes", "result_count", "0"),
				),
			},
		},
	})
}

// TestAccViewNewItems sets what a view starts new items with, part of its
// options, and removes it again.
func TestAccViewNewItems(t *testing.T) {
	accOnly(t)
	cfg := func(options string) string {
		return `
resource "orbit_view" "links" {
  slug   = "acc-links"
  name   = "Acc links"
  filter = "kind == \"note\" && \"links\" in tags"
` + options + "}\n"
	}
	with := cfg(`  options = jsonencode({ new_items = { kind = "note", text = "#links" } })` + "\n")
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		CheckDestroy:             gone(client.OpGetView, &id),
		Steps: []resource.TestStep{
			{
				Config: with,
				Check: resource.ComposeAggregateTestCheckFunc(
					capture(&id, "orbit_view.links", "id"),
					resource.TestCheckResourceAttr("orbit_view.links", "options", `{"new_items":{"kind":"note","text":"#links"}}`),
				),
			},
			{Config: with, PlanOnly: true},
			{Config: cfg(""), Check: resource.TestCheckResourceAttr("orbit_view.links", "options", "{}")},
			{Config: cfg(""), PlanOnly: true},
		},
	})
}
