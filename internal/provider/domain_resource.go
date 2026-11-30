package provider

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/duocircle/terraform-provider-dmarcreport/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

var (
	_ resource.Resource                   = &domainResource{}
	_ resource.ResourceWithConfigure      = &domainResource{}
	_ resource.ResourceWithImportState    = &domainResource{}
	_ resource.ResourceWithModifyPlan     = &domainResource{}
	_ resource.ResourceWithValidateConfig = &domainResource{}
)

// How long to retry a hosted DMARC change while the API reports one in progress
// (matches the API's HOSTED_PROCESSING_TIMEOUT).
var inProgressTimeout, inProgressPoll = 5 * time.Minute, 15 * time.Second

// The address as the API stores it: lowercase, no scheme or slash, no leading
// "www.", no trailing dot.
// shortcut: ASCII/punycode only; an IDN in Unicode form is rejected, write it as xn--.
var addressRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

var objectAsOptions = basetypes.ObjectAsOptions{}

var stringSet = types.SetType{ElemType: types.StringType}

var policyAttrTypes = map[string]attr.Type{
	"p": types.StringType, "sp": types.StringType, "pct": types.Int64Type, "adkim": types.StringType, "aspf": types.StringType,
	"fo": stringSet, "t": types.StringType, "np": types.StringType,
	"additional_rua_emails": stringSet, "additional_ruf_emails": stringSet,
}

// A plain email address: the API adds mailto: itself.
var emailRe = regexp.MustCompile(`^[^@\s:,;!]+@[^@\s:,;!]+\.[^@\s:,;!]+$`)

// NewDomainResource returns the dmarcreport_domain resource.
func NewDomainResource() resource.Resource { return &domainResource{} }

type domainResource struct {
	data *providerData
}

type domainModel struct {
	ID                     types.String `tfsdk:"id"`
	AccountID              types.String `tfsdk:"account_id"`
	Address                types.String `tfsdk:"address"`
	RuaReport              types.Bool   `tfsdk:"rua_report"`
	RufReport              types.Bool   `tfsdk:"ruf_report"`
	ParkedDomain           types.Bool   `tfsdk:"parked_domain"`
	HostedDmarc            types.Bool   `tfsdk:"hosted_dmarc"`
	HostedDmarcPolicy      types.Object `tfsdk:"hosted_dmarc_policy"`
	Slug                   types.String `tfsdk:"slug"`
	DmarcStatus            types.String `tfsdk:"dmarc_status"`
	MtaStsReport           types.Bool   `tfsdk:"mta_sts_report"`
	HostedDmarcCnameHost   types.String `tfsdk:"hosted_dmarc_cname_host"`
	HostedDmarcCnameValue  types.String `tfsdk:"hosted_dmarc_cname_value"`
	HostedDmarcCnameStatus types.String `tfsdk:"hosted_dmarc_cname_status"`
	HostedDmarcRecord      types.String `tfsdk:"hosted_dmarc_record"`
}

type policyModel struct {
	P     types.String `tfsdk:"p"`
	SP    types.String `tfsdk:"sp"`
	Pct   types.Int64  `tfsdk:"pct"`
	ADKIM types.String `tfsdk:"adkim"`
	ASPF  types.String `tfsdk:"aspf"`
	FO    types.Set    `tfsdk:"fo"`
	T     types.String `tfsdk:"t"`
	NP    types.String `tfsdk:"np"`
	RUA   types.Set    `tfsdk:"additional_rua_emails"`
	RUF   types.Set    `tfsdk:"additional_ruf_emails"`
}

