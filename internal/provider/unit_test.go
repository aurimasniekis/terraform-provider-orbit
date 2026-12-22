package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// ---------- helpers ----------

type request struct {
	Method, Path, IfMatch, Body string
}

// fakeAPI serves canned responses keyed by "METHOD /path" and records
// every request. A handler may be called several times; calls counts them.
type fakeAPI struct {
	mu       sync.Mutex
	requests []request
	calls    map[string]int
	routes   map[string]func(n int, r *http.Request) (int, string)
}

func newFakeAPI(t *testing.T, routes map[string]func(n int, r *http.Request) (int, string)) (*fakeAPI, *client.Client) {
	t.Helper()
	f := &fakeAPI{calls: map[string]int{}, routes: routes}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		key := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1")
		f.mu.Lock()
		f.requests = append(f.requests, request{Method: r.Method, Path: r.URL.Path, IfMatch: r.Header.Get("If-Match"), Body: string(body)})
		n := f.calls[key]
		f.calls[key]++
		h := f.routes[key]
		f.mu.Unlock()
		if h == nil {
			t.Errorf("unexpected request %s", key)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		status, out := h(n, r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(client.Options{URL: srv.URL, Token: "orb_test_token", UserAgent: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func (f *fakeAPI) ifMatches(method string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if r.Method == method {
			out = append(out, r.IfMatch)
		}
	}
	return out
}

func always(status int, body string) func(int, *http.Request) (int, string) {
	return func(int, *http.Request) (int, string) { return status, body }
}

func schemaOf(t *testing.T, r resource.Resource) rschema.Schema {
	t.Helper()
	var sr resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &sr)
	return sr.Schema
}

func rawOf(t *testing.T, s rschema.Schema, m any) tftypes.Value {
	t.Helper()
	// A zero types.Object has no attribute types; fixtures leave icon_style out.
	if v := reflect.ValueOf(m); v.Kind() == reflect.Pointer && v.Elem().Kind() == reflect.Struct {
		if f := v.Elem().FieldByName("IconStyle"); f.IsValid() && f.CanSet() && f.Type() == reflect.TypeOf(types.Object{}) && f.Interface().(types.Object).IsNull() && len(f.Interface().(types.Object).AttributeTypes(context.Background())) == 0 {
			f.Set(reflect.ValueOf(types.ObjectNull(iconStyleAttrTypes)))
		}
	}
	st := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
	if d := st.Set(context.Background(), m); d.HasError() {
		t.Fatal(d)
	}
	return st.Raw
}

func noErrors(t *testing.T, d diag.Diagnostics) {
	t.Helper()
	if d.HasError() {
		t.Fatal(d)
	}
}

func emptyList(et attr.Type) types.List { return types.ListValueMust(et, []attr.Value{}) }

const labelKeyJSON = `{"id":"lbk_1","key":"urgency","name":"Urgency","type":"enum","icon":"flame","position":0,"item_count":3,
	"values":[{"value":"high","name":"High","color":"urgent"},{"value":"low","name":"low","color":"neutral"}],"revision":%d,
	"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`

func labelKeyBody(rev int) string { return strings.Replace(labelKeyJSON, "%d", itoa(rev), 1) }

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func labelKeyState(t *testing.T, rev int64) labelKeyModel {
	t.Helper()
	m := labelKeyModel{ID: types.StringValue("lbk_1"), Values: types.ListNull(labelValueType)}
	var v client.LabelKey
	if err := json.Unmarshal([]byte(labelKeyBody(int(rev))), &v); err != nil {
		t.Fatal(err)
	}
	var d diag.Diagnostics
	m.from(context.Background(), &v, &d)
	noErrors(t, d)
	return m
}

// ---------- 404 drift ----------

func TestReadRemovesDeletedObjects(t *testing.T) {
	ctx := context.Background()
	notFound := always(http.StatusNotFound, `{"error":{"code":"not_found","message":"label key not found"}}`)
	tests := []struct {
		name  string
		route string
		r     resource.Resource
		model any
	}{
		{name: "label key", route: "GET /label-keys/lbk_1", r: &labelKeyResource{}, model: ptr(labelKeyState(t, 1))},
		{name: "view", route: "GET /views/viw_1", r: &viewResource{}, model: &viewModel{ID: types.StringValue("viw_1"),
			VisibleFields: emptyList(types.StringType), SharedWith: types.SetValueMust(types.StringType, nil)}},
		{name: "person", route: "GET /people/per_1", r: &personResource{}, model: &personModel{ID: types.StringValue("per_1"),
			HeadersWO: types.MapNull(types.StringType), HeaderNames: types.SetNull(types.StringType), Rotate: types.MapNull(types.StringType)}},
		{name: "token", route: "GET /tokens/tok_1", r: &tokenResource{}, model: &tokenModel{ID: types.StringValue("tok_1"),
			Grants: types.SetNull(types.StringType)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){tt.route: notFound})
			tt.r.(resource.ResourceWithConfigure).Configure(ctx, resource.ConfigureRequest{ProviderData: c}, &resource.ConfigureResponse{})
			s := schemaOf(t, tt.r)
			st := tfsdk.State{Schema: s, Raw: rawOf(t, s, tt.model)}
			resp := resource.ReadResponse{State: st}
			tt.r.Read(ctx, resource.ReadRequest{State: st}, &resp)
			noErrors(t, resp.Diagnostics)
			if !resp.State.Raw.IsNull() {
				t.Fatal("deleted object kept in state")
			}
		})
	}
}

func TestReadRemovesRevokedToken(t *testing.T) {
	ctx := context.Background()
	_, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){
		"GET /tokens/tok_1": always(200, `{"id":"tok_1","name":"x","owner_id":"usr_1","prefix":"orb_x","last4":"abcd","grants":["items.read"],
			"root":false,"created_at":"2026-01-01T00:00:00Z","revoked_at":"2026-02-01T00:00:00Z"}`),
	})
	r := &tokenResource{withClient{c}}
	s := schemaOf(t, r)
	st := tfsdk.State{Schema: s, Raw: rawOf(t, s, &tokenModel{ID: types.StringValue("tok_1"), Grants: types.SetNull(types.StringType)})}
	resp := resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, &resp)
	noErrors(t, resp.Diagnostics)
	if !resp.State.Raw.IsNull() {
		t.Fatal("revoked token kept in state")
	}
}

