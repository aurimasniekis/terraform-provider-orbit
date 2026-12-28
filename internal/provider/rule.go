package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// Rule vocabulary, mirroring the server (docs/contracts/pulse.md).
var (
	ruleActions    = []string{"create_item", "update_item"}
	ruleTargetBy   = []string{"item_id", "source_event_id", "label"}
	ruleFieldNames = []string{"title", "body", "kind", "status", "labels", "tags", "mentions", "due_at", "start_at", "end_at", "all_day",
		"place", "repeat", "visibility", "triaged"}
)

var ruleTargetType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"by": types.StringType, "expr": types.StringType, "label_key": types.StringType,
}}

type ruleTargetModel struct {
	By       types.String `tfsdk:"by"`
	Expr     types.String `tfsdk:"expr"`
	LabelKey types.String `tfsdk:"label_key"`
}

type ruleModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Description    types.String `tfsdk:"description"`
	Enabled        types.Bool   `tfsdk:"enabled"`
	Subject        types.String `tfsdk:"subject"`
	When           types.String `tfsdk:"when"`
	Action         types.String `tfsdk:"action"`
	Target         types.Object `tfsdk:"target"`
	FallbackCreate types.Bool   `tfsdk:"fallback_create"`
	Fields         types.Map    `tfsdk:"fields"`
	OwnerID        types.String `tfsdk:"owner_id"`
	DurableName    types.String `tfsdk:"durable_name"`
	Revision       types.Int64  `tfsdk:"revision"`
}

var ruleFields = map[string]string{"name": "name", "description": "description", "subject": "subject", "when": "when", "action": "action",
	"target": "target", "target.*": "object", "fallback_create": "fallback_create", "fields": "fields", "fields.*": "map"}

type ruleResource struct{ withClient }

var (
	_ resource.ResourceWithImportState    = (*ruleResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*ruleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*ruleResource)(nil)
)

func newPulseRuleResource() resource.Resource { return &ruleResource{} }

func (r *ruleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pulse_rule"
}

// subjectFilter validates a rule subject the way the server does.
type subjectFilter struct{}

func (subjectFilter) Description(context.Context) string {
	return "must be a Pulse subject filter under evt.<domain>, not evt.orbit"
}
func (v subjectFilter) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (subjectFilter) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if msg := subjectProblem(req.ConfigValue.ValueString()); msg != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid subject", msg)
	}
}

var subjectTokenRE = regexp.MustCompile(`^[a-z0-9_-]+$`)

// subjectProblem returns why a subject filter is invalid, or "".
func subjectProblem(f string) string {
	if len(f) > 256 {
		return "subject must be at most 256 characters."
	}
	if !strings.HasPrefix(f, "evt.") {
		return "subject must start with evt., e.g. evt.github.pr.>."
	}
	toks := strings.Split(f, ".")
	for i, t := range toks {
		if (t != ">" || i != len(toks)-1) && t != "*" && !subjectTokenRE.MatchString(t) {
			return "subject tokens are a-z, 0-9, _ and -, or the wildcards * and a final >; " + t + " is not."
		}
	}
	switch {
	case toks[1] == "*" || toks[1] == ">":
		return "the second token of subject must name a domain: a wildcard there would also match Orbit's own evt.orbit.> events."
	case toks[1] == "orbit":
		return "subject must not match evt.orbit.>: Orbit does not consume its own events."
	case toks[len(toks)-1] != ">" && len(toks) < 4:
		return "subject needs at least evt.<domain>.<entity>.<action>, or must end in >."
	}
	return ""
}

// durableName mirrors the server's durable consumer name for a subject.
func durableName(subject string) string {
	h := sha256.Sum256([]byte(subject))
	return "orbit-rules-" + hex.EncodeToString(h[:6])
}

