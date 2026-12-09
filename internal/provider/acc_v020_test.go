package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

func TestAccOAuthClient(t *testing.T) {
	accOnly(t)
	cfg := func(name, method, rotate, scopes string) string {
		return fmt.Sprintf(`
resource "orbit_oauth_client" "app" {
  client_name                = %q
  client_uri                 = "https://app.example.com"
  redirect_uris              = ["http://localhost:3000/callback", "http://127.0.0.1:4000/cb"]
  token_endpoint_auth_method = %q
  rotate                     = { generation = %q }
  %s
}

resource "orbit_oauth_client" "public" {
  client_name   = "Acc public app"
  redirect_uris = ["http://localhost:5000/callback"]
}
`, name, method, rotate, scopes)
	}
	var id, secret, last4 string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		CheckDestroy:             gone(client.OpGetOAuthClient, &id),
		Steps: []resource.TestStep{
			{
				Config: cfg("Acc app", "client_secret_basic", "1", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("orbit_oauth_client.app", "id", regexp.MustCompile(`^ocl_`)),
					resource.TestCheckResourceAttrSet("orbit_oauth_client.app", "client_id"),
					resource.TestMatchResourceAttr("orbit_oauth_client.app", "client_secret", regexp.MustCompile(`^orb_cs_`)),
					resource.TestCheckResourceAttrSet("orbit_oauth_client.app", "secret_last4"),
					resource.TestCheckNoResourceAttr("orbit_oauth_client.app", "secret_rotated_at"),
					resource.TestCheckResourceAttr("orbit_oauth_client.app", "redirect_uris.#", "2"),
					// Omitted scopes store a snapshot of the server's allowlist.
					resource.TestCheckTypeSetElemAttr("orbit_oauth_client.app", "scopes.*", "items.read"),
					resource.TestCheckNoResourceAttr("orbit_oauth_client.public", "client_secret"),
					resource.TestCheckResourceAttr("orbit_oauth_client.public", "token_endpoint_auth_method", "none"),
					capture(&id, "orbit_oauth_client.app", "id"),
					capture(&secret, "orbit_oauth_client.app", "client_secret"),
					capture(&last4, "orbit_oauth_client.app", "secret_last4"),
					func(*terraform.State) error {
						if !strings.HasSuffix(secret, last4) {
							return errors.New("secret_last4 is not the end of the secret")
						}
						return nil
					},
				),
			},
			// Import by id; the secret cannot be read back.
			{ResourceName: "orbit_oauth_client.app", ImportState: true, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"client_secret", "rotate"}},
			// Rename and narrow the scopes in place; the secret stays.
			{
				Config: cfg("Acc app renamed", "client_secret_basic", "1", `scopes = ["items.read"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_oauth_client.app", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("orbit_oauth_client.app", "client_name", "Acc app renamed"),
					resource.TestCheckResourceAttr("orbit_oauth_client.app", "scopes.#", "1"),
					func(s *terraform.State) error {
						if attrOf(s, "orbit_oauth_client.app", "client_secret") != secret {
							return errors.New("secret changed without a rotation")
						}
						return nil
					},
				),
			},
			// Drift: renamed in the app; the next apply sets the name back.
			{
				PreConfig: func() {
					name := "Changed elsewhere"
					outside(t, client.OpGetOAuthClient, client.OpUpdateOAuthClient, id, func(*client.OAuthClient) any {
						return client.OAuthClientPatch{ClientName: &name}
					}, func(v *client.OAuthClient) int64 { return v.Revision })
				},
				Config: cfg("Acc app renamed", "client_secret_basic", "1", `scopes = ["items.read"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_oauth_client.app", plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr("orbit_oauth_client.app", "client_name", "Acc app renamed"),
			},
			// Rotation: a new secret, the old one is gone, the id stays.
			{
				Config: cfg("Acc app renamed", "client_secret_basic", "2", `scopes = ["items.read"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_oauth_client.app", plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue("orbit_oauth_client.app", tfjsonpath.New("client_secret")),
				}},
				Check: func(s *terraform.State) error {
					if attrOf(s, "orbit_oauth_client.app", "secret_rotated_at") == "" {
						return errors.New("secret_rotated_at not set")
					}
					now := attrOf(s, "orbit_oauth_client.app", "client_secret")
					if now == secret || !strings.HasPrefix(now, "orb_cs_") || attrOf(s, "orbit_oauth_client.app", "id") != id ||
						!strings.HasSuffix(now, attrOf(s, "orbit_oauth_client.app", "secret_last4")) {
						return errors.New("secret not rotated")
					}
					return nil
				},
			},
			// The authentication method is fixed at creation: a new value replaces the client.
			{
				Config: cfg("Acc app renamed", "client_secret_post", "2", `scopes = ["items.read"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_oauth_client.app", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr("orbit_oauth_client.app", "token_endpoint_auth_method", "client_secret_post"),
			},
		},
	})
}

// reader is a second user's view of the server.
type reader struct{ c *client.Client }

// sees checks what the user can see: the folders and the view must all be
// visible (want) or none of them.
func (r reader) sees(t *testing.T, folder, child, view string, want bool) error {
	t.Helper()
	ctx := context.Background()
	folders, err := client.List[client.Folder](ctx, r.c, client.OpListViewFolders, nil)
	if err != nil {
		return err
	}
	views, err := client.List[client.View](ctx, r.c, client.OpListViews, nil)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, f := range folders {
		seen[f.ID] = true
	}
	for _, v := range views {
		seen[v.ID] = true
	}
	if got := seen[folder] && seen[child] && seen[view]; got != want {
		return fmt.Errorf("folder, subfolder and view visible = %v, want %v", got, want)
	}
	if want {
		for _, f := range folders {
			if f.ID == folder && !f.ShareRoot {
				return errors.New("shared folder is not a share root")
			}
		}
	}
	return nil
}

// secondUser creates a member the folders can be shared with and a client
// that acts as them.
func secondUser(t *testing.T, username string) (string, reader) {
	t.Helper()
	var out struct {
		ID string `json:"id"`
	}
	in := map[string]any{"username": username, "display_name": "Second " + username, "role": "member"}
	if err := srv.Client.Do(context.Background(), http.MethodPost, "/users", in, &out, 0); err != nil {
		t.Fatal(err)
	}
	tok, err := srv.TokenFor(context.Background(), username)
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.New(client.Options{URL: srv.URL, Token: tok, UserAgent: "acctest-reader"})
	if err != nil {
		t.Fatal(err)
	}
	return out.ID, reader{c}
}

func viewInputOf(v *client.View, folder *string) client.ViewInput {
	return client.ViewInput{Slug: v.Slug, Name: v.Name, Icon: v.Icon, Description: v.Description, Filter: v.Filter, Layout: v.Layout,
		GroupBy: v.GroupBy, Sort: v.Sort, VisibleFields: v.VisibleFields, Options: v.Options, SharedWith: v.SharedWith, FolderID: folder}
}

func TestAccViewFolder(t *testing.T) {
	accOnly(t)
	second, second2 := secondUser(t, "acc-folder-reader")
	cfg := func(childName, shared, folder string) string {
		return fmt.Sprintf(`
resource "orbit_view_folder" "home" {
  name        = "Acc Home"
  icon        = "home"
  description = "Household views"
  shared_with = [%s]
}

resource "orbit_view_folder" "child" {
  name      = %q
  parent_id = orbit_view_folder.home.id
}

resource "orbit_view" "filed" {
  slug      = "acc-filed"
  name      = "Acc filed"
  folder_id = %s
}

# folder_id left out: the placement is not managed.
resource "orbit_view" "loose" {
  slug = "acc-loose"
  name = "Acc loose"
}
`, shared, childName, folder)
	}
	home := `orbit_view_folder.home.id`
	child := `orbit_view_folder.child.id`
	var homeID, childID, filedID, looseID string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		CheckDestroy:             gone(client.OpGetViewFolder, &homeID),
		Steps: []resource.TestStep{
			{
				Config: cfg("Acc Kitchen", fmt.Sprintf("%q", second), child),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("orbit_view_folder.home", "id", regexp.MustCompile(`^vfd_`)),
					resource.TestCheckNoResourceAttr("orbit_view_folder.home", "parent_id"),
					resource.TestCheckResourceAttr("orbit_view_folder.home", "shared_with.#", "1"),
					resource.TestCheckResourceAttr("orbit_view_folder.child", "shared_with.#", "0"),
					resource.TestCheckResourceAttrPair("orbit_view_folder.child", "parent_id", "orbit_view_folder.home", "id"),
					resource.TestCheckResourceAttrPair("orbit_view.filed", "folder_id", "orbit_view_folder.child", "id"),
					resource.TestCheckNoResourceAttr("orbit_view.loose", "folder_id"),
					capture(&homeID, "orbit_view_folder.home", "id"),
					capture(&childID, "orbit_view_folder.child", "id"),
					capture(&filedID, "orbit_view.filed", "id"),
					capture(&looseID, "orbit_view.loose", "id"),
					// The second user sees the shared folder, its subfolder and the view inside, read-only.
					func(*terraform.State) error { return second2.sees(t, homeID, childID, filedID, true) },
				),
			},
			{ResourceName: "orbit_view_folder.home", ImportState: true, ImportStateVerify: true},
			{ResourceName: "orbit_view_folder.child", ImportState: true, ImportStateVerify: true},
			{ResourceName: "orbit_view.filed", ImportState: true, ImportStateVerify: true},
			// Unmanaged placement: a view moved in the app stays; a managed one moves back.
			{
				PreConfig: func() {
					elsewhere := homeID
					top := ""
					outside(t, client.OpGetView, client.OpUpdateView, looseID, func(v *client.View) any { return viewInputOf(v, &elsewhere) },
						func(v *client.View) int64 { return v.Revision })
					outside(t, client.OpGetView, client.OpUpdateView, filedID, func(v *client.View) any { return viewInputOf(v, &top) },
						func(v *client.View) int64 { return v.Revision })
				},
				Config: cfg("Acc Kitchen", fmt.Sprintf("%q", second), child),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_view.filed", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("orbit_view.loose", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("orbit_view.filed", "folder_id", "orbit_view_folder.child", "id"),
					resource.TestCheckResourceAttrPair("orbit_view.loose", "folder_id", "orbit_view_folder.home", "id"),
				),
			},
			// Move the view up a folder (it goes last there), rename and unshare in place.
			{
				Config: cfg("Acc Kitchen 2", "", home),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_view_folder.home", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("orbit_view_folder.child", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("orbit_view.filed", plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue("orbit_view.filed", tfjsonpath.New("position")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("orbit_view_folder.home", "shared_with.#", "0"),
					resource.TestCheckResourceAttr("orbit_view_folder.child", "name", "Acc Kitchen 2"),
					func(*terraform.State) error { return second2.sees(t, homeID, childID, filedID, false) },
					resource.TestCheckResourceAttrPair("orbit_view.filed", "folder_id", "orbit_view_folder.home", "id"),
				),
			},
			// "" puts the view at the top level.
			{
				Config: cfg("Acc Kitchen 2", "", `""`),
				Check:  resource.TestCheckResourceAttr("orbit_view.filed", "folder_id", ""),
			},
		},
	})
}

