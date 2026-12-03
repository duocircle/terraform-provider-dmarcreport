package provider

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const tagsPolicy = `hosted_dmarc_policy = {
  policy                             = "none"
  forensic_report_options            = ["dkim_fail", "any_fail"]
  test_mode                          = true
  public_suffix_domain               = false
  nonexistent_subdomain_policy       = "reject"
  additional_aggregate_report_emails = ["dmarc@example.com"]
  additional_forensic_report_emails  = ["forensic@example.com"]
}`

func TestDomain_recordTags(t *testing.T) {
	e := newTestEnv(t)
	addr := testAddress()
	res := "dmarcreport_domain.test"
	record := tfjsonpath.New("hosted_dmarc_record")
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{
				// The step's own empty-plan check covers reading every tag back (fo in another order too).
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = true\nhosted_dmarc = true\n"+tagsPolicy),
				Check: resource.ComposeTestCheckFunc(
					e.checkRecord(addr, "fo=1:d", true),
					e.checkRecord(addr, "t=y", true),
					e.checkRecord(addr, "np=reject", true),
					e.checkRecord(addr, "psd=n", true),
					e.checkRecord(addr, "mailto:dmarc@example.com", true),
					e.checkRecord(addr, "mailto:forensic@example.com", true),
				),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(res, record, knownvalue.StringRegexp(
						regexp.MustCompile(`^v=DMARC1; p=none; rua=mailto:[^;]+,mailto:dmarc@example\.com; .*fo=1:d`))),
				},
			},
			{
				// ruf_report off and on again with the same policy: the API rewrites the record itself
				// (its own RUF address); every tag must survive, so the plans after apply stay empty.
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true\n"+tagsPolicy),
				Check: resource.ComposeTestCheckFunc(
					e.checkRecord(addr, "mailto:forensic@example.com", true),
					e.checkRecord(addr, "t=y", true),
					e.checkRecord(addr, "psd=n", true),
				),
			},
			{
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = true\nhosted_dmarc = true\n"+tagsPolicy),
			},
			{
				// Tags removed from the configuration are removed from the record; fo is no longer
				// managed, so the default fo the provider sends while ruf_report is on is not drift.
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = true\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"none\" }"),
				Check: resource.ComposeTestCheckFunc(
					e.checkRecord(addr, "t=y", false),
					e.checkRecord(addr, "psd=", false),
					e.checkRecord(addr, "dmarc@example.com", false),
					e.checkRecord(addr, "fo=1", true),
				),
			},
			{
				// Without a policy block the record isn't read, so the attribute is null.
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = true\nhosted_dmarc = true"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(res, record, knownvalue.Null()),
				},
			},
		},
	})
}

func TestDomain_recordTagDriftRevertsToConfig(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	addr := testAddress()
	cfg := domainConfig(e, addr, "rua_report = true\nruf_report = true\nhosted_dmarc = true\n"+tagsPolicy)
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig: func() {
					d := e.fake.byAddress(addr)
					e.fake.mu.Lock()
					d.record = strings.NewReplacer("t=y", "t=n", ",mailto:dmarc@example.com", "", "fo=1:d", "fo=1").Replace(d.record)
					e.fake.mu.Unlock()
				},
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("dmarcreport_domain.test", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeTestCheckFunc(
					e.checkRecord(addr, "t=y", true),
					e.checkRecord(addr, "mailto:dmarc@example.com", true),
					e.checkRecord(addr, "fo=1:d", true),
				),
			},
		},
	})
}

func TestDomain_recordTooLongKeepsOldPolicy(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	addr := testAddress()
	short := domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"none\" }")
	var many []string
	for _, n := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight"} {
		many = append(many, `"aggregate-reports-`+n+`@example.com"`)
	}
	long := domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true\n"+
		"hosted_dmarc_policy = {\n  policy = \"none\"\n  additional_aggregate_report_emails = ["+strings.Join(many, ", ")+"]\n}")
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{Config: short},
			{Config: long, ExpectError: regexp.MustCompile(`exceeds 255 character`)},
			// The failed publish left the old record and the old policy in state.
			{Config: short, PlanOnly: true},
		},
	})
}

