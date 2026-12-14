package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// withClient provides Configure for resources.
type withClient struct {
	c *client.Client
}

func (w *withClient) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("%T", req.ProviderData))
		return
	}
	w.c = c
}

// withDSClient provides Configure for data sources.
type withDSClient struct {
	c *client.Client
}

func (w *withDSClient) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("%T", req.ProviderData))
		return
	}
	w.c = c
}

// Shared vocabularies and grammars (mirroring the server's validation so
// mistakes fail at plan time).
var (
	// colors are Orbit's colour token names.
	colors     = []string{"neutral", "primary", "time", "location", "urgent", "mcp"}
	labelKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	iconRE     = regexp.MustCompile(`^(?:(?:[a-z0-9]+(?:-[a-z0-9]+)*:)?[a-z0-9]+(?:-[a-z0-9]+)*)?$`)
	// legacyIconRE is the older lucide-only rule that the server still accepts.
	legacyIconRE = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
	folderIDRE   = regexp.MustCompile(`^vfd_\S+$`)
	slugRE       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	handleRE     = regexp.MustCompile(`^[a-z0-9_](?:[a-z0-9_.-]{0,46}[a-z0-9_])?$`)
	groupByRE    = regexp.MustCompile(`^(|status|source|due|labels\.[a-z][a-z0-9_]{0,31})$`)
	sortRE       = regexp.MustCompile(`^(|(created_at|updated_at|due_at|start_at|title|sort_key|labels\.[a-z][a-z0-9_]{0,31}):(asc|desc))$`)
	fieldNameRE  = regexp.MustCompile(`^[a-z_]{1,32}(\.[a-z][a-z0-9_]{0,31})?$`)
	headerRE     = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	trimmedRE    = regexp.MustCompile(`^\S(.*\S)?$`)
	// regexpTrimmedOrEmpty allows multi-line text without surrounding whitespace.
	regexpTrimmedOrEmpty = regexp.MustCompile(`(?s)^(|\S(.*\S)?)$`)
)

// iconValidators checks an icon: empty, a lucide name, or an Iconify name
// set:name, up to 128 characters. Like the server, it checks the syntax only:
// it does not check that the icon exists (the browser resolves the icon).
// Legacy names that the server still accepts (^[a-z0-9-]{1,64}$) stay valid.
func iconValidators() []validator.String {
	const msg = "must be a lucide icon name or an Iconify name set:name (lowercase letters, digits and -, up to 128 characters)"
	return []validator.String{
		stringvalidator.LengthAtMost(128),
		stringvalidator.Any(
			stringvalidator.RegexMatches(iconRE, msg),
			stringvalidator.RegexMatches(legacyIconRE, msg),
		),
	}
}

// iconStyleModel is the icon_style object of a resource, as read from a
// types.Object.
type iconStyleModel struct {
	Color  types.String `tfsdk:"color"`
	Rotate types.Int64  `tfsdk:"rotate"`
	HFlip  types.Bool   `tfsdk:"h_flip"`
	VFlip  types.Bool   `tfsdk:"v_flip"`
}

// iconStyleDS is the icon_style object of a data source.
type iconStyleDS struct {
	Color  string `tfsdk:"color"`
	Rotate int64  `tfsdk:"rotate"`
	HFlip  bool   `tfsdk:"h_flip"`
	VFlip  bool   `tfsdk:"v_flip"`
}

var (
	hexColorRE         = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	iconStyleAttrTypes = map[string]attr.Type{"color": types.StringType, "rotate": types.Int64Type,
		"h_flip": types.BoolType, "v_flip": types.BoolType}
)

func iconStyleObjectOf(s client.IconStyle) types.Object {
	return types.ObjectValueMust(iconStyleAttrTypes, map[string]attr.Value{"color": types.StringValue(s.Color),
		"rotate": types.Int64Value(s.Rotate), "h_flip": types.BoolValue(s.HFlip), "v_flip": types.BoolValue(s.VFlip)})
}

func iconStyleDSOf(s client.IconStyle) iconStyleDS {
	return iconStyleDS{Color: s.Color, Rotate: s.Rotate, HFlip: s.HFlip, VFlip: s.VFlip}
}

// iconStyleInput is the icon_style to send. Orbit before v0.4.0 rejects the
// property, and from v0.4.0 keeps the style when it is omitted. So it is left
// out (nil) when the plan is the default style and the prior state (null on
// create) is too: nothing to set and nothing to reset. Otherwise it is sent
// in full, which also resets the style when the block is removed.
func iconStyleInput(plan, prior types.Object) *client.IconStyle {
	p, pok := iconStyleOf(plan)
	q, qok := iconStyleOf(prior)
	if pok && (!qok || q == (client.IconStyle{})) && p == (client.IconStyle{}) {
		return nil
	}
	if !pok {
		p = client.IconStyle{}
	}
	return &p
}

