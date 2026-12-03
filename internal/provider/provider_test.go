package provider

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/duocircle/terraform-provider-dmarcreport/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"dmarcreport": providerserver.NewProtocol6WithError(New("test")()),
}

// testEnv is the API a test runs against: the in-memory fake by default, or the
// real API when DMARCREPORT_API_URL is set. Tests never run against production.
type testEnv struct {
	fake           *fakeAPI
	providerConfig string
	client         *client.Client
	account        string
}

func (e testEnv) real() bool { return e.fake == nil }

func newTestEnv(t *testing.T) testEnv {
	t.Helper()
	if url := os.Getenv("DMARCREPORT_API_URL"); url != "" {
		if isProduction(url) {
			t.Fatalf("refusing to run tests against production (%s)", url)
		}
		c, account, err := realAPI(url)
		if err != nil {
			t.Fatal(err)
		}
		return testEnv{providerConfig: `provider "dmarcreport" {}`, client: c, account: account}
	}
	f := newFakeAPI(t)
	return testEnv{
		fake: f,
		providerConfig: fmt.Sprintf(`provider "dmarcreport" {
  base_url   = %q
  token      = "fake-token"
  account_id = "1"
}`, f.srv.URL),
		client:  client.New(f.srv.URL, "fake-token", "test"),
		account: "1",
	}
}

// run uses resource.Test against a real API (needs TF_ACC=1) and resource.UnitTest against the fake.
func (e testEnv) run(t *testing.T, tc resource.TestCase) {
	t.Helper()
	tc.ProtoV6ProviderFactories = factories
	if e.real() {
		resource.Test(t, tc)
		return
	}
	resource.UnitTest(t, tc)
}

// realAPI returns a client for a real API and the test account. DMARCREPORT_ACCOUNT_ID is
// optional: a token that can use one account gets it the same way the provider does.
func realAPI(url string) (*client.Client, string, error) {
	key := os.Getenv("DMARCREPORT_API_KEY")
	if key == "" {
		return nil, "", fmt.Errorf("DMARCREPORT_API_KEY must be set when DMARCREPORT_API_URL is set")
	}
	c := client.New(url, key, "test")
	account, err := (&providerData{Client: c, AccountID: os.Getenv("DMARCREPORT_ACCOUNT_ID")}).account(context.Background(), "")
	return c, account, err
}

// isProduction guards tests and the sweeper: DMARCREPORT_API_URL may point at production in a
// developer's shell.
func isProduction(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	// The trailing dot of a fully qualified name is the same host.
	return err != nil || strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "api.dmarcreport.com")
}

func TestIsProduction(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://api.dmarcreport.com": true, "https://API.dmarcreport.com/": true, "https://api.dmarcreport.com:443": true, "https://api.dmarcreport.com.": true,
		"http://api.dmarcreport.com": true, "https://api.example.test": false,
	} {
		if got := isProduction(raw); got != want {
			t.Errorf("isProduction(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestDomain_hostedServicesForbiddenKeepsRefreshWorking(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	addr := testAddress()
	cfg := domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"quarantine\" }")
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				// After a downgrade, hosted_services answers 403: plan must still work, with no changes.
				PreConfig: func() { e.fake.noHostedPlan = true },
				Config:    cfg,
				PlanOnly:  true,
			},
		},
	})
}

func testAddress() string {
	return "tfacc-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum) + ".example.com" // RFC 2606 reserved name: never someone else's domain
}

func (e testEnv) checkDestroy(s *terraform.State) error {
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "dmarcreport_domain" {
			continue
		}
		_, err := e.client.GetDomain(context.Background(), rs.Primary.Attributes["account_id"], rs.Primary.ID)
		if err == nil {
			return fmt.Errorf("domain %s still exists", rs.Primary.ID)
		}
		if !client.IsDomainNotFound(err) {
			return err
		}
	}
	return nil
}

