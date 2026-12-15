package provider

import (
	"context"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

var labelKeyTypes = []string{"text", "enum", "number", "date", "duration"}

var labelValueType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"value": types.StringType, "name": types.StringType, "color": types.StringType,
}}

type labelValueModel struct {
	Value types.String `tfsdk:"value"`
	Name  types.String `tfsdk:"name"`
	Color types.String `tfsdk:"color"`
}

type labelKeyModel struct {
	ID        types.String `tfsdk:"id"`
	Key       types.String `tfsdk:"key"`
	Name      types.String `tfsdk:"name"`
	Type      types.String `tfsdk:"type"`
	Icon      types.String `tfsdk:"icon"`
	IconStyle types.Object `tfsdk:"icon_style"`
	Values    types.List   `tfsdk:"values"`
	Position  types.Int64  `tfsdk:"position"`
	Revision  types.Int64  `tfsdk:"revision"`
}

var labelKeyFields = map[string]string{"key": "key", "name": "name", "type": "type", "icon": "icon", "values": "values", "position": "position"}

type labelKeyResource struct{ withClient }

var (
	_ resource.ResourceWithImportState    = (*labelKeyResource)(nil)
	_ resource.ResourceWithValidateConfig = (*labelKeyResource)(nil)
)

func newLabelKeyResource() resource.Resource { return &labelKeyResource{} }

func (r *labelKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_label_key"
}

func (r *labelKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A label key: one of the household's custom fields (project, urgency, aisle, …) with a display name, a type " +
			"and, for `enum` keys, ordered values with display names and colours. The value order is the group and sort order in views. " +
			"Label keys are shared by all users. Deleting one removes only the definition: labels already on items stay, and the key " +
			"is recreated as `text` the next time an item uses it. Needs `items.read` and `items.write`.",
		Attributes: map[string]schema.Attribute{
			"id": idAttr("Label key id (`lbk_…`). Assigned by Orbit."),
			"key": schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators: []validator.String{stringvalidator.RegexMatches(labelKeyRE,
					"must be lowercase letters, digits and _, starting with a letter, up to 32 characters")},
				MarkdownDescription: "The key used in item labels and filters (`labels.<key>`). Cannot change: a new key replaces the definition."},
			"name": schema.StringAttribute{Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{defaultFrom{attr: "key", valid: labelKeyRE.MatchString, fn: titleCase,
					desc: "Defaults to the key in title case."}},
				Validators: []validator.String{stringvalidator.LengthBetween(1, 80),
					stringvalidator.RegexMatches(trimmedRE, "must not start or end with whitespace")},
				MarkdownDescription: "Display name. Defaults to the key in title case (`due_soon` → `Due Soon`)."},
			"type": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("text"),
				Validators:          []validator.String{stringvalidator.OneOf(labelKeyTypes...)},
				MarkdownDescription: "Value type: `text` (default), `enum`, `number`, `date` or `duration`. Numbers sort numerically and enum keys by value order."},
			"icon_style": iconStyleAttr(),
			"icon": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators:          iconValidators(),
				MarkdownDescription: "A lucide name or any Iconify name `set:name`, e.g. `flame`. Empty for none."},
			"values": schema.ListNestedAttribute{Optional: true, Computed: true,
				Default:             listdefault.StaticValue(types.ListValueMust(labelValueType, []attr.Value{})),
				Validators:          []validator.List{listvalidator.SizeAtMost(100)},
				MarkdownDescription: "Ordered values (at most 100). Their order is the group and sort order; mostly used with `type = \"enum\"`.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"value": schema.StringAttribute{Required: true,
						Validators: []validator.String{stringvalidator.LengthBetween(1, 200),
							stringvalidator.RegexMatches(trimmedRE, "must not start or end with whitespace")},
						MarkdownDescription: "The stored label value, e.g. `high`."},
					"name": schema.StringAttribute{Optional: true, Validators: []validator.String{stringvalidator.LengthBetween(1, 80)},
						MarkdownDescription: "Display name. Defaults to the value."},
					"color": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("neutral"),
						Validators:          []validator.String{stringvalidator.OneOf(colors...)},
						MarkdownDescription: "Colour token: `neutral` (default), `primary`, `time`, `location`, `urgent` or `mcp`."},
				}},
			},
			"position": schema.Int64Attribute{Optional: true, Computed: true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
				Validators:          []validator.Int64{int64validator.AtLeast(0)},
				MarkdownDescription: "Order among label keys. Defaults to after the last key."},
			"revision": revisionAttr(),
		},
	}
}

func (r *labelKeyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m labelKeyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || m.Values.IsNull() || m.Values.IsUnknown() {
		return
	}
	var vals []labelValueModel
	resp.Diagnostics.Append(m.Values.ElementsAs(ctx, &vals, false)...)
	seen := map[string]bool{}
	for i, v := range vals {
		if v.Value.IsUnknown() || v.Value.IsNull() {
			continue
		}
		if seen[v.Value.ValueString()] {
			resp.Diagnostics.AddAttributeError(path.Root("values").AtListIndex(i).AtName("value"), "Duplicate label value",
				"The value "+v.Value.ValueString()+" is listed twice.")
		}
		seen[v.Value.ValueString()] = true
	}
}

