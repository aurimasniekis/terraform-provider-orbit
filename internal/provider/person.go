package provider

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// Static header limits and names Orbit sets itself (mirroring the server).
const (
	maxHeaders     = 10
	maxHeaderValue = 1024
)

var reservedHeaders = []string{"content-type", "content-length", "content-encoding", "host", "user-agent", "connection",
	"transfer-encoding", "te", "trailer", "upgrade", "expect", "keep-alive", "date"}

type personModel struct {
	ID                      types.String `tfsdk:"id"`
	Handle                  types.String `tfsdk:"handle"`
	DisplayName             types.String `tfsdk:"display_name"`
	URL                     types.String `tfsdk:"url"`
	Enabled                 types.Bool   `tfsdk:"enabled"`
	When                    types.String `tfsdk:"when"`
	Color                   types.String `tfsdk:"color"`
	Icon                    types.String `tfsdk:"icon"`
	IconStyle               types.Object `tfsdk:"icon_style"`
	HeadersWO               types.Map    `tfsdk:"headers_wo"`
	HeadersWOVersion        types.Int64  `tfsdk:"headers_wo_version"`
	HeaderNames             types.Set    `tfsdk:"header_names"`
	Rotate                  types.Map    `tfsdk:"rotate"`
	Secret                  types.String `tfsdk:"secret"`
	PreviousSecretExpiresAt types.String `tfsdk:"previous_secret_expires_at"`
	DisabledReason          types.String `tfsdk:"disabled_reason"`
	Revision                types.Int64  `tfsdk:"revision"`
}

var personFields = map[string]string{"handle": "handle", "display_name": "display_name", "url": "url", "enabled": "enabled",
	"when": "when", "color": "color", "icon": "icon", "headers": "headers_wo"}

type personResource struct{ withClient }

var (
	_ resource.ResourceWithImportState = (*personResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*personResource)(nil)
)

func newPersonResource() resource.Resource { return &personResource{} }

func (r *personResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_person"
}

// webhookURL validates a webhook destination the way the server does before
// it applies its network policy.
type webhookURL struct{}

func (webhookURL) Description(context.Context) string {
	return "must be an absolute http(s) URL without credentials"
}
func (v webhookURL) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (webhookURL) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	raw := req.ConfigValue.ValueString()
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(raw) != raw || len(raw) > 2048:
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid url", "url must be an absolute http or https URL of at most 2048 characters.")
	case u.User != nil:
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid url", "url must not contain a user name or password; use headers_wo for credentials.")
	case strings.EqualFold(u.Hostname(), "localhost") || strings.HasSuffix(strings.ToLower(u.Hostname()), ".localhost"):
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid url", "Webhooks may not reach local addresses.")
	}
}

// headerMap validates static header names and values.
type headerMap struct{}

func (headerMap) Description(context.Context) string {
	return "header names are letters, digits and -, values one line of at most 1024 bytes"
}
func (v headerMap) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (headerMap) ValidateMap(_ context.Context, req validator.MapRequest, resp *validator.MapResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	seen := map[string]bool{}
	for k, v := range req.ConfigValue.Elements() {
		name := http.CanonicalHeaderKey(strings.TrimSpace(k))
		low := strings.ToLower(name)
		switch {
		case !headerRE.MatchString(name):
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid header", k+" is not a valid header name (letters, digits and -, up to 64).")
		case slices.Contains(reservedHeaders, low) || strings.HasPrefix(low, "orbit-") || strings.HasPrefix(low, "proxy-"):
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid header", name+" is set by Orbit and cannot be overridden.")
		}
		if seen[name] {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid header", name+" is given twice (header names are case-insensitive).")
		}
		seen[name] = true
		if s, ok := v.(types.String); ok && !s.IsUnknown() && !s.IsNull() {
			if len(s.ValueString()) > maxHeaderValue || strings.ContainsAny(s.ValueString(), "\r\n\x00") {
				// Never echo the value: it is a secret.
				resp.Diagnostics.AddAttributeError(req.Path, "Invalid header", "The value of "+name+" must be one line of at most 1024 bytes.")
			}
		}
	}
}

