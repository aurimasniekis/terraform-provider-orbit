package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Operation is one API operation the provider calls. Every operation is
// declared below with its OpenAPI operationId; TestOperationsInSpec fails
// when one is missing from the vendored spec.
type Operation struct {
	ID     string
	Method string
	Path   string
}

var operations []Operation

func op(id, method, path string) Operation {
	o := Operation{ID: id, Method: method, Path: path}
	operations = append(operations, o)
	return o
}

// Operations returns every operation the provider uses.
func Operations() []Operation { return append([]Operation(nil), operations...) }

// The operations the provider uses.
var (
	OpListLabelKeys  = op("list-label-keys", http.MethodGet, "/label-keys")
	OpCreateLabelKey = op("create-label-key", http.MethodPost, "/label-keys")
	OpGetLabelKey    = op("get-label-key", http.MethodGet, "/label-keys/{key}")
	OpUpdateLabelKey = op("update-label-key", http.MethodPut, "/label-keys/{key}")
	OpDeleteLabelKey = op("delete-label-key", http.MethodDelete, "/label-keys/{key}")

	OpListViewFolders  = op("list-view-folders", http.MethodGet, "/view-folders")
	OpCreateViewFolder = op("create-view-folder", http.MethodPost, "/view-folders")
	OpGetViewFolder    = op("get-view-folder", http.MethodGet, "/view-folders/{id}")
	OpUpdateViewFolder = op("update-view-folder", http.MethodPut, "/view-folders/{id}")
	OpDeleteViewFolder = op("delete-view-folder", http.MethodDelete, "/view-folders/{id}")

	OpListViews      = op("list-views", http.MethodGet, "/views")
	OpCreateView     = op("create-view", http.MethodPost, "/views")
	OpGetView        = op("get-view", http.MethodGet, "/views/{id}")
	OpUpdateView     = op("update-view", http.MethodPut, "/views/{id}")
	OpDeleteView     = op("delete-view", http.MethodDelete, "/views/{id}")
	OpValidateFilter = op("validate-filter", http.MethodPost, "/filters/validate")

	OpListPeople    = op("list-people", http.MethodGet, "/people")
	OpCreatePerson  = op("create-person", http.MethodPost, "/people")
	OpGetPerson     = op("get-person", http.MethodGet, "/people/{id}")
	OpUpdatePerson  = op("update-person", http.MethodPatch, "/people/{id}")
	OpDeletePerson  = op("delete-person", http.MethodDelete, "/people/{id}")
	OpRotatePersona = op("rotate-person-secret", http.MethodPost, "/people/{id}/rotate-secret")

	OpCreateOAuthClient = op("create-oauth-client", http.MethodPost, "/oauth/clients")
	OpGetOAuthClient    = op("get-oauth-client", http.MethodGet, "/oauth/clients/{id}")
	OpUpdateOAuthClient = op("update-oauth-client", http.MethodPatch, "/oauth/clients/{id}")
	OpDeleteOAuthClient = op("delete-oauth-client", http.MethodDelete, "/oauth/clients/{id}")
	OpRotateOAuthSecret = op("rotate-oauth-client-secret", http.MethodPost, "/oauth/clients/{id}/rotate-secret")

	OpCreateToken = op("create-token", http.MethodPost, "/tokens")
	OpGetToken    = op("get-token", http.MethodGet, "/tokens/{id}")
	OpRevokeToken = op("revoke-token", http.MethodDelete, "/tokens/{id}")

	OpListPulseRules  = op("list-pulse-rules", http.MethodGet, "/pulse/rules")
	OpCreatePulseRule = op("create-pulse-rule", http.MethodPost, "/pulse/rules")
	OpGetPulseRule    = op("get-pulse-rule", http.MethodGet, "/pulse/rules/{id}")
	OpUpdatePulseRule = op("update-pulse-rule", http.MethodPut, "/pulse/rules/{id}")
	OpDeletePulseRule = op("delete-pulse-rule", http.MethodDelete, "/pulse/rules/{id}")
	OpDryRunPulseRule = op("dry-run-pulse-rule", http.MethodPost, "/pulse/rules/dry-run")

	OpListItems             = op("list-items", http.MethodGet, "/items")
	OpGetIntegrationsStatus = op("get-integrations-status", http.MethodGet, "/integrations/status")
)