func domainConfig(e testEnv, addr, body string) string {
	return e.providerConfig + fmt.Sprintf(`
resource "dmarcreport_domain" "test" {
  address = %q
%s
}`, addr, body)
}

func TestDomain_basic(t *testing.T) {
	e := newTestEnv(t)
	addr := testAddress()
	res := "dmarcreport_domain.test"
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = false"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(res, tfjsonpath.New("id"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue(res, tfjsonpath.New("slug"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue(res, tfjsonpath.New("account_id"), knownvalue.StringExact(e.account)),
					statecheck.ExpectKnownValue(res, tfjsonpath.New("parked_domain"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(res, tfjsonpath.New("hosted_dmarc"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(res, tfjsonpath.New("hosted_dmarc_cname_host"), knownvalue.StringExact("")),
				},
			},
			{
				Config: domainConfig(e, addr, `rua_report   = true
ruf_report   = true
hosted_dmarc = true
hosted_dmarc_policy = {
  policy   = "quarantine"
  policy_percentage = 50
}`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(res, tfjsonpath.New("hosted_dmarc"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(res, tfjsonpath.New("hosted_dmarc_cname_host"), knownvalue.StringExact("_dmarc."+addr)),
					statecheck.ExpectKnownValue(res, tfjsonpath.New("hosted_dmarc_cname_value"), knownvalue.StringRegexp(regexp.MustCompile(`.+`))),
					statecheck.ExpectKnownValue(res, tfjsonpath.New("hosted_dmarc_policy").AtMapKey("policy"), knownvalue.StringExact("quarantine")),
					statecheck.ExpectKnownValue(res, tfjsonpath.New("hosted_dmarc_policy").AtMapKey("policy_percentage"), knownvalue.Int64Exact(50)),
				},
				Check: e.checkRecord(addr, "ruf=mailto:", true),
			},
			{
				// A RUF change re-publishes the record without our RUF address.
				Config: domainConfig(e, addr, `rua_report   = true
ruf_report   = false
hosted_dmarc = true
hosted_dmarc_policy = {
  policy   = "quarantine"
  policy_percentage = 50
}`),
				Check: e.checkRecord(addr, "ruf=mailto:", false),
			},
			{
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = false"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(res, tfjsonpath.New("hosted_dmarc"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(res, tfjsonpath.New("hosted_dmarc_cname_host"), knownvalue.StringExact("")),
				},
			},
			{
				ResourceName:      res,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					a := s.RootModule().Resources[res].Primary.Attributes
					return a["account_id"] + "/" + a["slug"], nil
				},
			},
		},
	})
}

// checkRecord asserts whether the published record contains part (fake API only).
func (e testEnv) checkRecord(addr, part string, want bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if e.real() {
			return nil
		}
		d := e.fake.byAddress(addr)
		if d == nil {
			return fmt.Errorf("%s not found", addr)
		}
		if strings.Contains(d.record, part) != want {
			return fmt.Errorf("record %q: contains %q = %v, want %v", d.record, part, !want, want)
		}
		return nil
	}
}

func TestDomain_disappears(t *testing.T) {
	e := newTestEnv(t)
	addr := testAddress()
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{{
			Config: domainConfig(e, addr, "rua_report = true\nruf_report = true"),
			Check: func(s *terraform.State) error {
				rs := s.RootModule().Resources["dmarcreport_domain.test"]
				return e.client.DeleteDomain(context.Background(), rs.Primary.Attributes["account_id"], rs.Primary.ID)
			},
			ExpectNonEmptyPlan: true,
		}},
	})
}

func TestDomain_destroyWithHostedDmarc(t *testing.T) {
	e := newTestEnv(t)
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{{
			// Destroy at the end of the test must turn hosted DMARC off first.
			Config: domainConfig(e, testAddress(), "rua_report = true\nruf_report = true\nhosted_dmarc = true"),
		}},
	})
}