func (r *personResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A webhook persona (a bot): mentioning `@handle` on an item sends the item to `url` as a signed POST, when the " +
			"persona is enabled and the item matches `when`. Needs `automations.manage`; Terraform 1.11 or later for `headers_wo`.\n\n" +
			"The signing secret (`whsec_…`) is returned by Orbit once, on create and on rotation. It is kept in state as the sensitive " +
			"`secret` and never re-read; it is null after an import. Change `rotate` to rotate it: the old secret keeps signing for 24 hours.\n\n" +
			"Static header values are secret: they are sent as the write-only `headers_wo` and never stored in plan or state. Orbit " +
			"returns only their names (`header_names`), so a change of names is detected, but a value changed in the app is not: bump " +
			"`headers_wo_version` to send the values again. Human people (one per user) are not managed here.",
		Attributes: map[string]schema.Attribute{
			"id": idAttr("Person id (`per_…`). Assigned by Orbit."),
			"handle": schema.StringAttribute{Required: true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(handleRE, "use 1-48 lowercase letters, digits, _, . or -, starting and ending with a letter, digit or _ (no @)"),
					stringvalidator.NoneOf("me"),
				},
				MarkdownDescription: "Mention handle without `@`, unique across people (`me` is reserved)."},
			"display_name": schema.StringAttribute{Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{defaultFrom{attr: "handle", valid: handleRE.MatchString,
					fn: func(s string) string { return s }, desc: "Defaults to the handle."}},
				Validators: []validator.String{stringvalidator.LengthBetween(1, 120),
					stringvalidator.RegexMatches(trimmedRE, "must not start or end with whitespace")},
				MarkdownDescription: "Name shown in the app. Defaults to the handle."},
			"url": schema.StringAttribute{Required: true, Validators: []validator.String{webhookURL{}},
				MarkdownDescription: "Public http(s) URL that receives the POST. Private, loopback and cloud metadata addresses are refused " +
					"by the server."},
			"enabled": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true),
				MarkdownDescription: "Disabled personas receive nothing. Orbit disables a persona whose receiver answers 410; the next apply " +
					"enables it again (see `disabled_reason`)."},
			"when": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{stringvalidator.LengthAtMost(2000),
					stringvalidator.RegexMatches(regexpTrimmedOrEmpty, "must not start or end with whitespace")},
				MarkdownDescription: "Filter expression: the persona fires only for items that match, e.g. `labels.room != nil`. Empty " +
					"matches every item. Checked with the server at plan time."},
			"color": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("mcp"),
				Validators:          []validator.String{stringvalidator.OneOf(colors...)},
				MarkdownDescription: "Avatar colour token: `mcp` (default), `neutral`, `primary`, `time`, `location` or `urgent`."},
			"icon_style": iconStyleAttr(),
			"icon": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators:          iconValidators(),
				MarkdownDescription: "Avatar icon: a lucide name, e.g. `bot`, or any Iconify name `set:name`. Empty shows initials."},
			"headers_wo": schema.MapAttribute{ElementType: types.StringType, Optional: true, Sensitive: true, WriteOnly: true,
				Validators: []validator.Map{mapvalidator.SizeAtMost(maxHeaders), headerMap{}},
				MarkdownDescription: "Write-only static headers sent with every delivery, e.g. an API key (at most 10). Never stored in plan " +
					"or state. Sent on create, when the set of names changes, and when `headers_wo_version` changes. Leaving it out removes them."},
			"headers_wo_version": schema.Int64Attribute{Optional: true,
				MarkdownDescription: "Change this number to send `headers_wo` again (Terraform cannot see write-only values)."},
			"header_names": schema.SetAttribute{ElementType: types.StringType, Computed: true,
				MarkdownDescription: "Names of the static headers (canonical form, e.g. `X-Api-Key`), as Orbit reports them."},
			"rotate": schema.MapAttribute{ElementType: types.StringType, Optional: true,
				MarkdownDescription: "Arbitrary values; any change rotates the signing secret (like `keepers`). The previous secret keeps " +
					"signing deliveries for 24 hours."},
			"secret": schema.StringAttribute{Computed: true, Sensitive: true, PlanModifiers: keep,
				MarkdownDescription: "Signing secret (`whsec_…`) for verifying `Orbit-Signature`. Returned by Orbit only on create and rotation; " +
					"null after an import."},
			"previous_secret_expires_at": schema.StringAttribute{Computed: true, PlanModifiers: keep,
				MarkdownDescription: "After a rotation, deliveries are also signed with the previous secret until this time (RFC 3339)."},
			"disabled_reason": schema.StringAttribute{Computed: true,
				MarkdownDescription: "Why Orbit disabled the persona (for example the receiver answered 410). Empty when not disabled by Orbit."},
			"revision": revisionAttr(),
		},
	}
}

