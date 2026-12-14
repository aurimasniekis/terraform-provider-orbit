package provider

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// Layouts and built-in view slugs, as the server defines them.
var (
	viewLayouts = []string{"list", "board", "table", "gallery", "timeline", "aisle", "grid"}
	systemSlugs = []string{"inbox", "today", "upcoming", "anytime"}
)

type viewModel struct {
	ID            types.String `tfsdk:"id"`
	Slug          types.String `tfsdk:"slug"`
	Name          types.String `tfsdk:"name"`
	Icon          types.String `tfsdk:"icon"`
	IconStyle     types.Object `tfsdk:"icon_style"`
	Description   types.String `tfsdk:"description"`
	Filter        types.String `tfsdk:"filter"`
	Layout        types.String `tfsdk:"layout"`
	GroupBy       types.String `tfsdk:"group_by"`
	SortBy        types.String `tfsdk:"sort_by"`
	VisibleFields types.List   `tfsdk:"visible_fields"`
	Options       types.String `tfsdk:"options"`
	Position      types.Int64  `tfsdk:"position"`
	SharedWith    types.Set    `tfsdk:"shared_with"`
	FolderID      types.String `tfsdk:"folder_id"`
	System        types.Bool   `tfsdk:"system"`
	OwnerID       types.String `tfsdk:"owner_id"`
	Revision      types.Int64  `tfsdk:"revision"`
}

var viewFields = map[string]string{"slug": "slug", "name": "name", "icon": "icon", "description": "description", "filter": "filter",
	"layout": "layout", "group_by": "group_by", "sort": "sort_by", "visible_fields": "visible_fields", "options": "options",
	"position": "position", "shared_with": "shared_with", "folder_id": "folder_id"}

type viewResource struct{ withClient }

var (
	_ resource.ResourceWithImportState = (*viewResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*viewResource)(nil)
)

func newViewResource() resource.Resource { return &viewResource{} }

func (r *viewResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_view"
}

// jsonObject validates that a string is a JSON object of at most 8 KiB.
type jsonObject struct{}

func (jsonObject) Description(context.Context) string {
	return "must be a JSON object of at most 8 KiB"
}
func (v jsonObject) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (jsonObject) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(req.ConfigValue.ValueString()), &m); err != nil || m == nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid options", "options must be a JSON object, e.g. jsonencode({ show_done = false }).")
		return
	}
	if b, _ := json.Marshal(m); len(b) > 8<<10 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid options", "options must be at most 8 KiB of JSON.")
	}
}