func TestDomain_failureAfterCreateIsTracked(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	e.fake.failHostedOn = true
	addr := testAddress()
	cfg := domainConfig(e, addr, "rua_report = true\nruf_report = true\nhosted_dmarc = true")
	var firstID string
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{
				// Turning hosted DMARC on fails after the domain exists: a warning, not a taint.
				Config:             cfg,
				ExpectNonEmptyPlan: true,
				Check: func(s *terraform.State) error {
					firstID = s.RootModule().Resources["dmarcreport_domain.test"].Primary.ID
					return nil
				},
			},
			{
				// The next apply turns hosted DMARC on in place: same domain, report history kept.
				PreConfig: func() { e.fake.failHostedOn = false },
				Config:    cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("dmarcreport_domain.test", plancheck.ResourceActionUpdate),
				}},
				Check: func(s *terraform.State) error {
					rs := s.RootModule().Resources["dmarcreport_domain.test"].Primary
					if rs.ID != firstID {
						return fmt.Errorf("domain was re-created: id %s, want %s", rs.ID, firstID)
					}
					if rs.Attributes["hosted_dmarc"] != "true" {
						return fmt.Errorf("hosted_dmarc = %s, want true", rs.Attributes["hosted_dmarc"])
					}
					return nil
				},
			},
		},
	})
}

func TestDomain_rufChangeKeepsLivePolicy(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	addr := testAddress()
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{Config: domainConfig(e, addr, "rua_report = true\nruf_report = true\nhosted_dmarc = true")},
			{
				// Policy tightened in DMARC Report. Turning RUF off only drops our RUF address (and fo,
				// as no RUF address is left): the API syncs the record, the rest of it stays.
				PreConfig: func() {
					d := e.fake.byAddress(addr)
					e.fake.mu.Lock()
					d.record = "v=DMARC1; p=reject; rua=mailto:" + d.Slug + ".a@dmarcinput.com,mailto:soc@vendor.example; ruf=mailto:" +
						d.Slug + ".f@dmarcinput.com; sp=quarantine; pct=40; np=reject; fo=d:s"
					e.fake.mu.Unlock()
				},
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true"),
				Check: resource.ComposeTestCheckFunc(
					e.checkRecord(addr, "p=reject", true), e.checkRecord(addr, "sp=quarantine", true),
					e.checkRecord(addr, "pct=40", true), e.checkRecord(addr, "np=reject", true),
					e.checkRecord(addr, "mailto:soc@vendor.example", true),
					e.checkRecord(addr, "ruf=mailto:", false), e.checkRecord(addr, "fo=", false)),
			},
		},
	})
}

func TestDomain_policyDriftRevertsToConfig(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	addr := testAddress()
	cfg := domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"quarantine\" }")
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig: func() {
					d := e.fake.byAddress(addr)
					e.fake.mu.Lock()
					d.record = "v=DMARC1; p=none; rua=mailto:" + d.Slug + ".a@dmarcinput.com"
					e.fake.mu.Unlock()
				},
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("dmarcreport_domain.test", plancheck.ResourceActionUpdate),
				}},
				Check: e.checkRecord(addr, "p=quarantine", true),
			},
		},
	})
}

func TestDomain_hostedOffRetriesWhileInProgress(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	poll := inProgressPoll
	inProgressPoll = 10 * time.Millisecond
	t.Cleanup(func() { inProgressPoll = poll })
	addr := testAddress()
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{Config: domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true")},
			{
				PreConfig: func() { e.fake.inProgress = 2 },
				Config:    domainConfig(e, addr, "rua_report = true\nruf_report = false"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("dmarcreport_domain.test", tfjsonpath.New("hosted_dmarc"), knownvalue.Bool(false)),
				},
			},
		},
	})
}

