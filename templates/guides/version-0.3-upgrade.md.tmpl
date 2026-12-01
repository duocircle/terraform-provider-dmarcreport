---
page_title: "Upgrade to version 0.3"
description: |-
  Rename the hosted_dmarc_policy attributes when you upgrade from 0.1 or 0.2 to 0.3.
---

# Upgrade to version 0.3

Version 0.3 gives the `hosted_dmarc_policy` attributes of `dmarcreport_domain` readable names and values. The published DMARC record doesn't change. Configurations without `hosted_dmarc_policy` need no changes.

1. Set the version constraint to `~> 0.3` and run `terraform init -upgrade` (or `tofu init -upgrade`).
2. Rename the attributes in your configuration:

| 0.1 / 0.2 | 0.3 |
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

3. Run `terraform plan`. The provider migrates the existing state, so the plan shows no changes.

Before:

```terraform
hosted_dmarc_policy = {
  p     = "quarantine"
  adkim = "s"
  fo    = ["1"]
}
```

After:

```terraform
hosted_dmarc_policy = {
  policy                  = "quarantine"
  dkim_alignment          = "strict"
  forensic_report_options = ["any_fail"]
}
```
