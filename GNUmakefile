default: fmt lint build generate test

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run

generate:
	cd tools; go generate ./...

fmt:
	gofmt -s -w -e .

# Full suite against the in-memory fake API (no account needed). Needs terraform on PATH.
test:
	go test -v -cover -timeout=10m ./...

# The same suite with OpenTofu (same variables opentofu/setup-opentofu sets in CI).
test-tofu:
	TF_ACC_TERRAFORM_PATH="$(shell command -v tofu)" TF_ACC_PROVIDER_NAMESPACE=hashicorp TF_ACC_PROVIDER_HOST=registry.opentofu.org \
		go test -v -cover -timeout=10m ./...

# Against a real API. Needs DMARCREPORT_API_URL (never defaults to production) and
# DMARCREPORT_API_KEY; DMARCREPORT_ACCOUNT_ID only when the token can use several accounts.
testacc:
	@test -n "$(DMARCREPORT_API_URL)" || { echo "Set DMARCREPORT_API_URL to a non-production API"; exit 1; }
	TF_ACC=1 go test -v -cover -timeout 60m ./internal/provider

# Delete tfacc-* domains left by failed tests in the account under DMARCREPORT_API_URL.
sweep:
	@test -n "$(DMARCREPORT_API_URL)" || { echo "Set DMARCREPORT_API_URL"; exit 1; }
	go test ./internal/provider -sweep=test

.PHONY: fmt lint test test-tofu testacc sweep build install generate
