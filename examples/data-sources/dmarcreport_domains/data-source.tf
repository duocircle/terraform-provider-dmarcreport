data "dmarcreport_domains" "all" {}

output "domain_addresses" {
  description = "Addresses of all domains in the account."
  value       = data.dmarcreport_domains.all.domains[*].address
}
