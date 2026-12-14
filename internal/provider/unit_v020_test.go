package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

const oauthClientJSON = `{"id":"ocl_1","client_id":"cid_1","kind":"static","client_name":"App","redirect_uris":["http://localhost:3000/cb"],
	"grant_types":["authorization_code"],"scopes":["items.read","items.write"],"token_endpoint_auth_method":"client_secret_basic",
	"secret_last4":"wxyz","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z","revision":%d%s}`

func oauthClientBody(rev int, extra string) string {
	return strings.Replace(strings.Replace(oauthClientJSON, "%d", itoa(rev), 1), "%s", extra, 1)
}

func oauthClientState() oauthClientModel {
	m := oauthClientModel{Rotate: types.MapValueMust(types.StringType, map[string]attr.Value{"n": types.StringValue("1")}),
		ClientSecret: types.StringValue("orb_cs_old")}
	var v client.OAuthClient
	_ = json.Unmarshal([]byte(oauthClientBody(2, "")), &v)
	m.from(&v)
	return m
}

func TestReadRemovesDeletedFoldersAndClients(t *testing.T) {
	ctx := context.Background()
	notFound := always(http.StatusNotFound, `{"error":{"code":"not_found","message":"gone"}}`)
	st := oauthClientState()
	tests := []struct {
		name, route string
		r           resource.Resource
		model       any
	}{
		{"folder", "GET /view-folders/vfd_1", &folderResource{}, &folderModel{ID: types.StringValue("vfd_1"),
			SharedWith: types.SetValueMust(types.StringType, nil)}},
		{"oauth client", "GET /oauth/clients/ocl_1", &oauthClientResource{}, &st},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){tt.route: notFound})
			tt.r.(resource.ResourceWithConfigure).Configure(ctx, resource.ConfigureRequest{ProviderData: c}, &resource.ConfigureResponse{})
			s := schemaOf(t, tt.r)
			state := tfsdk.State{Schema: s, Raw: rawOf(t, s, tt.model)}
			resp := resource.ReadResponse{State: state}
			tt.r.Read(ctx, resource.ReadRequest{State: state}, &resp)
			noErrors(t, resp.Diagnostics)
			if !resp.State.Raw.IsNull() {
				t.Fatal("deleted object kept in state")
			}
		})
	}
}

// TestOAuthClientUpdatePatchesOnlyChangesAndRotates checks that a rename does
// not send redirect URIs or scopes (the server drops pending authorization
// requests for those), that a rotation sends the revision as If-Match and
// keeps the new secret, and that a plain update keeps the old one.
func TestOAuthClientUpdatePatchesOnlyChangesAndRotates(t *testing.T) {
	ctx := context.Background()
	api, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){
		"PATCH /oauth/clients/ocl_1":              always(200, strings.Replace(oauthClientBody(3, ""), `"client_name":"App"`, `"client_name":"Renamed"`, 1)),
		"POST /oauth/clients/ocl_1/rotate-secret": always(200, oauthClientBody(4, `,"client_secret":"orb_cs_new"`)),
		"GET /oauth/clients/ocl_1":                always(200, oauthClientBody(4, "")),
	})
	r := &oauthClientResource{withClient{c}}
	s := schemaOf(t, r)
	run := func(plan oauthClientModel, state oauthClientModel) oauthClientModel {
		resp := resource.UpdateResponse{State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &state)}}
		r.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan{Schema: s, Raw: rawOf(t, s, &plan)},
			State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &state)}}, &resp)
		noErrors(t, resp.Diagnostics)
		var got oauthClientModel
		noErrors(t, resp.State.Get(ctx, &got))
		return got
	}
	state := oauthClientState()
	plan := state
	plan.ClientName = types.StringValue("Renamed")
	got := run(plan, state)
	if got.ClientName.ValueString() != "Renamed" || got.ClientSecret.ValueString() != "orb_cs_old" {
		t.Fatalf("state %+v", got)
	}
	var patch map[string]any
	for _, rq := range api.requests {
		if rq.Method == http.MethodPatch {
			_ = json.Unmarshal([]byte(rq.Body), &patch)
			if rq.IfMatch != `"r2"` {
				t.Fatalf("If-Match %s", rq.IfMatch)
			}
		}
	}
	if len(patch) != 1 || patch["client_name"] != "Renamed" {
		t.Fatalf("patch %v: only the name changed", patch)
	}
	plan = state
	plan.Rotate = types.MapValueMust(types.StringType, map[string]attr.Value{"n": types.StringValue("2")})
	plan.ClientSecret, plan.SecretLast4, plan.SecretRotatedAt = types.StringUnknown(), types.StringUnknown(), types.StringUnknown()
	got = run(plan, state)
	if got.ClientSecret.ValueString() != "orb_cs_new" || got.Revision.ValueInt64() != 4 {
		t.Fatalf("rotated state %+v", got)
	}
	if ifm := api.ifMatches(http.MethodPost); len(ifm) != 1 || ifm[0] != `"r2"` {
		t.Fatalf("rotate If-Match %v", ifm)
	}
}

func TestOAuthClientValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &oauthClientResource{}
	s := schemaOf(t, r)
	base := func() oauthClientModel {
		return oauthClientModel{ClientName: types.StringValue("App"), RedirectURIs: setOf([]string{"http://localhost/cb"}),
			TokenEndpointAuthMethod: types.StringValue("client_secret_basic"), Scopes: types.SetNull(types.StringType),
			Rotate: types.MapNull(types.StringType)}
	}
	check := func(m oauthClientModel) bool {
		resp := resource.ValidateConfigResponse{}
		r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: rawOf(t, s, &m)}}, &resp)
		return resp.Diagnostics.HasError()
	}
	if check(base()) {
		t.Fatal("valid config rejected")
	}
	m := base()
	m.Scopes = setOf([]string{"items.write"})
	if !check(m) {
		t.Fatal("scopes without items.read accepted")
	}
	m = base()
	m.TokenEndpointAuthMethod = types.StringNull()
	m.Rotate = types.MapValueMust(types.StringType, map[string]attr.Value{"n": types.StringValue("1")})
	if !check(m) {
		t.Fatal("rotate on a public client accepted")
	}
	m.TokenEndpointAuthMethod = types.StringUnknown()
	if check(m) {
		t.Fatal("unknown method rejected")
	}
}