func TestDomain_failedUpdateRereadsState(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	addr := testAddress()
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{Config: domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true")},
			{
				// rua_report=false is saved, then turning hosted DMARC off fails (the API's partial-save 503).
				PreConfig:   func() { e.fake.failHostedOff = true },
				Config:      domainConfig(e, addr, "rua_report = false\nruf_report = false"),
				ExpectError: regexp.MustCompile(`Error updating domain`),
			},
			{
				// State was re-read: rua_report=false is applied and hosted DMARC is still on.
				PreConfig: func() { e.fake.failHostedOff = false },
				Config:    domainConfig(e, addr, "rua_report = false\nruf_report = false\nhosted_dmarc = true"),
				PlanOnly:  true,
			},
		},
	})
}

func TestDomain_failedPublishWithForbiddenReadKeepsChangeVisible(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	addr := testAddress()
	want := domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"reject\" }")
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{Config: domainConfig(e, addr, "rua_report = true\nruf_report = false\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"quarantine\" }")},
			{
				// Publishing the new policy fails, and the record can't be read back (403 after a downgrade).
				PreConfig:   func() { e.fake.noHostedPlan, e.fake.failPublish = true, true },
				Config:      want,
				ExpectError: regexp.MustCompile(`publishing the DMARC policy failed`),
			},
			{
				// State kept the old policy, so the change is still planned even though the record can't be read.
				PreConfig:          func() { e.fake.failPublish = false },
				Config:             want,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				PreConfig: func() { e.fake.noHostedPlan = false },
				Config:    want,
				Check:     e.checkRecord(addr, "p=reject", true),
			},
		},
	})
}

func TestDomain_accountSlugOrIDIsSameAccount(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	addr := testAddress()
	res := "dmarcreport_domain.test"
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{Config: domainConfig(e, addr, "rua_report = true\nruf_report = false\naccount_id = \"1\"")},
			{
				// Account 1 written as its slug: an in-place update of the value, not an error or a move.
				Config: domainConfig(e, addr, "rua_report = true\nruf_report = false\naccount_id = \"default-abc\""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(res, tfjsonpath.New("account_id"), knownvalue.StringExact("default-abc")),
				},
			},
		},
	})
}

func TestDomain_noReplaceOfSameAddress(t *testing.T) {
	e := newTestEnv(t)
	addr := testAddress()
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{
			{Config: domainConfig(e, addr, "rua_report = true\nruf_report = false")},
			{
				Config:      domainConfig(e, addr, "rua_report = true\nruf_report = false\nparked_domain = true"),
				ExpectError: regexp.MustCompile(`parked_domain can't be changed from Terraform`),
			},
			{
				Config:      domainConfig(e, addr, "rua_report = true\nruf_report = false\naccount_id = \"999\""),
				ExpectError: regexp.MustCompile(`account_id can't be changed from Terraform`),
			},
		},
	})
}

func TestDomain_validation(t *testing.T) {
	e := newTestEnv(t)
	for name, tc := range map[string]struct{ addr, body, err string }{
		"www":            {"www.example.com", "rua_report = true\nruf_report = true", `Use "example.com"`},
		"uppercase":      {"Example.com", "rua_report = true\nruf_report = true", `lowercase domain name`},
		"scheme":         {"https://example.com", "rua_report = true\nruf_report = true", `lowercase domain name`},
		"policyNoHosted": {"example.com", "rua_report = true\nruf_report = true\nhosted_dmarc_policy = { policy = \"none\" }", `needs hosted_dmarc`},
		"parkedWeak": {"example.com", "rua_report = true\nruf_report = false\nparked_domain = true\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"none\" }",
			`Parked domains need policy = reject`},
		"foWithoutRuf": {"example.com", "rua_report = true\nruf_report = false\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"none\"\n forensic_report_options = [\"any_fail\"] }",
			`forensic_report_options needs a forensic report`},
		"foInvalid": {"example.com", "rua_report = true\nruf_report = true\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"none\"\n forensic_report_options = [\"2\"] }",
			`value must\s+be\s+one\s+of`},
		"emailMailto": {"example.com", "rua_report = true\nruf_report = true\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"none\"\n additional_aggregate_report_emails = [\"mailto:a@example.com\"] }",
			`plain email address`},
		"emptySet": {"example.com", "rua_report = true\nruf_report = true\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"none\"\n additional_forensic_report_emails = [] }",
			`must\s+contain\s+at\s+least`},
		"oldTagName": {"example.com", "rua_report = true\nruf_report = true\nhosted_dmarc = true\nhosted_dmarc_policy = { p = \"none\" }",
			`attribute "policy"\s+is\s+required`},
		"alignmentInvalid": {"example.com", "rua_report = true\nruf_report = true\nhosted_dmarc = true\nhosted_dmarc_policy = { policy = \"none\"\n dkim_alignment = \"r\" }",
			`value must be one of`},
	} {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				Steps: []resource.TestStep{{
					Config: domainConfig(e, tc.addr, tc.body), PlanOnly: true, ExpectError: regexp.MustCompile(tc.err),
				}},
			})
		})
	}
}