// sameMap treats null and empty maps alike.
func sameMap(a, b types.Map) bool {
	if a.IsUnknown() || b.IsUnknown() {
		return false
	}
	if len(a.Elements()) == 0 && len(b.Elements()) == 0 {
		return true
	}
	return a.Equal(b)
}

// headerNames returns the canonical, sorted names of configured headers, or
// ok=false when they are not known yet.
func headerNames(m types.Map) (names []string, ok bool) {
	if m.IsUnknown() {
		return nil, false
	}
	names = []string{}
	for k := range m.Elements() {
		names = append(names, http.CanonicalHeaderKey(strings.TrimSpace(k)))
	}
	slices.Sort(names)
	return names, true
}

func headerValues(ctx context.Context, m types.Map, diags *diagnostics) map[string]string {
	out := map[string]string{}
	if m.IsNull() || m.IsUnknown() {
		return out
	}
	diags.Append(m.ElementsAs(ctx, &out, false)...)
	return out
}

func (r *personResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan personModel
	var headers types.Map
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("headers_wo"), &headers)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if names, ok := headerNames(headers); ok {
		plan.HeaderNames = setOf(names)
	} else {
		plan.HeaderNames = types.SetUnknown(types.StringType)
	}
	if !req.State.Raw.IsNull() {
		var state personModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if !sameMap(plan.Rotate, state.Rotate) {
			plan.Secret = types.StringUnknown()
			plan.PreviousSecretExpiresAt = types.StringUnknown()
		}
	}
	validateFilter(ctx, r.c, &resp.Diagnostics, path.Root("when"), plan.When)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (m *personModel) from(v *client.Person) {
	m.ID = types.StringValue(v.ID)
	m.Handle = types.StringValue(v.Handle)
	m.DisplayName = types.StringValue(v.DisplayName)
	m.Color = types.StringValue(v.Color)
	m.Icon = types.StringValue(v.Icon)
	m.IconStyle = iconStyleObjectOf(v.IconStyle)
	w := v.Webhook
	if w == nil {
		w = &client.PersonWebhook{}
	}
	m.URL = types.StringValue(w.URL)
	m.Enabled = types.BoolValue(w.Enabled)
	m.When = types.StringValue(w.When)
	m.HeaderNames = setOf(sortedStrings(w.HeaderNames))
	m.DisabledReason = types.StringValue(w.DisabledReason)
	if w.PreviousSecretExpiresAt != nil {
		m.PreviousSecretExpiresAt = types.StringValue(w.PreviousSecretExpiresAt.UTC().Format(time.RFC3339))
	} else {
		m.PreviousSecretExpiresAt = types.StringNull()
	}
	m.HeadersWO = types.MapNull(types.StringType)
	m.Revision = types.Int64Value(v.Revision)
}