func (r *ruleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	trimmedOrEmpty := stringvalidator.RegexMatches(regexpTrimmedOrEmpty, "must not start or end with whitespace")
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Pulse rule: for each event on `subject` whose `when` expression is true, Orbit creates an item " +
			"(`create_item`) or changes one (`update_item`) for the token's user, with source `pulse`. Expressions are expr-lang over " +
			"`subject`, `tokens`, `type`, `source`, `id`, `time` and `payload` (see Orbit's `docs/contracts/pulse.md`). Every expression " +
			"is compiled by the server at plan time (with a dry run that writes nothing); problems are reported on the attribute with " +
			"their position. Rules belong to their creator. Needs `automations.manage`.",
		Attributes: map[string]schema.Attribute{
			"id": idAttr("Rule id (`rul_…`). Assigned by Orbit."),
			"name": schema.StringAttribute{Required: true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(trimmedRE, "must not start or end with whitespace")},
				MarkdownDescription: "Name shown in the app and the event log."},
			"description": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{stringvalidator.LengthAtMost(1000), trimmedOrEmpty}, MarkdownDescription: "Free-text description."},
			"enabled": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true),
				MarkdownDescription: "Disabled rules consume nothing."},
			"subject": schema.StringAttribute{Required: true, Validators: []validator.String{subjectFilter{}},
				MarkdownDescription: "Pulse subject filter, e.g. `evt.github.pr.>`: `*` matches one token and a final `>` one or more. " +
					"The domain (second token) must be a literal other than `orbit`."},
			"when": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{stringvalidator.LengthAtMost(4096), trimmedOrEmpty},
				MarkdownDescription: "Boolean expression; the rule acts only when it is true, e.g. " +
					"`type == \"github.pr.review_requested.v1\"`. Empty means always."},
			"action": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("create_item"),
				Validators:          []validator.String{stringvalidator.OneOf(ruleActions...)},
				MarkdownDescription: "`create_item` (default; needs a `title` field) or `update_item` (needs `target`)."},
			"target": schema.SingleNestedAttribute{Optional: true,
				MarkdownDescription: "How an `update_item` rule finds its item. The newest item the owner can see wins.",
				Attributes: map[string]schema.Attribute{
					"by": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.OneOf(ruleTargetBy...)},
						MarkdownDescription: "`item_id` (the expression yields an item id), `source_event_id` (the id of the event that created " +
							"the item) or `label` (the value of `label_key`, a correlation key)."},
					"expr": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthBetween(1, 4096)},
						MarkdownDescription: "Expression producing the id or label value, e.g. `payload.tracking`."},
					"label_key": schema.StringAttribute{Optional: true,
						Validators:          []validator.String{stringvalidator.RegexMatches(labelKeyRE, "must be a label key")},
						MarkdownDescription: "Label key holding the correlation value; required with `by = \"label\"`, not allowed otherwise."},
				}},
			"fallback_create": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "`update_item` only: create the item when no target is found (needs a `title` field)."},
			"fields": schema.MapAttribute{ElementType: types.StringType, Required: true,
				Validators: []validator.Map{
					mapvalidator.KeysAre(stringvalidator.OneOf(ruleFieldNames...)),
					mapvalidator.ValueStringsAre(stringvalidator.LengthBetween(1, 4096)),
				},
				MarkdownDescription: "Item field → expression. Fields: `title`, `body`, `kind` (`task` or `note`), `status`, `labels` (object), " +
					"`tags` (list), `mentions` (list), `due_at`, `start_at`, `end_at` (a time), `all_day`, `place`, `repeat` (an object " +
					"`{every, unit, basis, weekdays, until}`; the item needs a due or start date and must be a task), `visibility`, `triaged`. " +
					"`kind` and `repeat` need Orbit v0.5.0. A field whose " +
					"expression yields nil is left unset. Only the expression syntax is checked on save: values such as a `kind` other " +
					"than `task` or `note`, or a repeat with `every` below 1, are checked when an event arrives, and a dry run then reports the " +
					"item as invalid. Text literals need quotes inside the expression: `\"\\\"Review: \\\" + payload.title\"`."},
			"owner_id": schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "The user items are created and changed for (the token's user)."},
			"durable_name": schema.StringAttribute{Computed: true,
				PlanModifiers: []planmodifier.String{defaultFrom{attr: "subject", valid: func(s string) bool { return subjectProblem(s) == "" },
					fn: durableName, desc: "Derived from the subject."}},
				MarkdownDescription: "Durable consumer name for this subject. The Pulse client needs a durable grant with this name."},
			"revision": revisionAttr(),
		},
	}
}

