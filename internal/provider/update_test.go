package provider

import (
	"context"
	"strconv"
	"testing"

	"github.com/duocircle/terraform-provider-dmarcreport/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Calls Update directly: an acceptance test can't see the state an apply saved, because the
// next step refreshes it first.
func TestUpdate_keepsPriorStateWhenRereadFails(t *testing.T) {
	ctx := context.Background()
	f := newFakeAPI(t)
	c := client.New(f.srv.URL, "fake-token", "test")
	d, err := c.CreateDomain(ctx, "1", client.CreateDomainInput{Address: "reread.example.com", RuaReport: true})
	if err != nil {
		t.Fatal(err)
	}
	r := &domainResource{data: &providerData{Client: c, AccountID: "1"}}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)

	prior := domainModel{
		ID: types.StringValue(strconv.FormatInt(d.ID, 10)), AccountID: types.StringValue("1"),
		Address: types.StringValue(d.Address), RuaReport: types.BoolValue(true), RufReport: types.BoolValue(false),
		ParkedDomain: types.BoolValue(false), HostedDmarc: types.BoolValue(false),
		HostedDmarcPolicy: types.ObjectNull(policyAttrTypes), Slug: types.StringValue(d.Slug),
		DmarcStatus: types.StringValue("dmarc_inactive"), MtaStsReport: types.BoolValue(false),
		HostedDmarcCnameHost: types.StringValue(""), HostedDmarcCnameValue: types.StringValue(""),
		HostedDmarcCnameStatus: types.StringValue(""),
		DmarcRecord:            types.StringNull(), DmarcRecordErrors: types.ListNull(types.StringType),
	}
	planned := prior
	planned.RufReport = types.BoolValue(true)
	planned.DmarcStatus = types.StringUnknown()

	state := tfsdk.State{Schema: sr.Schema}
	plan := tfsdk.Plan{Schema: sr.Schema}
	if diags := append(state.Set(ctx, &prior), plan.Set(ctx, &planned)...); diags.HasError() {
		t.Fatal(diags)
	}
	// Like the framework: the response state starts as the plan.
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: sr.Schema, Raw: plan.Raw.Copy()}}

	f.failGetsAfterPut = true // the PUT succeeds, the re-read fails
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, &resp)

	if !resp.Diagnostics.HasError() {
		t.Fatal("want an error when the re-read fails")
	}
	var got domainModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.RufReport.ValueBool() || got.DmarcStatus.IsUnknown() {
		t.Fatalf("saved unconfirmed planned values: ruf_report=%v dmarc_status=%v", got.RufReport, got.DmarcStatus)
	}
}