func (r *domainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (r *domainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	policies := []string{"none", "quarantine", "reject"}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A domain in a DMARC Report account.\n\n" +
			"~> **Report history.** Deleting a domain is a soft delete: it can be restored in DMARC Report. " +
			"Adding the same address again, or the plan's purge of deleted domains, deletes its report history permanently. " +
			"Use `lifecycle { prevent_destroy = true }` on domains whose history matters.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Numeric domain ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"account_id": schema.StringAttribute{
				MarkdownDescription: "Account (numeric ID or slug). Defaults to the provider's `account_id`, or to the token's only account. Can't be changed from Terraform. To manage the domain through another account: add it to that account in DMARC Report, update this value, run `terraform state rm` on the resource, then `terraform import` it as `<new_account_id>/<domain id or slug>`.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"address": schema.StringAttribute{
				MarkdownDescription: "Domain name as DMARC Report stores it: lowercase, without scheme, `www.` or trailing dot (e.g. `example.com`). Changing it deletes this domain (soft delete) and adds the new address.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators: []validator.String{stringvalidator.RegexMatches(addressRe,
					"must be a lowercase domain name without scheme, slash or trailing dot, e.g. example.com"),
					noWWW{}},
			},
			"rua_report": schema.BoolAttribute{
				MarkdownDescription: "Receive aggregate (RUA) reports.",
				Required:            true,
			},
			"ruf_report": schema.BoolAttribute{
				MarkdownDescription: "Receive forensic (RUF) reports.",
				Required:            true,
			},
			"parked_domain": schema.BoolAttribute{
				MarkdownDescription: "Parked domain (sends no email). Needs parked-domain quota in the plan. Can't be changed from Terraform on an existing domain: change it in DMARC Report, then update this value.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"hosted_dmarc": schema.BoolAttribute{
				MarkdownDescription: "Let DMARC Report host the domain's DMARC record. Publish the CNAME from `hosted_dmarc_cname_host` / `hosted_dmarc_cname_value` in your DNS. Needs a plan with hosted services.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"hosted_dmarc_policy": schema.SingleNestedAttribute{
				MarkdownDescription: "Tags of the hosted DMARC record. DMARC Report adds its own RUA/RUF addresses. Without this block the DMARC Report default record is used. Removing the block leaves the published record as it is. Requires `hosted_dmarc = true`.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"p": schema.StringAttribute{
						MarkdownDescription: "Policy: `none`, `quarantine` or `reject`. Parked domains need `reject`.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.OneOf(policies...)},
					},
					"sp": schema.StringAttribute{
						MarkdownDescription: "Subdomain policy: `none`, `quarantine` or `reject`. Parked domains need `reject`.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.OneOf(policies...)},
					},
					"pct": schema.Int64Attribute{
						MarkdownDescription: "Percentage of messages the policy applies to, 0–100. RFC 9989 removed this tag; `t` replaces part of it.",
						Optional:            true,
						Validators:          []validator.Int64{int64validator.Between(0, 100)},
					},
					"adkim": schema.StringAttribute{
						MarkdownDescription: "DKIM alignment: `r` (relaxed) or `s` (strict).",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.OneOf("r", "s")},
					},
					"aspf": schema.StringAttribute{
						MarkdownDescription: "SPF alignment: `r` (relaxed) or `s` (strict).",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.OneOf("r", "s")},
					},
					"fo": schema.SetAttribute{
						MarkdownDescription: "Failure reporting options, any of `0` (all checks fail), `1` (any check fails), `d` (DKIM fails), `s` (SPF fails). " +
							"Needs a forensic report address: `ruf_report = true` or `additional_ruf_emails`. " +
							"When not set, DMARC Report uses `1` while forensic reports are on, and the provider doesn't track it.",
						ElementType: types.StringType,
						Optional:    true,
						Validators: []validator.Set{setvalidator.SizeAtLeast(1),
							setvalidator.ValueStringsAre(stringvalidator.OneOf("0", "1", "d", "s"))},
					},
					"t": schema.StringAttribute{
						MarkdownDescription: "Test mode (RFC 9989): `y` asks receivers to report without applying the policy, `n` applies it.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.OneOf("y", "n")},
					},
					"np": schema.StringAttribute{
						MarkdownDescription: "Policy for non-existent subdomains (RFC 9989): `none`, `quarantine` or `reject`.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.OneOf(policies...)},
					},
					"additional_rua_emails": schema.SetAttribute{
						MarkdownDescription: "Aggregate report addresses besides DMARC Report's own, as plain email addresses (`dmarc@example.com`). " +
							"Reports for another domain are only sent when that domain authorizes them (DMARC external destination verification).",
						ElementType: types.StringType,
						Optional:    true,
						Validators: []validator.Set{setvalidator.SizeAtLeast(1),
							setvalidator.ValueStringsAre(stringvalidator.RegexMatches(emailRe, "must be a plain email address, without mailto:"))},
					},
					"additional_ruf_emails": schema.SetAttribute{
						MarkdownDescription: "Forensic report addresses besides DMARC Report's own, as plain email addresses. " +
							"Reports for another domain are only sent when that domain authorizes them (DMARC external destination verification).",
						ElementType: types.StringType,
						Optional:    true,
						Validators: []validator.Set{setvalidator.SizeAtLeast(1),
							setvalidator.ValueStringsAre(stringvalidator.RegexMatches(emailRe, "must be a plain email address, without mailto:"))},
					},
				},
			},
			"hosted_dmarc_record": schema.StringAttribute{
				MarkdownDescription: "The published hosted DMARC record, as DMARC Report serves it. Set when `hosted_dmarc_policy` is set; null otherwise.",
				Computed:            true,
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "Domain slug, usable in imports and API paths.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"dmarc_status": schema.StringAttribute{
				MarkdownDescription: "DMARC status DMARC Report detected: `dmarc_inactive`, `dmarc_active` or `dmarc_record_published`.",
				Computed:            true,
			},
			"mta_sts_report": schema.BoolAttribute{
				MarkdownDescription: "Whether MTA-STS reporting is on. Read-only in this version.",
				Computed:            true,
			},
			"hosted_dmarc_cname_host": schema.StringAttribute{
				MarkdownDescription: "Name of the CNAME to publish for hosted DMARC (e.g. `_dmarc.example.com`). Empty when hosted DMARC is off.",
				Computed:            true,
			},
			"hosted_dmarc_cname_value": schema.StringAttribute{
				MarkdownDescription: "Target of the CNAME to publish for hosted DMARC. Empty when hosted DMARC is off.",
				Computed:            true,
			},
			"hosted_dmarc_cname_status": schema.StringAttribute{
				MarkdownDescription: "Whether DMARC Report found the CNAME: `found` or `not_found`. Empty when hosted DMARC is off.",
				Computed:            true,
			},
		},
	}
}