func (r *viewResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A saved view: a filter over items with a layout (list, board, table, gallery, timeline, aisle or grid), " +
			"grouping, sorting and visible fields. Custom views belong to the token's user and are visible to the users in `shared_with`.\n\n" +
			"The built-in views (`inbox`, `today`, `upcoming`, `anytime`) cannot be created or deleted. Adopt one with " +
			"`terraform import orbit_view.<name> inbox` and manage its editable fields; its slug never changes. Destroying an adopted " +
			"built-in view only removes it from state, with a warning. Built-in views are shared by every user, so a change applies to " +
			"everyone.\n\nThe `filter` is checked with the server at plan time. Needs `items.read` and `items.write`.",
		Attributes: map[string]schema.Attribute{
			"id": idAttr("View id (`viw_…`). Assigned by Orbit."),
			"slug": schema.StringAttribute{Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Validators:    []validator.String{stringvalidator.RegexMatches(slugRE, "must be lowercase letters, digits and -, up to 64 characters")},
				MarkdownDescription: "URL name, unique among your views. Derived from the name when the view is created without one. " +
					"Cannot change on a built-in view."},
			"name": schema.StringAttribute{Required: true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 80),
					stringvalidator.RegexMatches(trimmedRE, "must not start or end with whitespace")},
				MarkdownDescription: "Display name."},
			"icon_style": iconStyleAttr(),
			"icon": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators:          iconValidators(),
				MarkdownDescription: "A lucide name or any Iconify name `set:name`, e.g. `shopping-cart` or `tabler:plane`."},
			"description": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{stringvalidator.LengthAtMost(500)}, MarkdownDescription: "Free-text description."},
			"filter": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{stringvalidator.LengthAtMost(2000)},
				MarkdownDescription: "Filter expression (expr-lang syntax), e.g. `labels.project == \"home\" && status != \"done\"`. Empty " +
					"matches every item. A comparison with a missing value is false, `!=` included: `labels.x != \"a\"` only matches items that " +
					"have `labels.x`; use `!(labels.x == \"a\")` to include items without it. Checked with `POST /filters/validate` at plan time; errors show the server's message and position."},
			"layout": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("list"),
				Validators:          []validator.String{stringvalidator.OneOf(viewLayouts...)},
				MarkdownDescription: "`list` (default), `board`, `table`, `gallery`, `timeline`, `aisle` or `grid`."},
			"group_by": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators:          []validator.String{stringvalidator.RegexMatches(groupByRE, "must be empty, status, source, due or labels.<key>")},
				MarkdownDescription: "Grouping: empty, `status`, `source`, `due` (today / this week / later) or `labels.<key>`."},
			"sort_by": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{stringvalidator.RegexMatches(sortRE,
					"must be field:asc or field:desc with field created_at, updated_at, due_at, start_at, title, sort_key or labels.<key>")},
				MarkdownDescription: "Sort as `field:asc|desc` (`created_at`, `updated_at`, `due_at`, `start_at`, `title`, `sort_key` or " +
					"`labels.<key>`). Empty means `created_at:desc`."},
			"visible_fields": schema.ListAttribute{ElementType: types.StringType, Optional: true, Computed: true,
				Default: listdefault.StaticValue(types.ListValueMust(types.StringType, []attr.Value{})),
				Validators: []validator.List{listvalidator.SizeAtMost(30), listvalidator.ValueStringsAre(
					stringvalidator.RegexMatches(fieldNameRE, "must be a field name such as due_at, tags or labels.<key>"))},
				MarkdownDescription: "Fields shown on cards and rows, in order, e.g. `[\"labels.urgency\", \"tags\", \"due_at\"]`."},
			"options": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("{}"),
				Validators: []validator.String{jsonObject{}},
				MarkdownDescription: "Layout options as a JSON object (at most 8 KiB), e.g. `jsonencode({ show_done = false, card_cover = true })`. " +
					"Compared semantically, so key order and spacing never show as a change."},
			"position": schema.Int64Attribute{Optional: true, Computed: true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
				Validators:          []validator.Int64{int64validator.AtLeast(0)},
				MarkdownDescription: "Order in the sidebar. New views go after your last view."},
			"shared_with": schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true,
				Default:             setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
				Validators:          []validator.Set{setvalidator.SizeAtMost(50)},
				MarkdownDescription: "User ids (`usr_…`) that can see this view. Must be empty for built-in views, which everyone sees."},
			"folder_id": schema.StringAttribute{Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Validators:    []validator.String{stringvalidator.Any(stringvalidator.OneOf(""), stringvalidator.RegexMatches(folderIDRE, "must be a view folder id (vfd_…) or empty"))},
				MarkdownDescription: "The folder (`orbit_view_folder.id`) the view is filed in. Leave out to leave the placement unmanaged: the view " +
					"stays wherever it is (a new view goes to the top level) and moves made in the app are never reverted. Set it to move the view " +
					"into a folder (last there, unless `position` is set), or to `\"\"` to move it to the top level. Moving your view into a shared " +
					"folder shares it with that folder's people; moving it out stops that. On a view shared with you it files the view for you only. " +
					"Built-in views cannot be put in folders."},
			"system": schema.BoolAttribute{Computed: true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "Whether this is a built-in view (adopted by import)."},
			"owner_id": schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "Creator; empty for built-in views."},
			"revision": revisionAttr(),
		},
	}
}

func (r *viewResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan viewModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.State.Raw.IsNull() {
		// A new view without a slug gets one derived from its name, as the
		// server does: plan it so the plan shows the final slug.
		if plan.Slug.IsUnknown() && !plan.Name.IsUnknown() {
			var cfgSlug types.String
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("slug"), &cfgSlug)...)
			if cfgSlug.IsNull() {
				plan.Slug = types.StringValue(slugify(plan.Name.ValueString()))
				resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("slug"), plan.Slug)...)
			}
		}
		if slices.Contains(systemSlugs, plan.Slug.ValueString()) {
			resp.Diagnostics.AddAttributeError(path.Root("slug"), "Built-in view",
				"The "+plan.Slug.ValueString()+" view is built in and cannot be created. Adopt it instead: "+
					"terraform import <address> "+plan.Slug.ValueString())
			return
		}
	}
	if !req.State.Raw.IsNull() {
		// A view moved to another folder without a configured position goes last there.
		var state viewModel
		var cfgFolder types.String
		var cfgPosition types.Int64
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("folder_id"), &cfgFolder)...)
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("position"), &cfgPosition)...)
		if resp.Diagnostics.HasError() {
			return
		}
		// An unknown folder (created in this apply) is a move as far as the plan can tell.
		moves := cfgFolder.IsUnknown() || (!cfgFolder.IsNull() && cfgFolder.ValueString() != state.FolderID.ValueString())
		if moves && cfgPosition.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("position"), types.Int64Unknown())...)
		}
	}
	validateFilter(ctx, r.c, &resp.Diagnostics, path.Root("filter"), plan.Filter)
}

