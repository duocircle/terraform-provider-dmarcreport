resource "dmarcreport_domain" "example" {
  address    = "example.com"
  rua_report = true
  ruf_report = false

  hosted_dmarc = true
  hosted_dmarc_policy = {
    p   = "quarantine"
    pct = 100
  }

  # Deleting the domain and adding it again deletes its report history.
  lifecycle {
    prevent_destroy = true
  }
}

# Publish the CNAME with your DNS provider in the same apply. Complete examples for
# AWS Route 53, Cloudflare, Google Cloud DNS and GoDaddy are in examples/dns/ in the
# provider repository.
output "dmarc_cname" {
  description = "The hosted DMARC CNAME to publish in your DNS."
  value       = "${dmarcreport_domain.example.hosted_dmarc_cname_host} CNAME ${dmarcreport_domain.example.hosted_dmarc_cname_value}"
}