// URL fills the operation's {placeholders} in order with escaped args and
// appends query (when non-empty).
func (o Operation) URL(query url.Values, args ...string) string {
	p := o.Path
	for _, a := range args {
		i := strings.IndexByte(p, '{')
		j := strings.IndexByte(p, '}')
		if i < 0 || j < i {
			break
		}
		p = p[:i] + url.PathEscape(a) + p[j+1:]
	}
	if len(query) > 0 {
		p += "?" + query.Encode()
	}
	return p
}

// Call runs an operation. args fill the path placeholders in order.
func (c *Client) Call(ctx context.Context, o Operation, in, out any, ifMatch int64, args ...string) error {
	return c.Do(ctx, o.Method, o.URL(nil, args...), in, out, ifMatch)
}

// The types below mirror the schemas in api/openapi.yaml (vendored from the
// Orbit repository). Only fields the provider manages or exposes are listed.
// TestModelsMatchSpec checks every JSON field against its schema.

// IconStyle is how an icon is drawn. When sent it is sent in full: the server
// replaces the whole style with what is sent, so the zero value resets it.
// The provider leaves it out when there is nothing to set or reset, which
// keeps it working with Orbit before v0.4.0.
type IconStyle struct {
	Color  string `json:"color"`
	Rotate int64  `json:"rotate"`
	HFlip  bool   `json:"h_flip"`
	VFlip  bool   `json:"v_flip"`
}

// LabelValue is one ordered value of an enum label key.
type LabelValue struct {
	Value string `json:"value"`
	Name  string `json:"name,omitempty"`
	Color string `json:"color,omitempty"`
}

// LabelKey is a custom field definition shared by all users.
type LabelKey struct {
	ID        string       `json:"id"`
	Key       string       `json:"key"`
	Name      string       `json:"name"`
	Type      string       `json:"type"`
	Icon      string       `json:"icon"`
	IconStyle IconStyle    `json:"icon_style"`
	Values    []LabelValue `json:"values"`
	Position  int64        `json:"position"`
	ItemCount int64        `json:"item_count"`
	Revision  int64        `json:"revision"`
}

// LabelKeyInput creates or replaces a label key.
type LabelKeyInput struct {
	Key  string `json:"key,omitempty"`
	Name string `json:"name,omitempty"`
	Type string `json:"type,omitempty"`
	Icon string `json:"icon"`
	// IconStyle nil keeps the style; the provider always sends it.
	IconStyle *IconStyle   `json:"icon_style,omitempty"`
	Values    []LabelValue `json:"values"`
	Position  *int64       `json:"position,omitempty"`
}

// View is a saved view (system or custom).
type View struct {
	ID            string         `json:"id"`
	OwnerID       *string        `json:"owner_id"`
	Slug          string         `json:"slug"`
	Name          string         `json:"name"`
	Icon          string         `json:"icon"`
	IconStyle     IconStyle      `json:"icon_style"`
	Description   string         `json:"description"`
	Filter        string         `json:"filter"`
	Layout        string         `json:"layout"`
	GroupBy       string         `json:"group_by"`
	Sort          string         `json:"sort"`
	VisibleFields []string       `json:"visible_fields"`
	Options       map[string]any `json:"options"`
	System        bool           `json:"system"`
	Position      int64          `json:"position"`
	SharedWith    []string       `json:"shared_with"`
	FolderID      *string        `json:"folder_id"`
	ItemCount     int64          `json:"item_count"`
	Revision      int64          `json:"revision"`
}

// ViewInput creates or replaces a view.
type ViewInput struct {
	Slug          string         `json:"slug,omitempty"`
	Name          string         `json:"name"`
	Icon          string         `json:"icon"`
	IconStyle     *IconStyle     `json:"icon_style,omitempty"`
	Description   string         `json:"description"`
	Filter        string         `json:"filter"`
	Layout        string         `json:"layout,omitempty"`
	GroupBy       string         `json:"group_by"`
	Sort          string         `json:"sort"`
	VisibleFields []string       `json:"visible_fields"`
	Options       map[string]any `json:"options"`
	Position      *int64         `json:"position,omitempty"`
	SharedWith    []string       `json:"shared_with"`
	// FolderID files the view: "" is the top level, nil keeps it where it is.
	FolderID *string `json:"folder_id,omitempty"`
}