// noWWW rejects a leading "www.", which the API strips.
type noWWW struct{}

func (noWWW) Description(context.Context) string               { return "must not start with www." }
func (v noWWW) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (noWWW) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if s := req.ConfigValue.ValueString(); strings.HasPrefix(s, "www.") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid address",
			fmt.Sprintf("DMARC Report stores %q as %q. Use %q.", s, s[4:], s[4:]))
	}
}

func (r *domainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	r.data = data
}

func (r *domainResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m domainModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || m.HostedDmarcPolicy.IsNull() || m.HostedDmarcPolicy.IsUnknown() {
		return
	}
	if !m.HostedDmarc.IsUnknown() && !m.HostedDmarc.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("hosted_dmarc_policy"), "hosted_dmarc_policy needs hosted_dmarc",
			"Set hosted_dmarc = true, or remove hosted_dmarc_policy.")
	}
	var p policyModel
	resp.Diagnostics.Append(m.HostedDmarcPolicy.As(ctx, &p, objectAsOptions)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// RFC 9989 ignores fo without a ruf tag, and the API drops fo when no RUF address is left.
	if !p.FO.IsNull() && !p.FO.IsUnknown() && !m.RufReport.IsUnknown() && !m.RufReport.ValueBool() && p.RUF.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("hosted_dmarc_policy").AtName("fo"), "fo needs a forensic report address",
			"Set ruf_report = true or additional_ruf_emails, or remove fo.")
	}
	if m.ParkedDomain.IsUnknown() || !m.ParkedDomain.ValueBool() {
		return
	}
	// Same rule the API applies, checked at plan time so it fails before any change is made.
	if !p.P.IsUnknown() && p.P.ValueString() != "reject" {
		resp.Diagnostics.AddAttributeError(path.Root("hosted_dmarc_policy").AtName("p"), "Parked domains need p = reject", "")
	}
	if !p.SP.IsUnknown() && !p.SP.IsNull() && p.SP.ValueString() != "reject" {
		resp.Diagnostics.AddAttributeError(path.Root("hosted_dmarc_policy").AtName("sp"), "Parked domains need sp = reject", "")
	}
}

