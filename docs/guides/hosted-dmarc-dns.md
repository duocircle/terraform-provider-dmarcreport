---
page_title: "Hosted DMARC with your DNS provider"
description: |-
  Add a domain with hosted DMARC and publish its CNAME with your DNS provider in one apply.
---

# Hosted DMARC with your DNS provider

With hosted DMARC, DMARC Report hosts the domain's DMARC record. You publish one CNAME in your DNS: `_dmarc.<domain>` pointing to DMARC Report. The `dmarcreport_domain` resource returns both parts as `hosted_dmarc_cname_host` and `hosted_dmarc_cname_value`, so your DNS provider can publish the record in the same apply.

Each configuration below is complete and works with Terraform and OpenTofu. Set `DMARCREPORT_API_KEY` (and `DMARCREPORT_ACCOUNT_ID` if the token can use several accounts) plus your DNS provider's credentials, then:

```sh
terraform init && terraform apply -var domain=example.com   # or: tofu init && tofu apply ...
```

After the apply, `hosted_dmarc_cname_status` shows `found` once DMARC Report sees the CNAME. DNS changes can take a while to propagate; run `terraform apply -refresh-only` later to update it.

## AWS Route 53

```terraform
# Hosted DMARC with the CNAME in AWS Route 53, in one apply.
terraform {
  required_providers {
    dmarcreport = {
      source  = "duocircle/dmarcreport"
      version = "~> 0.4"
    }
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.74"
    }
  }
}

variable "domain" {
  description = "Domain name, e.g. example.com."
  type        = string
}

provider "dmarcreport" {} # DMARCREPORT_API_KEY, DMARCREPORT_ACCOUNT_ID
provider "aws" {}

data "aws_route53_zone" "this" {
  name = var.domain
}

resource "dmarcreport_domain" "this" {
  address      = var.domain
  rua_report   = true
  ruf_report   = false
  hosted_dmarc = true

  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_route53_record" "dmarc" {
  zone_id = data.aws_route53_zone.this.zone_id
  name    = dmarcreport_domain.this.hosted_dmarc_cname_host
  type    = "CNAME"
  ttl     = 3600
  records = [dmarcreport_domain.this.hosted_dmarc_cname_value]
}
```

## Cloudflare

Keep the record DNS-only (`proxied = false`). A proxied record answers with Cloudflare IPs instead of the CNAME, and DMARC lookups fail.

```terraform
# Hosted DMARC with the CNAME in Cloudflare, in one apply.
terraform {
  required_providers {
    dmarcreport = {
      source  = "duocircle/dmarcreport"
      version = "~> 0.4"
    }
    cloudflare = {
      source  = "cloudflare/cloudflare"
      version = "~> 5.29"
    }
  }
}

variable "domain" {
  description = "Domain name, e.g. example.com."
  type        = string
}

variable "cloudflare_zone_id" {
  description = "Cloudflare zone ID of the domain (Overview page of the zone)."
  type        = string
}

provider "dmarcreport" {} # DMARCREPORT_API_KEY, DMARCREPORT_ACCOUNT_ID
provider "cloudflare" {}  # CLOUDFLARE_API_TOKEN, with DNS edit permission on the zone

resource "dmarcreport_domain" "this" {
  address      = var.domain
  rua_report   = true
  ruf_report   = false
  hosted_dmarc = true

  lifecycle {
    prevent_destroy = true
  }
}

resource "cloudflare_dns_record" "dmarc" {
  zone_id = var.cloudflare_zone_id
  name    = dmarcreport_domain.this.hosted_dmarc_cname_host
  type    = "CNAME"
  content = dmarcreport_domain.this.hosted_dmarc_cname_value
  ttl     = 1     # automatic
  proxied = false # DNS only: a proxied record answers with Cloudflare IPs, not the CNAME, and DMARC lookups fail
}
```

## Google Cloud DNS

Cloud DNS needs fully qualified names: both the name and the target end with a dot.

```terraform
# Hosted DMARC with the CNAME in Google Cloud DNS, in one apply.
terraform {
  required_providers {
    dmarcreport = {
      source  = "duocircle/dmarcreport"
      version = "~> 0.4"
    }
    google = {
      source  = "hashicorp/google"
      version = "~> 8.12"
    }
  }
}

variable "domain" {
  description = "Domain name, e.g. example.com."
  type        = string
}

variable "managed_zone" {
  description = "Name of the Cloud DNS managed zone (not its DNS name), e.g. example-com."
  type        = string
}

variable "project" {
  description = "Google Cloud project that owns the zone."
  type        = string
}

provider "dmarcreport" {} # DMARCREPORT_API_KEY, DMARCREPORT_ACCOUNT_ID
provider "google" {
  project = var.project
}

resource "dmarcreport_domain" "this" {
  address      = var.domain
  rua_report   = true
  ruf_report   = false
  hosted_dmarc = true

  lifecycle {
    prevent_destroy = true
  }
}

# Cloud DNS needs fully qualified names: both the name and the target end with a dot.
resource "google_dns_record_set" "dmarc" {
  managed_zone = var.managed_zone
  name         = "${dmarcreport_domain.this.hosted_dmarc_cname_host}."
  type         = "CNAME"
  ttl          = 3600
  rrdatas      = ["${dmarcreport_domain.this.hosted_dmarc_cname_value}."]
}
```

