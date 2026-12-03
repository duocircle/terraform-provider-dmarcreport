resource "dmarcreport_domain" "example" {
  address    = "example.com"
  rua_report = true
  ruf_report = true

  hosted_dmarc = true
  hosted_dmarc_policy = {
    policy                  = "quarantine"
    subdomain_policy        = "reject"
    dkim_alignment          = "strict"
    spf_alignment           = "relaxed"
    forensic_report_options = ["any_fail"]
    test_mode               = true # report only, while you check the reports

    # Reports also go to your own mailbox; another domain must authorize them.
    additional_aggregate_report_emails = ["dmarc@example.com"]
  }

  # Deleting the domain and adding it again deletes its report history.
  lifecycle {
    prevent_destroy = true
  }
}

# Publish the CNAME with your DNS provider in the same apply: see the guide
# "Hosted DMARC with your DNS provider" (AWS Route 53, Cloudflare, Google Cloud DNS, GoDaddy).
output "dmarc_cname" {
  description = "The hosted DMARC CNAME to publish in your DNS."
  value       = "${dmarcreport_domain.example.hosted_dmarc_cname_host} CNAME ${dmarcreport_domain.example.hosted_dmarc_cname_value}"
}

output "hosted_dmarc_record" {
  description = "The DMARC record DMARC Report publishes for the domain."
  value       = dmarcreport_domain.example.hosted_dmarc_record
}

output "dmarc_record_in_dns" {
  description = "The DMARC record DMARC Report last saw in DNS, and any problems it found."
  value = {
    record = dmarcreport_domain.example.dmarc_record
    errors = dmarcreport_domain.example.dmarc_record_errors
  }
}