func (r *domainResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		// Create: resolve the account at plan time, so a missing account fails the plan, not the apply.
		if req.Plan.Raw.IsNull() || r.data == nil {
			return
		}
		var configured types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("account_id"), &configured)...)
		if configured.IsUnknown() || resp.Diagnostics.HasError() {
			return
		}
		account, err := r.data.account(ctx, configured.ValueString())
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("account_id"), "Missing account", err.Error())
			return
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("account_id"), account)...)
		return
	}
	if req.Plan.Raw.IsNull() {
		resp.Diagnostics.AddWarning("Domain report history",
			"The domain is soft-deleted and can be restored in DMARC Report. Its report history is deleted permanently "+
				"once the same address is added again or the plan's purge of deleted domains runs.")
		return
	}
	var plan, state domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Re-creating the same address would permanently delete its report history, so these never force a replace.
	if !plan.ParkedDomain.IsUnknown() && !plan.ParkedDomain.Equal(state.ParkedDomain) {
		resp.Diagnostics.AddAttributeError(path.Root("parked_domain"), "parked_domain can't be changed from Terraform",
			"Changing it would delete and re-create "+state.Address.ValueString()+", which deletes its report history. "+
				"Change it in DMARC Report, then update the configuration to match.")
	}
	if !plan.AccountID.IsUnknown() && !plan.AccountID.Equal(state.AccountID) {
		// The same account written as a slug in one place and as an ID in another is no move:
		// let it through as an in-place update that only rewrites the value in state.
		if r.data != nil {
			same, err := r.data.sameAccount(ctx, plan.AccountID.ValueString(), state.AccountID.ValueString())
			if err != nil {
				resp.Diagnostics.AddAttributeError(path.Root("account_id"), "Error checking account_id", err.Error())
				return
			}
			if same {
				return
			}
		}
		resp.Diagnostics.AddAttributeError(path.Root("account_id"), "account_id can't be changed from Terraform",
			"Changing it would delete and re-create "+state.Address.ValueString()+", which deletes its report history. "+
				"To manage it through another account: add the domain to that account in DMARC Report, "+
				"run `terraform state rm` on this resource, then `terraform import` it as <new_account_id>/<domain id or slug>.")
	}
}

