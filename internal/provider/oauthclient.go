package provider

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

var oauthAuthMethods = []string{"none", "client_secret_basic", "client_secret_post"}

type oauthClientModel struct {
	ID                      types.String `tfsdk:"id"`
	ClientID                types.String `tfsdk:"client_id"`
	ClientName              types.String `tfsdk:"client_name"`
	ClientURI               types.String `tfsdk:"client_uri"`
	RedirectURIs            types.Set    `tfsdk:"redirect_uris"`
	Scopes                  types.Set    `tfsdk:"scopes"`
	TokenEndpointAuthMethod types.String `tfsdk:"token_endpoint_auth_method"`
	Rotate                  types.Map    `tfsdk:"rotate"`
	ClientSecret            types.String `tfsdk:"client_secret"`
	SecretLast4             types.String `tfsdk:"secret_last4"`
	SecretRotatedAt         types.String `tfsdk:"secret_rotated_at"`
	CreatedAt               types.String `tfsdk:"created_at"`
	Revision                types.Int64  `tfsdk:"revision"`
}

var oauthClientFields = map[string]string{"client_name": "client_name", "client_uri": "client_uri", "redirect_uris": "redirect_uris",
	"scopes": "scopes", "token_endpoint_auth_method": "token_endpoint_auth_method"}

type oauthClientResource struct{ withClient }

var (
	_ resource.ResourceWithImportState    = (*oauthClientResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*oauthClientResource)(nil)
	_ resource.ResourceWithValidateConfig = (*oauthClientResource)(nil)
)

func newOAuthClientResource() resource.Resource { return &oauthClientResource{} }

func (r *oauthClientResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_oauth_client"
}

func (r *oauthClientResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A static OAuth client: an app an administrator trusts to connect users to Orbit (shown as verified on the " +
			"consent page). Users still consent to every connection. Needs `users.manage`.\n\n" +
			"A public client (`token_endpoint_auth_method = \"none\"`, the default) has no secret. For a confidential client Orbit " +
			"generates the secret and returns it only on create and on rotation; it is kept in state as the sensitive `client_secret` " +
			"(null after an import). Protect the state accordingly (encrypted remote backend, restricted access). Change `rotate` to " +
			"rotate the secret: the old one stops working at once, existing connections keep working.\n\n" +
			"Only static clients are managed here; the clients that register themselves (dynamic registration, metadata documents) " +
			"cannot be imported. Destroying the client removes every connection, token and pending request it has.",
		Attributes: map[string]schema.Attribute{
			"id": idAttr("Orbit's id for the client (`ocl_…`). Assigned by Orbit; use it to import."),
			"client_id": schema.StringAttribute{Computed: true, PlanModifiers: keep,
				MarkdownDescription: "The public OAuth `client_id` the app sends to Orbit."},
			"client_name": schema.StringAttribute{Required: true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(trimmedRE, "must not start or end with whitespace")},
				MarkdownDescription: "Name shown to users on the consent page."},
			"client_uri": schema.StringAttribute{Optional: true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 2048)},
				MarkdownDescription: "The app's home page. Shown as a host, never fetched."},
			"redirect_uris": schema.SetAttribute{ElementType: types.StringType, Required: true,
				Validators: []validator.Set{setvalidator.SizeBetween(1, 10), setvalidator.ValueStringsAre(stringvalidator.LengthBetween(1, 2048))},
				MarkdownDescription: "Redirect URIs, matched exactly. `https`, or `http` on `localhost`, `127.0.0.1` or `[::1]` (any port); " +
					"printable ASCII, no spaces or backslashes; hosts must pass the server's `mcp.oauth.redirect_hosts`. " +
					"Changing them drops the client's pending authorization requests."},
			"scopes": schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
				Validators:    []validator.Set{setvalidator.SizeBetween(1, 16)},
				MarkdownDescription: "Permissions the client may be granted, within the server's `mcp.oauth.scopes`; must include `items.read`. " +
					"When left out, Orbit stores a snapshot of `mcp.oauth.scopes` as it is at creation, so later additions to that list are not " +
					"picked up: set `scopes` to add them. Removing `scopes` from the configuration later keeps the last list (it does not reset to the server default). Narrowing applies to existing connections at their next call."},
			"token_endpoint_auth_method": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("none"),
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.OneOf(oauthAuthMethods...)},
				MarkdownDescription: "`none` (default) makes a public client; `client_secret_basic` or `client_secret_post` a confidential one with a secret. Cannot change: a new value replaces the client."},
			"rotate": schema.MapAttribute{ElementType: types.StringType, Optional: true,
				MarkdownDescription: "Arbitrary values; any change rotates the client secret (like `keepers`). Confidential clients only."},
			"client_secret": schema.StringAttribute{Computed: true, Sensitive: true, PlanModifiers: keep,
				MarkdownDescription: "The client secret (`orb_cs_…`) of a confidential client. Returned by Orbit only on create and rotation; null for a public " +
					"client and after an import."},
			"secret_last4": schema.StringAttribute{Computed: true, PlanModifiers: keep,
				MarkdownDescription: "Last four characters of the current secret, to tell secrets apart. Null for a public client."},
			"secret_rotated_at": schema.StringAttribute{Computed: true, PlanModifiers: keep,
				MarkdownDescription: "When the secret was last rotated (RFC 3339). Null until the first rotation and for a public client."},
			"created_at": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "When the client was created (RFC 3339)."},
			"revision":   revisionAttr(),
		},
	}
}

