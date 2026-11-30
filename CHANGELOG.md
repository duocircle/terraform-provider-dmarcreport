# Changelog

## 0.2.0

ENHANCEMENTS:

* resource/dmarcreport_domain: Add `hosted_dmarc_record` attribute with the published hosted DMARC record, set when `hosted_dmarc_policy` is set
* resource/dmarcreport_domain: Add `fo`, `t`, `np`, `additional_rua_emails` and `additional_ruf_emails` to `hosted_dmarc_policy`

## 0.1.1

NOTES:

* provider: Documentation reorganized: authentication and report history on the provider page, import on the resource page, and a new guide "Hosted DMARC with your DNS provider" (AWS Route 53, Cloudflare, Google Cloud DNS, GoDaddy). No code changes.

## 0.1.0

NOTES:

* provider: Works with Terraform and OpenTofu (plugin protocol 6).

FEATURES:

* **New Data Source:** `dmarcreport_domains`
* **New Resource:** `dmarcreport_domain`
* provider: `account_id` is optional when the token can use only one account; with several, the error lists them.
