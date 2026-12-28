package provider

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// ---------- orbit_items ----------

type itemDS struct {
	ID          string            `tfsdk:"id"`
	Title       string            `tfsdk:"title"`
	Kind        types.String      `tfsdk:"kind"`
	Status      string            `tfsdk:"status"`
	Labels      map[string]string `tfsdk:"labels"`
	Tags        []string          `tfsdk:"tags"`
	Mentions    []string          `tfsdk:"mentions"`
	DueAt       types.String      `tfsdk:"due_at"`
	StartAt     types.String      `tfsdk:"start_at"`
	EndAt       types.String      `tfsdk:"end_at"`
	CompletedAt types.String      `tfsdk:"completed_at"`
	Visibility  string            `tfsdk:"visibility"`
	Source      string            `tfsdk:"source"`
	OwnerID     string            `tfsdk:"owner_id"`
	CreatedAt   string            `tfsdk:"created_at"`
	UpdatedAt   string            `tfsdk:"updated_at"`
	Links       []itemLinkDS      `tfsdk:"links"`
	Repeat      *itemRepeatDS     `tfsdk:"repeat"`
}

type itemRepeatDS struct {
	Every    int64        `tfsdk:"every"`
	Unit     string       `tfsdk:"unit"`
	Basis    string       `tfsdk:"basis"`
	Weekdays []string     `tfsdk:"weekdays"`
	Until    types.String `tfsdk:"until"`
}

type itemLinkDS struct {
	URL   string `tfsdk:"url"`
	Title string `tfsdk:"title"`
	Site  string `tfsdk:"site"`
	Image string `tfsdk:"image"`
}

type itemsDSModel struct {
	Filter types.String `tfsdk:"filter"`
	Query  types.String `tfsdk:"query"`
	View   types.String `tfsdk:"view"`
	SortBy types.String `tfsdk:"sort_by"`
	Limit  types.Int64  `tfsdk:"limit"`
	Count  types.Int64  `tfsdk:"result_count"`
	IDs    []string     `tfsdk:"ids"`
	Items  []itemDS     `tfsdk:"items"`
}

func optTime(t *time.Time) types.String {
	if t == nil {
		return types.StringNull()
	}
	return types.StringValue(t.UTC().Format(time.RFC3339))
}

func itemDSOf(v *client.Item) itemDS {
	labels := v.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	tags, mentions := v.Tags, v.Mentions
	if tags == nil {
		tags = []string{}
	}
	if mentions == nil {
		mentions = []string{}
	}
	links := make([]itemLinkDS, 0, len(v.Links))
	for _, l := range v.Links {
		links = append(links, itemLinkDS{URL: l.URL, Title: l.Title, Site: l.Site, Image: l.Image})
	}
	var repeat *itemRepeatDS
	if r := v.Repeat; r != nil {
		weekdays := r.Weekdays
		if weekdays == nil {
			weekdays = []string{}
		}
		repeat = &itemRepeatDS{Every: r.Every, Unit: r.Unit, Basis: r.Basis, Weekdays: weekdays, Until: types.StringPointerValue(r.Until)}
	}
	// Orbit before v0.5.0 sends no kind: it is null then.
	return itemDS{Links: links, Repeat: repeat, ID: v.ID, Title: v.Title, Kind: optString(v.Kind), Status: v.Status, Labels: labels, Tags: tags, Mentions: mentions,
		DueAt: optTime(v.DueAt), StartAt: optTime(v.StartAt), EndAt: optTime(v.EndAt), CompletedAt: optTime(v.CompletedAt),
		Visibility: v.Visibility, Source: v.Source, OwnerID: v.OwnerID,
		CreatedAt: v.CreatedAt.UTC().Format(time.RFC3339), UpdatedAt: v.UpdatedAt.UTC().Format(time.RFC3339)}
}

type itemsDataSource struct{ withDSClient }

func newItemsDataSource() datasource.DataSource { return &itemsDataSource{} }

func (d *itemsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_items"
}