func (r *oauthClientResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m oauthClientModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !m.Scopes.IsNull() && !m.Scopes.IsUnknown() {
		known := true
		for _, e := range m.Scopes.Elements() {
			known = known && !e.IsUnknown()
		}
		scopes := stringsOf(ctx, m.Scopes, &resp.Diagnostics)
		if known && len(scopes) > 0 && !slices.Contains(scopes, "items.read") {
			resp.Diagnostics.AddAttributeError(path.Root("scopes"), "Missing items.read", "The scopes of an OAuth client must include items.read.")
		}
	}
	if !m.Rotate.IsNull() && !m.Rotate.IsUnknown() && len(m.Rotate.Elements()) > 0 && !m.TokenEndpointAuthMethod.IsUnknown() &&
		(m.TokenEndpointAuthMethod.IsNull() || m.TokenEndpointAuthMethod.ValueString() == "none") {
		resp.Diagnostics.AddAttributeError(path.Root("rotate"), "rotate needs a confidential client",
			"A public client has no secret to rotate. Set token_endpoint_auth_method to client_secret_basic or client_secret_post, or remove rotate.")
	}
}

func (r *oauthClientResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var plan, state oauthClientModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !sameMap(plan.Rotate, state.Rotate) {
		plan.ClientSecret = types.StringUnknown()
		plan.SecretLast4 = types.StringUnknown()
		plan.SecretRotatedAt = types.StringUnknown()
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
	}
}

func (m *oauthClientModel) from(v *client.OAuthClient) {
	m.ID = types.StringValue(v.ID)
	m.ClientID = types.StringValue(v.ClientID)
	m.ClientName = types.StringValue(v.ClientName)
	m.ClientURI = optString(v.ClientURI)
	m.RedirectURIs = setOf(sortedStrings(v.RedirectURIs))
	m.Scopes = setOf(sortedStrings(v.Scopes))
	m.TokenEndpointAuthMethod = types.StringValue(v.TokenEndpointAuthMethod)
	m.SecretLast4 = optString(v.SecretLast4)
	m.SecretRotatedAt = types.StringNull()
	if v.SecretRotatedAt != nil {
		m.SecretRotatedAt = types.StringValue(v.SecretRotatedAt.UTC().Format(time.RFC3339))
	}
	m.CreatedAt = types.StringValue(v.CreatedAt.UTC().Format(time.RFC3339))
	m.Revision = types.Int64Value(v.Revision)
}

