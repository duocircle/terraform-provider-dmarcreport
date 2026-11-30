# Changelog

## 0.1.0

NOTES:

* provider: Works with Terraform and OpenTofu (plugin protocol 6).

FEATURES:

* **New Data Source:** `dmarcreport_domains`
* **New Resource:** `dmarcreport_domain`
* provider: `account_id` is optional when the token can use only one account; with several, the error lists them.
