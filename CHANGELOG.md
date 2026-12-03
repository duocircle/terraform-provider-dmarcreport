# Changelog

## 0.4.1

NOTES:

* provider: The README, the provider example and the DNS examples require `~> 0.4`, because the guide uses `dmarc_record_errors`. No code changes.

## 0.4.0

NOTES:

* provider: Guide "Hosted DMARC with your DNS provider": new section "Check what DNS serves" with a `check` block on `dmarc_record_errors`. In the examples, the output with the hosted record is now named `hosted_dmarc_record`.

ENHANCEMENTS:

* data-source/dmarcreport_domains: Add `dmarc_record` and `dmarc_record_errors` to each domain
* resource/dmarcreport_domain: Add `dmarc_record` and `dmarc_record_errors`: the DMARC record DMARC Report last saw in DNS, and the problems it found
* resource/dmarcreport_domain: Add `public_suffix_domain` to `hosted_dmarc_policy` (DMARC `psd` tag)

## 0.3.1

NOTES:

* provider: Documentation for 0.3: a DMARC policy section in the guide "Hosted DMARC with your DNS provider", and examples that require `~> 0.3`. No code changes.

## 0.3.0

BREAKING CHANGES:

* resource/dmarcreport_domain: `hosted_dmarc_policy` attributes have readable names and values. Rename them in your configuration; existing state is migrated automatically and the first plan after the rename shows no changes:

| Before | After |
|---|---|
| `p` | `policy` |
| `sp` | `subdomain_policy` |
| `np` | `nonexistent_subdomain_policy` |
| `pct` | `policy_percentage` |
| `t = "y"` / `"n"` | `test_mode = true` / `false` |
| `adkim = "r"` / `"s"` | `dkim_alignment = "relaxed"` / `"strict"` |
| `aspf = "r"` / `"s"` | `spf_alignment = "relaxed"` / `"strict"` |
| `fo = ["0", "1", "d", "s"]` | `forensic_report_options = ["all_fail", "any_fail", "dkim_fail", "spf_fail"]` |
| `additional_rua_emails` | `additional_aggregate_report_emails` |
| `additional_ruf_emails` | `additional_forensic_report_emails` |

NOTES:

* resource/dmarcreport_domain: The published record and `hosted_dmarc_record` keep standard DMARC tag syntax.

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