func (r *personResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m personModel
	var headers types.Map
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("headers_wo"), &headers)...)
	if resp.Diagnostics.HasError() {
		return
	}
	enabled := m.Enabled.ValueBool()
	in := client.PersonInput{Handle: m.Handle.ValueString(), Color: m.Color.ValueString(), Icon: m.Icon.ValueString(), IconStyle: iconStyleInput(m.IconStyle, types.ObjectNull(iconStyleAttrTypes)),
		URL: m.URL.ValueString(), Enabled: &enabled, When: m.When.ValueString(), Headers: headerValues(ctx, headers, &resp.Diagnostics)}
	if !m.DisplayName.IsUnknown() {
		in.DisplayName = m.DisplayName.ValueString()
	}
	var out client.PersonWithSecret
	if err := r.c.Call(ctx, client.OpCreatePerson, in, &out, 0); err != nil {
		addAPIError(&resp.Diagnostics, "Cannot create person", err, personFields)
		return
	}
	m.from(&out.Person)
	m.Secret = types.StringValue(out.Secret)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *personResource) get(ctx context.Context, id string) (*client.Person, error) {
	return client.Get[client.Person](ctx, r.c, client.OpGetPerson, id)
}

func (r *personResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m personModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.get(ctx, m.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read person", err, nil)
		return
	}
	if v.Kind != "webhook" {
		resp.Diagnostics.AddError("Not a webhook persona", "@"+v.Handle+" is a "+v.Kind+" person; orbit_person manages webhook personas only.")
		return
	}
	m.from(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *personResource) reread(id string) func(context.Context) (int64, error) {
	return func(ctx context.Context) (int64, error) {
		v, err := r.get(ctx, id)
		if err != nil {
			return 0, err
		}
		return v.Revision, nil
	}
}

// patch builds the changes between state and plan. Headers are sent when
// their names or headers_wo_version changed.
func (r *personResource) patch(ctx context.Context, plan, state *personModel, headers types.Map, diags *diagnostics) (client.PersonPatch, bool) {
	var p client.PersonPatch
	changed := false
	str := func(pv, sv types.String, dst **string) {
		if pv.IsUnknown() || pv.Equal(sv) {
			return
		}
		v := pv.ValueString()
		*dst, changed = &v, true
	}
	str(plan.Handle, state.Handle, &p.Handle)
	str(plan.DisplayName, state.DisplayName, &p.DisplayName)
	str(plan.Color, state.Color, &p.Color)
	str(plan.Icon, state.Icon, &p.Icon)
	if !plan.IconStyle.Equal(state.IconStyle) {
		p.IconStyle, changed = iconStyleInput(plan.IconStyle, state.IconStyle), true
	}
	str(plan.URL, state.URL, &p.URL)
	str(plan.When, state.When, &p.When)
	if !plan.Enabled.Equal(state.Enabled) {
		e := plan.Enabled.ValueBool()
		p.Enabled, changed = &e, true
	}
	if !plan.HeadersWOVersion.Equal(state.HeadersWOVersion) || !plan.HeaderNames.Equal(state.HeaderNames) {
		h := headerValues(ctx, headers, diags)
		p.Headers, changed = &h, true
	}
	return p, changed
}

func (r *personResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state personModel
	var headers types.Map
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("headers_wo"), &headers)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	rev := state.Revision.ValueInt64()
	var out *client.Person
	if p, changed := r.patch(ctx, &plan, &state, headers, &resp.Diagnostics); changed {
		var v client.Person
		err := writeWithRetry(ctx, &resp.Diagnostics, "person", rev, r.reread(id), func(ctx context.Context, rev int64) error {
			return r.c.Call(ctx, client.OpUpdatePerson, p, &v, rev, id)
		})
		if err != nil {
			addAPIError(&resp.Diagnostics, "Cannot update person", err, personFields)
			return
		}
		out, rev = &v, v.Revision
	}
	secret := state.Secret
	if !sameMap(plan.Rotate, state.Rotate) {
		var v client.PersonWithSecret
		err := writeWithRetry(ctx, &resp.Diagnostics, "person", rev, r.reread(id), func(ctx context.Context, rev int64) error {
			return r.c.Call(ctx, client.OpRotatePersona, nil, &v, rev, id)
		})
		if err != nil {
			addAPIError(&resp.Diagnostics, "Cannot rotate the signing secret", err, nil)
			return
		}
		out, secret = &v.Person, types.StringValue(v.Secret)
	}
	if out == nil {
		v, err := r.get(ctx, id)
		if err != nil {
			addAPIError(&resp.Diagnostics, "Cannot read person", err, nil)
			return
		}
		out = v
	}
	plan.from(out)
	plan.Secret = secret
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *personResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m personModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := m.ID.ValueString()
	err := writeWithRetry(ctx, &resp.Diagnostics, "person", m.Revision.ValueInt64(), r.reread(id), func(ctx context.Context, rev int64) error {
		return r.c.Call(ctx, client.OpDeletePerson, nil, nil, rev, id)
	})
	if err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "Cannot delete person", err, nil)
	}
}