// Folder is a folder of views.
type Folder struct {
	ID          string    `json:"id"`
	OwnerID     string    `json:"owner_id"`
	ParentID    *string   `json:"parent_id"`
	Name        string    `json:"name"`
	Icon        string    `json:"icon"`
	IconStyle   IconStyle `json:"icon_style"`
	Description string    `json:"description"`
	Position    int64     `json:"position"`
	SharedWith  []string  `json:"shared_with"`
	ShareRoot   bool      `json:"share_root"`
	Depth       int64     `json:"depth"`
	ViewCount   int64     `json:"view_count"`
	Revision    int64     `json:"revision"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// FolderInput creates or replaces a folder. ParentID "" is the top level; nil
// keeps a folder where it is. Position nil puts a new or moved folder last.
type FolderInput struct {
	Name        string     `json:"name"`
	Icon        string     `json:"icon"`
	IconStyle   *IconStyle `json:"icon_style,omitempty"`
	Description string     `json:"description"`
	ParentID    *string    `json:"parent_id,omitempty"`
	Position    *int64     `json:"position,omitempty"`
	SharedWith  []string   `json:"shared_with"`
}

// OAuthClient is a registered OAuth client; the provider manages the static
// ones. The secret is never part of it.
type OAuthClient struct {
	ID                      string     `json:"id"`
	ClientID                string     `json:"client_id"`
	Kind                    string     `json:"kind"`
	ClientName              string     `json:"client_name"`
	ClientURI               string     `json:"client_uri"`
	RedirectURIs            []string   `json:"redirect_uris"`
	Scopes                  []string   `json:"scopes"`
	TokenEndpointAuthMethod string     `json:"token_endpoint_auth_method"`
	SecretLast4             string     `json:"secret_last4"`
	SecretRotatedAt         *time.Time `json:"secret_rotated_at"`
	CreatedAt               time.Time  `json:"created_at"`
	Revision                int64      `json:"revision"`
}

// OAuthClientCreated is returned by create and rotate and carries the secret
// of a confidential client once.
type OAuthClientCreated struct {
	OAuthClient
	ClientSecret string `json:"client_secret"`
}

// OAuthClientCreate registers a static client. Scopes nil lets the server
// store a snapshot of its allowlist.
type OAuthClientCreate struct {
	ClientName              string   `json:"client_name"`
	ClientURI               string   `json:"client_uri,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	Scopes                  []string `json:"scopes,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
}

