package provider

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/duocircle/terraform-provider-dmarcreport/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The hosted DMARC policy uses readable names; this file maps them to DMARC tags (RFC 9989)
// for the API, back from the published record, and from the v0 state that used the tags.

var stringSet = types.SetType{ElemType: types.StringType}

var policyAttrTypes = map[string]attr.Type{
	"policy": types.StringType, "subdomain_policy": types.StringType, "nonexistent_subdomain_policy": types.StringType,
	"policy_percentage": types.Int64Type, "test_mode": types.BoolType, "public_suffix_domain": types.BoolType,
	"dkim_alignment": types.StringType, "spf_alignment": types.StringType, "forensic_report_options": stringSet,
	"additional_aggregate_report_emails": stringSet, "additional_forensic_report_emails": stringSet,
}

type policyModel struct {
	Policy                     types.String `tfsdk:"policy"`
	SubdomainPolicy            types.String `tfsdk:"subdomain_policy"`
	NonexistentSubdomainPolicy types.String `tfsdk:"nonexistent_subdomain_policy"`
	PolicyPercentage           types.Int64  `tfsdk:"policy_percentage"`
	TestMode                   types.Bool   `tfsdk:"test_mode"`
	PublicSuffixDomain         types.Bool   `tfsdk:"public_suffix_domain"`
	DKIMAlignment              types.String `tfsdk:"dkim_alignment"`
	SPFAlignment               types.String `tfsdk:"spf_alignment"`
	ForensicReportOptions      types.Set    `tfsdk:"forensic_report_options"`
	AdditionalAggregateEmails  types.Set    `tfsdk:"additional_aggregate_report_emails"`
	AdditionalForensicEmails   types.Set    `tfsdk:"additional_forensic_report_emails"`
}

var policies = []string{"none", "quarantine", "reject"}

// Attribute value -> DMARC tag value.
var (
	yesNo         = map[bool]string{true: "y", false: "n"}
	alignmentTags = map[string]string{"relaxed": "r", "strict": "s"}
	forensicTags  = map[string]string{"all_fail": "0", "any_fail": "1", "dkim_fail": "d", "spf_fail": "s"}
)

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// fromTag returns the attribute value for a tag value, or "" when it has none.
func fromTag(m map[string]string, tag string) string {
	for k, v := range m {
		if v == tag {
			return k
		}
	}
	return ""
}