## GoDaddy

There is no official GoDaddy provider. The community provider `n3integration/godaddy` manages the whole zone and deletes records that are not in the configuration. Import the zone first, or publish the CNAME by hand from the `dmarc_cname` output.

```terraform
# Hosted DMARC with the CNAME in GoDaddy DNS, in one apply.
#
# WARNING: GoDaddy has no official Terraform provider. This uses the community
# provider n3integration/godaddy (last release 1.9.1, January 2023). Its
# godaddy_domain_record resource manages the WHOLE zone: any record that is not in
# this configuration is deleted on apply. Import the zone first and copy every
# existing record into this resource:
#
#   terraform import godaddy_domain_record.zone example.com
#   terraform plan   # must show no deletions before you apply
#
# If you don't want Terraform to own the GoDaddy zone, create the CNAME by hand from
# the outputs below instead.
terraform {
  required_providers {
    dmarcreport = {
      source  = "duocircle/dmarcreport"
      version = "~> 0.4"
    }
    godaddy = {
      source  = "n3integration/godaddy"
      version = "~> 1.9"
    }
  }
}

variable "domain" {
  description = "Domain name, e.g. example.com."
  type        = string
}

provider "dmarcreport" {} # DMARCREPORT_API_KEY, DMARCREPORT_ACCOUNT_ID
provider "godaddy" {}     # GODADDY_API_KEY, GODADDY_API_SECRET

resource "dmarcreport_domain" "this" {
  address      = var.domain
  rua_report   = true
  ruf_report   = false
  hosted_dmarc = true

  lifecycle {
    prevent_destroy = true
  }
}

resource "godaddy_domain_record" "zone" {
  domain = var.domain

  # ... every existing record of the zone goes here (see the warning above) ...

  record {
    name = "_dmarc" # relative to the domain
    type = "CNAME"
    data = dmarcreport_domain.this.hosted_dmarc_cname_value
    ttl  = 3600
  }
}

output "dmarc_cname" {
  description = "The CNAME to publish, if you create it by hand."
  value       = "${dmarcreport_domain.this.hosted_dmarc_cname_host} CNAME ${dmarcreport_domain.this.hosted_dmarc_cname_value}"
}
```

## Set the DMARC policy

Without `hosted_dmarc_policy`, DMARC Report publishes its default record. Add the block to choose the policy. A safe rollout starts with `none`, then moves to `quarantine` and `reject` once the reports show that your own mail passes:

```terraform
resource "dmarcreport_domain" "this" {
  address      = var.domain
  rua_report   = true
  ruf_report   = true
  hosted_dmarc = true

  hosted_dmarc_policy = {
    policy                  = "quarantine"
    policy_percentage       = 25 # apply it to a quarter of the failing mail first
    subdomain_policy        = "quarantine"
    forensic_report_options = ["any_fail"]
  }
}

output "hosted_dmarc_record" {
  value = dmarcreport_domain.this.hosted_dmarc_record
}
```

`hosted_dmarc_record` shows the record DMARC Report publishes, for example `v=DMARC1; p=quarantine; ...`. See the [`dmarcreport_domain` resource](../resources/domain) for every policy attribute.

## Check what DNS serves

`dmarc_record` is the DMARC record DMARC Report last saw in the domain's DNS, and `dmarc_record_errors` lists the problems it found in it. DMARC Report refreshes them about every 3 hours, so right after the CNAME is published, or after Terraform changes the policy, they can still show the old record. A [`check` block](https://developer.hashicorp.com/terraform/language/checks) reports problems as a warning on every `plan` and `apply`, without blocking them:

```terraform
check "dmarc_in_dns" {
  assert {
    condition     = dmarcreport_domain.this.dmarc_record_errors == null
    error_message = "DMARC Report found problems in the DMARC record of ${var.domain}: see dmarc_record_errors."
  }
}

output "dmarc_record_in_dns" {
  value = dmarcreport_domain.this.dmarc_record
}
```
