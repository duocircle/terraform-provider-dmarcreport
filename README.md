# Terraform / OpenTofu provider for DMARC Report

Manage your [DMARC Report](https://dmarcreport.com) domains as code: add domains, turn reporting on or off, and let DMARC Report host your DMARC record while your DNS provider publishes the CNAME in the same apply.

Works with **Terraform** and **OpenTofu**.

## Get an API token

1. Sign up at DMARC Report and choose a plan that includes API access (hosted DMARC needs a plan with hosted services).
2. Create an API token **with write access**.
3. Export it. Keep it out of configuration files:

```sh
export DMARCREPORT_API_KEY="..."
```

If the token can use more than one account (for example one per client), also set the account. The provider's error message lists the accounts the token can use:

```sh
export DMARCREPORT_ACCOUNT_ID="184"   # account ID or slug
```

## Use

```hcl
terraform {
  required_providers {
    dmarcreport = {
      source  = "duocircle/dmarcreport"
      version = "~> 0.1"
    }
  }
}

provider "dmarcreport" {}

resource "dmarcreport_domain" "example" {
  address      = "example.com"
  rua_report   = true
  ruf_report   = false
  hosted_dmarc = true

  hosted_dmarc_policy = {
    policy = "quarantine"
  }

  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_route53_record" "dmarc" {
  zone_id = var.zone_id
  name    = dmarcreport_domain.example.hosted_dmarc_cname_host
  type    = "CNAME"
  ttl     = 3600
  records = [dmarcreport_domain.example.hosted_dmarc_cname_value]
}
```

The same configuration works with `terraform init` and `tofu init`. Full reference: [docs/](docs/).

Complete examples with the CNAME in **AWS Route 53, Cloudflare, Google Cloud DNS and GoDaddy**: the guide [Hosted DMARC with your DNS provider](https://registry.terraform.io/providers/duocircle/dmarcreport/latest/docs/guides/hosted-dmarc-dns), or [examples/dns/](examples/dns/) in this repository.

| Setting | Provider attribute | Environment variable | Default |
|---|---|---|---|
| API token (write access) | `token` | `DMARCREPORT_API_KEY` | — |
| Default account | `account_id` | `DMARCREPORT_ACCOUNT_ID` | the token's only account |
| API URL | `base_url` | `DMARCREPORT_API_URL` | `https://api.dmarcreport.com` |

## Good to know

- **Report history.** Deleting a domain is a soft delete; you can restore it in DMARC Report. Adding the same address again, or the plan's purge of deleted domains, deletes its report history permanently. Use `prevent_destroy` on domains whose history matters. For the same reason the provider never re-creates a domain: changing `parked_domain` or `account_id` is a plan error.
  - `parked_domain`: change it in DMARC Report, then update your configuration.
  - `account_id` (manage the domain through another account): add the domain to that account in DMARC Report, update `account_id`, then re-attach the state: `terraform state rm dmarcreport_domain.example` and `terraform import dmarcreport_domain.example <new_account_id>/<domain id or slug>`. The same account written as a slug instead of its numeric ID is not a change.
- **"Domain is already configured for reporting".** A create that fails this way means the domain already exists in DMARC Report, for example after a create that timed out. Nothing is deleted; import it: `terraform import dmarcreport_domain.example <account_id>/<domain id or slug>`.
- **Address format.** Write the address the way DMARC Report stores it: lowercase, no `https://`, no `www.`, no trailing dot.
- **A warning after create.** If turning hosted DMARC on or publishing the policy fails after the domain was created, the apply ends with a warning instead of an error, so the domain is never re-created. The next normal `plan` reads the real settings and applies them in place. Plans with `-refresh=false` or `-minimal-refresh` skip that read and don't show the missing settings: run a normal `plan` after such a warning.
- **Removing `hosted_dmarc_policy`** leaves the published record as it is. Set `hosted_dmarc = false` to stop hosting it.
- **Rate limit.** The API allows 20 requests per 20 seconds per token. The provider stays under it and retries when throttled, so large portfolios apply at about one request per second.
- **Not yet supported:** MTA-STS, hosted MTA-STS and tags (waiting for API changes).

## Develop

Requirements: Go 1.27+, Terraform and/or OpenTofu.

```sh
make test        # full suite against an in-memory fake API, Terraform
make test-tofu   # the same with OpenTofu
make lint
make generate    # docs/ from templates/, examples/ and schema descriptions
```

Against a real, non-production API (the tests refuse production):

```sh
export DMARCREPORT_API_URL=<API URL>   # a non-production API; the tests refuse production
export DMARCREPORT_API_KEY=<API token> # write-enabled token of a test account
# export DMARCREPORT_ACCOUNT_ID=...    # only if the token can use several accounts
make testacc
make sweep       # delete tfacc-* domains left by failed tests
```

Try a local build with `dev_overrides` in `~/.terraformrc` (Terraform) or `~/.tofurc` (OpenTofu):

```hcl
provider_installation {
  dev_overrides {
    "duocircle/dmarcreport" = "/path/to/go/bin"
  }
  direct {}
}
```

then `go install .` and run `plan` (skip `init` for overridden providers).

## License

[MPL-2.0](LICENSE)