// ImportState accepts an id (per_…) or a handle (with or without @). The
// signing secret cannot be recovered, so secret stays null.
func (r *personResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	v, err := r.get(ctx, strings.TrimSpace(req.ID))
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot import person "+req.ID, err, nil)
		return
	}
	if v.Kind != "webhook" {
		resp.Diagnostics.AddError("Not a webhook persona", "@"+v.Handle+" is a "+v.Kind+" person; orbit_person manages webhook personas only.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), v.ID)...)
}

// ---------- Data sources ----------

type personDS struct {
	ID             string      `tfsdk:"id"`
	Handle         string      `tfsdk:"handle"`
	DisplayName    string      `tfsdk:"display_name"`
	Kind           string      `tfsdk:"kind"`
	UserID         string      `tfsdk:"user_id"`
	Color          string      `tfsdk:"color"`
	Icon           string      `tfsdk:"icon"`
	IconStyle      iconStyleDS `tfsdk:"icon_style"`
	WebhookURL     string      `tfsdk:"webhook_url"`
	Enabled        bool        `tfsdk:"enabled"`
	When           string      `tfsdk:"when"`
	HeaderNames    []string    `tfsdk:"header_names"`
	DisabledReason string      `tfsdk:"disabled_reason"`
	URLRedacted    bool        `tfsdk:"webhook_url_redacted"`
}

func personDSOf(v *client.Person) personDS {
	out := personDS{ID: v.ID, Handle: v.Handle, DisplayName: v.DisplayName, Kind: v.Kind, UserID: v.UserID, Color: v.Color, Icon: v.Icon, IconStyle: iconStyleDSOf(v.IconStyle),
		HeaderNames: []string{}}
	if w := v.Webhook; w != nil {
		out.WebhookURL, out.Enabled, out.When, out.DisabledReason = w.URL, w.Enabled, w.When, w.DisabledReason
		out.HeaderNames = sortedStrings(w.HeaderNames)
		out.URLRedacted = w.URLRedacted
	}
	return out
}

func personDSAttrs(lookup bool) map[string]dschema.Attribute {
	attrs := map[string]dschema.Attribute{
		"id":           dschema.StringAttribute{Computed: true, MarkdownDescription: "Person id (`per_…`)."},
		"handle":       dschema.StringAttribute{Computed: true, MarkdownDescription: "Mention handle without `@`."},
		"display_name": dschema.StringAttribute{Computed: true, MarkdownDescription: "Display name."},
		"kind":         dschema.StringAttribute{Computed: true, MarkdownDescription: "`human` or `webhook`."},
		"user_id":      dschema.StringAttribute{Computed: true, MarkdownDescription: "The user a human person stands for; empty for personas."},
		"color":        dschema.StringAttribute{Computed: true, MarkdownDescription: "Avatar colour token."},
		"icon":         dschema.StringAttribute{Computed: true, MarkdownDescription: "Avatar icon: a lucide name or any Iconify name `set:name`. Empty shows initials."},
		"icon_style":   iconStyleDSAttr(),
		"webhook_url": dschema.StringAttribute{Computed: true,
			MarkdownDescription: "Webhook URL (personas only; only scheme and host without `automations.manage`)."},
		"webhook_url_redacted": dschema.BoolAttribute{Computed: true,
			MarkdownDescription: "Whether `webhook_url` was shortened to scheme and host because the token lacks `automations.manage`."},
		"enabled":         dschema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the persona receives deliveries."},
		"when":            dschema.StringAttribute{Computed: true, MarkdownDescription: "The persona's filter expression: it fires only for items that match. Empty matches every item."},
		"header_names":    dschema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Static header names (values are never returned)."},
		"disabled_reason": dschema.StringAttribute{Computed: true, MarkdownDescription: "Why Orbit disabled the persona (for example the receiver answered 410). Empty when not disabled by Orbit."},
	}
	if lookup {
		attrs["id"] = dschema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Look up by id (`per_…`)."}
		attrs["handle"] = dschema.StringAttribute{Optional: true, Computed: true,
			MarkdownDescription: "Look up by handle (with or without `@`), or `me` for the token's own person."}
	}
	return attrs
}

type personDataSource struct{ withDSClient }

func newPersonDataSource() datasource.DataSource { return &personDataSource{} }

func (d *personDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_person"
}

func (d *personDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{MarkdownDescription: "Looks up a person (a human or a webhook persona) by handle or id. Never returns " +
		"secrets. Needs `items.read`.", Attributes: personDSAttrs(true)}
}

func (d *personDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{exactlyOne("id", "handle")}
}

func (d *personDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var id, handle types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &id)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("handle"), &handle)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lookup := id.ValueString() + handle.ValueString()
	v, err := client.Get[client.Person](ctx, d.c, client.OpGetPerson, lookup)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot find person "+lookup, err, nil)
		return
	}
	out := personDSOf(v)
	if !handle.IsNull() {
		out.Handle = handle.ValueString() // keep the lookup argument as written (@x, me)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

type peopleDSModel struct {
	Kind    types.String `tfsdk:"kind"`
	Prefix  types.String `tfsdk:"prefix"`
	Handles []string     `tfsdk:"handles"`
	People  []personDS   `tfsdk:"people"`
}

type peopleDataSource struct{ withDSClient }

func newPeopleDataSource() datasource.DataSource { return &peopleDataSource{} }

func (d *peopleDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_people"
}

func (d *peopleDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{MarkdownDescription: "Lists people: humans first, then by handle. Never returns secrets. Needs `items.read`.",
		Attributes: map[string]dschema.Attribute{
			"kind": dschema.StringAttribute{Optional: true, Validators: []validator.String{stringvalidator.OneOf("human", "webhook")},
				MarkdownDescription: "Only `human` or only `webhook` people."},
			"prefix": dschema.StringAttribute{Optional: true, Validators: []validator.String{stringvalidator.LengthAtMost(64)},
				MarkdownDescription: "Only people whose handle or display name starts with this."},
			"handles": dschema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The handles, in order."},
			"people": dschema.ListNestedAttribute{Computed: true, MarkdownDescription: "The people, in order.",
				NestedObject: dschema.NestedAttributeObject{Attributes: personDSAttrs(false)}},
		}}
}

func (d *peopleDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m peopleDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	q := url.Values{}
	if s := m.Kind.ValueString(); s != "" {
		q.Set("kind", s)
	}
	if s := m.Prefix.ValueString(); s != "" {
		q.Set("prefix", s)
	}
	list, err := client.List[client.Person](ctx, d.c, client.OpListPeople, q)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot list people", err, nil)
		return
	}
	m.Handles, m.People = []string{}, []personDS{}
	for i := range list {
		m.Handles = append(m.Handles, list[i].Handle)
		m.People = append(m.People, personDSOf(&list[i]))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