func (m *labelKeyModel) input(ctx context.Context, diags *diagnostics, prior types.Object) client.LabelKeyInput {
	in := client.LabelKeyInput{Key: m.Key.ValueString(), Name: m.Name.ValueString(), Type: m.Type.ValueString(), Icon: m.Icon.ValueString(), IconStyle: iconStyleInput(m.IconStyle, prior),
		Values: []client.LabelValue{}}
	if !m.Position.IsNull() && !m.Position.IsUnknown() {
		p := m.Position.ValueInt64()
		in.Position = &p
	}
	if !m.Values.IsNull() && !m.Values.IsUnknown() {
		var vals []labelValueModel
		diags.Append(m.Values.ElementsAs(ctx, &vals, false)...)
		for _, v := range vals {
			in.Values = append(in.Values, client.LabelValue{Value: v.Value.ValueString(), Name: v.Name.ValueString(), Color: v.Color.ValueString()})
		}
	}
	return in
}

// from copies the server's label key. A value's name stays null when it
// equals the value and the configuration did not spell it out.
func (m *labelKeyModel) from(ctx context.Context, v *client.LabelKey, diags *diagnostics) {
	var prior []labelValueModel
	if !m.Values.IsNull() && !m.Values.IsUnknown() {
		diags.Append(m.Values.ElementsAs(ctx, &prior, false)...)
	}
	elems := make([]attr.Value, len(v.Values))
	for i, sv := range v.Values {
		name := types.StringValue(sv.Name)
		explicit := i < len(prior) && !prior[i].Name.IsNull() && prior[i].Name.ValueString() == sv.Name
		if sv.Name == sv.Value && !explicit {
			name = types.StringNull()
		}
		color := sv.Color
		if color == "" {
			color = "neutral"
		}
		elems[i] = types.ObjectValueMust(labelValueType.AttrTypes, map[string]attr.Value{
			"value": types.StringValue(sv.Value), "name": name, "color": types.StringValue(color)})
	}
	m.ID = types.StringValue(v.ID)
	m.Key = types.StringValue(v.Key)
	m.Name = types.StringValue(v.Name)
	m.Type = types.StringValue(v.Type)
	m.Icon = types.StringValue(v.Icon)
	m.IconStyle = iconStyleObjectOf(v.IconStyle)
	m.Values = types.ListValueMust(labelValueType, elems)
	m.Position = types.Int64Value(v.Position)
	m.Revision = types.Int64Value(v.Revision)
}

func (r *labelKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m labelKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := m.input(ctx, &resp.Diagnostics, types.ObjectNull(iconStyleAttrTypes))
	if m.Name.IsUnknown() {
		in.Name = ""
	}
	var out client.LabelKey
	if err := r.c.Call(ctx, client.OpCreateLabelKey, in, &out, 0); err != nil {
		addAPIError(&resp.Diagnostics, "Cannot create label key", err, labelKeyFields)
		if client.Status(err) == 422 {
			resp.Diagnostics.AddAttributeWarning(path.Root("key"), "Existing label keys can be adopted",
				"Orbit creates a text label key automatically the first time an item uses it. If the key already exists, import it: "+
					"terraform import <address> "+m.Key.ValueString())
		}
		return
	}
	m.from(ctx, &out, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *labelKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m labelKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := client.Get[client.LabelKey](ctx, r.c, client.OpGetLabelKey, m.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read label key", err, nil)
		return
	}
	m.from(ctx, v, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *labelKeyResource) reread(id string) func(context.Context) (int64, error) {
	return func(ctx context.Context) (int64, error) {
		v, err := client.Get[client.LabelKey](ctx, r.c, client.OpGetLabelKey, id)
		if err != nil {
			return 0, err
		}
		return v.Revision, nil
	}
}

func (r *labelKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state labelKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	in := plan.input(ctx, &resp.Diagnostics, state.IconStyle)
	var out client.LabelKey
	err := writeWithRetry(ctx, &resp.Diagnostics, "label key", state.Revision.ValueInt64(), r.reread(id), func(ctx context.Context, rev int64) error {
		return r.c.Call(ctx, client.OpUpdateLabelKey, in, &out, rev, id)
	})
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot update label key", err, labelKeyFields)
		return
	}
	plan.from(ctx, &out, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *labelKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m labelKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := m.ID.ValueString()
	err := writeWithRetry(ctx, &resp.Diagnostics, "label key", m.Revision.ValueInt64(), r.reread(id), func(ctx context.Context, rev int64) error {
		return r.c.Call(ctx, client.OpDeleteLabelKey, nil, nil, rev, id)
	})
	if err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "Cannot delete label key", err, nil)
	}
}

// ImportState accepts an id (lbk_…) or a key.
func (r *labelKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	v, err := client.Get[client.LabelKey](ctx, r.c, client.OpGetLabelKey, req.ID)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot import label key "+req.ID, err, nil)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), v.ID)...)
}