// Moving an existing view and an existing folder into a folder created in the
// same apply: their folder_id / parent_id are unknown at plan time.
func TestAccViewFolderMoveIntoNew(t *testing.T) {
	accOnly(t)
	cfg := func(withDest bool) string {
		dest, folderID, parentID := "", "", ""
		if withDest {
			dest = `resource "orbit_view_folder" "dest" {
  name = "Acc Dest"
}`
			folderID = "folder_id = orbit_view_folder.dest.id"
			parentID = "parent_id = orbit_view_folder.dest.id"
		}
		return fmt.Sprintf(`
%s

resource "orbit_view_folder" "mover" {
  name = "Acc Mover"
  %s
}

resource "orbit_view" "mover" {
  slug = "acc-mover"
  name = "Acc mover"
  %s
}
`, dest, parentID, folderID)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		Steps: []resource.TestStep{
			{Config: cfg(false)},
			{
				Config: cfg(true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("orbit_view.mover", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("orbit_view_folder.mover", plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue("orbit_view.mover", tfjsonpath.New("position")),
					plancheck.ExpectUnknownValue("orbit_view_folder.mover", tfjsonpath.New("position")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("orbit_view.mover", "folder_id", "orbit_view_folder.dest", "id"),
					resource.TestCheckResourceAttrPair("orbit_view_folder.mover", "parent_id", "orbit_view_folder.dest", "id"),
				),
			},
		},
	})
}

func TestAccViewFolderDataSources(t *testing.T) {
	accOnly(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6,
		Steps: []resource.TestStep{{
			Config: `
resource "orbit_view_folder" "ds" {
  name = "Acc DS Folder"
}

resource "orbit_view" "ds" {
  name      = "Acc DS View"
  folder_id = orbit_view_folder.ds.id
}

data "orbit_view_folder" "by_id" {
  id = orbit_view_folder.ds.id
}

data "orbit_view_folder" "by_name" {
  name       = orbit_view_folder.ds.name
  depends_on = [orbit_view.ds]
}

data "orbit_view_folders" "all" {
  depends_on = [orbit_view_folder.ds]
}

data "orbit_view" "ds" {
  id = orbit_view.ds.id
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.orbit_view_folder.by_id", "name", "Acc DS Folder"),
				resource.TestCheckResourceAttr("data.orbit_view_folder.by_id", "depth", "1"),
				resource.TestCheckResourceAttr("data.orbit_view_folder.by_id", "parent_id", ""),
				resource.TestCheckResourceAttrPair("data.orbit_view_folder.by_name", "id", "orbit_view_folder.ds", "id"),
				resource.TestCheckResourceAttr("data.orbit_view_folder.by_name", "view_count", "1"),
				resource.TestCheckTypeSetElemNestedAttrs("data.orbit_view_folders.all", "folders.*", map[string]string{"name": "Acc DS Folder"}),
				resource.TestCheckResourceAttrPair("data.orbit_view.ds", "folder_id", "orbit_view_folder.ds", "id"),
			),
		}},
	})
}