// slugify mirrors the server's slug derivation from a view name.
func slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 64 {
		out = strings.Trim(out[:64], "-")
	}
	if out == "" {
		out = "view"
	}
	return out
}

// input builds the request. folder is the configured folder_id: nil (null or
// unknown in the configuration) leaves the placement alone.
func (m *viewModel) input(ctx context.Context, diags *diagnostics, folder types.String, prior types.Object) client.ViewInput {
	in := client.ViewInput{Name: m.Name.ValueString(), Icon: m.Icon.ValueString(), IconStyle: iconStyleInput(m.IconStyle, prior), Description: m.Description.ValueString(),
		Filter: m.Filter.ValueString(), Layout: m.Layout.ValueString(), GroupBy: m.GroupBy.ValueString(), Sort: m.SortBy.ValueString(),
		VisibleFields: stringsOf(ctx, m.VisibleFields, diags), SharedWith: sortedStrings(stringsOf(ctx, m.SharedWith, diags)),
		Options: map[string]any{}}
	if !folder.IsNull() && !folder.IsUnknown() {
		f := folder.ValueString()
		in.FolderID = &f
	}
	if !m.Slug.IsUnknown() {
		in.Slug = m.Slug.ValueString()
	}
	if !m.Position.IsNull() && !m.Position.IsUnknown() {
		p := m.Position.ValueInt64()
		in.Position = &p
	}
	if s := m.Options.ValueString(); s != "" && !m.Options.IsUnknown() {
		if err := json.Unmarshal([]byte(s), &in.Options); err != nil || in.Options == nil {
			diags.AddAttributeError(path.Root("options"), "Invalid options", "options must be a JSON object.")
		}
	}
	return in
}

func (m *viewModel) from(v *client.View) {
	m.ID = types.StringValue(v.ID)
	m.Slug = types.StringValue(v.Slug)
	m.Name = types.StringValue(v.Name)
	m.Icon = types.StringValue(v.Icon)
	m.IconStyle = iconStyleObjectOf(v.IconStyle)
	m.Description = types.StringValue(v.Description)
	m.Filter = types.StringValue(v.Filter)
	m.Layout = types.StringValue(v.Layout)
	m.GroupBy = types.StringValue(v.GroupBy)
	m.SortBy = types.StringValue(v.Sort)
	fields := v.VisibleFields
	if fields == nil {
		fields = []string{}
	}
	m.VisibleFields = listOf(fields)
	m.Options = keepJSON(m.Options, v.Options)
	m.Position = types.Int64Value(v.Position)
	m.SharedWith = setOf(sortedStrings(v.SharedWith))
	// A view at the top level has no folder (null); keep a configured "" as it is.
	switch {
	case v.FolderID != nil:
		m.FolderID = types.StringValue(*v.FolderID)
	case !m.FolderID.IsNull() && !m.FolderID.IsUnknown() && m.FolderID.ValueString() == "":
	default:
		m.FolderID = types.StringNull()
	}
	m.System = types.BoolValue(v.System)
	owner := ""
	if v.OwnerID != nil {
		owner = *v.OwnerID
	}
	m.OwnerID = types.StringValue(owner)
	m.Revision = types.Int64Value(v.Revision)
}