func ptr[T any](v T) *T { return &v }

// ---------- 412: one re-read and retry ----------

func TestUpdateRetriesOnceAfterPreconditionFailed(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name        string
		putStatuses []int
		wantErr     string
		wantIfMatch []string
	}{
		{name: "retry succeeds", putStatuses: []int{412, 200}, wantIfMatch: []string{`"r1"`, `"r5"`}},
		{name: "second 412 fails", putStatuses: []int{412, 412}, wantErr: "changed outside Terraform", wantIfMatch: []string{`"r1"`, `"r5"`}},
		{name: "no 412, no retry", putStatuses: []int{200}, wantIfMatch: []string{`"r1"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){
				"GET /label-keys/lbk_1": always(200, labelKeyBody(5)),
				"PUT /label-keys/lbk_1": func(n int, _ *http.Request) (int, string) {
					if tt.putStatuses[n] == 412 {
						return 412, `{"error":{"code":"precondition_failed","message":"the object was modified since it was read"}}`
					}
					return 200, labelKeyBody(6)
				},
			})
			r := &labelKeyResource{withClient{c}}
			s := schemaOf(t, r)
			state := labelKeyState(t, 1)
			plan := state
			plan.Name = types.StringValue("Urgency")
			resp := resource.UpdateResponse{State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &state)}}
			r.Update(ctx, resource.UpdateRequest{
				Plan:  tfsdk.Plan{Schema: s, Raw: rawOf(t, s, &plan)},
				State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &state)},
			}, &resp)
			if got := api.ifMatches(http.MethodPut); strings.Join(got, ",") != strings.Join(tt.wantIfMatch, ",") {
				t.Fatalf("If-Match %v, want %v", got, tt.wantIfMatch)
			}
			if tt.wantErr != "" {
				if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), tt.wantErr) {
					t.Fatalf("diagnostics %v", resp.Diagnostics)
				}
				return
			}
			noErrors(t, resp.Diagnostics)
			if wantWarn := len(tt.putStatuses) > 1; (resp.Diagnostics.WarningsCount() == 1) != wantWarn {
				t.Fatalf("warnings %v", resp.Diagnostics)
			}
			var got labelKeyModel
			noErrors(t, resp.State.Get(ctx, &got))
			if got.Revision.ValueInt64() != 6 {
				t.Fatalf("revision %d", got.Revision.ValueInt64())
			}
		})
	}
}

func TestDeleteRetriesOnceAndIgnoresGone(t *testing.T) {
	ctx := context.Background()
	api, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){
		"GET /label-keys/lbk_1": always(200, labelKeyBody(9)),
		"DELETE /label-keys/lbk_1": func(n int, _ *http.Request) (int, string) {
			if n == 0 {
				return 412, `{"error":{"code":"precondition_failed","message":"stale"}}`
			}
			return 204, ""
		},
	})
	r := &labelKeyResource{withClient{c}}
	s := schemaOf(t, r)
	state := labelKeyState(t, 1)
	var resp resource.DeleteResponse
	r.Delete(ctx, resource.DeleteRequest{State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &state)}}, &resp)
	noErrors(t, resp.Diagnostics)
	if got := api.ifMatches(http.MethodDelete); strings.Join(got, ",") != `"r1","r9"` {
		t.Fatalf("If-Match %v", got)
	}
}

// ---------- built-in views ----------

func TestDeletingBuiltInViewOnlyForgetsIt(t *testing.T) {
	ctx := context.Background()
	api, c := newFakeAPI(t, nil)
	r := &viewResource{withClient{c}}
	s := schemaOf(t, r)
	m := viewModel{ID: types.StringValue("viw_inbox"), Slug: types.StringValue("inbox"), System: types.BoolValue(true),
		VisibleFields: emptyList(types.StringType), SharedWith: types.SetValueMust(types.StringType, nil)}
	var resp resource.DeleteResponse
	r.Delete(ctx, resource.DeleteRequest{State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &m)}}, &resp)
	noErrors(t, resp.Diagnostics)
	if resp.Diagnostics.WarningsCount() != 1 || len(api.requests) != 0 {
		t.Fatalf("warnings %v, requests %v", resp.Diagnostics, api.requests)
	}
}

func TestCreatingBuiltInViewFailsAtPlan(t *testing.T) {
	ctx := context.Background()
	r := &viewResource{}
	s := schemaOf(t, r)
	m := viewModel{Slug: types.StringValue("today"), Name: types.StringValue("Today"), Filter: types.StringValue(""),
		VisibleFields: emptyList(types.StringType), SharedWith: types.SetValueMust(types.StringType, nil),
		ID: types.StringUnknown(), System: types.BoolUnknown(), OwnerID: types.StringUnknown(), Revision: types.Int64Unknown(),
		Position: types.Int64Unknown()}
	raw := rawOf(t, s, &m)
	resp := resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: raw}}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{Plan: tfsdk.Plan{Schema: s, Raw: raw}, Config: tfsdk.Config{Schema: s, Raw: raw},
		State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}}, &resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "terraform import") {
		t.Fatalf("%v", resp.Diagnostics)
	}
}

// ---------- plan-time filter validation ----------

func TestFilterValidatedAtPlanTime(t *testing.T) {
	ctx := context.Background()
	api, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){
		"POST /filters/validate": func(_ int, r *http.Request) (int, string) {
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), "nope") {
				return 200, `{"ok":false,"message":"unknown field nope","position":20}`
			}
			return 200, `{"ok":true}`
		},
	})
	r := &viewResource{withClient{c}}
	s := schemaOf(t, r)
	for _, tt := range []struct {
		filter, want string
	}{
		{filter: `status != "done" && nope == 1`, want: "unknown field nope (at position 20)\n\n  status != \"done\" && nope == 1\n                      ^"},
		{filter: `status != "done"`},
		{filter: ``},
	} {
		m := viewModel{Slug: types.StringUnknown(), Name: types.StringValue("X"), Filter: types.StringValue(tt.filter),
			VisibleFields: emptyList(types.StringType), SharedWith: types.SetValueMust(types.StringType, nil),
			ID: types.StringUnknown(), System: types.BoolUnknown(), OwnerID: types.StringUnknown(), Revision: types.Int64Unknown(),
			Position: types.Int64Unknown()}
		raw := rawOf(t, s, &m)
		resp := resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: raw}}
		r.ModifyPlan(ctx, resource.ModifyPlanRequest{Plan: tfsdk.Plan{Schema: s, Raw: raw}, Config: tfsdk.Config{Schema: s, Raw: raw},
			State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}}, &resp)
		if tt.want == "" {
			noErrors(t, resp.Diagnostics)
			continue
		}
		if !resp.Diagnostics.HasError() {
			t.Fatalf("%q accepted: %v", tt.filter, resp.Diagnostics)
		}
		d := resp.Diagnostics.Errors()[0]
		if wp, ok := d.(diag.DiagnosticWithPath); !ok || !wp.Path().Equal(path.Root("filter")) || d.Detail() != tt.want {
			t.Fatalf("%q: %v\n%s", tt.filter, d, d.Detail())
		}
	}
	if api.calls["POST /filters/validate"] != 2 {
		t.Fatalf("validate calls %d (empty filters must not be sent)", api.calls["POST /filters/validate"])
	}
}

func TestFilterMessagePositionsAreUTF16(t *testing.T) {
	// "😀" is two UTF-16 units: position 17 is the rune at index 16 ("x").
	got := filterMessage("title == \"😀\" && x", "bad", 17)
	if !strings.HasSuffix(got, "  title == \"😀\" && x\n"+strings.Repeat(" ", 18)+"^") {
		t.Fatalf("%q", got)
	}
	got = filterMessage("a &&\nb ==", "unexpected end", 9)
	if !strings.HasSuffix(got, "\n  b ==\n      ^") {
		t.Fatalf("%q", got)
	}
	if filterMessage("x", "m", -1) != "m" {
		t.Fatal("no position")
	}
}

// ---------- person: rotation and headers ----------

func personPlanModel() personModel {
	return personModel{ID: types.StringValue("per_1"), Handle: types.StringValue("home-bot"), DisplayName: types.StringValue("Home bot"),
		URL: types.StringValue("https://hooks.example.com/orbit"), Enabled: types.BoolValue(true), When: types.StringValue(""),
		Color: types.StringValue("mcp"), Icon: types.StringValue("bot"), HeadersWO: types.MapNull(types.StringType),
		HeaderNames: setOf([]string{}), Rotate: types.MapNull(types.StringType), Secret: types.StringValue("whsec_old"),
		PreviousSecretExpiresAt: types.StringNull(), DisabledReason: types.StringValue(""), Revision: types.Int64Value(1)}
}

func TestPersonPlanRotationAndHeaderNames(t *testing.T) {
	ctx := context.Background()
	r := &personResource{}
	s := schemaOf(t, r)
	state := personPlanModel()
	plan := state
	plan.Rotate = types.MapValueMust(types.StringType, map[string]attr.Value{"at": types.StringValue("2027-01")})
	cfg := plan
	cfg.HeadersWO = types.MapValueMust(types.StringType, map[string]attr.Value{"x-api-key": types.StringValue("secret-value")})
	resp := resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: rawOf(t, s, &plan)}}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{Plan: tfsdk.Plan{Schema: s, Raw: rawOf(t, s, &plan)},
		Config: tfsdk.Config{Schema: s, Raw: rawOf(t, s, &cfg)}, State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &state)}}, &resp)
	noErrors(t, resp.Diagnostics)
	var got personModel
	noErrors(t, resp.Plan.Get(ctx, &got))
	if !got.Secret.IsUnknown() || !got.PreviousSecretExpiresAt.IsUnknown() {
		t.Fatal("rotation does not plan a new secret")
	}
	if !got.HeaderNames.Equal(setOf([]string{"X-Api-Key"})) {
		t.Fatalf("header names %v", got.HeaderNames)
	}
	if !got.HeadersWO.IsNull() {
		t.Fatal("write-only value in plan")
	}
	// Null and empty rotate maps are the same: no rotation.
	plan.Rotate = types.MapValueMust(types.StringType, map[string]attr.Value{})
	resp = resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: rawOf(t, s, &plan)}}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{Plan: tfsdk.Plan{Schema: s, Raw: rawOf(t, s, &plan)},
		Config: tfsdk.Config{Schema: s, Raw: rawOf(t, s, &plan)}, State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &state)}}, &resp)
	noErrors(t, resp.Plan.Get(ctx, &got))
	if got.Secret.ValueString() != "whsec_old" {
		t.Fatal("empty rotate map rotated the secret")
	}
}

func TestPersonUpdateRotatesAndSendsHeaders(t *testing.T) {
	ctx := context.Background()
	person := `{"id":"per_1","handle":"home-bot","display_name":"Home bot","kind":"webhook","color":"mcp","icon":"bot",
		"webhook":{"url":"https://hooks.example.com/orbit","enabled":true,"when":"","header_names":["X-Api-Key"]},
		"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z","revision":%d%s}`
	body := func(rev int, extra string) string {
		return strings.Replace(strings.Replace(person, "%d", itoa(rev), 1), "%s", extra, 1)
	}
	api, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){
		"PATCH /people/per_1":               always(200, body(2, "")),
		"POST /people/per_1/rotate-secret":  always(200, body(3, `,"secret":"whsec_new"`)),
		"GET /people/per_1":                 always(200, body(3, "")),
		"POST /filters/validate":            always(200, `{"ok":true}`),
		"DELETE /people/per_1":              always(204, ""),
		"POST /people/per_1/test-not-found": always(404, ""),
	})
	r := &personResource{withClient{c}}
	s := schemaOf(t, r)
	state := personPlanModel()
	plan := state
	plan.Rotate = types.MapValueMust(types.StringType, map[string]attr.Value{"n": types.StringValue("1")})
	plan.HeaderNames = setOf([]string{"X-Api-Key"})
	plan.Secret = types.StringUnknown()
	plan.Revision = types.Int64Unknown()
	cfg := plan
	cfg.HeadersWO = types.MapValueMust(types.StringType, map[string]attr.Value{"X-Api-Key": types.StringValue("k-123")})
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &state)}}
	r.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan{Schema: s, Raw: rawOf(t, s, &plan)},
		Config: tfsdk.Config{Schema: s, Raw: rawOf(t, s, &cfg)}, State: tfsdk.State{Schema: s, Raw: rawOf(t, s, &state)}}, &resp)
	noErrors(t, resp.Diagnostics)
	var got personModel
	noErrors(t, resp.State.Get(ctx, &got))
	if got.Secret.ValueString() != "whsec_new" || got.Revision.ValueInt64() != 3 || !got.HeadersWO.IsNull() {
		t.Fatalf("state %+v", got)
	}
	var patch map[string]any
	for _, rq := range api.requests {
		if rq.Method == http.MethodPatch {
			_ = json.Unmarshal([]byte(rq.Body), &patch)
		}
	}
	if h, _ := patch["headers"].(map[string]any); h["X-Api-Key"] != "k-123" || len(patch) != 1 {
		t.Fatalf("patch %v (only headers changed)", patch)
	}
	if got := api.ifMatches(http.MethodPost); len(got) != 1 || got[0] != `"r2"` {
		t.Fatalf("rotate If-Match %v", got)
	}
}

// ---------- round trips ----------

// TestStateRoundTrip checks that a server object written to state and read
// back is unchanged, and that a second refresh of the same object plans no
// difference (no state upgrade needed, no spurious drift).
func TestStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	t.Run("label key", func(t *testing.T) {
		m := labelKeyState(t, 4)
		var vals []labelValueModel
		noErrors(t, m.Values.ElementsAs(ctx, &vals, false))
		// "low" has the name "low": it stays null unless configured.
		if vals[0].Name.ValueString() != "High" || !vals[1].Name.IsNull() || vals[1].Color.ValueString() != "neutral" {
			t.Fatalf("values %+v", vals)
		}
		s := schemaOf(t, &labelKeyResource{})
		st := tfsdk.State{Schema: s, Raw: rawOf(t, s, &m)}
		var back labelKeyModel
		noErrors(t, st.Get(ctx, &back))
		var v client.LabelKey
		_ = json.Unmarshal([]byte(labelKeyBody(4)), &v)
		var d diag.Diagnostics
		back.from(ctx, &v, &d)
		if !rawOf(t, s, &back).Equal(st.Raw) {
			t.Fatal("refresh changed the state")
		}
	})
	t.Run("view options keep config form", func(t *testing.T) {
		m := viewModel{Options: types.StringValue(`{ "show_done": false, "columns": [1, 2] }`)}
		m.from(&client.View{ID: "viw_1", Slug: "x", Options: map[string]any{"columns": []any{1.0, 2.0}, "show_done": false},
			VisibleFields: nil, SharedWith: []string{"usr_b", "usr_a"}})
		if m.Options.ValueString() != `{ "show_done": false, "columns": [1, 2] }` {
			t.Fatalf("options %s", m.Options.ValueString())
		}
		if !m.SharedWith.Equal(setOf([]string{"usr_a", "usr_b"})) || len(m.VisibleFields.Elements()) != 0 || !m.OwnerID.Equal(types.StringValue("")) {
			t.Fatalf("%+v", m)
		}
		m.from(&client.View{ID: "viw_1", Options: map[string]any{"show_done": true}})
		if m.Options.ValueString() != `{"show_done":true}` {
			t.Fatalf("changed options %s", m.Options.ValueString())
		}
	})
	t.Run("token expiry keeps config spelling", func(t *testing.T) {
		m := tokenModel{ExpiresAt: types.StringValue("2027-01-01T02:00:00+02:00")}
		var v client.Token
		_ = json.Unmarshal([]byte(`{"id":"tok_1","grants":["items.write","items.read"],"expires_at":"2027-01-01T00:00:00Z"}`), &v)
		m.from(&v)
		if m.ExpiresAt.ValueString() != "2027-01-01T02:00:00+02:00" || !m.Grants.Equal(setOf([]string{"items.read", "items.write"})) {
			t.Fatalf("%+v", m)
		}
	})
}

// ---------- helpers and validators ----------

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{"DIY & Making": "diy-making", "Today": "today", "  ": "view", "Trip — Lisbon 2027!": "trip-lisbon-2027",
		strings.Repeat("ab ", 30): strings.TrimRight(strings.Repeat("ab-", 22)[:64], "-")} {
		if got := slugify(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestTitleCase(t *testing.T) {
	for in, want := range map[string]string{"urgency": "Urgency", "due_soon": "Due Soon", "a__b": "A B", "x1": "X1"} {
		if got := titleCase(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

func TestGrammars(t *testing.T) {
	tests := []struct {
		name string
		re   interface{ MatchString(string) bool }
		ok   []string
		bad  []string
	}{
		{name: "handle", re: handleRE, ok: []string{"home-bot", "a", "x_1.y"}, bad: []string{"@x", "Home", "-x", "x-", ""}},
		{name: "group_by", re: groupByRE, ok: []string{"", "status", "due", "labels.aisle"}, bad: []string{"labels.", "title", "labels.Aisle"}},
		{name: "sort", re: sortRE, ok: []string{"", "due_at:asc", "labels.urgency:desc"}, bad: []string{"due_at", "distance:asc", "title:up"}},
		{name: "slug", re: slugRE, ok: []string{"groceries", "trip-2027"}, bad: []string{"-x", "Trip", ""}},
		{name: "field", re: fieldNameRE, ok: []string{"due_at", "labels.effort", "tags"}, bad: []string{"Labels.x", "labels.1"}},
	}
	for _, tt := range tests {
		for _, s := range tt.ok {
			if !tt.re.MatchString(s) {
				t.Errorf("%s: %q rejected", tt.name, s)
			}
		}
		for _, s := range tt.bad {
			if tt.re.MatchString(s) {
				t.Errorf("%s: %q accepted", tt.name, s)
			}
		}
	}
}

func TestAddAPIErrorMapsFieldsToAttributes(t *testing.T) {
	err := &client.Error{Status: 422, Code: "invalid_filter", Message: "filter: bad", RequestID: "req_9", Position: 3,
		Fields: []client.FieldError{{Field: "filter", Location: "body.filter", Message: "bad"}, {Field: "mystery", Message: "odd"}}}
	var d diag.Diagnostics
	addAPIError(&d, "Cannot create view", err, viewFields)
	if d.ErrorsCount() != 2 {
		t.Fatalf("%v", d)
	}
	wp, ok := d[0].(diag.DiagnosticWithPath)
	if !ok || !wp.Path().Equal(path.Root("filter")) || !strings.Contains(d[0].Detail(), "(at position 3) (request req_9)") {
		t.Fatalf("%v", d[0])
	}
	for status, want := range map[int]string{412: "changed outside Terraform", 401: "not authenticated", 403: "permission denied", 409: "conflict"} {
		var d diag.Diagnostics
		addAPIError(&d, "X", &client.Error{Status: status, Message: "m", Position: -1}, nil)
		if !strings.Contains(d[0].Summary(), want) {
			t.Errorf("%d: %q", status, d[0].Summary())
		}
	}
}

func TestProviderConfigure(t *testing.T) {
	ctx := context.Background()
	p := New("1.2.3")()
	var sr provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &sr)
	cfg := func(m providerModel) tfsdk.Config {
		st := tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil)}
		noErrors(t, st.Set(ctx, &m))
		return tfsdk.Config{Schema: sr.Schema, Raw: st.Raw}
	}
	null := providerModel{URL: types.StringNull(), Token: types.StringNull(), RequestTimeout: types.StringNull(),
		CACertFile: types.StringNull(), InsecureSkipVerify: types.BoolNull()}
	tests := []struct {
		name    string
		env     map[string]string
		m       func(providerModel) providerModel
		wantErr string
	}{
		{name: "env", env: map[string]string{EnvURL: "https://orbit.example.com", EnvToken: "orb_x_y"}},
		{name: "missing token", env: map[string]string{EnvURL: "https://orbit.example.com"}, wantErr: "Missing API token"},
		{name: "not an orbit token", env: map[string]string{EnvURL: "https://orbit.example.com", EnvToken: "ldg_x"}, wantErr: "Not an Orbit API token"},
		{name: "missing url", env: map[string]string{EnvToken: "orb_x"}, wantErr: "Missing url"},
		{name: "bad timeout", env: map[string]string{EnvURL: "https://orbit.example.com", EnvToken: "orb_x"},
			m: func(m providerModel) providerModel { m.RequestTimeout = types.StringValue("10m"); return m }, wantErr: "Invalid request_timeout"},
		{name: "config wins", env: map[string]string{EnvURL: "nope", EnvToken: "nope"},
			m: func(m providerModel) providerModel {
				m.URL, m.Token = types.StringValue("https://orbit.example.com"), types.StringValue("orb_cfg")
				return m
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnvURL, "")
			t.Setenv(EnvToken, "")
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			m := null
			if tt.m != nil {
				m = tt.m(m)
			}
			var resp provider.ConfigureResponse
			p.Configure(ctx, provider.ConfigureRequest{Config: cfg(m)}, &resp)
			if tt.wantErr == "" {
				noErrors(t, resp.Diagnostics)
				if _, ok := resp.ResourceData.(*client.Client); !ok {
					t.Fatal("no client")
				}
				return
			}
			if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != tt.wantErr {
				t.Fatalf("%v", resp.Diagnostics)
			}
			for _, d := range resp.Diagnostics {
				if strings.Contains(d.Detail(), "ldg_x") {
					t.Fatal("token in diagnostics")
				}
			}
		})
	}
}

func TestPulseSubjects(t *testing.T) {
	for subject, want := range map[string]string{
		"evt.github.pr.>":                 "",
		"evt.shop.package.delivered":      "",
		"evt.github.*.opened":             "",
		"github.pr.>":                     "must start with evt.",
		"evt.>":                           "must name a domain",
		"evt.*.pr.opened":                 "must name a domain",
		"evt.orbit.item.>":                "must not match evt.orbit",
		"evt.shop.package":                "at least evt.<domain>.<entity>.<action>",
		"evt.Shop.package.x":              "Shop is not",
		"evt.shop.>.x":                    "> is not",
		"evt." + strings.Repeat("a", 260): "at most 256",
	} {
		got := subjectProblem(subject)
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", subject, got, want)
		}
	}
	if s := sampleSubject("evt.github.*.>"); s != "evt.github.x.x" || subjectProblem(s) != "" {
		t.Fatal(s)
	}
	if s := sampleSubject("evt.shop.>"); s != "evt.shop.x.x" {
		t.Fatal(s)
	}
}

func TestPulseRuleExpressionsCheckedAtPlan(t *testing.T) {
	ctx := context.Background()
	_, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){
		"POST /pulse/rules/dry-run": func(_ int, r *http.Request) (int, string) {
			var in client.DryRunInput
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Event == nil || in.Event.Subject != "evt.github.pr.x" || in.Rule == nil || in.Rule.Fields["title"] == "" {
				t.Errorf("dry run input %+v", in)
			}
			return 200, `{"subject_match":true,"when":null,"fields":{},"outcome":"error","already_handled":false,
				"expressions":[{"field":"fields.title","message":"unexpected end","position":11,"line":1,"column":11}]}`
		},
	})
	r := &ruleResource{withClient{c}}
	s := schemaOf(t, r)
	m := ruleModel{ID: types.StringUnknown(), Name: types.StringValue("R"), Description: types.StringValue(""), Enabled: types.BoolValue(true),
		Subject: types.StringValue("evt.github.pr.>"), When: types.StringValue(""), Action: types.StringValue("create_item"),
		Target: types.ObjectNull(ruleTargetType.AttrTypes), FallbackCreate: types.BoolValue(false),
		Fields:  types.MapValueMust(types.StringType, map[string]attr.Value{"title": types.StringValue(`"Review" +`)}),
		OwnerID: types.StringUnknown(), DurableName: types.StringUnknown(), Revision: types.Int64Unknown()}
	raw := rawOf(t, s, &m)
	resp := resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: raw}}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{Plan: tfsdk.Plan{Schema: s, Raw: raw}, Config: tfsdk.Config{Schema: s, Raw: raw},
		State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}}, &resp)
	if resp.Diagnostics.ErrorsCount() != 1 {
		t.Fatalf("%v", resp.Diagnostics)
	}
	d := resp.Diagnostics.Errors()[0]
	wp, ok := d.(diag.DiagnosticWithPath)
	if !ok || !wp.Path().Equal(path.Root("fields").AtMapKey("title")) || !strings.Contains(d.Detail(), "unexpected end (at position 11)") {
		t.Fatalf("%v %s", d, d.Detail())
	}
}

// TestAddAPIErrorFieldText covers a field error with and without a name or a
// message, in both error formats, through the HTTP client.
func TestAddAPIErrorFieldText(t *testing.T) {
	envelope := func(entries string) string {
		return `{"error":{"code":"invalid_filter","message":"bad","request_id":"req_1","details":{"fields":[` + entries + `]}}}`
	}
	problem := func(entries string) string {
		return `{"title":"Unprocessable Entity","status":422,"detail":"bad","code":"invalid_filter","request_id":"req_1","errors":[` + entries + `]}`
	}
	formats := []struct {
		name, key string
		body      func(string) string
	}{
		{"envelope", "message", envelope},
		{"problem", "detail", problem},
	}
	tests := []struct {
		name, want string
		attr       bool
		entry      func(key string) string
	}{
		{"named", "filter: unknown field (request req_1)", true,
			func(key string) string {
				return `{"field":"filter","location":"body.filter","` + key + `":"unknown field"}`
			}},
		{"named without message", "filter: bad (request req_1)", true,
			func(string) string { return `{"field":"filter","location":"body.filter"}` }},
		{"without name", "unknown field (request req_1)", false,
			func(key string) string { return `{"` + key + `":"unknown field"}` }},
	}
	for _, f := range formats {
		for _, tt := range tests {
			t.Run(f.name+" "+tt.name, func(t *testing.T) {
				body := f.body(tt.entry(f.key))
				_, c := newFakeAPI(t, map[string]func(int, *http.Request) (int, string){
					"POST /views": func(int, *http.Request) (int, string) { return http.StatusUnprocessableEntity, body },
				})
				err := c.Call(context.Background(), client.OpCreateView, map[string]string{"filter": "x"}, nil, 0)
				var d diag.Diagnostics
				addAPIError(&d, "Cannot create view", err, viewFields)
				if d.ErrorsCount() != 1 || d[0].Summary() != "Cannot create view" || d[0].Detail() != tt.want {
					t.Fatalf("got %v, want detail %q", d, tt.want)
				}
				_, isAttr := d[0].(diag.DiagnosticWithPath)
				if isAttr != tt.attr {
					t.Fatalf("attribute diagnostic = %v, want %v", isAttr, tt.attr)
				}
				if wp, ok := d[0].(diag.DiagnosticWithPath); ok && !wp.Path().Equal(path.Root("filter")) {
					t.Fatalf("path %v", wp.Path())
				}
			})
		}
	}
}