func (r *ruleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m ruleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || m.Action.IsUnknown() || m.Fields.IsUnknown() || m.Target.IsUnknown() {
		return
	}
	action := m.Action.ValueString()
	if m.Action.IsNull() {
		action = "create_item"
	}
	_, hasTitle := m.Fields.Elements()["title"]
	switch action {
	case "create_item":
		if !hasTitle {
			resp.Diagnostics.AddAttributeError(path.Root("fields"), "Missing title", "create_item rules need a title expression in fields.")
		}
		if !m.Target.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("target"), "Unexpected target", "Only update_item rules have a target.")
		}
		if m.FallbackCreate.ValueBool() {
			resp.Diagnostics.AddAttributeError(path.Root("fallback_create"), "Unexpected fallback_create", "Only update_item rules fall back to creating.")
		}
	case "update_item":
		if m.Target.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("target"), "Missing target", "update_item rules need a target { by, expr }.")
		}
		if !m.Fields.IsNull() && len(m.Fields.Elements()) == 0 {
			resp.Diagnostics.AddAttributeError(path.Root("fields"), "No fields", "update_item rules need at least one field to change.")
		}
		if m.FallbackCreate.ValueBool() && !hasTitle {
			resp.Diagnostics.AddAttributeError(path.Root("fields"), "Missing title", "fallback_create needs a title expression in fields.")
		}
	}
	if m.Target.IsNull() {
		return
	}
	var tg ruleTargetModel
	resp.Diagnostics.Append(m.Target.As(ctx, &tg, basetypes.ObjectAsOptions{})...)
	if tg.By.IsUnknown() || tg.LabelKey.IsUnknown() {
		return
	}
	if tg.By.ValueString() == "label" && tg.LabelKey.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("target").AtName("label_key"), "Missing label_key", "by = \"label\" needs label_key.")
	}
	if tg.By.ValueString() != "label" && !tg.LabelKey.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("target").AtName("label_key"), "Unexpected label_key", "label_key is only used with by = \"label\".")
	}
}

// input builds the API body; ok is false while a value is unknown.
func (m *ruleModel) input(ctx context.Context, diags *diagnostics) (client.RuleInput, bool) {
	for _, v := range []attr.Value{m.Name, m.Description, m.Enabled, m.Subject, m.When, m.Action, m.Target, m.FallbackCreate, m.Fields} {
		if v.IsUnknown() {
			return client.RuleInput{}, false
		}
	}
	enabled := m.Enabled.ValueBool()
	in := client.RuleInput{Name: m.Name.ValueString(), Description: m.Description.ValueString(), Enabled: &enabled,
		Subject: m.Subject.ValueString(), When: m.When.ValueString(), Action: m.Action.ValueString(),
		FallbackCreate: m.FallbackCreate.ValueBool(), Fields: map[string]string{}}
	for k, v := range m.Fields.Elements() {
		s, ok := v.(types.String)
		if !ok || s.IsUnknown() {
			return client.RuleInput{}, false
		}
		in.Fields[k] = s.ValueString()
	}
	if !m.Target.IsNull() {
		var tg ruleTargetModel
		diags.Append(m.Target.As(ctx, &tg, basetypes.ObjectAsOptions{})...)
		if tg.By.IsUnknown() || tg.Expr.IsUnknown() || tg.LabelKey.IsUnknown() {
			return client.RuleInput{}, false
		}
		in.Target = &client.RuleTarget{By: tg.By.ValueString(), Expr: tg.Expr.ValueString(), LabelKey: tg.LabelKey.ValueString()}
	}
	return in, true
}

func (m *ruleModel) from(v *client.Rule) {
	m.ID = types.StringValue(v.ID)
	m.Name = types.StringValue(v.Name)
	m.Description = types.StringValue(v.Description)
	m.Enabled = types.BoolValue(v.Enabled)
	m.Subject = types.StringValue(v.Subject)
	m.When = types.StringValue(v.When)
	m.Action = types.StringValue(v.Action)
	m.FallbackCreate = types.BoolValue(v.FallbackCreate)
	fields := map[string]attr.Value{}
	for k, x := range v.Fields {
		fields[k] = types.StringValue(x)
	}
	m.Fields = types.MapValueMust(types.StringType, fields)
	if v.Target == nil {
		m.Target = types.ObjectNull(ruleTargetType.AttrTypes)
	} else {
		m.Target = types.ObjectValueMust(ruleTargetType.AttrTypes, map[string]attr.Value{
			"by": types.StringValue(v.Target.By), "expr": types.StringValue(v.Target.Expr), "label_key": optString(v.Target.LabelKey)})
	}
	m.OwnerID = types.StringValue(v.OwnerID)
	m.DurableName = types.StringValue(v.DurableName)
	m.Revision = types.Int64Value(v.Revision)
}

// sampleSubject turns a subject filter into a concrete subject it matches.
func sampleSubject(filter string) string {
	toks := strings.Split(filter, ".")
	for i, t := range toks {
		if t == "*" || t == ">" {
			toks[i] = "x"
		}
	}
	for len(toks) < 4 {
		toks = append(toks, "x")
	}
	return strings.Join(toks, ".")
}