// iconStyleOf reads an icon_style object; ok is false for null or unknown.
func iconStyleOf(o types.Object) (client.IconStyle, bool) {
	if o.IsNull() || o.IsUnknown() {
		return client.IconStyle{}, false
	}
	var m iconStyleModel
	if diags := o.As(context.Background(), &m, basetypes.ObjectAsOptions{}); diags.HasError() {
		return client.IconStyle{}, false
	}
	return client.IconStyle{Color: m.Color.ValueString(), Rotate: m.Rotate.ValueInt64(),
		HFlip: m.HFlip.ValueBool(), VFlip: m.VFlip.ValueBool()}, true
}

// iconStyleAttr is the icon_style attribute of a resource. Without the block
// (or fields) the defaults apply, which is the server's default style: the
// attribute is reset when it is removed from the configuration.
func iconStyleAttr() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{Optional: true, Computed: true,
		Default: objectdefault.StaticValue(types.ObjectValueMust(iconStyleAttrTypes, map[string]attr.Value{
			"color": types.StringValue(""), "rotate": types.Int64Value(0), "h_flip": types.BoolValue(false), "v_flip": types.BoolValue(false)})),
		MarkdownDescription: "How the icon is drawn. Removing the block (or a field) resets it to the default: " +
			"the colour of the surrounding text, upright, not flipped. Needs Orbit v0.4.0.",
		Attributes: map[string]schema.Attribute{
			"color": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{stringvalidator.Any(
					stringvalidator.OneOf(append([]string{""}, colors...)...),
					stringvalidator.RegexMatches(hexColorRE, "must be empty, a colour token (neutral, primary, time, location, urgent, mcp) or #rrggbb"),
				)},
				MarkdownDescription: "A colour token (`neutral`, `primary`, `time`, `location`, `urgent`, `mcp`) or a custom `#rrggbb`. " +
					"Orbit compares hex colours case-sensitively and returns them as sent, so `#FF0000` and `#ff0000` are different values; " +
					"keep one case. Empty (default) is the colour of the surrounding text."},
			"rotate": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0),
				Validators:          []validator.Int64{int64validator.OneOf(0, 90, 180, 270)},
				MarkdownDescription: "Clockwise rotation in degrees: `0` (default), `90`, `180` or `270`."},
			"h_flip": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Mirror the icon horizontally. Default `false`."},
			"v_flip": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Mirror the icon vertically. Default `false`."},
		}}
}

// iconStyleDSAttr is the icon_style attribute of a data source.
func iconStyleDSAttr() dschema.SingleNestedAttribute {
	return dschema.SingleNestedAttribute{Computed: true, MarkdownDescription: "How the icon is drawn.",
		Attributes: map[string]dschema.Attribute{
			"color":  dschema.StringAttribute{Computed: true, MarkdownDescription: "A colour token or `#rrggbb`; empty for the colour of the surrounding text."},
			"rotate": dschema.Int64Attribute{Computed: true, MarkdownDescription: "Clockwise rotation in degrees: 0, 90, 180 or 270."},
			"h_flip": dschema.BoolAttribute{Computed: true, MarkdownDescription: "Mirrored horizontally."},
			"v_flip": dschema.BoolAttribute{Computed: true, MarkdownDescription: "Mirrored vertically."},
		}}
}

// idAttr is the computed id of a resource; desc names the object and its
// id prefix.
func idAttr(desc string) schema.StringAttribute {
	return schema.StringAttribute{Computed: true, MarkdownDescription: desc,
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}}
}

func revisionAttr() schema.Int64Attribute {
	return schema.Int64Attribute{Computed: true,
		MarkdownDescription: "Server revision. Updates and deletes send it as `If-Match`. When the object changed after the last refresh, " +
			"the provider re-reads it once, applies the configuration over the change and warns."}
}

