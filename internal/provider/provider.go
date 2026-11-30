// Package provider implements the DMARC Report Terraform/OpenTofu provider.
package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/duocircle/terraform-provider-dmarcreport/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const docsURL = "https://registry.terraform.io/providers/duocircle/dmarcreport/latest/docs"

var _ provider.Provider = &dmarcReportProvider{}

type dmarcReportProvider struct {
	version string
}

type providerModel struct {
	Token     types.String `tfsdk:"token"`
	AccountID types.String `tfsdk:"account_id"`
	BaseURL   types.String `tfsdk:"base_url"`
}

// providerData is handed to resources and data sources.
type providerData struct {
	Client    *client.Client
	AccountID string // default account from the provider block or env; may be empty

	// GET /v2/accounts, error included, cached for the run.
	mu       sync.Mutex
	listed   bool
	accounts []client.Account
	listErr  error
}

func (d *providerData) listAccounts(ctx context.Context) ([]client.Account, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.listed {
		d.accounts, d.listErr = d.Client.ListAccounts(ctx)
		d.listed = true
	}
	return d.accounts, d.listErr
}

// sameAccount reports whether a and b, each a numeric ID or a slug, name the same account.
func (d *providerData) sameAccount(ctx context.Context, a, b string) (bool, error) {
	if a == b {
		return true, nil
	}
	accounts, err := d.listAccounts(ctx)
	if err != nil {
		return false, err
	}
	for _, acc := range accounts {
		id := strconv.FormatInt(acc.ID, 10)
		if (a == id || a == acc.Slug) && (b == id || b == acc.Slug) {
			return true, nil
		}
	}
	return false, nil
}

// account returns the account to use: the one configured on the resource or data source,
// else the provider default, else the token's only account. GET /v2/accounts is called
// at most once per run, and only when no account is configured anywhere.
func (d *providerData) account(ctx context.Context, configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	if d.AccountID != "" {
		return d.AccountID, nil
	}
	accounts, err := d.listAccounts(ctx)
	if err != nil {
		return "", fmt.Errorf("finding the account for this token: %w", err)
	}
	switch len(accounts) {
	case 0:
		return "", errors.New("the token has no DMARC Report account it can use")
	case 1:
		return strconv.FormatInt(accounts[0].ID, 10), nil
	}
	lines := make([]string, 0, len(accounts))
	for _, a := range accounts {
		lines = append(lines, fmt.Sprintf("  %d (%s, %q)", a.ID, a.Slug, a.Title))
	}
	return "", fmt.Errorf("the token can use %d accounts; set account_id (on the resource, in the provider block, "+
		"or DMARCREPORT_ACCOUNT_ID) to one of:\n%s", len(accounts), strings.Join(lines, "\n"))
}

// New returns the provider factory.
func New(version string) func() provider.Provider {
	return func() provider.Provider { return &dmarcReportProvider{version: version} }
}

func (p *dmarcReportProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "dmarcreport"
	resp.Version = p.version
}

func (p *dmarcReportProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage domains in [DMARC Report](https://dmarcreport.com) with Terraform or OpenTofu.",
		Attributes: map[string]schema.Attribute{
			"token": schema.StringAttribute{
				MarkdownDescription: "DMARC Report API token with write access. Can also be set with the `DMARCREPORT_API_KEY` environment variable.",
				Optional:            true,
				Sensitive:           true,
			},
			"account_id": schema.StringAttribute{
				MarkdownDescription: "Default account (numeric ID or slug) for resources and data sources that don't set their own. Can also be set with the `DMARCREPORT_ACCOUNT_ID` environment variable. Not needed when the token can use only one account: the provider finds it.",
				Optional:            true,
			},
			"base_url": schema.StringAttribute{
				MarkdownDescription: "API base URL. Defaults to production, `" + client.DefaultBaseURL + "`. Can also be set with the `DMARCREPORT_API_URL` environment variable.",
				Optional:            true,
			},
		},
	}
}

func (p *dmarcReportProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for name, v := range map[string]types.String{"token": cfg.Token, "account_id": cfg.AccountID, "base_url": cfg.BaseURL} {
		if v.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown "+name,
				"The provider can't be configured with a value that is only known after apply. Set it statically or use its environment variable.")
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// Environment first; configuration overrides it.
	token := pick(cfg.Token, "DMARCREPORT_API_KEY")
	accountID := pick(cfg.AccountID, "DMARCREPORT_ACCOUNT_ID")
	baseURL := pick(cfg.BaseURL, "DMARCREPORT_API_URL")
	if baseURL == "" {
		baseURL = client.DefaultBaseURL
	}

	if token == "" {
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Missing API token",
			"Set token in the provider block or the DMARCREPORT_API_KEY environment variable. "+
				"Create a token with write access in DMARC Report. See "+docsURL+".")
		return
	}

	data := &providerData{Client: client.New(baseURL, token, p.version), AccountID: accountID}
	resp.DataSourceData = data
	resp.ResourceData = data
}

func pick(v types.String, env string) string {
	if !v.IsNull() && v.ValueString() != "" {
		return v.ValueString()
	}
	return os.Getenv(env)
}

func (p *dmarcReportProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{NewDomainResource}
}

func (p *dmarcReportProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{NewDomainsDataSource}
}
