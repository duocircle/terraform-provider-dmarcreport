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
      version = "~> 0.1"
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
