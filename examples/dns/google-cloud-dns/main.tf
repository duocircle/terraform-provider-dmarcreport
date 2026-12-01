# Hosted DMARC with the CNAME in Google Cloud DNS, in one apply.
terraform {
  required_providers {
    dmarcreport = {
      source  = "duocircle/dmarcreport"
      version = "~> 0.3"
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