// OAuthClientPatch changes the fields present (an empty ClientURI removes it).
type OAuthClientPatch struct {
	ClientName   *string  `json:"client_name,omitempty"`
	ClientURI    *string  `json:"client_uri,omitempty"`
	RedirectURIs []string `json:"redirect_uris,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
}

// ValidateFilterInput asks the server to check a filter expression.
type ValidateFilterInput struct {
	Filter string `json:"filter"`
}

// ValidateFilterResult is the outcome of validate-filter.
type ValidateFilterResult struct {
	OK       bool   `json:"ok"`
	Message  string `json:"message"`
	Position *int   `json:"position"`
}

// PersonWebhook holds a persona's delivery settings (never its secrets).
type PersonWebhook struct {
	URL                     string     `json:"url"`
	Enabled                 bool       `json:"enabled"`
	When                    string     `json:"when"`
	HeaderNames             []string   `json:"header_names"`
	DisabledReason          string     `json:"disabled_reason,omitempty"`
	URLRedacted             bool       `json:"url_redacted,omitempty"`
	PreviousSecretExpiresAt *time.Time `json:"previous_secret_expires_at,omitempty"`
}

// Person is a human (a user) or a webhook persona.
type Person struct {
	ID          string         `json:"id"`
	Handle      string         `json:"handle"`
	DisplayName string         `json:"display_name"`
	Kind        string         `json:"kind"`
	UserID      string         `json:"user_id,omitempty"`
	Color       string         `json:"color"`
	Icon        string         `json:"icon"`
	IconStyle   IconStyle      `json:"icon_style"`
	Webhook     *PersonWebhook `json:"webhook"`
	Revision    int64          `json:"revision"`
}

// PersonWithSecret is returned by create-person and rotate-person-secret.
type PersonWithSecret struct {
	Person
	Secret string `json:"secret"`
}

// PersonInput creates a webhook persona.
type PersonInput struct {
	Handle      string            `json:"handle"`
	DisplayName string            `json:"display_name,omitempty"`
	Color       string            `json:"color,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	IconStyle   *IconStyle        `json:"icon_style,omitempty"`
	URL         string            `json:"url"`
	Enabled     *bool             `json:"enabled,omitempty"`
	When        string            `json:"when,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

// PersonPatch changes the fields present. Headers, when non-nil, replace all
// static headers (an empty map removes them).
type PersonPatch struct {
	Handle      *string            `json:"handle,omitempty"`
	DisplayName *string            `json:"display_name,omitempty"`
	Color       *string            `json:"color,omitempty"`
	Icon        *string            `json:"icon,omitempty"`
	IconStyle   *IconStyle         `json:"icon_style,omitempty"`
	URL         *string            `json:"url,omitempty"`
	Enabled     *bool              `json:"enabled,omitempty"`
	When        *string            `json:"when,omitempty"`
	Headers     *map[string]string `json:"headers,omitempty"`
}

// Token is API token metadata; the value is never returned after creation.
type Token struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	OwnerID   string     `json:"owner_id"`
	Prefix    string     `json:"prefix"`
	Last4     string     `json:"last4"`
	Grants    []string   `json:"grants"`
	Root      bool       `json:"root"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// TokenCreated is returned once on creation and carries the value.
type TokenCreated struct {
	Token
	Value string `json:"token"`
}

// TokenCreate creates an API token.
type TokenCreate struct {
	Name      string     `json:"name"`
	Grants    []string   `json:"grants,omitempty"`
	Root      bool       `json:"root,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// RuleTarget finds the item an update_item rule changes.
type RuleTarget struct {
	By       string `json:"by"`
	Expr     string `json:"expr"`
	LabelKey string `json:"label_key,omitempty"`
}

// Rule is a Pulse rule: events on a subject create or change items.
type Rule struct {
	ID             string            `json:"id"`
	OwnerID        string            `json:"owner_id"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	Enabled        bool              `json:"enabled"`
	Subject        string            `json:"subject"`
	When           string            `json:"when"`
	Action         string            `json:"action"`
	Target         *RuleTarget       `json:"target,omitempty"`
	FallbackCreate bool              `json:"fallback_create"`
	Fields         map[string]string `json:"fields"`
	DurableName    string            `json:"durable_name"`
	Revision       int64             `json:"revision"`
}

// RuleInput creates or replaces a Pulse rule.
type RuleInput struct {
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	Enabled        *bool             `json:"enabled,omitempty"`
	Subject        string            `json:"subject"`
	When           string            `json:"when"`
	Action         string            `json:"action"`
	Target         *RuleTarget       `json:"target,omitempty"`
	FallbackCreate bool              `json:"fallback_create"`
	Fields         map[string]string `json:"fields"`
}

// DryRunEvent is a pasted event for a dry run.
type DryRunEvent struct {
	Subject string `json:"subject"`
	Payload any    `json:"payload"`
}

// DryRunInput runs a rule draft against an event without writing anything.
type DryRunInput struct {
	Rule  *RuleInput   `json:"rule,omitempty"`
	Event *DryRunEvent `json:"event,omitempty"`
}

// ExprIssue is an expression that does not compile.
type ExprIssue struct {
	Field    string `json:"field"`
	Message  string `json:"message"`
	Position int    `json:"position"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
}

// DryRunResult is the part of a dry run the provider reads: compile problems.
type DryRunResult struct {
	Expressions []ExprIssue `json:"expressions"`
}

// Item is the subset of an item exposed by the orbit_items data source.
type Item struct {
	ID          string            `json:"id"`
	OwnerID     string            `json:"owner_id"`
	Title       string            `json:"title"`
	Kind        string            `json:"kind"`
	Status      string            `json:"status"`
	Labels      map[string]string `json:"labels"`
	Tags        []string          `json:"tags"`
	Mentions    []string          `json:"mentions"`
	DueAt       *time.Time        `json:"due_at"`
	StartAt     *time.Time        `json:"start_at"`
	EndAt       *time.Time        `json:"end_at"`
	CompletedAt *time.Time        `json:"completed_at"`
	Visibility  string            `json:"visibility"`
	Source      string            `json:"source"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	Revision    int64             `json:"revision"`
	Links       []ItemLink        `json:"links"`
	Repeat      *ItemRepeat       `json:"repeat"`
}

// ItemRepeat is how a repeating item repeats.
type ItemRepeat struct {
	Every    int64    `json:"every"`
	Unit     string   `json:"unit"`
	Basis    string   `json:"basis"`
	Weekdays []string `json:"weekdays"`
	Until    *string  `json:"until"`
}

// ItemLink is a URL found in an item's title or notes, with its cached preview.
type ItemLink struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Site  string `json:"site"`
	Image string `json:"image"`
}