func (r *domainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	account, err := r.data.account(ctx, plan.AccountID.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("account_id"), "Missing account", err.Error())
		return
	}
	addr := plan.Address.ValueString()

	d, err := r.data.Client.CreateDomain(ctx, account, client.CreateDomainInput{
		Address: addr, RuaReport: plan.RuaReport.ValueBool(), RufReport: plan.RufReport.ValueBool(), ParkedDomain: plan.ParkedDomain.ValueBool(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error creating domain "+addr, err.Error())
		return
	}

	// Track the domain at once, without an error for later steps: an error would taint it, and the
	// next apply would delete and re-add the same address, which deletes its report history.
	// A later step that fails becomes a warning; the next refresh reads the real hosted DMARC
	// settings and the next plan applies them again in place.
	plan.AccountID = types.StringValue(account)
	plan.ID = types.StringValue(strconv.FormatInt(d.ID, 10))
	saved := plan
	setDomain(&saved, d)
	saved.HostedDmarc, saved.HostedDmarcPolicy = plan.HostedDmarc, plan.HostedDmarcPolicy
	saved.HostedDmarcRecord = types.StringNull()
	resp.Diagnostics.Append(resp.State.Set(ctx, &saved)...)
	retry := "The domain was created. The next plan shows the missing hosted DMARC settings as an in-place change."

	if plan.HostedDmarc.ValueBool() {
		on := true
		if err := r.data.Client.UpdateDomain(ctx, account, plan.ID.ValueString(), client.UpdateDomainInput{HostedDmarc: &on}); err != nil {
			resp.Diagnostics.AddWarning("Hosted DMARC not turned on for "+addr, err.Error()+"\n\n"+retry)
			return
		}
		if !plan.HostedDmarcPolicy.IsNull() {
			if err := r.publish(ctx, account, plan); err != nil {
				resp.Diagnostics.AddWarning("DMARC policy not published for "+addr, err.Error()+"\n\n"+retry)
				return
			}
		}
	}

	var readDiags diag.Diagnostics
	r.readInto(ctx, account, plan.ID.ValueString(), &plan, &readDiags)
	if readDiags.HasError() {
		resp.Diagnostics.AddWarning("Domain "+addr+" created but not read back", readDiags.Errors()[0].Detail())
		return
	}
	resp.Diagnostics.Append(readDiags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *domainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found := r.readInto(ctx, state.AccountID.ValueString(), state.ID.ValueString(), &state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *domainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	account, id, addr := state.AccountID.ValueString(), state.ID.ValueString(), state.Address.ValueString()
	// account_id keeps the configured form: ModifyPlan only lets a change through when it names the same account.
	plan.ID = state.ID

	err := r.update(ctx, account, id, plan, state)
	if err != nil {
		// The new policy may not be published. Start from the old one: a successful read of the
		// record below replaces it, and a read that can't see the record (403) keeps the old one,
		// so the next plan still shows the outstanding change.
		plan.HostedDmarcPolicy = state.HostedDmarcPolicy
	}
	// The record is computed; start from the last known one, which a read that can't see it (403) keeps.
	plan.HostedDmarcRecord = state.HostedDmarcRecord
	// Re-read even on error: an update can fail after the API saved part of it.
	var readDiags diag.Diagnostics
	found := r.readInto(ctx, account, id, &plan, &readDiags)
	resp.Diagnostics.Append(readDiags...)
	if err != nil {
		resp.Diagnostics.AddError("Error updating domain "+addr, err.Error())
	}
	switch {
	case readDiags.HasError():
		// What the API saved is unknown: keep the last known state, never unconfirmed planned values.
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	case !found:
		resp.Diagnostics.AddError("Domain "+addr+" disappeared during update", "")
		resp.State.RemoveResource(ctx)
	default:
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *domainResource) update(ctx context.Context, account, id string, plan, state domainModel) error {
	in := client.UpdateDomainInput{}
	if !plan.RuaReport.Equal(state.RuaReport) {
		in.RuaReport = plan.RuaReport.ValueBoolPointer()
	}
	if !plan.RufReport.Equal(state.RufReport) {
		in.RufReport = plan.RufReport.ValueBoolPointer()
	}
	hostedOn, hostedWasOn := plan.HostedDmarc.ValueBool(), state.HostedDmarc.ValueBool()
	if hostedOn && !hostedWasOn {
		in.HostedDmarc = plan.HostedDmarc.ValueBoolPointer()
	}
	if in != (client.UpdateDomainInput{}) {
		if err := r.data.Client.UpdateDomain(ctx, account, id, in); err != nil {
			return err
		}
	}
	if !hostedOn && hostedWasOn {
		return hostedOff(ctx, r.data.Client, account, id)
	}
	if !hostedOn {
		return nil
	}

	// A RUF change needs no publish: the API syncs its RUF address in the record itself.
	if !plan.HostedDmarcPolicy.IsNull() && !plan.HostedDmarcPolicy.Equal(state.HostedDmarcPolicy) {
		if err := r.publish(ctx, account, plan); err != nil {
			return fmt.Errorf("publishing the DMARC policy failed: %w", err)
		}
	}
	return nil
}

func (r *domainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	account, id, addr := state.AccountID.ValueString(), state.ID.ValueString(), state.Address.ValueString()
	if state.HostedDmarc.ValueBool() {
		if err := hostedOff(ctx, r.data.Client, account, id); err != nil && !client.IsDomainNotFound(err) {
			resp.Diagnostics.AddError("Error turning off hosted DMARC for "+addr, err.Error())
			return
		}
	}
	if err := r.data.Client.DeleteDomain(ctx, account, id); err != nil {
		resp.Diagnostics.AddError("Error deleting domain "+addr, err.Error())
	}
}

func (r *domainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	account, domain, ok := strings.Cut(req.ID, "/")
	if !ok || account == "" || domain == "" || strings.Contains(domain, "/") {
		resp.Diagnostics.AddError("Unexpected import ID",
			fmt.Sprintf("Expected <account_id>/<domain id or slug>, e.g. 184/example-com. Got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("account_id"), account)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), domain)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("hosted_dmarc_policy"), types.ObjectNull(policyAttrTypes))...)
}

// hostedOff turns hosted DMARC off, retrying while a previous hosted change is still processing.
func hostedOff(ctx context.Context, c *client.Client, account, id string) error {
	off := false
	deadline := time.Now().Add(inProgressTimeout)
	for {
		err := c.UpdateDomain(ctx, account, id, client.UpdateDomainInput{HostedDmarc: &off})
		if !client.IsInProgress(err) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(inProgressPoll):
		}
	}
}

// publish sends the configured hosted_dmarc_policy; the API adds its own RUA/RUF addresses.
func (r *domainResource) publish(ctx context.Context, account string, m domainModel) error {
	var pm policyModel
	if diags := m.HostedDmarcPolicy.As(ctx, &pm, objectAsOptions); diags.HasError() {
		return fmt.Errorf("reading hosted_dmarc_policy: %v", diags)
	}
	p := client.DmarcPolicy{P: pm.P.ValueString(), SP: pm.SP.ValueString(), Pct: pm.Pct.ValueInt64Pointer(),
		ADKIM: pm.ADKIM.ValueString(), ASPF: pm.ASPF.ValueString(), T: pm.T.ValueString(), NP: pm.NP.ValueString(),
		FO: strings.Join(setStrings(pm.FO), ":"), AdditionalRUA: setStrings(pm.RUA), AdditionalRUF: setStrings(pm.RUF)}
	if p.FO == "" && m.RufReport.ValueBool() {
		p.FO = "1" // fo not managed: as in the API's default record while forensic reports are on
	}
	return r.data.Client.PublishDmarcPolicy(ctx, account, m.ID.ValueString(), p)
}

// readInto refreshes m from the API. It returns false when the domain is gone.
func (r *domainResource) readInto(ctx context.Context, account, id string, m *domainModel, diags *diag.Diagnostics) bool {
	d, err := r.data.Client.GetDomain(ctx, account, id)
	if client.IsDomainNotFound(err) {
		return false
	}
	if err != nil {
		diags.AddError("Error reading domain "+m.Address.ValueString(), err.Error())
		return true
	}
	setDomain(m, d)
	if m.AccountID.ValueString() == "" {
		m.AccountID = types.StringValue(account)
	}

	if !d.HostedDmarc {
		m.HostedDmarcPolicy = types.ObjectNull(policyAttrTypes)
		m.HostedDmarcRecord = types.StringNull()
		return true
	}
	// Only compare the record when Terraform manages the policy; otherwise any record is fine.
	// Its RUF address needs no check: the API keeps it in step with ruf_report itself.
	if m.HostedDmarcPolicy.IsNull() || m.HostedDmarcPolicy.IsUnknown() {
		m.HostedDmarcRecord = types.StringNull()
		return true
	}
	if m.HostedDmarcRecord.IsUnknown() {
		m.HostedDmarcRecord = types.StringNull() // kept null if the record can't be read below
	}
	record, err := r.data.Client.GetHostedDmarcConfig(ctx, account, m.ID.ValueString())
	switch {
	case client.IsForbidden(err):
		// The plan lost hosted services: keep the policy from state, so refresh, plan and destroy still work.
		diags.AddWarning("Hosted DMARC record of "+d.Address+" not checked",
			"The account's plan no longer allows reading hosted services, so changes to the record made outside Terraform are not detected.")
	case err != nil:
		diags.AddError("Error reading the hosted DMARC record of "+d.Address, err.Error())
	default:
		m.HostedDmarcPolicy = policyFromRecord(ctx, record, m.HostedDmarcPolicy)
		m.HostedDmarcRecord = types.StringValue(record)
	}
	return true
}

func setDomain(m *domainModel, d *client.Domain) {
	m.ID = types.StringValue(strconv.FormatInt(d.ID, 10))
	m.Address = types.StringValue(d.Address)
	m.Slug = types.StringValue(d.Slug)
	m.RuaReport = types.BoolValue(d.RuaReport)
	m.RufReport = types.BoolValue(d.RufReport)
	m.ParkedDomain = types.BoolValue(d.ParkedDomain)
	m.HostedDmarc = types.BoolValue(d.HostedDmarc)
	m.DmarcStatus = types.StringValue(d.DmarcStatus)
	m.MtaStsReport = types.BoolValue(d.MtaStsReport)
	host, value, status := "", "", ""
	if d.HostedServices != nil && d.HostedServices.Dmarc != nil {
		host, value, status = d.HostedServices.Dmarc.CnameRecord.Host, d.HostedServices.Dmarc.CnameRecord.Value, d.HostedServices.Dmarc.CnameStatus
	}
	m.HostedDmarcCnameHost = types.StringValue(host)
	m.HostedDmarcCnameValue = types.StringValue(value)
	m.HostedDmarcCnameStatus = types.StringValue(status)
}

// recordTags splits a DMARC record into lower-case tag names and their values.
func recordTags(record string) map[string]string {
	tags := map[string]string{}
	for _, part := range strings.Split(record, ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok {
			tags[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return tags
}

// policyFromRecord parses the tags Terraform manages out of a DMARC record. prior is the policy
// in plan or state: fo is read back only when it is set there, because the API adds a default fo
// that configurations without fo don't manage.
func policyFromRecord(ctx context.Context, record string, prior types.Object) types.Object {
	tags := recordTags(record)
	str := func(k string) types.String {
		if v, ok := tags[k]; ok {
			return types.StringValue(v)
		}
		return types.StringNull()
	}
	pct := types.Int64Null()
	if n, err := strconv.ParseInt(tags["pct"], 10, 64); err == nil {
		pct = types.Int64Value(n)
	}
	fo := types.SetNull(types.StringType)
	var pm policyModel
	if !prior.IsNull() && !prior.IsUnknown() && !prior.As(ctx, &pm, objectAsOptions).HasError() && !pm.FO.IsNull() {
		fo = stringSetValue(strings.Split(tags["fo"], ":"))
	}
	obj, _ := types.ObjectValue(policyAttrTypes, map[string]attr.Value{
		"p": str("p"), "sp": str("sp"), "pct": pct, "adkim": str("adkim"), "aspf": str("aspf"),
		"fo": fo, "t": str("t"), "np": str("np"),
		"additional_rua_emails": stringSetValue(additionalAddresses(tags["rua"])),
		"additional_ruf_emails": stringSetValue(additionalAddresses(tags["ruf"])),
	})
	return obj
}

// additionalAddresses returns the plain addresses of a rua/ruf value, without DMARC Report's own.
func additionalAddresses(uris string) []string {
	var out []string
	for _, u := range strings.Split(uris, ",") {
		u = strings.TrimSpace(u)
		if len(u) >= 7 && strings.EqualFold(u[:7], "mailto:") {
			u = u[7:]
		}
		u, _, _ = strings.Cut(u, "!") // size limit, e.g. !10m
		_, host, ok := strings.Cut(u, "@")
		host = strings.ToLower(host)
		if !ok || host == "dmarcinput.com" || strings.HasSuffix(host, ".dmarcinput.com") {
			continue
		}
		out = append(out, u)
	}
	return out
}

// stringSetValue builds a set from the non-empty values; null when there are none.
func stringSetValue(values []string) types.Set {
	var elems []attr.Value
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			elems = append(elems, types.StringValue(v))
		}
	}
	if len(elems) == 0 {
		return types.SetNull(types.StringType)
	}
	set, _ := types.SetValue(types.StringType, elems)
	return set
}

// setStrings returns a set's values sorted, so the record is stable.
func setStrings(s types.Set) []string {
	var out []string
	for _, e := range s.Elements() {
		if v, ok := e.(types.String); ok {
			out = append(out, v.ValueString())
		}
	}
	sort.Strings(out)
	return out
}