func (d *itemsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) dschema.StringAttribute {
		return dschema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Finds items the token's user can see (their own, household items and items that mention them), for outputs " +
			"and `check` blocks. Items are day-to-day records, not configuration, so there is no item resource. Needs `items.read`.",
		Attributes: map[string]dschema.Attribute{
			"filter": dschema.StringAttribute{Optional: true, Validators: []validator.String{stringvalidator.LengthAtMost(2000)},
				MarkdownDescription: "Filter expression, e.g. `status != \"done\" && due_at < today() + days(7)`. A filter that does not " +
					"compile fails with the server's message and position."},
			"query": dschema.StringAttribute{Optional: true, Validators: []validator.String{stringvalidator.LengthAtMost(200)},
				MarkdownDescription: "Full-text search: every word must match as a prefix; accents are ignored."},
			"view": dschema.StringAttribute{Optional: true, Validators: []validator.String{stringvalidator.LengthAtMost(64)},
				MarkdownDescription: "View id or slug: applies its filter, and its sort unless `sort_by` is set."},
			"sort_by": dschema.StringAttribute{Optional: true,
				Validators: []validator.String{stringvalidator.RegexMatches(sortRE,
					"must be field:asc or field:desc with field created_at, updated_at, due_at, start_at, title, sort_key or labels.<key>")},
				MarkdownDescription: "Sort as `field:asc|desc`. Defaults to `created_at:desc`."},
			"limit": dschema.Int64Attribute{Optional: true, Validators: []validator.Int64{int64validator.Between(1, 5000)},
				MarkdownDescription: "Maximum number of items to return (default 100, at most 5000)."},
			"result_count": dschema.Int64Attribute{Computed: true, MarkdownDescription: "Number of items returned."},
			"ids":          dschema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Item ids, in order."},
			"items": dschema.ListNestedAttribute{Computed: true, MarkdownDescription: "The items, in order.",
				NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{
					"id":    str("Item id (`itm_…`)."),
					"title": str("Title."),
					"kind": str("`task`, or `note`: something to keep that is never done, such as a link. Null with Orbit " +
						"before v0.5.0."),
					"status": str("`open`, `in_progress`, `done` or `archived`."),
					"labels": dschema.MapAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Labels (key → value)."},
					"tags":   dschema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Tags."},
					"mentions": dschema.ListAttribute{Computed: true, ElementType: types.StringType,
						MarkdownDescription: "Handles in the item's mentions field."},
					"due_at":       str("Due time (RFC 3339), or null."),
					"start_at":     str("Start time (RFC 3339), or null."),
					"end_at":       str("End time (RFC 3339), or null."),
					"completed_at": str("Completion time (RFC 3339), or null."),
					"visibility":   str("`private` or `household`."),
					"source":       str("`user`, `mcp`, `pulse`, `telegram` or `api`."),
					"owner_id":     str("Owner user id."),
					"created_at":   str("Creation time (RFC 3339)."),
					"updated_at":   str("Time of the last change (RFC 3339)."),
					"repeat": dschema.SingleNestedAttribute{Computed: true,
						MarkdownDescription: "How the item repeats (finishing it creates the next one), or null when it does not. " +
							"Needs Orbit v0.5.0.",
						Attributes: map[string]dschema.Attribute{
							"every": dschema.Int64Attribute{Computed: true, MarkdownDescription: "Interval, in units."},
							"unit":  str("`hour`, `day`, `week`, `month` or `year`."),
							"basis": str("What the next date counts from: `schedule`, `completion_date` or `completion_time`."),
							"weekdays": dschema.ListAttribute{Computed: true, ElementType: types.StringType,
								MarkdownDescription: "Days of the week (`mon` to `sun`) of a weekly schedule; empty otherwise."},
							"until": str("Last date the item may repeat on (`YYYY-MM-DD`), or null."),
						}},
					"links": dschema.ListNestedAttribute{Computed: true,
						MarkdownDescription: "URLs in the title and notes (up to 10) with their cached previews; title, site and image are empty until a preview is cached.",
						NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{
							"url":   str("The URL as written."),
							"title": str("Preview title."),
							"site":  str("Preview site name."),
							"image": str("Preview image URL."),
						}}},
				}}},
		},
	}
}