// exprPath maps a server expression field (when, target.expr, fields.x).
func exprPath(field string) path.Path {
	if p, ok := attrPath(ruleFields, field); ok {
		return p
	}
	return path.Root("fields")
}

// exprText returns the configured expression for a server field name.
func exprText(in client.RuleInput, field string) string {
	switch {
	case field == "when":
		return in.When
	case field == "target.expr" && in.Target != nil:
		return in.Target.Expr
	case strings.HasPrefix(field, "fields."):
		return in.Fields[strings.TrimPrefix(field, "fields.")]
	}
	return ""
}

// ModifyPlan compiles every expression with the server (a dry run against a
// sample event; nothing is written) so mistakes fail at plan time.
func (r *ruleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.c == nil {
		return
	}
	var plan ruleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, ok := plan.input(ctx, &resp.Diagnostics)
	if !ok || subjectProblem(in.Subject) != "" {
		return
	}
	var out client.DryRunResult
	err := r.c.Call(ctx, client.OpDryRunPulseRule, client.DryRunInput{Rule: &in,
		Event: &client.DryRunEvent{Subject: sampleSubject(in.Subject), Payload: map[string]any{}}}, &out, 0)
	if client.Status(err) == 422 {
		addAPIError(&resp.Diagnostics, "Invalid Pulse rule", err, ruleFields)
		return
	}
	if err != nil {
		resp.Diagnostics.AddWarning("Pulse rule not checked at plan time",
			"The server could not compile the rule now ("+err.Error()+"). It is validated again when applied.")
		return
	}
	issues := slices.Clone(out.Expressions)
	slices.SortFunc(issues, func(a, b client.ExprIssue) int { return strings.Compare(a.Field, b.Field) })
	for _, is := range issues {
		resp.Diagnostics.AddAttributeError(exprPath(is.Field), "Invalid expression",
			is.Field+": "+filterMessage(exprText(in, is.Field), is.Message, is.Position))
	}
}

func (r *ruleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m ruleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, _ := m.input(ctx, &resp.Diagnostics)
	var out client.Rule
	if err := r.c.Call(ctx, client.OpCreatePulseRule, in, &out, 0); err != nil {
		addAPIError(&resp.Diagnostics, "Cannot create Pulse rule", err, ruleFields)
		return
	}
	m.from(&out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *ruleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m ruleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := client.Get[client.Rule](ctx, r.c, client.OpGetPulseRule, m.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read Pulse rule", err, nil)
		return
	}
	m.from(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *ruleResource) reread(id string) func(context.Context) (int64, error) {
	return func(ctx context.Context) (int64, error) {
		v, err := client.Get[client.Rule](ctx, r.c, client.OpGetPulseRule, id)
		if err != nil {
			return 0, err
		}
		return v.Revision, nil
	}
}

func (r *ruleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state ruleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, _ := plan.input(ctx, &resp.Diagnostics)
	id := state.ID.ValueString()
	var out client.Rule
	err := writeWithRetry(ctx, &resp.Diagnostics, "Pulse rule", state.Revision.ValueInt64(), r.reread(id), func(ctx context.Context, rev int64) error {
		return r.c.Call(ctx, client.OpUpdatePulseRule, in, &out, rev, id)
	})
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot update Pulse rule", err, ruleFields)
		return
	}
	plan.from(&out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *ruleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m ruleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := m.ID.ValueString()
	err := writeWithRetry(ctx, &resp.Diagnostics, "Pulse rule", m.Revision.ValueInt64(), r.reread(id), func(ctx context.Context, rev int64) error {
		return r.c.Call(ctx, client.OpDeletePulseRule, nil, nil, rev, id)
	})
	if err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "Cannot delete Pulse rule", err, nil)
	}
}

// ImportState accepts an id (rul_…) or the name of one of your rules (it
// must be unique).
func (r *ruleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := strings.TrimSpace(req.ID)
	if !isID(id, "rul") {
		list, err := client.List[client.Rule](ctx, r.c, client.OpListPulseRules, nil)
		if err != nil {
			addAPIError(&resp.Diagnostics, "Cannot look up the Pulse rule to import", err, nil)
			return
		}
		var found []string
		for _, v := range list {
			if strings.EqualFold(v.Name, id) {
				found = append(found, v.ID)
			}
		}
		if len(found) != 1 {
			resp.Diagnostics.AddError("Cannot import Pulse rule",
				"Import by id (rul_…) or by a unique rule name; "+strconv.Itoa(len(found))+" of your rules are named "+id+".")
			return
		}
		id = found[0]
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