func (r *viewResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m viewModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var folder types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("folder_id"), &folder)...)
	in := m.input(ctx, &resp.Diagnostics, folder, types.ObjectNull(iconStyleAttrTypes))
	if resp.Diagnostics.HasError() {
		return
	}
	var out client.View
	if err := r.c.Call(ctx, client.OpCreateView, in, &out, 0); err != nil {
		addAPIError(&resp.Diagnostics, "Cannot create view", err, viewFields)
		return
	}
	m.from(&out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *viewResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m viewModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := client.Get[client.View](ctx, r.c, client.OpGetView, m.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read view", err, nil)
		return
	}
	m.from(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *viewResource) reread(id string) func(context.Context) (int64, error) {
	return func(ctx context.Context) (int64, error) {
		v, err := client.Get[client.View](ctx, r.c, client.OpGetView, id)
		if err != nil {
			return 0, err
		}
		return v.Revision, nil
	}
}

func (r *viewResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state viewModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var folder types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("folder_id"), &folder)...)
	if folder.ValueString() == "" && !folder.IsNull() && !folder.IsUnknown() && state.FolderID.IsNull() {
		// "" on a view already at the top level (e.g. right after import): nothing to move.
		folder = types.StringNull()
	}
	in := plan.input(ctx, &resp.Diagnostics, folder, state.IconStyle)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	var out client.View
	err := writeWithRetry(ctx, &resp.Diagnostics, "view", state.Revision.ValueInt64(), r.reread(id), func(ctx context.Context, rev int64) error {
		return r.c.Call(ctx, client.OpUpdateView, in, &out, rev, id)
	})
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot update view", err, viewFields)
		return
	}
	plan.from(&out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *viewResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m viewModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if m.System.ValueBool() {
		resp.Diagnostics.AddWarning("Built-in view kept",
			"The "+m.Slug.ValueString()+" view is built in and cannot be deleted. It was removed from Terraform state only and keeps its "+
				"current settings in Orbit.")
		return
	}
	id := m.ID.ValueString()
	err := writeWithRetry(ctx, &resp.Diagnostics, "view", m.Revision.ValueInt64(), r.reread(id), func(ctx context.Context, rev int64) error {
		return r.c.Call(ctx, client.OpDeleteView, nil, nil, rev, id)
	})
	if err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "Cannot delete view", err, nil)
	}
}

// ImportState accepts an id (viw_…) or a slug (your own view wins over a
// built-in or shared view with the same slug, as in the app).
func (r *viewResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	v, err := client.Get[client.View](ctx, r.c, client.OpGetView, strings.TrimSpace(req.ID))
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot import view "+req.ID, err, nil)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), v.ID)...)
}

// ---------- Data sources ----------

type viewDS struct {
	ID            string      `tfsdk:"id"`
	Slug          string      `tfsdk:"slug"`
	Name          string      `tfsdk:"name"`
	Icon          string      `tfsdk:"icon"`
	IconStyle     iconStyleDS `tfsdk:"icon_style"`
	Description   string      `tfsdk:"description"`
	Filter        string      `tfsdk:"filter"`
	Layout        string      `tfsdk:"layout"`
	GroupBy       string      `tfsdk:"group_by"`
	SortBy        string      `tfsdk:"sort_by"`
	VisibleFields []string    `tfsdk:"visible_fields"`
	Options       string      `tfsdk:"options"`
	Position      int64       `tfsdk:"position"`
	SharedWith    []string    `tfsdk:"shared_with"`
	FolderID      string      `tfsdk:"folder_id"`
	System        bool        `tfsdk:"system"`
	OwnerID       string      `tfsdk:"owner_id"`
	ItemCount     int64       `tfsdk:"item_count"`
}

func viewDSOf(v *client.View) viewDS {
	opts := v.Options
	if opts == nil {
		opts = map[string]any{}
	}
	b, _ := json.Marshal(opts)
	owner := ""
	if v.OwnerID != nil {
		owner = *v.OwnerID
	}
	fields := v.VisibleFields
	if fields == nil {
		fields = []string{}
	}
	folder := ""
	if v.FolderID != nil {
		folder = *v.FolderID
	}
	return viewDS{FolderID: folder, ID: v.ID, Slug: v.Slug, Name: v.Name, Icon: v.Icon, IconStyle: iconStyleDSOf(v.IconStyle), Description: v.Description, Filter: v.Filter, Layout: v.Layout,
		GroupBy: v.GroupBy, SortBy: v.Sort, VisibleFields: fields, Options: string(b), Position: v.Position,
		SharedWith: sortedStrings(v.SharedWith), System: v.System, OwnerID: owner, ItemCount: v.ItemCount}
}

