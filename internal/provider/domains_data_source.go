package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSourceWithConfigure = &domainsDataSource{}

// NewDomainsDataSource returns the dmarcreport_domains data source.
func NewDomainsDataSource() datasource.DataSource { return &domainsDataSource{} }

type domainsDataSource struct {
	data *providerData
}

type domainsModel struct {
	AccountID types.String    `tfsdk:"account_id"`
	Domains   []domainSummary `tfsdk:"domains"`
}

type domainSummary struct {
	ID           types.String `tfsdk:"id"`
	Address      types.String `tfsdk:"address"`
	Slug         types.String `tfsdk:"slug"`
	RuaReport    types.Bool   `tfsdk:"rua_report"`
	RufReport    types.Bool   `tfsdk:"ruf_report"`
	MtaStsReport types.Bool   `tfsdk:"mta_sts_report"`
	ParkedDomain types.Bool   `tfsdk:"parked_domain"`
	DmarcStatus  types.String `tfsdk:"dmarc_status"`
	DmarcRecord  types.String `tfsdk:"dmarc_record"`
	DmarcErrors  types.List   `tfsdk:"dmarc_record_errors"`
}

func (d *domainsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domains"
}

func (d *domainsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "All domains in a DMARC Report account.",
		Attributes: map[string]schema.Attribute{
			"account_id": schema.StringAttribute{
				MarkdownDescription: "Account (numeric ID or slug). Defaults to the provider's `account_id`, or to the token's only account.",
				Optional:            true,
				Computed:            true,
			},
			"domains": schema.ListNestedAttribute{
				MarkdownDescription: "Domains in the account. Empty when the account has none.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":             schema.StringAttribute{Computed: true, MarkdownDescription: "Numeric domain ID."},
					"address":        schema.StringAttribute{Computed: true, MarkdownDescription: "Domain name."},
					"slug":           schema.StringAttribute{Computed: true, MarkdownDescription: "Domain slug."},
					"rua_report":     schema.BoolAttribute{Computed: true, MarkdownDescription: "Aggregate (RUA) reports on."},
					"ruf_report":     schema.BoolAttribute{Computed: true, MarkdownDescription: "Forensic (RUF) reports on."},
					"mta_sts_report": schema.BoolAttribute{Computed: true, MarkdownDescription: "MTA-STS reports on."},
					"parked_domain":  schema.BoolAttribute{Computed: true, MarkdownDescription: "Parked domain."},
					"dmarc_status":   schema.StringAttribute{Computed: true, MarkdownDescription: "DMARC status DMARC Report detected."},
					"dmarc_record":   schema.StringAttribute{Computed: true, MarkdownDescription: dnsRecordDescription},
					"dmarc_record_errors": schema.ListAttribute{Computed: true, ElementType: types.StringType,
						MarkdownDescription: dnsRecordErrorsDescription},
				}},
			},
		},
	}
}

func (d *domainsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	d.data = data
}

func (d *domainsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m domainsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	account, err := d.data.account(ctx, m.AccountID.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("account_id"), "Missing account", err.Error())
		return
	}
	list, err := d.data.Client.ListDomains(ctx, account)
	if err != nil {
		resp.Diagnostics.AddError("Error listing domains in account "+account, err.Error())
		return
	}
	m.AccountID = types.StringValue(account)
	m.Domains = make([]domainSummary, 0, len(list))
	for _, x := range list {
		rec, errs := dnsRecord(&x)
		m.Domains = append(m.Domains, domainSummary{
			ID: types.StringValue(strconv.FormatInt(x.ID, 10)), Address: types.StringValue(x.Address), Slug: types.StringValue(x.Slug),
			RuaReport: types.BoolValue(x.RuaReport), RufReport: types.BoolValue(x.RufReport), MtaStsReport: types.BoolValue(x.MtaStsReport),
			ParkedDomain: types.BoolValue(x.ParkedDomain), DmarcStatus: types.StringValue(x.DmarcStatus),
			DmarcRecord: rec, DmarcErrors: errs,
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