func TestDomainsDataSource(t *testing.T) {
	e := newTestEnv(t)
	addr := testAddress()
	cfg := domainConfig(e, addr, "rua_report = true\nruf_report = false") + `
data "dmarcreport_domains" "all" {
  depends_on = [dmarcreport_domain.test]
}`
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{{
			Config: cfg,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.dmarcreport_domains.all", tfjsonpath.New("domains"),
					knownvalue.ListPartial(map[int]knownvalue.Check{0: knownvalue.NotNull()})),
			},
		}},
	})
}

func TestDomainsDataSource_emptyAccount(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("needs an empty account")
	}
	e.run(t, resource.TestCase{Steps: []resource.TestStep{{
		Config: e.providerConfig + "\ndata \"dmarcreport_domains\" \"all\" {}",
		ConfigStateChecks: []statecheck.StateCheck{
			statecheck.ExpectKnownValue("data.dmarcreport_domains.all", tfjsonpath.New("domains"), knownvalue.ListExact([]knownvalue.Check{})),
		},
	}}})
}

func TestProvider_missingToken(t *testing.T) {
	t.Setenv("DMARCREPORT_API_KEY", "")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config:      `provider "dmarcreport" {}` + "\ndata \"dmarcreport_domains\" \"all\" { account_id = \"1\" }",
			ExpectError: regexp.MustCompile(`DMARCREPORT_API_KEY`),
		}},
	})
}

func TestProvider_configBeatsEnv(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	t.Setenv("DMARCREPORT_API_KEY", "wrong-token")
	t.Setenv("DMARCREPORT_ACCOUNT_ID", "999")
	e.run(t, resource.TestCase{Steps: []resource.TestStep{{
		Config: e.providerConfig + "\ndata \"dmarcreport_domains\" \"all\" {}",
		ConfigStateChecks: []statecheck.StateCheck{
			statecheck.ExpectKnownValue("data.dmarcreport_domains.all", tfjsonpath.New("account_id"), knownvalue.StringExact("1")),
		},
	}}})
}

func TestProvider_envFallback(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	t.Setenv("DMARCREPORT_API_URL", e.fake.srv.URL)
	t.Setenv("DMARCREPORT_API_KEY", "fake-token")
	t.Setenv("DMARCREPORT_ACCOUNT_ID", "1")
	e.run(t, resource.TestCase{Steps: []resource.TestStep{{
		Config: `provider "dmarcreport" {}` + "\ndata \"dmarcreport_domains\" \"all\" {}",
	}}})
}

func TestProvider_rejectedToken(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	// That the token never appears in an error is tested in internal/client.
	cfg := strings.Replace(e.providerConfig, "fake-token", "wrong-token", 1) + "\ndata \"dmarcreport_domains\" \"all\" {}"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps:                    []resource.TestStep{{Config: cfg, ExpectError: regexp.MustCompile(`rejected the token`)}},
	})
}