// TelegramStatus is the Telegram part of the integrations status.
type TelegramStatus struct {
	Configured  bool   `json:"configured"`
	Mode        string `json:"mode"`
	BotUsername string `json:"bot_username"`
	Linked      bool   `json:"linked"`
	Links       int64  `json:"links"`
}

// WebPushStatus is the web push part of the integrations status.
type WebPushStatus struct {
	Configured    bool  `json:"configured"`
	Subscriptions int64 `json:"subscriptions"`
}

// PulseStatus is the Pulse part of the integrations status.
type PulseStatus struct {
	Enabled   bool `json:"enabled"`
	Connected bool `json:"connected"`
}

// CalendarProviderStatus tells whether a calendar provider is usable on the server.
type CalendarProviderStatus struct {
	Configured bool `json:"configured"`
}

// CalendarAccountSummary is one of the caller's calendar accounts.
type CalendarAccountSummary struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
}

// CalendarStatus is the calendar part of the integrations status.
type CalendarStatus struct {
	CalDAV   CalendarProviderStatus   `json:"caldav"`
	Google   CalendarProviderStatus   `json:"google"`
	Accounts []CalendarAccountSummary `json:"accounts"`
}

// IntegrationsStatus reports which integrations run, without secrets.
type IntegrationsStatus struct {
	Telegram TelegramStatus `json:"telegram"`
	WebPush  WebPushStatus  `json:"web_push"`
	Pulse    PulseStatus    `json:"pulse"`
	Calendar CalendarStatus `json:"calendar"`
}

type items[T any] struct {
	Items []T `json:"items"`
}

// List runs a collection operation that returns {"items": [...]}.
func List[T any](ctx context.Context, c *Client, o Operation, query url.Values) ([]T, error) {
	var out items[T]
	if err := c.Do(ctx, o.Method, o.URL(query), nil, &out, 0); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// Get runs a read operation for one object.
func Get[T any](ctx context.Context, c *Client, o Operation, args ...string) (*T, error) {
	var out T
	if err := c.Call(ctx, o, nil, &out, 0, args...); err != nil {
		return nil, err
	}
	return &out, nil
}

type page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor"`
}

// ListPaged follows cursor pagination until max items (max > 0) or the end.
func ListPaged[T any](ctx context.Context, c *Client, o Operation, query url.Values, max int) ([]T, error) {
	all := []T{}
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	for range 1000 {
		lim := 500
		if max > 0 && max-len(all) < lim {
			lim = max - len(all)
		}
		q.Set("limit", strconv.Itoa(lim))
		var out page[T]
		if err := c.Do(ctx, o.Method, o.URL(q), nil, &out, 0); err != nil {
			return nil, err
		}
		all = append(all, out.Items...)
		if out.NextCursor == "" || (max > 0 && len(all) >= max) {
			if max > 0 && len(all) > max {
				all = all[:max]
			}
			return all, nil
		}
		q.Set("cursor", out.NextCursor)
	}
	return nil, errors.New("too many pages")
}
