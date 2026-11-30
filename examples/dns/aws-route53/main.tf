# Hosted DMARC with the CNAME in AWS Route 53, in one apply.
terraform {
  required_providers {
    dmarcreport = {
      source  = "duocircle/dmarcreport"
      version = "~> 0.1"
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