func TestPolicyFromRecord(t *testing.T) {
	var p policyModel
	obj := policyFromRecord(context.Background(), "v=DMARC1; p=reject;pct=25 ; rua=mailto:x.a@dmarcinput.com; ADKIM=s; aspf=x; fo=1",
		types.ObjectNull(policyAttrTypes))
	if d := obj.As(context.Background(), &p, objectAsOptions); d.HasError() {
		t.Fatal(d)
	}
	if p.Policy.ValueString() != "reject" || p.PolicyPercentage.ValueInt64() != 25 || p.DKIMAlignment.ValueString() != "strict" ||
		!p.SubdomainPolicy.IsNull() || !p.SPFAlignment.IsNull() { // aspf=x has no mapping: null
		t.Fatalf("parsed %+v", p)
	}
	// Only our own RUA address, and forensic options not managed in the prior policy: both read back as null.
	if !p.AdditionalAggregateEmails.IsNull() || !p.AdditionalForensicEmails.IsNull() || !p.ForensicReportOptions.IsNull() ||
		!p.TestMode.IsNull() || !p.NonexistentSubdomainPolicy.IsNull() {
		t.Fatalf("parsed %+v", p)
	}
}

func TestPolicyFromRecordNewTags(t *testing.T) {
	ctx := context.Background()
	prior, _ := types.ObjectValue(policyAttrTypes, map[string]attr.Value{
		"policy": types.StringValue("none"), "subdomain_policy": types.StringNull(), "nonexistent_subdomain_policy": types.StringNull(),
		"policy_percentage": types.Int64Null(), "test_mode": types.BoolNull(), "public_suffix_domain": types.BoolNull(),
		"dkim_alignment": types.StringNull(), "spf_alignment": types.StringNull(),
		"forensic_report_options":            stringSetValue([]string{"any_fail"}),
		"additional_aggregate_report_emails": types.SetNull(types.StringType),
		"additional_forensic_report_emails":  types.SetNull(types.StringType),
	})
	record := "v=DMARC1; p=none; rua=mailto:abc.a@dev.dmarcinput.com,MAILTO:Dmarc@Example.com!10m, mailto:b@example.org; " +
		"ruf=mailto:abc.f@dmarcinput.com,mailto:f@example.com; t=y; np=reject; fo=d:1; psd=n"
	var p policyModel
	if d := policyFromRecord(ctx, record, prior).As(ctx, &p, objectAsOptions); d.HasError() {
		t.Fatal(d)
	}
	got := func(s types.Set) string { return strings.Join(setStrings(s), " ") }
	if got(p.AdditionalAggregateEmails) != "Dmarc@Example.com b@example.org" || got(p.AdditionalForensicEmails) != "f@example.com" ||
		got(p.ForensicReportOptions) != "any_fail dkim_fail" || !p.TestMode.ValueBool() || p.NonexistentSubdomainPolicy.ValueString() != "reject" ||
		p.PublicSuffixDomain.IsNull() || p.PublicSuffixDomain.ValueBool() {
		t.Fatalf("parsed %+v", p)
	}
	// psd: y reads as true; u (the UI's default) and anything else as null.
	for rec, want := range map[string]string{"psd=y": "true", "psd=u": "<null>", "psd=x": "<null>"} {
		if d := policyFromRecord(ctx, "v=DMARC1; p=none; "+rec, prior).As(ctx, &p, objectAsOptions); d.HasError() || p.PublicSuffixDomain.String() != want {
			t.Fatalf("%s: public_suffix_domain = %v, %v", rec, p.PublicSuffixDomain, d)
		}
	}
	// Forensic options managed but missing from the record (e.g. the API dropped them): null, so the plan shows them.
	if d := policyFromRecord(ctx, "v=DMARC1; p=none", prior).As(ctx, &p, objectAsOptions); d.HasError() || !p.ForensicReportOptions.IsNull() {
		t.Fatalf("forensic_report_options = %v, %v", p.ForensicReportOptions, d)
	}
}

