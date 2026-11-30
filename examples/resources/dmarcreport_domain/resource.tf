resource "dmarcreport_domain" "example" {
  address    = "example.com"
  rua_report = true
  ruf_report = true

  hosted_dmarc = true
  hosted_dmarc_policy = {
    p     = "quarantine"
    sp    = "reject"
    adkim = "s"
    aspf  = "r"
    fo    = ["1"] # forensic reports when any check fails

    # Reports also go to your own mailbox; that domain must authorize them (RFC 9990).
    additional_rua_emails = ["dmarc@example.com"]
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

output "dmarc_record" {
  description = "The DMARC record DMARC Report publishes for the domain."
  value       = dmarcreport_domain.example.hosted_dmarc_record
}