func (d *itemsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m itemsDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	q := url.Values{}
	for k, v := range map[string]types.String{"filter": m.Filter, "q": m.Query, "view": m.View, "sort": m.SortBy} {
		if s := v.ValueString(); s != "" {
			q.Set(k, s)
		}
	}
	limit := 100
	if !m.Limit.IsNull() {
		limit = int(m.Limit.ValueInt64())
	}
	list, err := client.ListPaged[client.Item](ctx, d.c, client.OpListItems, q, limit)
	if err != nil {
		var ce *client.Error
		if errors.As(err, &ce) && ce.Code == "invalid_filter" && m.Filter.ValueString() != "" {
			resp.Diagnostics.AddAttributeError(path.Root("filter"), "Invalid filter expression",
				filterMessage(m.Filter.ValueString(), ce.Message, ce.Position)+requestID(ce))
			return
		}
		addAPIError(&resp.Diagnostics, "Cannot list items", err, map[string]string{"filter": "filter", "q": "query", "view": "view", "sort": "sort_by"})
		return
	}
	m.Count = types.Int64Value(int64(len(list)))
	m.IDs, m.Items = []string{}, []itemDS{}
	for i := range list {
		m.IDs = append(m.IDs, list[i].ID)
		m.Items = append(m.Items, itemDSOf(&list[i]))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// ---------- orbit_integrations_status ----------

type telegramDS struct {
	Configured  bool   `tfsdk:"configured"`
	Mode        string `tfsdk:"mode"`
	BotUsername string `tfsdk:"bot_username"`
	Linked      bool   `tfsdk:"linked"`
	Links       int64  `tfsdk:"links"`
}

type webPushDS struct {
	Configured    bool  `tfsdk:"configured"`
	Subscriptions int64 `tfsdk:"subscriptions"`
}

type pulseDS struct {
	Enabled   bool `tfsdk:"enabled"`
	Connected bool `tfsdk:"connected"`
}

type calendarAccountDS struct {
	ID          string `tfsdk:"id"`
	Provider    string `tfsdk:"provider"`
	DisplayName string `tfsdk:"display_name"`
	Status      string `tfsdk:"status"`
}

type calendarDS struct {
	CalDAVConfigured bool                `tfsdk:"caldav_configured"`
	GoogleConfigured bool                `tfsdk:"google_configured"`
	Accounts         []calendarAccountDS `tfsdk:"accounts"`
}

type integrationsDSModel struct {
	Calendar calendarDS `tfsdk:"calendar"`
	Telegram telegramDS `tfsdk:"telegram"`
	WebPush  webPushDS  `tfsdk:"web_push"`
	Pulse    pulseDS    `tfsdk:"pulse"`
}

type integrationsStatusDataSource struct{ withDSClient }

func newIntegrationsStatusDataSource() datasource.DataSource { return &integrationsStatusDataSource{} }

func (d *integrationsStatusDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_integrations_status"
}

func (d *integrationsStatusDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	b := func(desc string) dschema.BoolAttribute {
		return dschema.BoolAttribute{Computed: true, MarkdownDescription: desc}
	}
	i := func(desc string) dschema.Int64Attribute {
		return dschema.Int64Attribute{Computed: true, MarkdownDescription: desc}
	}
	s := func(desc string) dschema.StringAttribute {
		return dschema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Whether Telegram, web push, Pulse and calendars are configured and connected, for `check` blocks and outputs. " +
			"Linked chats and push subscriptions are the token's user's. No secrets, endpoints or keys. Needs `settings.read`.",
		Attributes: map[string]dschema.Attribute{
			"calendar": dschema.SingleNestedAttribute{Computed: true, MarkdownDescription: "Calendar promotion.",
				Attributes: map[string]dschema.Attribute{
					"caldav_configured": b("Whether CalDAV can be used (it needs no server configuration)."),
					"google_configured": b("Whether the server has Google Calendar credentials."),
					"accounts": dschema.ListNestedAttribute{Computed: true, MarkdownDescription: "The user's own calendar accounts.",
						NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{
							"id":           s("Calendar account id (`cal_…`)."),
							"provider":     s("`caldav` or `google`."),
							"display_name": s("Display name."),
							"status":       s("`active` or `needs_reauth`."),
						}}},
				}},
			"telegram": dschema.SingleNestedAttribute{Computed: true, MarkdownDescription: "Telegram bot.",
				Attributes: map[string]dschema.Attribute{
					"configured":   b("Whether the bot runs on this server."),
					"mode":         s("`polling`, `webhook`, or empty when not configured."),
					"bot_username": s("The bot's username."),
					"linked":       b("Whether the user linked a chat."),
					"links":        i("Number of linked chats."),
				}},
			"web_push": dschema.SingleNestedAttribute{Computed: true, MarkdownDescription: "Web push.",
				Attributes: map[string]dschema.Attribute{
					"configured":    b("Whether web push is enabled."),
					"subscriptions": i("The user's push subscriptions."),
				}},
			"pulse": dschema.SingleNestedAttribute{Computed: true, MarkdownDescription: "Pulse event publishing.",
				Attributes: map[string]dschema.Attribute{
					"enabled":   b("Whether publishing to Pulse is enabled."),
					"connected": b("Whether the connection to Pulse is up and the last outbox drain succeeded."),
				}},
		},
	}
}

func (d *integrationsStatusDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	v, err := client.Get[client.IntegrationsStatus](ctx, d.c, client.OpGetIntegrationsStatus)
	if err != nil {
		addAPIError(&resp.Diagnostics, "Cannot read integrations status", err, nil)
		return
	}
	out := integrationsDSModel{
		Telegram: telegramDS{Configured: v.Telegram.Configured, Mode: v.Telegram.Mode, BotUsername: v.Telegram.BotUsername,
			Linked: v.Telegram.Linked, Links: v.Telegram.Links},
		WebPush: webPushDS{Configured: v.WebPush.Configured, Subscriptions: v.WebPush.Subscriptions},
		Pulse:   pulseDS{Enabled: v.Pulse.Enabled, Connected: v.Pulse.Connected},
	}
	out.Calendar = calendarDS{CalDAVConfigured: v.Calendar.CalDAV.Configured, GoogleConfigured: v.Calendar.Google.Configured,
		Accounts: []calendarAccountDS{}}
	for _, a := range v.Calendar.Accounts {
		out.Calendar.Accounts = append(out.Calendar.Accounts, calendarAccountDS{ID: a.ID, Provider: a.Provider,
			DisplayName: a.DisplayName, Status: a.Status})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}
