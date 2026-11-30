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
  p                     = "none"
  fo                    = ["d", "1"]
  t                     = "y"
  np                    = "reject"
  additional_rua_emails = ["dmarc@example.com"]
  additional_ruf_emails = ["forensic@example.com"]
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
				),
			},
			{
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = true\nhosted_dmarc = true\n"+tagsPolicy),
			},
			{
				// Tags removed from the configuration are removed from the record; fo is no longer
				// managed, so the default fo the provider sends while ruf_report is on is not drift.
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = true\nhosted_dmarc = true\nhosted_dmarc_policy = { p = \"none\" }"),
				Check: resource.ComposeTestCheckFunc(
					e.checkRecord(addr, "t=y", false),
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
	short := domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true\nhosted_dmarc_policy = { p = \"none\" }")
	var many []string
	for _, n := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight"} {
		many = append(many, `"aggregate-reports-`+n+`@example.com"`)
	}
	long := domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true\n"+
		"hosted_dmarc_policy = {\n  p = \"none\"\n  additional_rua_emails = ["+strings.Join(many, ", ")+"]\n}")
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

// A domain with a policy written by the published v0.1.0 provider plans no changes with this one:
// the new policy attributes read back as null and fo stays unmanaged.
func TestDomain_upgradeFromV010PlansNoChanges(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	addr := testAddress()
	cfg := domainConfig(e, addr, "rua_report = true\nruf_report = true\nhosted_dmarc = true\nhosted_dmarc_policy = { p = \"quarantine\"\n adkim = \"s\" }")
	resource.UnitTest(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{
				ExternalProviders: map[string]resource.ExternalProvider{
					"dmarcreport": {Source: "duocircle/dmarcreport", VersionConstraint: "0.1.0"},
				},
				Config: cfg,
			},
			{ProtoV6ProviderFactories: factories, Config: cfg, PlanOnly: true},
			{ProtoV6ProviderFactories: factories, Config: cfg},
		},
	})
}
