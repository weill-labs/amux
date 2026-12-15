.PHONY: setup install bench coverage diff-coverage release-dry-run verify-release

setup: ## Configure git hooks and install tools
	git config core.hooksPath .githooks
	@echo "Hooks activated from .githooks/"

install: ## Install amux
	scripts/install.sh

bench: ## Run microbenchmarks
	go test -bench=. -benchmem -count=3 -run='^$$' ./internal/... -timeout 120s

coverage: ## Collect merged unit + integration coverage
	scripts/coverage.sh

diff-coverage: ## Check local diff coverage against the Codecov patch target
	scripts/check-diff-coverage.sh

GORELEASER ?= go run github.com/goreleaser/goreleaser/v2@latest

release-dry-run: ## Test release build locally (no publish)
	$(GORELEASER) release --snapshot --clean

verify-release: ## Install a published release into a temp HOME and check it (needs network; VERSION=v0.6.0)
	@test -n "$(VERSION)" || { echo "usage: make verify-release VERSION=v0.6.0" >&2; exit 2; }
	scripts/verify-release.sh $(VERSION)

xterm-oracle: ## Check client frames against xterm.js (needs node)
	cd scripts/xterm-oracle && npm ci --no-audit --no-fund
	go test -tags xtermoracle ./internal/client -run '^TestXtermOracle' -count=1 -v