func TestPolicyMapsToTags(t *testing.T) {
	pm := policyModel{
		Policy: types.StringValue("reject"), SubdomainPolicy: types.StringValue("quarantine"),
		NonexistentSubdomainPolicy: types.StringValue("reject"), PolicyPercentage: types.Int64Value(50),
		TestMode: types.BoolValue(false), PublicSuffixDomain: types.BoolValue(true), DKIMAlignment: types.StringValue("strict"), SPFAlignment: types.StringValue("relaxed"),
		ForensicReportOptions:     stringSetValue([]string{"spf_fail", "all_fail"}),
		AdditionalAggregateEmails: stringSetValue([]string{"a@example.com"}),
		AdditionalForensicEmails:  types.SetNull(types.StringType),
	}
	got := pm.dmarcPolicy(true)
	if got.P != "reject" || got.SP != "quarantine" || got.NP != "reject" || *got.Pct != 50 || got.T != "n" || got.PSD != "y" ||
		got.ADKIM != "s" || got.ASPF != "r" || got.FO != "0:s" || len(got.AdditionalRUA) != 1 || got.AdditionalRUF != nil {
		t.Fatalf("dmarcPolicy = %+v", got)
	}
	// Forensic options not set: the default fo=1 while forensic reports are on, nothing otherwise.
	pm.ForensicReportOptions, pm.TestMode, pm.PublicSuffixDomain = types.SetNull(types.StringType), types.BoolNull(), types.BoolNull()
	if got := pm.dmarcPolicy(true); got.FO != "1" || got.T != "" || got.PSD != "" {
		t.Fatalf("dmarcPolicy = %+v", got)
	}
	if got := pm.dmarcPolicy(false); got.FO != "" {
		t.Fatalf("dmarcPolicy = %+v", got)
	}
}

func TestPolicyV0Upgrade(t *testing.T) {
	old := policyV0Model{
		P: types.StringValue("reject"), SP: types.StringNull(), Pct: types.Int64Value(25),
		ADKIM: types.StringValue("r"), ASPF: types.StringValue("x"), T: types.StringValue("n"), NP: types.StringValue("none"),
		FO:  stringSetValue([]string{"d", "1"}),
		RUA: stringSetValue([]string{"a@example.com"}), RUF: types.SetNull(types.StringType),
	}
	var p policyModel
	if d := old.upgrade().As(context.Background(), &p, objectAsOptions); d.HasError() {
		t.Fatal(d)
	}
	if p.Policy.ValueString() != "reject" || !p.SubdomainPolicy.IsNull() || p.PolicyPercentage.ValueInt64() != 25 ||
		p.DKIMAlignment.ValueString() != "relaxed" || !p.SPFAlignment.IsNull() || p.TestMode.IsNull() || p.TestMode.ValueBool() ||
		p.NonexistentSubdomainPolicy.ValueString() != "none" || strings.Join(setStrings(p.ForensicReportOptions), " ") != "any_fail dkim_fail" ||
		strings.Join(setStrings(p.AdditionalAggregateEmails), " ") != "a@example.com" || !p.AdditionalForensicEmails.IsNull() ||
		!p.PublicSuffixDomain.IsNull() {
		t.Fatalf("upgraded %+v", p)
	}
}

// providerConfigWithoutAccount is the fake provider block with no account_id.
func (e testEnv) providerConfigWithoutAccount(t *testing.T) string {
	t.Helper()
	t.Setenv("DMARCREPORT_ACCOUNT_ID", "")
	return strings.Replace(e.providerConfig, "  account_id = \"1\"\n", "", 1)
}

