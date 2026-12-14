package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

type folderModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Icon        types.String `tfsdk:"icon"`
	IconStyle   types.Object `tfsdk:"icon_style"`
	Description types.String `tfsdk:"description"`
	ParentID    types.String `tfsdk:"parent_id"`
	Position    types.Int64  `tfsdk:"position"`
	SharedWith  types.Set    `tfsdk:"shared_with"`
	OwnerID     types.String `tfsdk:"owner_id"`
	Revision    types.Int64  `tfsdk:"revision"`
}

var folderFields = map[string]string{"name": "name", "icon": "icon", "description": "description", "parent_id": "parent_id",
	"position": "position", "shared_with": "shared_with"}

type folderResource struct{ withClient }

var (
	_ resource.ResourceWithImportState = (*folderResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*folderResource)(nil)
)

func newViewFolderResource() resource.Resource { return &folderResource{} }

func (r *folderResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_view_folder"
}

func (r *folderResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A folder of saved views. Folders nest (at most 4 levels, 200 folders per user) and can be shared " +
			"read-only with other users: the people in `shared_with` see the folder and every view and folder inside it.\n\n" +
			"Destroying a folder never deletes views: its subfolders and views move to the folder's parent. Put a view in a folder with " +
			"`orbit_view.folder_id`. Needs `items.read` and `items.write`.",
		Attributes: map[string]schema.Attribute{
			"id": idAttr("Folder id (`vfd_…`). Assigned by Orbit."),
			"name": schema.StringAttribute{Required: true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 80),
					stringvalidator.RegexMatches(trimmedRE, "must not start or end with whitespace")},
				MarkdownDescription: "Display name."},
			"icon_style": iconStyleAttr(),
			"icon": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators:          iconValidators(),
				MarkdownDescription: "A lucide name or any Iconify name `set:name`, e.g. `home` or `tabler:folder`. Empty shows a folder."},
			"description": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{stringvalidator.LengthAtMost(500)}, MarkdownDescription: "Free-text description."},
			"parent_id": schema.StringAttribute{Optional: true,
				Validators:          []validator.String{stringvalidator.RegexMatches(folderIDRE, "must be a view folder id (vfd_…)")},
				MarkdownDescription: "The folder this one is in (`vfd_…`). Leave out for the top level: unlike `orbit_view.folder_id`, this is always managed, so removing it moves the folder to the top level. Moving a folder into a shared folder shares it with that folder's people."},
			"position": schema.Int64Attribute{Optional: true, Computed: true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
				Validators:          []validator.Int64{int64validator.AtLeast(0)},
				MarkdownDescription: "Order among the folders with the same parent. New and moved folders go last unless a position is given."},
			"shared_with": schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true,
				Default:             setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
				Validators:          []validator.Set{setvalidator.SizeAtMost(50)},
				MarkdownDescription: "User ids (`usr_…`) that see the folder and everything inside it, read-only."},
			"owner_id": schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "The user who owns the folder."},
			"revision": revisionAttr(),
		},
	}
}

// ModifyPlan plans a new position for a folder that moves to another parent
// (or to a parent not known until apply) without a configured position:
// the server puts it last.
func (r *folderResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var plan, state folderModel
	var cfgPos types.Int64
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("position"), &cfgPos)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfgPos.IsNull() && (plan.ParentID.IsUnknown() || plan.ParentID.ValueString() != state.ParentID.ValueString()) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("position"), types.Int64Unknown())...)
	}
}

func (m *folderModel) input(ctx context.Context, diags *diagnostics, prior types.Object) client.FolderInput {
	parent := m.ParentID.ValueString()
	in := client.FolderInput{Name: m.Name.ValueString(), Icon: m.Icon.ValueString(), IconStyle: iconStyleInput(m.IconStyle, prior), Description: m.Description.ValueString(),
		ParentID: &parent, SharedWith: sortedStrings(stringsOf(ctx, m.SharedWith, diags))}
	if !m.Position.IsNull() && !m.Position.IsUnknown() {
		p := m.Position.ValueInt64()
		in.Position = &p
	}
	return in
}

