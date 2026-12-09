package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// The acceptance tests run against the real server started in TestMain. Each
// step's apply is followed by a plan that must be empty (the framework's
// default), which checks that a re-plan of unchanged configuration is clean.

// accOnly skips a test when no acceptance server runs (TF_ACC unset).
func accOnly(t *testing.T) {
	t.Helper()
	if srv == nil {
		t.Skip("acceptance tests need TF_ACC=1")
	}
}

func attrOf(s *terraform.State, addr, attr string) string {
	rs := s.RootModule().Resources[addr]
	if rs == nil {
		return ""
	}
	return rs.Primary.Attributes[attr]
}

// capture stores a state attribute for later steps.
func capture(dst *string, addr, attr string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		*dst = attrOf(s, addr, attr)
		if *dst == "" {
			return fmt.Errorf("%s.%s is empty", addr, attr)
		}
		return nil
	}
}

// outside changes an object through the API the way the app would,
// simulating a change made outside Terraform.
func outside[T any](t *testing.T, get, put client.Operation, id string, mutate func(*T) any, rev func(*T) int64) {
	t.Helper()
	ctx := context.Background()
	cur, err := client.Get[T](ctx, srv.Client, get, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Client.Call(ctx, put, mutate(cur), nil, rev(cur), id); err != nil {
		t.Fatal(err)
	}
}

// gone checks that an object no longer exists.
func gone(op client.Operation, id *string) func(*terraform.State) error {
	return func(*terraform.State) error {
		if *id == "" {
			return nil
		}
		err := srv.Client.Call(context.Background(), op, nil, nil, 0, *id)
		if err == nil {
			return fmt.Errorf("%s %s still exists", op.ID, *id)
		}
		if !client.IsNotFound(err) {
			return fmt.Errorf("%s %s: %w", op.ID, *id, err)
		}
		return nil
	}
}

func TestAccLabelKey(t *testing.T) {
	accOnly(t)
	cfg := func(name, extraValue string) string {
		return fmt.Sprintf(`
resource "orbit_label_key" "urgency" {
  key  = "acc_urgency"
  name = %q
  type = "enum"
  icon = "flame"
  values = [
    { value = "high", name = "High", color = "urgent" },
    { value = "medium", color = "time" },
    %s
  ]
}

resource "orbit_label_key" "project" {
  key = "acc_project"
}
`, name, extraValue)
	}
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		CheckDestroy:             gone(client.OpGetLabelKey, &id),
		Steps: []resource.TestStep{
			{
				Config: cfg("Urgency", `{ value = "low" }`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("orbit_label_key.urgency", tfjsonpath.New("values").AtSliceIndex(1).AtMapKey("name"), knownvalue.Null()),
					statecheck.ExpectKnownValue("orbit_label_key.urgency", tfjsonpath.New("values").AtSliceIndex(2).AtMapKey("color"),
						knownvalue.StringExact("neutral")),
					statecheck.ExpectKnownValue("orbit_label_key.project", tfjsonpath.New("name"), knownvalue.StringExact("Acc Project")),
					statecheck.ExpectKnownValue("orbit_label_key.project", tfjsonpath.New("type"), knownvalue.StringExact("text")),
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("orbit_label_key.urgency", "id", regexp.MustCompile(`^lbk_`)),
					capture(&id, "orbit_label_key.urgency", "id"),
					func(*terraform.State) error {
						v, err := client.Get[client.LabelKey](context.Background(), srv.Client, client.OpGetLabelKey, "acc_urgency")
						if err != nil {
							return err
						}
						if len(v.Values) != 3 || v.Values[1].Name != "medium" || v.Values[0].Color != "urgent" {
							return fmt.Errorf("server has %+v", v.Values)
						}
						return nil
					},
				),
			},
			// Import by key and by id.
			{ResourceName: "orbit_label_key.urgency", ImportState: true, ImportStateVerify: true, ImportStateId: "acc_urgency"},
			{ResourceName: "orbit_label_key.project", ImportState: true, ImportStateVerify: true},
			// Drift: a rename made in the app is detected and reverted.
			{
				PreConfig: func() {
					outside(t, client.OpGetLabelKey, client.OpUpdateLabelKey, id, func(v *client.LabelKey) any {
						return client.LabelKeyInput{Name: "Renamed in app", Type: v.Type, Icon: v.Icon, Values: v.Values}
					}, func(v *client.LabelKey) int64 { return v.Revision })
				},
				Config: cfg("Urgency", `{ value = "low" }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_label_key.urgency", plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr("orbit_label_key.urgency", "name", "Urgency"),
			},
			// Deleted outside Terraform: planned for re-creation.
			{
				PreConfig: func() {
					if err := srv.Client.Call(context.Background(), client.OpDeleteLabelKey, nil, nil, 0, id); err != nil {
						t.Fatal(err)
					}
				},
				Config: cfg("Urgency", `{ value = "low" }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_label_key.urgency", plancheck.ResourceActionCreate),
				}},
				Check: capture(&id, "orbit_label_key.urgency", "id"),
			},
			// In-place update: rename and reorder values.
			{
				Config: cfg("Priority", `{ value = "low", name = "Low", color = "neutral" }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_label_key.urgency", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("orbit_label_key.urgency", "name", "Priority"),
					resource.TestCheckResourceAttr("orbit_label_key.urgency", "values.2.name", "Low"),
				),
			},
		},
	})
}

func TestAccView(t *testing.T) {
	accOnly(t)
	cfg := func(name, filter, layout string) string {
		return fmt.Sprintf(`
resource "orbit_label_key" "aisle" {
  key  = "acc_aisle"
  type = "enum"
  values = [{ value = "produce" }, { value = "dairy" }]
}

resource "orbit_view" "groceries" {
  slug           = "acc-groceries"
  name           = %q
  icon           = "shopping-cart"
  description    = "Shopping list by aisle"
  filter         = %q
  layout         = %q
  group_by       = "labels.${orbit_label_key.aisle.key}"
  sort_by        = "title:asc"
  visible_fields = ["labels.acc_aisle", "tags"]
  options        = jsonencode({ show_done = false, columns = ["produce", "dairy"] })
}

resource "orbit_view" "derived" {
  name = "Acc Derived Slug"
}
`, name, filter, layout)
	}
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		CheckDestroy:             gone(client.OpGetView, &id),
		Steps: []resource.TestStep{
			{
				Config: cfg("Groceries", `"groceries" in tags && status != "done"`, "aisle"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("orbit_view.groceries", "id", regexp.MustCompile(`^viw_`)),
					resource.TestCheckResourceAttr("orbit_view.groceries", "system", "false"),
					resource.TestCheckResourceAttr("orbit_view.derived", "slug", "acc-derived-slug"),
					resource.TestCheckResourceAttr("orbit_view.derived", "layout", "list"),
					resource.TestCheckResourceAttr("orbit_view.derived", "options", "{}"),
					capture(&id, "orbit_view.groceries", "id"),
				),
			},
			{ResourceName: "orbit_view.groceries", ImportState: true, ImportStateVerify: true, ImportStateId: "acc-groceries",
				// options are compared semantically; import reads the server's JSON form.
				ImportStateVerifyIgnore: []string{"options"}},
			{ResourceName: "orbit_view.derived", ImportState: true, ImportStateVerify: true},
			// Drift: a layout changed in the app is reverted.
			{
				PreConfig: func() {
					outside(t, client.OpGetView, client.OpUpdateView, id, func(v *client.View) any {
						return client.ViewInput{Slug: v.Slug, Name: v.Name, Icon: v.Icon, Description: v.Description, Filter: v.Filter,
							Layout: "board", GroupBy: v.GroupBy, Sort: v.Sort, VisibleFields: v.VisibleFields, Options: v.Options, SharedWith: v.SharedWith}
					}, func(v *client.View) int64 { return v.Revision })
				},
				Config: cfg("Groceries", `"groceries" in tags && status != "done"`, "aisle"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_view.groceries", plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr("orbit_view.groceries", "layout", "aisle"),
			},
			// The filter is checked by the server at plan time.
			{
				Config:      cfg("Groceries", `"groceries" in tags && status =! "done"`, "aisle"),
				ExpectError: regexp.MustCompile(`(?s)Invalid filter expression.*position`),
			},
			// In-place update.
			{
				Config: cfg("Shopping", `"groceries" in tags`, "list"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_view.groceries", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("orbit_view.groceries", "name", "Shopping"),
					resource.TestCheckResourceAttr("orbit_view.groceries", "layout", "list"),
				),
			},
		},
	})
}

// TestAccViewBuiltIn adopts the built-in "upcoming" view by import, changes
// its editable fields, and checks that destroy only forgets it.
func TestAccViewBuiltIn(t *testing.T) {
	accOnly(t)
	ctx := context.Background()
	orig, err := client.Get[client.View](ctx, srv.Client, client.OpGetView, "upcoming")
	if err != nil {
		t.Fatal(err)
	}
	fields, _ := json.Marshal(orig.VisibleFields)
	opts, _ := json.Marshal(orig.Options)
	cfg := func(icon, description string) string {
		return fmt.Sprintf(`
resource "orbit_view" "upcoming" {
  name           = %q
  icon           = %q
  description    = %q
  filter         = %q
  layout         = %q
  group_by       = %q
  sort_by        = %q
  visible_fields = %s
  options        = %q
  position       = %d
}
`, orig.Name, icon, description, orig.Filter, orig.Layout, orig.GroupBy, orig.Sort, fields, string(opts), orig.Position)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		CheckDestroy: func(*terraform.State) error {
			v, err := client.Get[client.View](ctx, srv.Client, client.OpGetView, "upcoming")
			if err != nil {
				return fmt.Errorf("built-in view deleted: %w", err)
			}
			if !v.System || v.Description != "Managed by Terraform" {
				return fmt.Errorf("built-in view changed on destroy: %+v", v)
			}
			return nil
		},
		Steps: []resource.TestStep{
			// Creating a built-in view fails at plan time with a pointer to import.
			{
				Config:      "resource \"orbit_view\" \"inbox\" {\n  slug = \"inbox\"\n  name = \"Inbox\"\n}\n",
				ExpectError: regexp.MustCompile(`(?s)Built-in view.*terraform\s+import`),
			},
			// So does a view whose derived slug is a built-in one.
			{
				Config:      "resource \"orbit_view\" \"today\" {\n  name = \"Today\"\n}\n",
				ExpectError: regexp.MustCompile(`(?s)The today view is built in`),
			},
			{
				Config: cfg(orig.Icon, orig.Description), ResourceName: "orbit_view.upcoming", ImportState: true,
				ImportStateId: "upcoming", ImportStatePersist: true,
			},
			{
				Config: cfg(orig.Icon, orig.Description),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.TestCheckResourceAttr("orbit_view.upcoming", "system", "true"),
			},
			{
				Config: cfg("calendar-clock", "Managed by Terraform"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_view.upcoming", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("orbit_view.upcoming", "slug", "upcoming"),
					resource.TestCheckResourceAttr("orbit_view.upcoming", "icon", "calendar-clock"),
				),
			},
		},
	})
}

func TestAccPerson(t *testing.T) {
	accOnly(t)
	cfg := func(display, rotate, headers string, version int) string {
		return fmt.Sprintf(`
resource "orbit_person" "bot" {
  handle             = "acc-home-bot"
  display_name       = %q
  url                = "https://hooks.example.com/orbit"
  when               = "labels.room != nil"
  icon               = "bot"
  headers_wo         = %s
  headers_wo_version = %d
  rotate             = { generation = %q }
}
`, display, headers, version, rotate)
	}
	var id, secret string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		CheckDestroy:             gone(client.OpGetPerson, &id),
		Steps: []resource.TestStep{
			{
				Config: cfg("Home bot", "1", `{ "x-api-key" = "k-1" }`, 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("orbit_person.bot", "id", regexp.MustCompile(`^per_`)),
					resource.TestMatchResourceAttr("orbit_person.bot", "secret", regexp.MustCompile(`^whsec_`)),
					resource.TestCheckResourceAttr("orbit_person.bot", "header_names.#", "1"),
					resource.TestCheckResourceAttr("orbit_person.bot", "header_names.0", "X-Api-Key"),
					resource.TestCheckResourceAttr("orbit_person.bot", "color", "mcp"),
					resource.TestCheckResourceAttr("orbit_person.bot", "enabled", "true"),
					resource.TestCheckNoResourceAttr("orbit_person.bot", "headers_wo"),
					capture(&id, "orbit_person.bot", "id"),
					capture(&secret, "orbit_person.bot", "secret"),
				),
			},
			// Import by handle; the secret cannot be read back.
			{ResourceName: "orbit_person.bot", ImportState: true, ImportStateVerify: true, ImportStateId: "@acc-home-bot",
				ImportStateVerifyIgnore: []string{"secret", "rotate", "headers_wo_version"}},
			// Drift: disabled in the app; the next apply enables it again.
			{
				PreConfig: func() {
					outside(t, client.OpGetPerson, client.OpUpdatePerson, id, func(*client.Person) any {
						disabled := false
						return client.PersonPatch{Enabled: &disabled}
					}, func(v *client.Person) int64 { return v.Revision })
				},
				Config: cfg("Home bot", "1", `{ "x-api-key" = "k-1" }`, 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_person.bot", plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr("orbit_person.bot", "enabled", "true"),
			},
			// Rotation and header changes in place.
			{
				Config: cfg("Home automation", "2", `{ "x-api-key" = "k-2", "x-team" = "home" }`, 2),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_person.bot", plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue("orbit_person.bot", tfjsonpath.New("secret")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("orbit_person.bot", "display_name", "Home automation"),
					resource.TestCheckResourceAttr("orbit_person.bot", "header_names.#", "2"),
					resource.TestCheckResourceAttrSet("orbit_person.bot", "previous_secret_expires_at"),
					func(s *terraform.State) error {
						if now := attrOf(s, "orbit_person.bot", "secret"); now == secret || !strings.HasPrefix(now, "whsec_") {
							return errors.New("secret not rotated")
						}
						return nil
					},
				),
			},
			// The when filter is checked by the server at plan time.
			{
				Config:      strings.Replace(cfg("Home automation", "2", `{ "x-api-key" = "k-2", "x-team" = "home" }`, 2), "labels.room != nil", "labels.room !=", 1),
				ExpectError: regexp.MustCompile(`Invalid filter expression`),
			},
		},
	})
}

func TestAccAPIToken(t *testing.T) {
	accOnly(t)
	cfg := func(name string) string {
		return fmt.Sprintf(`
resource "orbit_api_token" "reader" {
  name       = %q
  grants     = ["items.read", "settings.read"]
  expires_at = "2099-01-01T00:00:00Z"
}

resource "orbit_api_token" "root" {
  name = "acc-root"
  root = true
}
`, name)
	}
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		CheckDestroy: func(*terraform.State) error {
			v, err := client.Get[client.Token](context.Background(), srv.Client, client.OpGetToken, id)
			if err != nil && !client.IsNotFound(err) {
				return err
			}
			if err == nil && v.RevokedAt == nil {
				return errors.New("token not revoked on destroy")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: cfg("acc-reader"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("orbit_api_token.reader", "token", regexp.MustCompile(`^orb_`)),
					resource.TestCheckResourceAttr("orbit_api_token.root", "grants.#", "8"),
					capture(&id, "orbit_api_token.reader", "id"),
					func(s *terraform.State) error {
						// The issued token works and is limited to its grants.
						c, err := client.New(client.Options{URL: srv.URL, Token: attrOf(s, "orbit_api_token.reader", "token")})
						if err != nil {
							return err
						}
						if _, err := client.List[client.LabelKey](context.Background(), c, client.OpListLabelKeys, nil); err != nil {
							return fmt.Errorf("reader cannot read: %w", err)
						}
						err = c.Call(context.Background(), client.OpCreateLabelKey, client.LabelKeyInput{Key: "acc_nope", Values: []client.LabelValue{}}, nil, 0)
						if err == nil {
							return errors.New("reader could write")
						}
						if client.Status(err) != http.StatusForbidden {
							return fmt.Errorf("reader write: want 403, got %w", err)
						}
						return nil
					},
				),
			},
			{ResourceName: "orbit_api_token.reader", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"token"}},
			// Any change replaces the token.
			{
				Config: cfg("acc-reader-2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_api_token.reader", plancheck.ResourceActionDestroyBeforeCreate),
					plancheck.ExpectResourceAction("orbit_api_token.root", plancheck.ResourceActionNoop),
				}},
			},
			// Revoked outside Terraform: planned for re-creation.
			{
				PreConfig: func() {
					var cur string
					toks, err := client.List[client.Token](context.Background(), srv.Client, client.Operation{Method: http.MethodGet, Path: "/tokens"}, nil)
					if err != nil {
						t.Fatal(err)
					}
					for _, tk := range toks {
						if tk.Name == "acc-reader-2" {
							cur = tk.ID
						}
					}
					if err := srv.Client.Call(context.Background(), client.OpRevokeToken, nil, nil, 0, cur); err != nil {
						t.Fatal(err)
					}
				},
				Config: cfg("acc-reader-2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_api_token.reader", plancheck.ResourceActionCreate),
				}},
				Check: capture(&id, "orbit_api_token.reader", "id"),
			},
		},
	})
}

func TestAccDataSources(t *testing.T) {
	accOnly(t)
	ctx := context.Background()
	for _, title := range []string{"Acc milk", "Acc bread"} {
		in := map[string]any{"title": title, "labels": map[string]string{"acc_store": "market"}, "tags": []string{"accgroceries"}}
		if err := srv.Client.Do(ctx, http.MethodPost, "/items", in, nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		Steps: []resource.TestStep{
			{
				Config: `
resource "orbit_label_key" "store" {
  key  = "acc_ds_store"
  type = "enum"
  values = [{ value = "market", name = "Market", color = "location" }]
}

resource "orbit_person" "bot" {
  handle = "acc-ds-bot"
  url    = "https://hooks.example.com/ds"
}

data "orbit_label_key" "store" {
  key = orbit_label_key.store.key
}

data "orbit_label_key" "by_id" {
  id = orbit_label_key.store.id
}

data "orbit_label_keys" "all" {
  depends_on = [orbit_label_key.store]
}

data "orbit_view" "inbox" {
  slug = "inbox"
}

data "orbit_views" "all" {}

data "orbit_person" "me" {
  handle = "me"
}

data "orbit_person" "bot" {
  handle = "@${orbit_person.bot.handle}"
}

data "orbit_people" "bots" {
  kind       = "webhook"
  depends_on = [orbit_person.bot]
}

data "orbit_items" "groceries" {
  filter  = "\"accgroceries\" in tags && labels.acc_store == \"market\""
  sort_by = "title:asc"
  limit   = 10
}

data "orbit_integrations_status" "now" {}

output "first_grocery" {
  value = data.orbit_items.groceries.items[0].title
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.orbit_label_key.store", "values.0.name", "Market"),
					resource.TestCheckResourceAttr("data.orbit_label_key.by_id", "key", "acc_ds_store"),
					resource.TestCheckTypeSetElemAttr("data.orbit_label_keys.all", "keys.*", "acc_ds_store"),
					resource.TestCheckResourceAttr("data.orbit_view.inbox", "system", "true"),
					resource.TestCheckTypeSetElemAttr("data.orbit_views.all", "slugs.*", "today"),
					resource.TestCheckResourceAttr("data.orbit_person.me", "kind", "human"),
					resource.TestCheckResourceAttr("data.orbit_person.me", "handle", "me"),
					resource.TestCheckResourceAttr("data.orbit_person.bot", "kind", "webhook"),
					resource.TestCheckResourceAttr("data.orbit_person.bot", "webhook_url", "https://hooks.example.com/ds"),
					resource.TestCheckTypeSetElemAttr("data.orbit_people.bots", "handles.*", "acc-ds-bot"),
					resource.TestCheckResourceAttr("data.orbit_items.groceries", "result_count", "2"),
					resource.TestCheckResourceAttr("data.orbit_items.groceries", "items.0.labels.acc_store", "market"),
					resource.TestCheckResourceAttr("data.orbit_integrations_status.now", "telegram.configured", "false"),
					resource.TestCheckResourceAttr("data.orbit_integrations_status.now", "pulse.enabled", "false"),
					resource.TestCheckResourceAttr("data.orbit_integrations_status.now", "calendar.caldav_configured", "true"),
					resource.TestCheckResourceAttr("data.orbit_integrations_status.now", "calendar.google_configured", "false"),
					resource.TestCheckResourceAttr("data.orbit_integrations_status.now", "calendar.accounts.#", "0"),
					resource.TestCheckResourceAttr("data.orbit_items.groceries", "items.0.links.#", "0"),
				),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownOutputValue("first_grocery", knownvalue.StringExact("Acc bread")),
				},
			},
			{
				Config:      `data "orbit_items" "bad" { filter = "status ==" }`,
				ExpectError: regexp.MustCompile(`(?s)Invalid filter expression.*position`),
			},
		},
	})
}