func TestAccount_singleAccountIsDetected(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	cfg := e.providerConfigWithoutAccount(t) + fmt.Sprintf(`
resource "dmarcreport_domain" "test" {
  address    = %q
  rua_report = true
  ruf_report = false
}
data "dmarcreport_domains" "all" {
  depends_on = [dmarcreport_domain.test]
}`, testAddress())
	e.run(t, resource.TestCase{
		CheckDestroy: e.checkDestroy,
		Steps: []resource.TestStep{{
			Config: cfg,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				// Resolved at plan time, so the plan already shows the account.
				plancheck.ExpectKnownValue("dmarcreport_domain.test", tfjsonpath.New("account_id"), knownvalue.StringExact("1")),
			}},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("dmarcreport_domain.test", tfjsonpath.New("account_id"), knownvalue.StringExact("1")),
				statecheck.ExpectKnownValue("data.dmarcreport_domains.all", tfjsonpath.New("account_id"), knownvalue.StringExact("1")),
			},
		}},
	})
}

func TestAccount_severalAccountsNeedAccountID(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	e.fake.accounts = append(e.fake.accounts, map[string]any{"id": 2, "slug": "client-a", "title": "Client A"})
	noAccount := e.providerConfigWithoutAccount(t)
	e.run(t, resource.TestCase{Steps: []resource.TestStep{
		{
			Config:      noAccount + "\ndata \"dmarcreport_domains\" \"all\" {}",
			ExpectError: regexp.MustCompile(`can use 2 accounts(?s).*1 \(default-abc, "Default"\)(?s).*2 \(client-a, "Client A"\)`),
		},
		{
			Config:      noAccount + fmt.Sprintf("\nresource \"dmarcreport_domain\" \"test\" {\n  address = %q\n  rua_report = true\n  ruf_report = false\n}", testAddress()),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`can use 2 accounts`),
		},
	}})
}

func TestAccount_failedDiscoveryIsCachedPerRun(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	e.fake.accounts = append(e.fake.accounts, map[string]any{"id": 2, "slug": "client-a", "title": "Client A"})
	noAccount := e.providerConfigWithoutAccount(t)
	e.run(t, resource.TestCase{Steps: []resource.TestStep{
		{
			// Two data sources need the default account; the failing lookup must run once, not per data source.
			Config:      noAccount + "\ndata \"dmarcreport_domains\" \"a\" {}\ndata \"dmarcreport_domains\" \"b\" {}",
			ExpectError: regexp.MustCompile(`can use 2 accounts`),
		},
		{
			PreConfig: func() {
				if e.fake.accountsCalls != 1 {
					t.Errorf("GET /v2/accounts called %d times in one run, want 1", e.fake.accountsCalls)
				}
			},
			Config: e.providerConfig + "\ndata \"dmarcreport_domains\" \"a\" {}",
		},
	}})
}

func TestAccount_configuredAccountMakesNoExtraCall(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	e.fake.accounts = append(e.fake.accounts, map[string]any{"id": 2, "slug": "client-a", "title": "Client A"})
	cfg := e.providerConfigWithoutAccount(t) + "\ndata \"dmarcreport_domains\" \"all\" {\n  account_id = \"1\"\n}"
	e.run(t, resource.TestCase{Steps: []resource.TestStep{{
		Config: cfg,
		Check: func(*terraform.State) error {
			if e.fake.accountsCalls != 0 {
				return fmt.Errorf("GET /v2/accounts called %d times, want 0", e.fake.accountsCalls)
			}
			return nil
		},
	}}})
}

func TestAccount_noAccount(t *testing.T) {
	e := newTestEnv(t)
	if e.real() {
		t.Skip("fake API only")
	}
	e.fake.accounts = nil
	e.run(t, resource.TestCase{Steps: []resource.TestStep{{
		Config:      e.providerConfigWithoutAccount(t) + "\ndata \"dmarcreport_domains\" \"all\" {}",
		ExpectError: regexp.MustCompile(`no DMARC Report account`),
	}}})
}
