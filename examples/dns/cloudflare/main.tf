# Hosted DMARC with the CNAME in Cloudflare, in one apply.
terraform {
  required_providers {
    dmarcreport = {
      source  = "duocircle/dmarcreport"
      version = "~> 0.1"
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