func TestAccValidation(t *testing.T) {
	accOnly(t)
	res := func(typ string, attrs ...string) string {
		return "resource \"" + typ + "\" \"x\" {\n  " + strings.Join(attrs, "\n  ") + "\n}\n"
	}
	steps := []struct{ cfg, want string }{
		{res("orbit_label_key", `key = "Bad-Key"`), `must be lowercase letters`},
		{res("orbit_label_key", `key = "dup"`, `values = [{ value = "a" }, { value = "a" }]`), `Duplicate label value`},
		{res("orbit_view", `name = "X"`, `sort_by = "due_at"`), `must be field:asc or field:desc`},
		{res("orbit_view", `name = "X"`, `options = "[1]"`), `options must be a JSON object`},
		{res("orbit_person", `handle = "@Bot"`, `url = "https://example.com"`), `lowercase letters`},
		{res("orbit_person", `handle = "bot"`, `url = "https://u:p@example.com"`), `must not contain a user name`},
		{res("orbit_api_token", `name = "x"`, `root = true`, `grants = ["items.read"]`), `grants and root together`},
		{res("orbit_api_token", `name = "x"`, `grants = ["items.delete"]`), `value must be one of`},
		{res("orbit_pulse_rule", `name = "x"`, `subject = "evt.orbit.item.>"`, `fields = { title = "\"x\"" }`), `must not match evt.orbit`},
		{res("orbit_pulse_rule", `name = "x"`, `subject = "evt.shop.>"`, `action = "update_item"`, `fields = { status = "\"done\"" }`), `update_item rules need a target`},
		// A server-side refusal is reported on the attribute (private address).
		{res("orbit_person", `handle = "acc-private"`, `url = "http://10.0.0.1/hook"`), `url: points to a private`},
	}
	var ts []resource.TestStep
	for _, s := range steps {
		ts = append(ts, resource.TestStep{Config: s.cfg, ExpectError: regexp.MustCompile(s.want)})
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: protoV6, Steps: ts})
}