// State written by published providers is read by this build: schema version 0 (DMARC tag names,
// configuration renamed) is upgraded, and v0.3.x state reads attributes added since as null.
// The first plan shows no changes.
func TestDomain_upgradeFromV0PlansNoChanges(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	base := "rua_report = true\nruf_report = true\nhosted_dmarc = true\n"
	for version, tc := range map[string]struct{ old, renamed string }{
		"0.1.0": {
			old:     `hosted_dmarc_policy = { p = "quarantine", adkim = "s" }`,
			renamed: `hosted_dmarc_policy = { policy = "quarantine", dkim_alignment = "strict" }`,
		},
		"0.2.0": {
			old: `hosted_dmarc_policy = { p = "quarantine", adkim = "s", t = "y", np = "reject", fo = ["1", "d"],
  additional_rua_emails = ["dmarc@example.com"] }`,
			renamed: `hosted_dmarc_policy = { policy = "quarantine", dkim_alignment = "strict", test_mode = true,
  nonexistent_subdomain_policy = "reject", forensic_report_options = ["any_fail", "dkim_fail"],
  additional_aggregate_report_emails = ["dmarc@example.com"] }`,
		},
		"0.3.1": {
			old:     `hosted_dmarc_policy = { policy = "quarantine", dkim_alignment = "strict", test_mode = true }`,
			renamed: `hosted_dmarc_policy = { policy = "quarantine", dkim_alignment = "strict", test_mode = true }`,
		},
	} {
		t.Run(version, func(t *testing.T) {
			addr := testAddress()
			renamed := domainConfig(e, addr, base+tc.renamed)
			resource.UnitTest(t, resource.TestCase{
				CheckDestroy: e.checkDestroy,
				Steps: []resource.TestStep{
					{
						ExternalProviders: map[string]resource.ExternalProvider{
							"dmarcreport": {Source: "duocircle/dmarcreport", VersionConstraint: version},
						},
						Config: domainConfig(e, addr, base+tc.old),
					},
					{ProtoV6ProviderFactories: factories, Config: renamed, PlanOnly: true},
					{ProtoV6ProviderFactories: factories, Config: renamed},
				},
			})
		})
	}
}

func TestDomain_publicSuffixDomain(t *testing.T) {
	e := newTestEnv(t)
	addr := testAddress()
	cfg := func(psd string) string {
		return domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true\n"+
			"hosted_dmarc_policy = {\n  policy = \"none\"\n"+psd+"}")
	}
	steps := []resource.TestStep{
		{Config: cfg("  public_suffix_domain = false\n"), Check: e.checkRecord(addr, "psd=n", true)},
		{Config: cfg("  public_suffix_domain = true\n"), Check: e.checkRecord(addr, "psd=y", true)},
		{Config: cfg(""), Check: e.checkRecord(addr, "psd=", false)},
	}
	if !e.real() {
		setRecord := func(edit func(string) string) {
			d := e.fake.byAddress(addr)
			e.fake.mu.Lock()
			d.record = edit(d.record)
			e.fake.mu.Unlock()
		}
		steps = append(steps,
			// psd=u (the UI's default) with no attribute configured: nothing to change.
			resource.TestStep{
				PreConfig: func() { setRecord(func(r string) string { return r + "; psd=u" }) },
				Config:    cfg(""), PlanOnly: true,
			},
			// psd changed in the UI: the next apply restores the configured value.
			resource.TestStep{Config: cfg("  public_suffix_domain = false\n")},
			resource.TestStep{
				PreConfig: func() { setRecord(func(r string) string { return strings.Replace(r, "psd=n", "psd=y", 1) }) },
				Config:    cfg("  public_suffix_domain = false\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("dmarcreport_domain.test", plancheck.ResourceActionUpdate),
				}},
				Check: e.checkRecord(addr, "psd=n", true),
			},
		)
	}
	e.run(t, resource.TestCase{CheckDestroy: e.checkDestroy, Steps: steps})
}

// The record DMARC Report saw in DNS is read on every refresh; a change there is not a change to apply.
func TestDomain_dnsRecord(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	addr := testAddress()
	res := "dmarcreport_domain.test"
	rec, errs := tfjsonpath.New("dmarc_record"), tfjsonpath.New("dmarc_record_errors")
	cfg := domainConfig(e, addr, "rua_report = true\nruf_report = false") + `
data "dmarcreport_domains" "all" {
  depends_on = [dmarcreport_domain.test]
}`
	seen := "v=DMARC1; p=reject; rua=mailto:x.a@dmarcinput.com"
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(res, rec, knownvalue.Null()),
					statecheck.ExpectKnownValue(res, errs, knownvalue.Null()),
				},
			},
			{
				PreConfig: func() {
					d := e.fake.byAddress(addr)
					e.fake.mu.Lock()
					d.DNSRecord, d.DNSErrors = &seen, []string{"pct is deprecated"}
					e.fake.mu.Unlock()
				},
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(res, plancheck.ResourceActionNoop),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(res, rec, knownvalue.StringExact(seen)),
					statecheck.ExpectKnownValue(res, errs, knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("pct is deprecated")})),
					statecheck.ExpectKnownValue("data.dmarcreport_domains.all", tfjsonpath.New("domains"),
						knownvalue.ListPartial(map[int]knownvalue.Check{0: knownvalue.ObjectPartial(map[string]knownvalue.Check{
							"dmarc_record": knownvalue.StringExact(seen),
						})})),
				},
			},
		},
	})
}
