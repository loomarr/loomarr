## ---- OpenAPI (Phase 8) ---------------------------------------------------

.PHONY: openapi
openapi: ## export api/openapi.yaml from the running definitions
	$(GO) run ./cmd/openapi api/openapi.yaml

.PHONY: openapi-verify
openapi-verify: openapi ## regenerated spec must match committed (CI red on drift)
	@git diff --exit-code api/openapi.yaml

ci-lint: ## actionlint over .github/workflows — catches what YAML parsing cannot
	@# Installed first: actionlint starts one ShellCheck per run: block, all at once.
	@./scripts/shellcheck.sh --version >/dev/null
	@$(GO) run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12 -shellcheck scripts/shellcheck.sh .github/workflows/*.yml

retired-verify: ## retired identifiers must not appear as live instructions (CI red on drift)
	@./scripts/check-retired.sh

.PHONY: migration-order-verify migration-order-test
migration-order-verify: ## every migration this branch adds is numbered above BASE's newest (default origin/main)
	@./scripts/check-migration-order.sh --base "$(or $(BASE),origin/main)"

migration-order-test: ## the migration order check's contract, on throwaway repositories
	@./scripts/check-migration-order-test.sh

## ---- config docs (settings registry) ------------------------------------

.PHONY: config-docs
config-docs: ## generate docs/reference/settings.md from the settings registry
	$(GO) run ./cmd/config-docs docs/reference/settings.md

.PHONY: settings-keys
settings-keys: ## regenerate internal/platform/settings/keys_gen.go (typed setting handles) from the registry
	$(GO) generate ./internal/platform/settings

.PHONY: config-docs-verify
config-docs-verify: config-docs ## regenerated config docs must match committed (CI red on drift)
	@git diff --exit-code docs/reference/settings.md

## ---- database reference (every table and column in plain words) ----------

.PHONY: db-docs
db-docs: ## generate docs/reference/database.md from the migrations and internal/platform/store/schemadoc
	$(GO) run ./cmd/db-docs docs/reference/database.md

.PHONY: db-docs-verify
db-docs-verify: db-docs ## regenerated database reference must match committed (CI red on drift)
	@git diff --exit-code docs/reference/database.md

## ---- architecture map (docs/design/package-map.md) -----------------------
# The same discipline as config-docs, applied to the one section a newcomer reads first.
# §2's diagram had omitted `filler` (explicitly, "to keep the diagram legible") and `playout`
# (which arrived later as §9.1) — between them two of the five largest packages. A hand-kept
# architecture map is the same shape as scripts/check-retired.sh and the TAGS list: a list
# that drifts. This one is derived from each package's own doc comment and its imports.
#
# ⚠ Writes ONE marker-delimited block inside the page and refuses to run over a malformed
# marker pair — the page's heading and introduction are hand-written.

.PHONY: arch-docs
arch-docs: ## regenerate the package map and its area pages in docs/design/ from the code
	$(GO) run ./cmd/arch-docs docs/design/package-map.md internal

.PHONY: arch-docs-verify
arch-docs-verify: arch-docs ## regenerated package map and area pages must match committed (CI red on drift)
	@drift="$$(git status --porcelain -- docs/design/package-map.md docs/design/areas)"; \
	if [ -n "$$drift" ]; then echo "$$drift"; git diff -- docs/design/package-map.md docs/design/areas; exit 1; fi

## ---- dev docs (the command contract) ------------------------------------

.PHONY: dev-docs
dev-docs: ## generate docs/reference/make.md from this Makefile + the CI workflows
	$(GO) run ./cmd/dev-docs docs/reference/make.md

.PHONY: dev-docs-verify
dev-docs-verify: dev-docs ## regenerated command reference must match committed (CI red on drift)
	@git diff --exit-code docs/reference/make.md