func (m *folderModel) from(v *client.Folder) {
	m.ID = types.StringValue(v.ID)
	m.Name = types.StringValue(v.Name)
	m.Icon = types.StringValue(v.Icon)
	m.IconStyle = iconStyleObjectOf(v.IconStyle)
	m.Description = types.StringValue(v.Description)
	m.ParentID = types.StringNull()
	if v.ParentID != nil {
		m.ParentID = optString(*v.ParentID)
	}
	m.Position = types.Int64Value(v.Position)
	m.SharedWith = setOf(sortedStrings(v.SharedWith))
	m.OwnerID = types.StringValue(v.OwnerID)
	m.Revision = types.Int64Value(v.Revision)
}

func (r *folderResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m folderModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := m.input(ctx, &resp.Diagnostics, types.ObjectNull(iconStyleAttrTypes))
	if resp.Diagnostics.HasError() {
		return
	}
	var out client.Folder
	if err := r.c.Call(ctx, client.OpCreateViewFolder, in, &out, 0); err != nil {
		addAPIError(&resp.Diagnostics, "Cannot create view folder", err, folderFields)
		return
	}
	m.from(&out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *folderResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m folderModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := client.Get[client.Folder](ctx, r.c, client.OpGetViewFolder, m.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read view folder", err, nil)
		return
	}
	m.from(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *folderResource) reread(id string) func(context.Context) (int64, error) {
	return func(ctx context.Context) (int64, error) {
		v, err := client.Get[client.Folder](ctx, r.c, client.OpGetViewFolder, id)
		if err != nil {
			return 0, err
		}
		return v.Revision, nil
	}
}

func (r *folderResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state folderModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := plan.input(ctx, &resp.Diagnostics, state.IconStyle)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	var out client.Folder
	err := writeWithRetry(ctx, &resp.Diagnostics, "view folder", state.Revision.ValueInt64(), r.reread(id), func(ctx context.Context, rev int64) error {
		return r.c.Call(ctx, client.OpUpdateViewFolder, in, &out, rev, id)
	})
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot update view folder", err, folderFields)
		return
	}
	plan.from(&out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete removes the folder without deleting views: they move to its parent.
func (r *folderResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m folderModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := m.ID.ValueString()
	err := writeWithRetry(ctx, &resp.Diagnostics, "view folder", m.Revision.ValueInt64(), r.reread(id), func(ctx context.Context, rev int64) error {
		return r.c.Call(ctx, client.OpDeleteViewFolder, nil, nil, rev, id)
	})
	if err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "Cannot delete view folder", err, nil)
	}
}

// ImportState adopts a folder by id (vfd_…).
func (r *folderResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	v, err := client.Get[client.Folder](ctx, r.c, client.OpGetViewFolder, strings.TrimSpace(req.ID))
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot import view folder "+req.ID, err, nil)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), v.ID)...)
}

// ---------- Data sources ----------

type folderDS struct {
	ID          string      `tfsdk:"id"`
	Name        string      `tfsdk:"name"`
	Icon        string      `tfsdk:"icon"`
	IconStyle   iconStyleDS `tfsdk:"icon_style"`
	Description string      `tfsdk:"description"`
	ParentID    string      `tfsdk:"parent_id"`
	Position    int64       `tfsdk:"position"`
	Depth       int64       `tfsdk:"depth"`
	SharedWith  []string    `tfsdk:"shared_with"`
	ShareRoot   bool        `tfsdk:"share_root"`
	OwnerID     string      `tfsdk:"owner_id"`
	ViewCount   int64       `tfsdk:"view_count"`
}

func folderDSOf(v *client.Folder) folderDS {
	parent := ""
	if v.ParentID != nil {
		parent = *v.ParentID
	}
	return folderDS{ID: v.ID, Name: v.Name, Icon: v.Icon, IconStyle: iconStyleDSOf(v.IconStyle), Description: v.Description, ParentID: parent, Position: v.Position,
		Depth: v.Depth, SharedWith: sortedStrings(v.SharedWith), ShareRoot: v.ShareRoot, OwnerID: v.OwnerID, ViewCount: v.ViewCount}
}

func folderDSAttrs(lookup bool) map[string]dschema.Attribute {
	attrs := map[string]dschema.Attribute{
		"id":          dschema.StringAttribute{Computed: true, MarkdownDescription: "Folder id (`vfd_…`)."},
		"name":        dschema.StringAttribute{Computed: true, MarkdownDescription: "Display name."},
		"icon":        dschema.StringAttribute{Computed: true, MarkdownDescription: "A lucide name or any Iconify name `set:name`; empty shows a folder."},
		"icon_style":  iconStyleDSAttr(),
		"description": dschema.StringAttribute{Computed: true, MarkdownDescription: "Free-text description."},
		"parent_id":   dschema.StringAttribute{Computed: true, MarkdownDescription: "The folder it is in, in the token's user's tree; empty at the top level."},
		"position":    dschema.Int64Attribute{Computed: true, MarkdownDescription: "Order among the folders with the same parent."},
		"depth":       dschema.Int64Attribute{Computed: true, MarkdownDescription: "1 for a top-level folder."},
		"shared_with": dschema.SetAttribute{Computed: true, ElementType: types.StringType,
			MarkdownDescription: "User ids the folder is shared with. Only the owner sees them: empty on folders shared with the token's user."},
		"share_root": dschema.BoolAttribute{Computed: true,
			MarkdownDescription: "A folder shared with the token's user, at the top of the share. It is read-only."},
		"owner_id":   dschema.StringAttribute{Computed: true, MarkdownDescription: "The user who owns the folder."},
		"view_count": dschema.Int64Attribute{Computed: true, MarkdownDescription: "Views directly in the folder that the token's user can see."},
	}
	if lookup {
		attrs["id"] = dschema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Look up by id (`vfd_…`)."}
		attrs["name"] = dschema.StringAttribute{Optional: true, Computed: true,
			MarkdownDescription: "Look up by name. It must match exactly one folder the token's user can see."}
	}
	return attrs
}

type folderDataSource struct{ withDSClient }

func newViewFolderDataSource() datasource.DataSource { return &folderDataSource{} }

func (d *folderDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_view_folder"
}

func (d *folderDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{MarkdownDescription: "Looks up one view folder by id or name. Needs `items.read`.",
		Attributes: folderDSAttrs(true)}
}

func (d *folderDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{exactlyOne("id", "name")}
}

func (d *folderDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var id, name types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &id)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("name"), &name)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var v *client.Folder
	if !id.IsNull() {
		f, err := client.Get[client.Folder](ctx, d.c, client.OpGetViewFolder, id.ValueString())
		if err != nil {
			addAPIError(&resp.Diagnostics, "Cannot find view folder "+id.ValueString(), err, nil)
			return
		}
		v = f
	} else {
		list, err := client.List[client.Folder](ctx, d.c, client.OpListViewFolders, nil)
		if err != nil {
			addAPIError(&resp.Diagnostics, "Cannot list view folders", err, nil)
			return
		}
		var found []int
		for i := range list {
			if list[i].Name == name.ValueString() {
				found = append(found, i)
			}
		}
		switch len(found) {
		case 0:
			resp.Diagnostics.AddAttributeError(path.Root("name"), "View folder not found", "No folder named "+name.ValueString()+" is visible to the token's user.")
			return
		case 1:
			v = &list[found[0]]
		default:
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Ambiguous view folder name",
				"More than one folder is named "+name.ValueString()+"; look it up by id.")
			return
		}
	}
	out := folderDSOf(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

type foldersDSModel struct {
	IDs     []string   `tfsdk:"ids"`
	Folders []folderDS `tfsdk:"folders"`
}

type foldersDataSource struct{ withDSClient }

func newViewFoldersDataSource() datasource.DataSource { return &foldersDataSource{} }

func (d *foldersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_view_folders"
}

func (d *foldersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Lists the view folders the token's user can see, in tree order (each folder followed by its subfolders), " +
			"including folders shared with them. Needs `items.read`.",
		Attributes: map[string]dschema.Attribute{
			"ids": dschema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The folder ids, in order."},
			"folders": dschema.ListNestedAttribute{Computed: true, MarkdownDescription: "The folders, in order.",
				NestedObject: dschema.NestedAttributeObject{Attributes: folderDSAttrs(false)}},
		}}
}

func (d *foldersDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	list, err := client.List[client.Folder](ctx, d.c, client.OpListViewFolders, nil)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot list view folders", err, nil)
		return
	}
	out := foldersDSModel{IDs: []string{}, Folders: []folderDS{}}
	for i := range list {
		out.IDs = append(out.IDs, list[i].ID)
		out.Folders = append(out.Folders, folderDSOf(&list[i]))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}
