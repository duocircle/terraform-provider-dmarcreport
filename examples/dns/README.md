# Hosted DMARC with your DNS provider

Each folder is a complete configuration: it adds the domain to DMARC Report with hosted DMARC and publishes the `_dmarc` CNAME with the DNS provider, in one apply. All of them work with Terraform and OpenTofu.

| Folder | DNS provider | Provider used |
|---|---|---|
| [aws-route53](aws-route53/main.tf) | AWS Route 53 | `hashicorp/aws` |
| [cloudflare](cloudflare/main.tf) | Cloudflare | `cloudflare/cloudflare` (v5, `cloudflare_dns_record`) |
| [google-cloud-dns](google-cloud-dns/main.tf) | Google Cloud DNS | `hashicorp/google` |
| [godaddy](godaddy/main.tf) | GoDaddy | `n3integration/godaddy` (community) |

Notes:

- **Cloudflare:** keep the record DNS-only (`proxied = false`). A proxied record answers with Cloudflare IPs instead of the CNAME, and DMARC lookups fail.
- **Google Cloud DNS:** names are fully qualified, so the name and the target end with a dot.
- **GoDaddy:** there is no official provider. The community provider (last release January 2023) manages the whole zone and deletes records that are not in the configuration. Import the zone first, or publish the CNAME by hand from the `dmarc_cname` output.

Set `DMARCREPORT_API_KEY` and `DMARCREPORT_ACCOUNT_ID`, plus your DNS provider's credentials, then:

```sh
terraform init && terraform apply -var domain=example.com   # or: tofu init && tofu apply ...
```
