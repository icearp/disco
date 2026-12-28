# The checks a change must pass. CI runs `make check` for a pull request and
# `make check-full` for a push to main, and nothing else, so CI and a developer run the
# same commands. The Go patch release and the vulnerability database
# can still differ between the two.
#
# Each target runs in every Go module of the repository, but for `size`, because only the
# core has an executable. A nested module is not part of
# `./...` of the module above it, so each one is visited by name.

MODULES := . plugin

# Pinned tools. CI reads the golangci-lint version from here.
GOLANGCI_LINT_VERSION := 2.16.0
GOVULNCHECK_VERSION := v1.11.0
GO_LICENSES_VERSION := v2.0.1

# The most bytes that the core's executable may have. Binary size, in docs/architecture.md,
# says which measured size this is plus 10%.
# Digits only: `size` fails for anything else.
CORE_SIZE_BUDGET := 14251388

# The licences a dependency may carry, each by the name go-licenses gives it. That is
# the SPDX name, except BSD-0-Clause: SPDX calls that licence 0BSD.
# docs/architecture.md, under Threat model and release integrity, has the list. The
# project owner chose the tool, these three BSD names, and that tests are checked too.
# Ask before you change any of the three.
ALLOWED_LICENCES := MIT,BSD-0-Clause,BSD-2-Clause,BSD-3-Clause,ISC,Apache-2.0,MPL-2.0

# Run one command in every module, and stop at the first module where it fails.
define in_each_module
	@for module in $(MODULES); do \
		echo "== $(1) (module: $$module)"; \
		(cd "$$module" && $(1)) || exit 1; \
	done
endef

# What every pull request must pass, and what a developer runs before a commit.
.PHONY: check
check: mod-check lint build size test vuln licences

# The full suite: `make check` with the slow tests. CI runs it on every push to main.
.PHONY: check-full
check-full: mod-check lint build size test-full vuln licences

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

# Fails when the core's executable is larger than its budget. docs/architecture.md, under
# Binary size, says how it was set. The build is for one system on every machine, because
# the size differs from one system to another.
.PHONY: size
size:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/disco-linux-amd64 ./cmd/disco
	@size=$$(wc -c < bin/disco-linux-amd64) || exit 1; \
	echo "bin/disco-linux-amd64 has $$size bytes, and the budget is $(CORE_SIZE_BUDGET)."; \
	if ! [ "$$size" -le "$(CORE_SIZE_BUDGET)" ]; then \
		echo "error: the core is larger than its budget, or CORE_SIZE_BUDGET is not a number in digits alone."; \
		echo "To see which packages a change links in, compare 'go list -deps ./cmd/disco' with and without it."; \
		echo "Where they are the same, the linker may keep unused methods: build without -ldflags, and look for"; \
		echo "reflect.Value.Method in the output of 'go tool nm'. Binary size, in docs/architecture.md, says why."; \
		echo "The budget is raised only on purpose."; \
		exit 1; \
	fi

# The race detector needs cgo and a C compiler.
#
# The tests come in two tiers, which the project owner decided:
# .claude/rules/ci.instructions.md, under Speed, has the rule. The build tag `full`
# marks the full suite, and two tests of internal/endtoend read it.
# - The crash test runs under the race detector in the full suite only, and without it
#   in `make test`: its file carries `!race || full`. So the first line of `make test`
#   runs no test of internal/endtoend, and the second runs the crash test.
# - The million-resource test runs in the full suite only, and never under the race
#   detector: its file carries `full && !race`.
.PHONY: test
test:
	$(call in_each_module,CGO_ENABLED=1 go test -race -count=1 ./...)
	go test -count=1 ./internal/endtoend/

# The two runs of the full suite go on at once, to shorten the wait: the tests under
# the race detector, the crash test among them, and internal/endtoend without it, for
# the million-resource test. The second run has the crash test too, a second time,
# without the race detector. --output-sync keeps the output of each run together.
# The timeout is go test's limit for one package, 10 minutes by default. It is under
# the limit of the CI job, so that a test that hangs ends with go test's list of
# goroutines, and not with the job cut off.
.PHONY: test-full
test-full:
	@$(MAKE) --no-print-directory -j2 --output-sync=target test-full-race test-full-norace

.PHONY: test-full-race
test-full-race:
	$(call in_each_module,CGO_ENABLED=1 go test -race -count=1 -timeout 25m -tags full ./...)

.PHONY: test-full-norace
test-full-norace:
	go test -count=1 -timeout 25m -tags full ./internal/endtoend/

# `go run package@version` does not read this module's go.mod. Left alone it can build
# govulncheck with an older Go than the module requires, and govulncheck then refuses to
# load the module. GOTOOLCHAIN names the Go that the module itself is built with.
.PHONY: vuln
vuln:
	$(call in_each_module,GOTOOLCHAIN=$$(go env GOVERSION) go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...)

# Fails when a package that disco's code or tests import, directly or through another
# package, has a licence outside the list, or none that the tool can name.
# Four gaps. It reads the build for this machine, so it does not see an import in a
# file that this build leaves out: another operating system or architecture, a build
# tag, cgo switched the other way. It reads one file for a package, the nearest in which
# it recognises a licence, so another licence file beside or above that one is not read.
# And with --include_tests it skips every package whose import path ends in `.test`.
# The fourth: it names a text by the licence that the text resembles, so a restriction
# that somebody added to a licence passes.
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