func (r *oauthClientResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m oauthClientModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := client.OAuthClientCreate{ClientName: m.ClientName.ValueString(), ClientURI: m.ClientURI.ValueString(),
		RedirectURIs:            sortedStrings(stringsOf(ctx, m.RedirectURIs, &resp.Diagnostics)),
		TokenEndpointAuthMethod: m.TokenEndpointAuthMethod.ValueString()}
	if !m.Scopes.IsNull() && !m.Scopes.IsUnknown() {
		in.Scopes = sortedStrings(stringsOf(ctx, m.Scopes, &resp.Diagnostics))
	}
	var out client.OAuthClientCreated
	if err := r.c.Call(ctx, client.OpCreateOAuthClient, in, &out, 0); err != nil {
		addAPIError(&resp.Diagnostics, "Cannot create OAuth client", err, oauthClientFields)
		return
	}
	m.from(&out.OAuthClient)
	m.ClientSecret = optString(out.ClientSecret)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *oauthClientResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m oauthClientModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := client.Get[client.OAuthClient](ctx, r.c, client.OpGetOAuthClient, m.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read OAuth client", err, nil)
		return
	}
	m.from(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *oauthClientResource) reread(id string) func(context.Context) (int64, error) {
	return func(ctx context.Context) (int64, error) {
		v, err := client.Get[client.OAuthClient](ctx, r.c, client.OpGetOAuthClient, id)
		if err != nil {
			return 0, err
		}
		return v.Revision, nil
	}
}

// patch sends only what changed, so a rename does not drop the client's
// pending authorization requests (a redirect URI or scope change does).
func (m *oauthClientModel) patch(ctx context.Context, state *oauthClientModel, diags *diagnostics) (client.OAuthClientPatch, bool) {
	var p client.OAuthClientPatch
	changed := false
	if !m.ClientName.Equal(state.ClientName) {
		s := m.ClientName.ValueString()
		p.ClientName, changed = &s, true
	}
	if !m.ClientURI.Equal(state.ClientURI) {
		s := m.ClientURI.ValueString() // "" removes it
		p.ClientURI, changed = &s, true
	}
	if !m.RedirectURIs.Equal(state.RedirectURIs) {
		p.RedirectURIs, changed = sortedStrings(stringsOf(ctx, m.RedirectURIs, diags)), true
	}
	if !m.Scopes.IsUnknown() && !m.Scopes.Equal(state.Scopes) {
		p.Scopes, changed = sortedStrings(stringsOf(ctx, m.Scopes, diags)), true
	}
	return p, changed
}

func (r *oauthClientResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state oauthClientModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	rev := state.Revision.ValueInt64()
	var out *client.OAuthClient
	if p, changed := plan.patch(ctx, &state, &resp.Diagnostics); changed {
		var v client.OAuthClient
		err := writeWithRetry(ctx, &resp.Diagnostics, "OAuth client", rev, r.reread(id), func(ctx context.Context, rev int64) error {
			return r.c.Call(ctx, client.OpUpdateOAuthClient, p, &v, rev, id)
		})
		if err != nil {
			addAPIError(&resp.Diagnostics, "Cannot update OAuth client", err, oauthClientFields)
			return
		}
		out, rev = &v, v.Revision
	}
	secret := state.ClientSecret
	if !sameMap(plan.Rotate, state.Rotate) {
		var v client.OAuthClientCreated
		err := writeWithRetry(ctx, &resp.Diagnostics, "OAuth client", rev, r.reread(id), func(ctx context.Context, rev int64) error {
			return r.c.Call(ctx, client.OpRotateOAuthSecret, nil, &v, rev, id)
		})
		if err != nil {
			addAPIError(&resp.Diagnostics, "Cannot rotate the client secret", err, nil)
			return
		}
		out, secret = &v.OAuthClient, optString(v.ClientSecret)
	}
	if out == nil {
		v, err := client.Get[client.OAuthClient](ctx, r.c, client.OpGetOAuthClient, id)
		if err != nil {
			addAPIError(&resp.Diagnostics, "Cannot read OAuth client", err, nil)
			return
		}
		out = v
	}
	plan.from(out)
	plan.ClientSecret = secret
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *oauthClientResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m oauthClientModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.c.Call(ctx, client.OpDeleteOAuthClient, nil, nil, 0, m.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "Cannot delete OAuth client", err, nil)
	}
}

// ImportState adopts a static client by id (ocl_…). The secret cannot be
// recovered, so client_secret stays null.
func (r *oauthClientResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	v, err := client.Get[client.OAuthClient](ctx, r.c, client.OpGetOAuthClient, strings.TrimSpace(req.ID))
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot import OAuth client "+req.ID, err, nil)
		return
	}
	if v.Kind != "static" {
		resp.Diagnostics.AddError("Not a static OAuth client",
			"Only static clients can be managed. "+req.ID+" registered itself ("+v.Kind+").")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), v.ID)...)
}