func policySchema() schema.Attribute {
	emails := []validator.Set{setvalidator.SizeAtLeast(1),
		setvalidator.ValueStringsAre(stringvalidator.RegexMatches(emailRe, "must be a plain email address, without mailto:"))}
	external := "Reports for another domain are only sent when that domain authorizes them (DMARC external destination verification)."
	return schema.SingleNestedAttribute{
		MarkdownDescription: "Settings of the hosted DMARC record. DMARC Report adds its own report addresses. Without this block the DMARC Report default record is used. Removing the block leaves the published record as it is. Requires `hosted_dmarc = true`.",
		Optional:            true,
		Attributes: map[string]schema.Attribute{
			"policy": schema.StringAttribute{
				MarkdownDescription: "What receivers do with mail that fails DMARC (`p`): `none`, `quarantine` or `reject`. Parked domains need `reject`.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(policies...)},
			},
			"subdomain_policy": schema.StringAttribute{
				MarkdownDescription: "Policy for subdomains (`sp`): `none`, `quarantine` or `reject`. Parked domains need `reject`.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf(policies...)},
			},
			"nonexistent_subdomain_policy": schema.StringAttribute{
				MarkdownDescription: "Policy for subdomains that don't exist in DNS (`np`, RFC 9989): `none`, `quarantine` or `reject`.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf(policies...)},
			},
			"policy_percentage": schema.Int64Attribute{
				MarkdownDescription: "Percentage of failing mail the policy applies to (`pct`), 0–100. RFC 9989 removed this tag; `test_mode` replaces part of it.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.Between(0, 100)},
			},
			"test_mode": schema.BoolAttribute{
				MarkdownDescription: "Test mode (`t`, RFC 9989): `true` asks receivers to report without applying the policy, `false` applies it.",
				Optional:            true,
			},
			"public_suffix_domain": schema.BoolAttribute{
				MarkdownDescription: "Public suffix domain (`psd`, RFC 9989): `true` publishes `psd=y`, `false` publishes `psd=n`; when not set, the tag is left out, which receivers read as unknown (`psd=u`). " +
					"Set `true` only for a public suffix operated by a registry, such as a TLD; on an ordinary domain it can break DKIM and SPF alignment.",
				Optional: true,
			},
			"dkim_alignment": schema.StringAttribute{
				MarkdownDescription: "DKIM alignment (`adkim`): `relaxed` or `strict`.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf(keys(alignmentTags)...)},
			},
			"spf_alignment": schema.StringAttribute{
				MarkdownDescription: "SPF alignment (`aspf`): `relaxed` or `strict`.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf(keys(alignmentTags)...)},
			},
			"forensic_report_options": schema.SetAttribute{
				MarkdownDescription: "When to send forensic reports (`fo`), any of `all_fail` (DKIM and SPF both fail), `any_fail` (either fails), `dkim_fail`, `spf_fail`. " +
					"Needs a forensic report address: `ruf_report = true` or `additional_forensic_report_emails`. " +
					"When not set, DMARC Report uses `any_fail` while forensic reports are on, and the provider doesn't track it.",
				ElementType: types.StringType,
				Optional:    true,
				Validators: []validator.Set{setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.OneOf(keys(forensicTags)...))},
			},
			"additional_aggregate_report_emails": schema.SetAttribute{
				MarkdownDescription: "Aggregate report addresses besides DMARC Report's own (`rua`), as plain email addresses (`dmarc@example.com`). " + external,
				ElementType:         types.StringType,
				Optional:            true,
				Validators:          emails,
			},
			"additional_forensic_report_emails": schema.SetAttribute{
				MarkdownDescription: "Forensic report addresses besides DMARC Report's own (`ruf`), as plain email addresses. " + external,
				ElementType:         types.StringType,
				Optional:            true,
				Validators:          emails,
			},
		},
	}
}

// dmarcPolicy maps the policy to the API's generate_dmarc_record parameters.
func (pm policyModel) dmarcPolicy(rufOn bool) client.DmarcPolicy {
	p := client.DmarcPolicy{
		P: pm.Policy.ValueString(), SP: pm.SubdomainPolicy.ValueString(), NP: pm.NonexistentSubdomainPolicy.ValueString(),
		Pct:   pm.PolicyPercentage.ValueInt64Pointer(),
		ADKIM: alignmentTags[pm.DKIMAlignment.ValueString()], ASPF: alignmentTags[pm.SPFAlignment.ValueString()],
		AdditionalRUA: setStrings(pm.AdditionalAggregateEmails), AdditionalRUF: setStrings(pm.AdditionalForensicEmails),
	}
	if !pm.TestMode.IsNull() {
		p.T = yesNo[pm.TestMode.ValueBool()]
	}
	if !pm.PublicSuffixDomain.IsNull() {
		p.PSD = yesNo[pm.PublicSuffixDomain.ValueBool()]
	}
	var fo []string
	for _, v := range setStrings(pm.ForensicReportOptions) {
		fo = append(fo, forensicTags[v])
	}
	sort.Strings(fo)
	p.FO = strings.Join(fo, ":")
	if p.FO == "" && rufOn {
		p.FO = "1" // not managed: as in the API's default record while forensic reports are on
	}
	return p
}

