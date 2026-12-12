# The checks a change must pass. CI runs `make check` and nothing else, so CI and a
# developer run the same commands. The Go patch release and the vulnerability database
# can still differ between the two.
#
# Each target runs in every Go module of the repository. A nested module is not part of
# `./...` of the module above it, so each one is visited by name.

MODULES := . plugin

# Pinned tools. CI reads the golangci-lint version from here.
GOLANGCI_LINT_VERSION := 2.16.0
GOVULNCHECK_VERSION := v1.11.0

# Run one command in every module, and stop at the first module where it fails.
define in_each_module
	@for module in $(MODULES); do \
		echo "== $(1) (module: $$module)"; \
		(cd "$$module" && $(1)) || exit 1; \
	done
endef

.PHONY: check
check: mod-check lint build test vuln

# Changes nothing: fails when go.mod or go.sum is not tidy, or a downloaded module does
# not match go.sum.
.PHONY: mod-check
mod-check:
	$(call in_each_module,go mod tidy -diff)
	$(call in_each_module,go mod verify)

.PHONY: lint
lint: golangci-lint-is-pinned
	$(call in_each_module,golangci-lint run ./...)

.PHONY: build
build:
	$(call in_each_module,go build ./...)

# The race detector needs cgo and a C compiler.
.PHONY: test
test:
	$(call in_each_module,CGO_ENABLED=1 go test -race -count=1 ./...)

# `go run package@version` does not read this module's go.mod. Left alone it can build
# govulncheck with an older Go than the module requires, and govulncheck then refuses to
# load the module. GOTOOLCHAIN names the Go that the module itself is built with.
.PHONY: vuln
vuln:
	$(call in_each_module,GOTOOLCHAIN=$$(go env GOVERSION) go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...)

.PHONY: golangci-lint-is-pinned
golangci-lint-is-pinned:
	@found=$$(golangci-lint version --short) || { \
		echo "error: golangci-lint is not installed or did not run."; \
		echo "Install version $(GOLANGCI_LINT_VERSION): https://golangci-lint.run/docs/welcome/install/"; \
		exit 1; \
	}; \
	if [ "$$found" != "$(GOLANGCI_LINT_VERSION)" ]; then \
		echo "error: golangci-lint is version $$found, and this repository pins $(GOLANGCI_LINT_VERSION)."; \
		echo "Another version can report different findings than CI does."; \
		echo "Install version $(GOLANGCI_LINT_VERSION): https://golangci-lint.run/docs/welcome/install/"; \
		exit 1; \
	fi

.PHONY: print-golangci-lint-version
print-golangci-lint-version:
	@echo $(GOLANGCI_LINT_VERSION)
