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
GO_LICENSES_VERSION := v2.0.1

# The licences a dependency may carry, by SPDX name. docs/architecture.md, under Threat
# model and release integrity, has the list. The project owner chose the tool, these
# two BSD names, and that tests are checked too. Ask before you change any of the three.
ALLOWED_LICENCES := MIT,BSD-2-Clause,BSD-3-Clause,ISC,Apache-2.0,MPL-2.0

# Run one command in every module, and stop at the first module where it fails.
define in_each_module
	@for module in $(MODULES); do \
		echo "== $(1) (module: $$module)"; \
		(cd "$$module" && $(1)) || exit 1; \
	done
endef

.PHONY: check
check: mod-check lint build test vuln licences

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

# Fails when a package that disco's code or tests import, directly or through another
# package, has a licence outside the list, or none that the tool can name.
# Three gaps. It reads the build for this machine, so it does not see an import in a
# file that this build leaves out: another operating system or architecture, a build
# tag, cgo switched the other way. It reads one file for a package, the nearest in which
# it recognises a licence, so another licence file beside or above that one is not read.
# And with --include_tests it skips every package whose import path ends in `.test`.
# --ignore leaves out every package whose path starts with the text given, and still
# checks what those packages import. The text ends in a slash so that it matches the
# packages below the root of disco's module path and no other module. The tool stops
# with an error at a package of a module in which it finds no licence file, and
# `plugin/` is such a module.
# GOTOOLCHAIN makes `go run` build the tool with the Go that the module is built with.
# Built with another Go, the tool does not know the standard library's packages and
# stops with an error.
.PHONY: licences
licences:
	$(call in_each_module,GOTOOLCHAIN=$$(go env GOVERSION) go run github.com/google/go-licenses/v2@$(GO_LICENSES_VERSION) check ./... --include_tests --allowed_licenses=$(ALLOWED_LICENCES) --ignore github.com/icearp/disco/)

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