// optString maps "" to null.
func optString(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

func setOf(xs []string) types.Set {
	elems := make([]attr.Value, len(xs))
	for i, x := range xs {
		elems[i] = types.StringValue(x)
	}
	return types.SetValueMust(types.StringType, elems)
}

func listOf(xs []string) types.List {
	elems := make([]attr.Value, len(xs))
	for i, x := range xs {
		elems[i] = types.StringValue(x)
	}
	return types.ListValueMust(types.StringType, elems)
}

// stringsOf reads a list or set of strings (null and unknown give an empty
// slice).
func stringsOf(ctx context.Context, v interface {
	IsNull() bool
	IsUnknown() bool
	ElementsAs(context.Context, any, bool) diag.Diagnostics
}, diags *diag.Diagnostics) []string {
	out := []string{}
	if v.IsNull() || v.IsUnknown() {
		return out
	}
	diags.Append(v.ElementsAs(ctx, &out, false)...)
	return out
}

func sortedStrings(xs []string) []string {
	out := slices.Clone(xs)
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	return out
}

// isID reports whether s looks like an Orbit id with the given prefix.
func isID(s, prefix string) bool { return strings.HasPrefix(s, prefix+"_") }

// jsonEqual reports whether two JSON documents are semantically equal.
func jsonEqual(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// keepJSON returns the prior JSON text when it means the same as the
// server's object, so formatting and key order never show as drift.
func keepJSON(prior types.String, server map[string]any) types.String {
	if server == nil {
		server = map[string]any{}
	}
	b, _ := json.Marshal(server)
	if !prior.IsNull() && !prior.IsUnknown() && jsonEqual(prior.ValueString(), string(b)) {
		return prior
	}
	return types.StringValue(string(b))
}

// titleCase mirrors the server's default display name for a label key.
func titleCase(key string) string {
	parts := strings.FieldsFunc(key, func(r rune) bool { return r == '_' })
	for i, p := range parts {
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

// writeWithRetry runs write with the revision Terraform last read. When the
// server answers 412 (the object changed after the refresh), it re-reads the
// current revision once and retries, warning that the configuration was
// applied over that change. A second 412 is returned as an error.
func writeWithRetry(ctx context.Context, diags *diag.Diagnostics, what string, rev int64,
	reread func(context.Context) (int64, error), write func(context.Context, int64) error) error {
	err := write(ctx, rev)
	if !client.IsPreconditionFailed(err) {
		return err
	}
	cur, rerr := reread(ctx)
	if rerr != nil {
		return rerr
	}
	diags.AddWarning("The "+what+" changed during apply",
		fmt.Sprintf("The %s changed after Terraform last read it (revision %d, now %d). Terraform re-read it and applied the configuration "+
			"over that change. Review the object if someone else is editing it.", what, rev, cur))
	return write(ctx, cur)
}

// validateFilter checks a filter expression with the server at plan time
// (POST /filters/validate). The server's message and position become an
// attribute error. When the check itself cannot run (provider not yet
// configured, missing permission, network), it is skipped with a warning
// where useful: the server validates again on apply.
func validateFilter(ctx context.Context, c *client.Client, diags *diag.Diagnostics, at path.Path, v types.String) {
	if c == nil || v.IsNull() || v.IsUnknown() || strings.TrimSpace(v.ValueString()) == "" {
		return
	}
	var out client.ValidateFilterResult
	if err := c.Call(ctx, client.OpValidateFilter, client.ValidateFilterInput{Filter: v.ValueString()}, &out, 0); err != nil {
		diags.AddAttributeWarning(at, "Filter not checked at plan time",
			"The server could not check the filter now ("+err.Error()+"). It is validated again when applied.")
		return
	}
	if out.OK {
		return
	}
	pos := -1
	if out.Position != nil {
		pos = *out.Position
	}
	diags.AddAttributeError(at, "Invalid filter expression", filterMessage(v.ValueString(), out.Message, pos))
}

// filterMessage formats a filter error with the offending line and a caret
// under the reported position (UTF-16 code units, as the server counts).
func filterMessage(filter, msg string, pos int) string {
	if pos < 0 {
		return msg
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s (at position %d)", msg, pos)
	runes := []rune(filter)
	idx, units := len(runes), 0
	for i, r := range runes {
		if units >= pos {
			idx = i
			break
		}
		units += len(utf16.Encode([]rune{r}))
	}
	lineStart := idx
	for lineStart > 0 && runes[lineStart-1] != '\n' {
		lineStart--
	}
	lineEnd := idx
	for lineEnd < len(runes) && runes[lineEnd] != '\n' {
		lineEnd++
	}
	fmt.Fprintf(&b, "\n\n  %s\n  %s^", string(runes[lineStart:lineEnd]), strings.Repeat(" ", idx-lineStart))
	return b.String()
}

// diagnostics is a short alias used in helper signatures.
type diagnostics = diag.Diagnostics

func exactlyOne(attrs ...string) datasource.ConfigValidator {
	exprs := make([]path.Expression, len(attrs))
	for i, a := range attrs {
		exprs[i] = path.MatchRoot(a)
	}
	return datasourcevalidator.ExactlyOneOf(exprs...)
}

// defaultFrom plans the server's default for an optional string derived from
// another attribute (a label key's name from its key, a persona's display
// name from its handle), so the plan shows the final value instead of
// "known after apply".
type defaultFrom struct {
	attr  string
	valid func(string) bool
	fn    func(string) string
	desc  string
}

func (m defaultFrom) Description(context.Context) string             { return m.desc }
func (m defaultFrom) MarkdownDescription(ctx context.Context) string { return m.desc }

func (m defaultFrom) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.ConfigValue.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var src types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(m.attr), &src)...)
	if src.IsUnknown() || src.IsNull() || !m.valid(src.ValueString()) {
		resp.PlanValue = types.StringUnknown()
		return
	}
	resp.PlanValue = types.StringValue(m.fn(src.ValueString()))
}