func TestAccPulseRule(t *testing.T) {
	accOnly(t)
	cfg := func(name, titleExpr string) string {
		return fmt.Sprintf(`
resource "orbit_pulse_rule" "review" {
  name    = %q
  subject = "evt.github.pr.>"
  when    = "type == \"github.pr.review_requested.v1\" && payload.requested_reviewer == \"me\""
  fields = {
    title  = %q
    body   = "payload.pull_request.html_url"
    labels = "{\"source\": \"github\", \"repo\": slug(payload.repository)}"
    tags   = "[\"review\"]"
    due_at = "time + duration(\"24h\")"
  }
}

resource "orbit_pulse_rule" "delivered" {
  name    = "Acc delivered"
  subject = "evt.shop.package.delivered"
  action  = "update_item"
  target = {
    by        = "label"
    label_key = "tracking"
    expr      = "payload.tracking"
  }
  fields = {
    status  = "\"done\""
    triaged = "true"
  }
}
`, name, titleExpr)
	}
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		CheckDestroy:             gone(client.OpGetPulseRule, &id),
		Steps: []resource.TestStep{
			{
				Config: cfg("Acc review requests", `"Review: " + payload.pull_request.title`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("orbit_pulse_rule.review", "id", regexp.MustCompile(`^rul_`)),
					resource.TestCheckResourceAttr("orbit_pulse_rule.review", "action", "create_item"),
					resource.TestCheckResourceAttr("orbit_pulse_rule.review", "enabled", "true"),
					resource.TestCheckResourceAttr("orbit_pulse_rule.review", "durable_name", durableName("evt.github.pr.>")),
					resource.TestCheckResourceAttr("orbit_pulse_rule.delivered", "target.by", "label"),
					resource.TestCheckResourceAttrSet("orbit_pulse_rule.review", "owner_id"),
					capture(&id, "orbit_pulse_rule.review", "id"),
				),
			},
			// Import by id and by name.
			{ResourceName: "orbit_pulse_rule.review", ImportState: true, ImportStateVerify: true},
			{ResourceName: "orbit_pulse_rule.delivered", ImportState: true, ImportStateVerify: true, ImportStateId: "Acc delivered"},
			// Drift: disabled in the app; the next apply enables it again.
			{
				PreConfig: func() {
					outside(t, client.OpGetPulseRule, client.OpUpdatePulseRule, id, func(v *client.Rule) any {
						disabled := false
						return client.RuleInput{Name: v.Name, Description: v.Description, Enabled: &disabled, Subject: v.Subject, When: v.When,
							Action: v.Action, Target: v.Target, FallbackCreate: v.FallbackCreate, Fields: v.Fields}
					}, func(v *client.Rule) int64 { return v.Revision })
				},
				Config: cfg("Acc review requests", `"Review: " + payload.pull_request.title`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_pulse_rule.review", plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr("orbit_pulse_rule.review", "enabled", "true"),
			},
			// Expressions are compiled by the server at plan time.
			{
				Config:      cfg("Acc review requests", `"Review: " + payload.pull_request.title +`),
				ExpectError: regexp.MustCompile(`(?s)Invalid expression.*fields\.title.*position`),
			},
			// In-place update.
			{
				Config: cfg("Acc PR reviews", `"PR review: " + payload.pull_request.title`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_pulse_rule.review", plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr("orbit_pulse_rule.review", "name", "Acc PR reviews"),
			},
		},
	})
}