func viewDSAttrs(lookup bool) map[string]dschema.Attribute {
	attrs := map[string]dschema.Attribute{
		"id":             dschema.StringAttribute{Computed: true, MarkdownDescription: "View id (`viw_…`)."},
		"slug":           dschema.StringAttribute{Computed: true, MarkdownDescription: "URL name, unique among the owner's views."},
		"name":           dschema.StringAttribute{Computed: true, MarkdownDescription: "Display name."},
		"icon":           dschema.StringAttribute{Computed: true, MarkdownDescription: "A lucide name or any Iconify name `set:name`."},
		"icon_style":     iconStyleDSAttr(),
		"description":    dschema.StringAttribute{Computed: true, MarkdownDescription: "Free-text description."},
		"filter":         dschema.StringAttribute{Computed: true, MarkdownDescription: "Filter expression that selects the view's items. Empty matches every item."},
		"layout":         dschema.StringAttribute{Computed: true, MarkdownDescription: "`list`, `board`, `table`, `gallery`, `timeline`, `aisle` or `grid`."},
		"group_by":       dschema.StringAttribute{Computed: true, MarkdownDescription: "Grouping: empty, `status`, `source`, `due` or `labels.<key>`."},
		"sort_by":        dschema.StringAttribute{Computed: true, MarkdownDescription: "Sort (`field:asc|desc`); empty means `created_at:desc`."},
		"visible_fields": dschema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Fields shown on cards and rows, in order."},
		"options":        dschema.StringAttribute{Computed: true, MarkdownDescription: "Layout options as a JSON object; read it with `jsondecode`."},
		"position":       dschema.Int64Attribute{Computed: true, MarkdownDescription: "Order in the sidebar."},
		"shared_with":    dschema.SetAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "User ids the view is shared with."},
		"folder_id":      dschema.StringAttribute{Computed: true, MarkdownDescription: "The view folder (`vfd_…`) the view is filed in for the token's user; empty at the top level and for built-in views."},
		"system":         dschema.BoolAttribute{Computed: true, MarkdownDescription: "Whether it is a built-in view."},
		"owner_id":       dschema.StringAttribute{Computed: true, MarkdownDescription: "Creator; empty for built-in views."},
		"item_count":     dschema.Int64Attribute{Computed: true, MarkdownDescription: "Matching items the token's user can see."},
	}
	if lookup {
		attrs["id"] = dschema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Look up by id (`viw_…`)."}
		attrs["slug"] = dschema.StringAttribute{Optional: true, Computed: true,
			MarkdownDescription: "Look up by slug. Your own view wins over a built-in or shared view with the same slug."}
	}
	return attrs
}

type viewDataSource struct{ withDSClient }

func newViewDataSource() datasource.DataSource { return &viewDataSource{} }

func (d *viewDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_view"
}

func (d *viewDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{MarkdownDescription: "Looks up one view (built-in or custom) by slug or id. Needs `items.read`.",
		Attributes: viewDSAttrs(true)}
}

func (d *viewDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{exactlyOne("id", "slug")}
}

func (d *viewDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var id, slug types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &id)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("slug"), &slug)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lookup := id.ValueString() + slug.ValueString()
	v, err := client.Get[client.View](ctx, d.c, client.OpGetView, lookup)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot find view "+lookup, err, nil)
		return
	}
	out := viewDSOf(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

type viewsDSModel struct {
	Slugs []string `tfsdk:"slugs"`
	Views []viewDS `tfsdk:"views"`
}

type viewsDataSource struct{ withDSClient }

func newViewsDataSource() datasource.DataSource { return &viewsDataSource{} }

func (d *viewsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_views"
}

func (d *viewsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Lists the views the token's user can see: built-in views first, then by position and name. Needs `items.read`.",
		Attributes: map[string]dschema.Attribute{
			"slugs": dschema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The slugs, in order."},
			"views": dschema.ListNestedAttribute{Computed: true, MarkdownDescription: "The views, in order.",
				NestedObject: dschema.NestedAttributeObject{Attributes: viewDSAttrs(false)}},
		}}
}

func (d *viewsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	list, err := client.List[client.View](ctx, d.c, client.OpListViews, nil)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot list views", err, nil)
		return
	}
	out := viewsDSModel{Slugs: []string{}, Views: []viewDS{}}
	for i := range list {
		out.Slugs = append(out.Slugs, list[i].Slug)
		out.Views = append(out.Views, viewDSOf(&list[i]))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}