// ---------- Data sources ----------

type labelValueDS struct {
	Value string `tfsdk:"value"`
	Name  string `tfsdk:"name"`
	Color string `tfsdk:"color"`
}

type labelKeyDS struct {
	ID        string         `tfsdk:"id"`
	Key       string         `tfsdk:"key"`
	Name      string         `tfsdk:"name"`
	Type      string         `tfsdk:"type"`
	Icon      string         `tfsdk:"icon"`
	IconStyle iconStyleDS    `tfsdk:"icon_style"`
	Values    []labelValueDS `tfsdk:"values"`
	Position  int64          `tfsdk:"position"`
	ItemCount int64          `tfsdk:"item_count"`
}

func labelKeyDSOf(v *client.LabelKey) labelKeyDS {
	out := labelKeyDS{ID: v.ID, Key: v.Key, Name: v.Name, Type: v.Type, Icon: v.Icon, IconStyle: iconStyleDSOf(v.IconStyle), Position: v.Position, ItemCount: v.ItemCount,
		Values: []labelValueDS{}}
	for _, x := range v.Values {
		out.Values = append(out.Values, labelValueDS{Value: x.Value, Name: x.Name, Color: x.Color})
	}
	return out
}

func labelKeyDSAttrs(lookup bool) map[string]dschema.Attribute {
	attrs := map[string]dschema.Attribute{
		"id":         dschema.StringAttribute{Computed: true, MarkdownDescription: "Label key id (`lbk_…`)."},
		"key":        dschema.StringAttribute{Computed: true, MarkdownDescription: "The key used in labels and filters."},
		"name":       dschema.StringAttribute{Computed: true, MarkdownDescription: "Display name."},
		"type":       dschema.StringAttribute{Computed: true, MarkdownDescription: "`text`, `enum`, `number`, `date` or `duration`."},
		"icon":       dschema.StringAttribute{Computed: true, MarkdownDescription: "A lucide name or any Iconify name `set:name`."},
		"icon_style": iconStyleDSAttr(),
		"values": dschema.ListNestedAttribute{Computed: true, MarkdownDescription: "The values in order; the order is the group and sort order in views. Empty for keys without listed values.",
			NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{
				"value": dschema.StringAttribute{Computed: true, MarkdownDescription: "The stored label value, e.g. `high`."},
				"name":  dschema.StringAttribute{Computed: true, MarkdownDescription: "Display name; the value itself when none was set."},
				"color": dschema.StringAttribute{Computed: true,
					MarkdownDescription: "Colour token: `neutral`, `primary`, `time`, `location`, `urgent` or `mcp`."},
			}}},
		"position":   dschema.Int64Attribute{Computed: true, MarkdownDescription: "Order among label keys."},
		"item_count": dschema.Int64Attribute{Computed: true, MarkdownDescription: "Items with this label that the token's user can see."},
	}
	if lookup {
		attrs["id"] = dschema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Look up by id (`lbk_…`)."}
		attrs["key"] = dschema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Look up by key, e.g. `urgency`."}
	}
	return attrs
}

type labelKeyDataSource struct{ withDSClient }

func newLabelKeyDataSource() datasource.DataSource { return &labelKeyDataSource{} }

func (d *labelKeyDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_label_key"
}

func (d *labelKeyDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{MarkdownDescription: "Looks up one label key by key or id. Needs `items.read`.", Attributes: labelKeyDSAttrs(true)}
}

func (d *labelKeyDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{exactlyOne("id", "key")}
}

func (d *labelKeyDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var id, key types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &id)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("key"), &key)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lookup := id.ValueString() + key.ValueString()
	v, err := client.Get[client.LabelKey](ctx, d.c, client.OpGetLabelKey, lookup)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot find label key "+lookup, err, nil)
		return
	}
	out := labelKeyDSOf(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

type labelKeysDSModel struct {
	Keys      []string     `tfsdk:"keys"`
	LabelKeys []labelKeyDS `tfsdk:"label_keys"`
}

type labelKeysDataSource struct{ withDSClient }

func newLabelKeysDataSource() datasource.DataSource { return &labelKeysDataSource{} }

func (d *labelKeysDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_label_keys"
}

func (d *labelKeysDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{MarkdownDescription: "Lists every label key in display order. Needs `items.read`.",
		Attributes: map[string]dschema.Attribute{
			"keys": dschema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The keys, in order."},
			"label_keys": dschema.ListNestedAttribute{Computed: true, MarkdownDescription: "The label keys, in order.",
				NestedObject: dschema.NestedAttributeObject{Attributes: labelKeyDSAttrs(false)}},
		}}
}

func (d *labelKeysDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	list, err := client.List[client.LabelKey](ctx, d.c, client.OpListLabelKeys, url.Values{})
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot list label keys", err, nil)
		return
	}
	out := labelKeysDSModel{Keys: []string{}, LabelKeys: []labelKeyDS{}}
	for i := range list {
		out.Keys = append(out.Keys, list[i].Key)
		out.LabelKeys = append(out.LabelKeys, labelKeyDSOf(&list[i]))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}
