data "dmarcreport_domains" "all" {}

output "domain_addresses" {
  description = "Addresses of all domains in the account."
  value       = data.dmarcreport_domains.all.domains[*].address
}

output "domains_with_dmarc_problems" {
  description = "Domains whose DMARC record in DNS has problems, with the problems DMARC Report found."
  value = {
    for d in data.dmarcreport_domains.all.domains : d.address => d.dmarc_record_errors
    if d.dmarc_record_errors != null
  }
}
