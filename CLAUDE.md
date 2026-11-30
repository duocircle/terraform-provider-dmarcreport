# CLAUDE.md

Terraform/OpenTofu provider for DMARC Report (`duocircle/dmarcreport`), built on the Terraform Plugin Framework, protocol 6.

## Layout

- `internal/client` — hand-written client for the DMARC Report API v2 domain endpoints (Bearer token, rate limit 18 req/20 s, retries).
- `internal/provider` — provider, `dmarcreport_domain` resource, `dmarcreport_domains` data source.
- `internal/provider/fakeapi_test.go` — in-memory fake of the API. Its status codes and messages must match the real API; update it when the API changes.
- `templates/` + `examples/` → `docs/` via `make generate` (tfplugindocs). Page layout lives in `templates/` (provider page, resource, data source, `guides/`); field descriptions come from the schema (`.SchemaMarkdown`), never copied by hand. Commit `docs/`; CI fails if it is stale.

## Commands

- `make test` — full suite against the fake API with Terraform (no account needed).
- `make test-tofu` — same suite with OpenTofu.
- `make testacc` — against a real API, run by hand only (not in CI: it creates and deletes domains, which sends account emails); needs `DMARCREPORT_API_URL` (never production; the tests refuse it) and `DMARCREPORT_API_KEY`; `DMARCREPORT_ACCOUNT_ID` only when the token can use several accounts.
- `make sweep` — delete `tfacc-*` domains left by failed tests.
- `make lint`, `make generate`.

## Rules that are easy to break

- `account_id` is resolved lazily (`providerData.account`): configured value, then provider default, then `GET /v2/accounts` once per run, only when nothing is configured.
- `base_url` defaults to production. Tests and the Makefile must never reach production by default.
- Never plan a delete + create of the same address: re-adding an address permanently deletes its report history in DMARC Report. `parked_domain` and `account_id` changes are plan errors, not replaces. In Create, a failure after the POST is a warning, never an error: an error taints the resource and the next apply re-creates the address.
- Send booleans as the strings `"true"`/`"false"` (`json:",string"`): the API's validation rejects a JSON `false` (422 "value nil"). Never send `mta_sts_report: "false"` on create: that action reads any present value as true. The fake API enforces the first rule. Retry 5xx only on GET/PUT/DELETE, never POST.
- The token never goes into logs, diagnostics or error messages.
- OpenTofu tests need `TF_ACC_PROVIDER_NAMESPACE` / `TF_ACC_PROVIDER_HOST` (see `make test-tofu`; CI uses `opentofu/setup-opentofu` with `provider_acceptance_tests: true`).

## Release

- The GitHub release text is the `CHANGELOG.md` section for the tag: `## X.Y.Z` (tag `vX.Y.Z`), or `## X.Y.Z (anything)`, up to the next `## `. The heading itself is not included. `release.yml` extracts it and passes it to GoReleaser with `--release-notes`; a missing or empty section fails the release before anything is built.
- Keep `changelog.disable` unset in `.goreleaser.yml`: it would also drop the `--release-notes` text.
- `CHANGELOG.md` follows the HashiCorp format: newest version on top; categories `BREAKING CHANGES:`, `NOTES:`, `FEATURES:`, `ENHANCEMENTS:`, `BUG FIXES:` (only those with entries); entries `* <subsystem>: <user-facing change>` with subsystem `provider`, `resource/dmarcreport_domain`, `data-source/dmarcreport_domains`; `provider` entries first.
- Steps: a PR adds the `## X.Y.Z` section; its checks pass and it is merged (CI runs on PRs only, not on `main`). Then `git tag vX.Y.Z`, check `git rev-parse vX.Y.Z^{commit}` is the merge commit, and `git push origin refs/tags/vX.Y.Z`. Check the text first with `v=X.Y.Z; awk -v h="## $v" '$0 == h || index($0, h " ") == 1 {f=1; next} /^## / {f=0} f' CHANGELOG.md`.
- Versions: patch for bug fixes, minor for new features, `BREAKING CHANGES:` for incompatible ones (allowed in a minor while on 0.x). A published version is never re-tagged.

## Conventions

- Commits: `ADD:/CHANGE:/FIX: <what>`. Feature branches, squash merge only (`main` is protected: PR and green checks required). Tags `v0.1.x` trigger the signed release (`.github/workflows/release.yml`).
- Versions: latest stable, verified at the source. Go modules and tools pinned exactly; GitHub Actions pinned to the major tag (e.g. `@v7`), except actions that receive the GPG signing key in `release.yml`: those are pinned by SHA. Secrets go on the steps that need them, not on the job.
