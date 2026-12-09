// Package provider implements the Orbit Terraform provider.
package provider

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/aurimasniekis/terraform-provider-orbit/internal/client"
)

// Environment variables read when the provider block leaves a setting out.
const (
	EnvURL   = "ORBIT_URL"
	EnvToken = "ORBIT_TOKEN" //nolint:gosec // environment variable name
)

// tokenPrefix starts every Orbit API token.
const tokenPrefix = "orb_"

var _ provider.Provider = (*orbitProvider)(nil)

type orbitProvider struct {
	version string
}

// New returns a provider factory.
func New(version string) func() provider.Provider {
	return func() provider.Provider { return &orbitProvider{version: version} }
}

type providerModel struct {
	URL                types.String `tfsdk:"url"`
	Token              types.String `tfsdk:"token"`
	RequestTimeout     types.String `tfsdk:"request_timeout"`
	CACertFile         types.String `tfsdk:"ca_cert_file"`
	InsecureSkipVerify types.Bool   `tfsdk:"insecure_skip_verify"`
}

func (p *orbitProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "orbit"
	resp.Version = p.version
}

func (p *orbitProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages Orbit's label keys, saved views and view folders, webhook personas (bots), API tokens, static OAuth clients and Pulse rules through the API. " +
			"Authenticate with an API token that has the permissions for the resources you manage.",
		Attributes: map[string]schema.Attribute{
			"url": schema.StringAttribute{Optional: true,
				MarkdownDescription: "Server origin, e.g. `https://orbit.example.com`. Defaults to `$" + EnvURL + "`."},
			"token": schema.StringAttribute{Optional: true, Sensitive: true,
				MarkdownDescription: "API token (`orb_…`). Defaults to `$" + EnvToken + "`. Prefer the environment variable: a token written " +
					"in configuration is stored in plan files."},
			"request_timeout": schema.StringAttribute{Optional: true,
				MarkdownDescription: "Per-request timeout as a Go duration (default `30s`, between `1s` and `5m`)."},
			"ca_cert_file": schema.StringAttribute{Optional: true,
				MarkdownDescription: "PEM bundle used to verify the server certificate instead of the system roots."},
			"insecure_skip_verify": schema.BoolAttribute{Optional: true,
				MarkdownDescription: "Disable TLS certificate verification. For testing only."},
		},
	}
}

func (p *orbitProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var m providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if m.URL.IsUnknown() || m.Token.IsUnknown() {
		// Values from not-yet-created resources: defer configuration.
		return
	}
	u := m.URL.ValueString()
	if u == "" {
		u = os.Getenv(EnvURL)
	}
	if u == "" {
		resp.Diagnostics.AddAttributeError(path.Root("url"), "Missing url", "Set url or "+EnvURL+".")
	}
	token := m.Token.ValueString()
	if token == "" {
		token = strings.TrimSpace(os.Getenv(EnvToken))
	}
	switch {
	case token == "":
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Missing API token", "Set token or "+EnvToken+".")
	case !strings.HasPrefix(token, tokenPrefix):
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Not an Orbit API token",
			"Orbit API tokens start with "+tokenPrefix+". Create one under Settings → API tokens or with `orbit admin token create`.")
	}
	timeout := 30 * time.Second
	if s := m.RequestTimeout.ValueString(); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d < time.Second || d > 5*time.Minute {
			resp.Diagnostics.AddAttributeError(path.Root("request_timeout"), "Invalid request_timeout", "Use a duration between 1s and 5m, e.g. 30s.")
		}
		timeout = d
	}
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := client.New(client.Options{URL: u, Token: token, CACertFile: m.CACertFile.ValueString(),
		InsecureSkipVerify: m.InsecureSkipVerify.ValueBool(), Timeout: timeout, UserAgent: "terraform-provider-orbit/" + p.version,
		Log: func(ctx context.Context, msg string, fields map[string]any) { tflog.Debug(ctx, msg, fields) }})
	if err != nil {
		resp.Diagnostics.AddError("Invalid provider configuration", err.Error())
		return
	}
	tflog.Debug(ctx, "configured Orbit client", map[string]any{"url": u})
	resp.ResourceData = c
	resp.DataSourceData = c
}

func (p *orbitProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newLabelKeyResource,
		newViewResource,
		newViewFolderResource,
		newOAuthClientResource,
		newPersonResource,
		newAPITokenResource,
		newPulseRuleResource,
	}
}

func (p *orbitProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newLabelKeyDataSource,
		newLabelKeysDataSource,
		newViewDataSource,
		newViewsDataSource,
		newViewFolderDataSource,
		newViewFoldersDataSource,
		newPersonDataSource,
		newPeopleDataSource,
		newItemsDataSource,
		newIntegrationsStatusDataSource,
	}
}