// policyFromRecord reads the policy back from a published DMARC record. prior is the policy in
// plan or state: forensic_report_options is read only when it is set there, because the API adds
// a default fo that configurations without it don't manage. Tag values with no mapping read as null.
func policyFromRecord(ctx context.Context, record string, prior types.Object) types.Object {
	tags := recordTags(record)
	str := func(k string) types.String {
		if v, ok := tags[k]; ok {
			return types.StringValue(v)
		}
		return types.StringNull()
	}
	word := func(m map[string]string, k string) types.String {
		if v := fromTag(m, tags[k]); v != "" {
			return types.StringValue(v)
		}
		return types.StringNull()
	}
	pct := types.Int64Null()
	if n, err := strconv.ParseInt(tags["pct"], 10, 64); err == nil {
		pct = types.Int64Value(n)
	}
	flag := func(k string) types.Bool { // y/n; u, absent or anything else reads as null
		if v, ok := map[string]bool{"y": true, "n": false}[tags[k]]; ok {
			return types.BoolValue(v)
		}
		return types.BoolNull()
	}
	fo := types.SetNull(types.StringType)
	var pm policyModel
	if !prior.IsNull() && !prior.IsUnknown() && !prior.As(ctx, &pm, objectAsOptions).HasError() && !pm.ForensicReportOptions.IsNull() {
		fo = forensicWords(tags["fo"])
	}
	obj, _ := types.ObjectValue(policyAttrTypes, map[string]attr.Value{
		"policy": str("p"), "subdomain_policy": str("sp"), "nonexistent_subdomain_policy": str("np"),
		"policy_percentage": pct, "test_mode": flag("t"), "public_suffix_domain": flag("psd"),
		"dkim_alignment": word(alignmentTags, "adkim"), "spf_alignment": word(alignmentTags, "aspf"),
		"forensic_report_options":            fo,
		"additional_aggregate_report_emails": stringSetValue(additionalAddresses(tags["rua"])),
		"additional_forensic_report_emails":  stringSetValue(additionalAddresses(tags["ruf"])),
	})
	return obj
}

// forensicWords maps an fo value such as "1:d" to its words; unknown codes are dropped.
func forensicWords(fo string) types.Set {
	var words []string
	for _, code := range strings.Split(fo, ":") {
		if w := fromTag(forensicTags, strings.TrimSpace(code)); w != "" {
			words = append(words, w)
		}
	}
	return stringSetValue(words)
}

// --- State version 0 (v0.1.x, v0.2.0): the policy used the DMARC tag names. ---

type policyV0Model struct {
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

func policySchemaV0() schema.Attribute {
	str := schema.StringAttribute{Optional: true}
	set := schema.SetAttribute{ElementType: types.StringType, Optional: true}
	return schema.SingleNestedAttribute{
		Optional: true,
		Attributes: map[string]schema.Attribute{
			"p": schema.StringAttribute{Required: true}, "sp": str, "pct": schema.Int64Attribute{Optional: true},
			"adkim": str, "aspf": str, "fo": set, "t": str, "np": str,
			"additional_rua_emails": set, "additional_ruf_emails": set,
		},
	}
}

func (r *domainResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	prior := domainSchema(policySchemaV0(), 0)
	return map[int64]resource.StateUpgrader{
		0: {
			PriorSchema: &prior,
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				var m domainModel
				resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
				if resp.Diagnostics.HasError() {
					return
				}
				policy := m.HostedDmarcPolicy
				m.HostedDmarcPolicy = types.ObjectNull(policyAttrTypes)
				if !policy.IsNull() && !policy.IsUnknown() {
					var old policyV0Model
					resp.Diagnostics.Append(policy.As(ctx, &old, objectAsOptions)...)
					m.HostedDmarcPolicy = old.upgrade()
				}
				if resp.Diagnostics.HasError() {
					return
				}
				resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
			},
		},
	}
}

// upgrade maps a v0 policy (DMARC tag names and values) to the readable one.
func (o policyV0Model) upgrade() types.Object {
	word := func(m map[string]string, v types.String) types.String {
		if w := fromTag(m, v.ValueString()); w != "" {
			return types.StringValue(w)
		}
		return types.StringNull()
	}
	test := types.BoolNull()
	if v, ok := map[string]bool{"y": true, "n": false}[o.T.ValueString()]; ok {
		test = types.BoolValue(v)
	}
	fo := types.SetNull(types.StringType)
	if !o.FO.IsNull() {
		fo = forensicWords(strings.Join(setStrings(o.FO), ":"))
	}
	obj, _ := types.ObjectValue(policyAttrTypes, map[string]attr.Value{
		"policy": o.P, "subdomain_policy": o.SP, "nonexistent_subdomain_policy": o.NP,
		"policy_percentage": o.Pct, "test_mode": test, "public_suffix_domain": types.BoolNull(),
		"dkim_alignment": word(alignmentTags, o.ADKIM), "spf_alignment": word(alignmentTags, o.ASPF),
		"forensic_report_options":            fo,
		"additional_aggregate_report_emails": o.RUA,
		"additional_forensic_report_emails":  o.RUF,
	})
	return obj
}
