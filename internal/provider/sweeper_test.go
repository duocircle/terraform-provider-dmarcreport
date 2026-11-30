package provider

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/duocircle/terraform-provider-dmarcreport/internal/client"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestMain(m *testing.M) {
	resource.TestMain(m)
}

// The sweeper deletes tfacc-* domains a failed test left in the test account:
//
//	DMARCREPORT_API_URL=... DMARCREPORT_API_KEY=... go test ./internal/provider -sweep=test
//
// DMARCREPORT_ACCOUNT_ID is needed only when the token can use more than one account.
func init() {
	resource.AddTestSweepers("dmarcreport_domain", &resource.Sweeper{
		Name: "dmarcreport_domain",
		F: func(_ string) error {
			url := os.Getenv("DMARCREPORT_API_URL")
			if url == "" {
				return fmt.Errorf("DMARCREPORT_API_URL must be set")
			}
			if isProduction(url) {
				return fmt.Errorf("refusing to sweep production (%s)", url)
			}
			c, account, err := realAPI(url)
			if err != nil {
				return err
			}
			ctx := context.Background()
			domains, err := c.ListDomains(ctx, account)
			if err != nil {
				return err
			}
			for _, d := range domains {
				// Only addresses testAddress makes: tfacc-<random>.example.com.
				if !strings.HasPrefix(d.Address, "tfacc-") || !strings.HasSuffix(d.Address, ".example.com") {
					continue
				}
				id := strconv.FormatInt(d.ID, 10)
				// The list doesn't include hosted_dmarc; read the domain.
				full, err := c.GetDomain(ctx, account, id)
				if client.IsDomainNotFound(err) {
					continue
				}
				if err != nil {
					return err
				}
				if full.HostedDmarc {
					if err := hostedOff(ctx, c, account, id); err != nil {
						return fmt.Errorf("turning off hosted DMARC for %s: %w", d.Address, err)
					}
				}
				if err := c.DeleteDomain(ctx, account, id); err != nil {
					return fmt.Errorf("deleting %s: %w", d.Address, err)
				}
			}
			return nil
		},
	})
}