func TestOAuthClientImportRejectsDynamicClients(t *testing.T) {
	ctx := context.Background()
	_, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){
		"GET /oauth/clients/ocl_dyn": always(200, strings.Replace(oauthClientBody(1, ""), `"kind":"static"`, `"kind":"dcr"`, 1)),
	})
	r := &oauthClientResource{withClient{c}}
	s := schemaOf(t, r)
	resp := resource.ImportStateResponse{State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &oauthClientModel{RedirectURIs: types.SetNull(types.StringType), Scopes: types.SetNull(types.StringType),
		Rotate: types.MapNull(types.StringType)})}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "ocl_dyn"}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a dynamic client was imported")
	}
}

func TestFolderRequests(t *testing.T) {
	ctx := context.Background()
	folder := `{"id":"vfd_1","owner_id":"usr_1","parent_id":%s,"name":"Home","icon":"","description":"","position":2,"shared_with":["usr_b","usr_a"],
		"share_root":false,"depth":1,"view_count":0,"revision":5,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`
	api, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){
		"POST /view-folders":         always(201, strings.Replace(folder, "%s", "null", 1)),
		"PUT /view-folders/vfd_1":    always(200, strings.Replace(folder, "%s", `"vfd_p"`, 1)),
		"GET /view-folders/vfd_1":    always(200, strings.Replace(folder, "%s", `"vfd_p"`, 1)),
		"DELETE /view-folders/vfd_1": always(200, `{"deleted_folders":["vfd_1"],"deleted_views":[],"moved_folders":[],"moved_views":["viw_1"]}`),
	})
	r := &folderResource{withClient{c}}
	s := schemaOf(t, r)
	plan := folderModel{ID: types.StringUnknown(), Name: types.StringValue("Home"), Icon: types.StringValue(""), Description: types.StringValue(""),
		ParentID: types.StringNull(), Position: types.Int64Unknown(), SharedWith: setOf([]string{"usr_b", "usr_a"}),
		OwnerID: types.StringUnknown(), Revision: types.Int64Unknown()}
	cresp := resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &folderModel{SharedWith: types.SetNull(types.StringType)})}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: rawOf(t, s, &plan)}}, &cresp)
	noErrors(t, cresp.Diagnostics)
	var created folderModel
	noErrors(t, cresp.State.Get(ctx, &created))
	if !created.ParentID.IsNull() || created.Position.ValueInt64() != 2 || !created.SharedWith.Equal(setOf([]string{"usr_a", "usr_b"})) {
		t.Fatalf("created %+v", created)
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(api.requests[0].Body), &sent)
	if p, ok := sent["parent_id"]; !ok || p != "" || sent["position"] != nil {
		t.Fatalf("create body %v: the top level is sent as an empty parent_id and no position", sent)
	}
	// Moving into a parent sends it; destroying never asks to delete views.
	upd := created
	upd.ParentID = types.StringValue("vfd_p")
	uresp := resource.UpdateResponse{State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &created)}}
	r.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan{Schema: s, Raw: rawOf(t, s, &upd)}, State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &created)}}, &uresp)
	noErrors(t, uresp.Diagnostics)
	var dresp resource.DeleteResponse
	r.Delete(ctx, resource.DeleteRequest{State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &created)}}, &dresp)
	noErrors(t, dresp.Diagnostics)
	for _, rq := range api.requests {
		if rq.Method == http.MethodDelete && strings.Contains(rq.Path, "?") {
			t.Fatalf("delete %s must not set delete_views", rq.Path)
		}
	}
}

func TestViewFolderIDState(t *testing.T) {
	top := viewModel{FolderID: types.StringNull()}
	top.from(&client.View{ID: "viw_1"})
	if !top.FolderID.IsNull() {
		t.Fatalf("top level view: %v", top.FolderID)
	}
	empty := viewModel{FolderID: types.StringValue("")}
	empty.from(&client.View{ID: "viw_1"})
	if empty.FolderID.IsNull() || empty.FolderID.ValueString() != "" {
		t.Fatalf("configured empty folder_id lost: %v", empty.FolderID)
	}
	f := "vfd_1"
	filed := viewModel{FolderID: types.StringUnknown()}
	filed.from(&client.View{ID: "viw_1", FolderID: &f})
	if filed.FolderID.ValueString() != "vfd_1" {
		t.Fatalf("filed view: %v", filed.FolderID)
	}
	// folder_id is sent only when configured.
	in := (&viewModel{Name: types.StringValue("x"), VisibleFields: emptyList(types.StringType), SharedWith: setOf(nil)}).input(
		context.Background(), new(diagnostics), types.StringNull(), types.ObjectNull(iconStyleAttrTypes))
	if in.FolderID != nil {
		t.Fatal("unconfigured folder_id sent")
	}
	in = (&viewModel{Name: types.StringValue("x"), VisibleFields: emptyList(types.StringType), SharedWith: setOf(nil)}).input(
		context.Background(), new(diagnostics), types.StringValue(""), types.ObjectNull(iconStyleAttrTypes))
	if in.FolderID == nil || *in.FolderID != "" {
		t.Fatal("empty folder_id (top level) not sent")
	}
}
