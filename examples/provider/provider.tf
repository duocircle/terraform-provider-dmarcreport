terraform {
  required_providers {
    dmarcreport = {
      source  = "duocircle/dmarcreport"
      version = "~> 0.1"
    }
  }
}

# The token is read from DMARCREPORT_API_KEY. Keep it out of configuration files.
# account_id is only needed when the token can use more than one account
# (GET /v2/accounts lists them); with a single account the provider finds it.
provider "dmarcreport" {
  account_id = "184"
}
