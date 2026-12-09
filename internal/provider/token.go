package provider

import (
	"context"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// permissions a token can be granted.
var permissions = []string{"items.read", "items.write", "automations.manage", "settings.read", "settings.write", "tokens.manage",
	"users.manage", "audit.read"}

type tokenModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Grants    types.Set    `tfsdk:"grants"`
	Root      types.Bool   `tfsdk:"root"`
	ExpiresAt types.String `tfsdk:"expires_at"`
	Token     types.String `tfsdk:"token"`
	Prefix    types.String `tfsdk:"prefix"`
	Last4     types.String `tfsdk:"last4"`
	OwnerID   types.String `tfsdk:"owner_id"`
}

type tokenResource struct{ withClient }

var (
	_ resource.ResourceWithImportState    = (*tokenResource)(nil)
	_ resource.ResourceWithValidateConfig = (*tokenResource)(nil)
)

func newAPITokenResource() resource.Resource { return &tokenResource{} }

func (r *tokenResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_token"
}

func (r *tokenResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepStr := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	replStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An API token owned by the user of the provider's token. Needs `tokens.manage`. Tokens cannot be edited: " +
			"every argument change issues a new token and revokes the old one. A token never has more permissions than its creator, " +
			"and only a root token can create a root token. A revoked or expired token is recreated on the next apply.\n\n" +
			"Orbit asks browser sessions for a recent sign-in before creating a token; API tokens skip that step, so the provider can " +
			"create tokens without a password.\n\n" +
			"The token value is shown by Orbit only once. It is kept in state as the sensitive `token`; protect the state accordingly " +
			"(encrypted remote backend, restricted access) and prefer `expires_at`.",
		Attributes: map[string]schema.Attribute{
			"id": idAttr("Token id (`tok_…`). Assigned by Orbit; it is not the token value."),
			"name": schema.StringAttribute{Required: true, PlanModifiers: replStr,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(trimmedRE, "must not start or end with whitespace")},
				MarkdownDescription: "Name that identifies the token in the app and the audit log."},
			"grants": schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown(), setplanmodifier.RequiresReplace()},
				Validators:    []validator.Set{setvalidator.ValueStringsAre(stringvalidator.OneOf(permissions...))},
				MarkdownDescription: "Permissions: any of `items.read`, `items.write`, `automations.manage`, `settings.read`, `settings.write`, " +
					"`tokens.manage`, `users.manage`, `audit.read`. Leave out with `root = true` (a root token holds all of them)."},
			"root": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
				MarkdownDescription: "Create a root token with every administrative permission. Only a root token (or an administrator in " +
					"the app) can create one. Treat it like a password."},
			"expires_at": schema.StringAttribute{Optional: true, PlanModifiers: replStr,
				MarkdownDescription: "Expiry as an RFC 3339 time in the future. Tokens do not expire by default."},
			"token": schema.StringAttribute{Computed: true, Sensitive: true, PlanModifiers: keepStr,
				MarkdownDescription: "The token value (`orb_…`), set once on create. Null after an import."},
			"prefix":   schema.StringAttribute{Computed: true, PlanModifiers: keepStr, MarkdownDescription: "Identifying prefix, e.g. `orb_ab12cd34`."},
			"last4":    schema.StringAttribute{Computed: true, PlanModifiers: keepStr, MarkdownDescription: "Last four characters of the token."},
			"owner_id": schema.StringAttribute{Computed: true, PlanModifiers: keepStr, MarkdownDescription: "User who owns the token."},
		},
	}
}

func (r *tokenResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m tokenModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	hasGrants := !m.Grants.IsNull() && !m.Grants.IsUnknown() && len(m.Grants.Elements()) > 0
	if m.Root.ValueBool() && hasGrants {
		resp.Diagnostics.AddAttributeError(path.Root("grants"), "grants and root together", "A root token carries every permission; leave grants out.")
	}
	if !m.Root.IsUnknown() && !m.Root.ValueBool() && !m.Grants.IsUnknown() && !hasGrants {
		resp.Diagnostics.AddAttributeError(path.Root("grants"), "Missing grants", "Choose at least one permission, or set root = true.")
	}
	if s := m.ExpiresAt.ValueString(); s != "" {
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("expires_at"), "Invalid expires_at", "Use an RFC 3339 time such as 2027-01-01T00:00:00Z.")
		}
	}
}

func (m *tokenModel) from(v *client.Token) {
	m.ID = types.StringValue(v.ID)
	m.Name = types.StringValue(v.Name)
	g := slices.Clone(v.Grants)
	slices.Sort(g)
	m.Grants = setOf(g)
	m.Root = types.BoolValue(v.Root)
	m.Prefix = types.StringValue(v.Prefix)
	m.Last4 = types.StringValue(v.Last4)
	m.OwnerID = types.StringValue(v.OwnerID)
	// Keep the configured spelling of expires_at when it is the same instant.
	if v.ExpiresAt == nil {
		m.ExpiresAt = types.StringNull()
	} else if t, err := time.Parse(time.RFC3339, m.ExpiresAt.ValueString()); err != nil || !t.Equal(*v.ExpiresAt) {
		m.ExpiresAt = types.StringValue(v.ExpiresAt.UTC().Format(time.RFC3339))
	}
}

func (r *tokenResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m tokenModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := client.TokenCreate{Name: m.Name.ValueString(), Root: m.Root.ValueBool()}
	if !m.Root.ValueBool() {
		in.Grants = sortedStrings(stringsOf(ctx, m.Grants, &resp.Diagnostics))
	}
	if s := m.ExpiresAt.ValueString(); s != "" {
		t, _ := time.Parse(time.RFC3339, s)
		in.ExpiresAt = &t
	}
	var out client.TokenCreated
	if err := r.c.Call(ctx, client.OpCreateToken, in, &out, 0); err != nil {
		addAPIError(&resp.Diagnostics, "Cannot create API token", err, map[string]string{"name": "name", "grants": "grants", "expires_at": "expires_at"})
		return
	}
	m.from(&out.Token)
	m.Token = types.StringValue(out.Value)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *tokenResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m tokenModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := client.Get[client.Token](ctx, r.c, client.OpGetToken, m.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read API token", err, nil)
		return
	}
	if v.RevokedAt != nil || (v.ExpiresAt != nil && !v.ExpiresAt.After(time.Now())) {
		// A revoked or expired token is gone: plan a new one.
		resp.State.RemoveResource(ctx)
		return
	}
	m.from(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *tokenResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Every argument requires replacement; only computed values can reach here.
	var m tokenModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *tokenResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m tokenModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.c.Call(ctx, client.OpRevokeToken, nil, nil, 0, m.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "Cannot revoke API token", err, nil)
	}
}

// ImportState adopts an existing token by id. The value cannot be recovered,
// so token stays null.
func (r *tokenResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
