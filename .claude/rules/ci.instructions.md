---
paths:
  - ".github/**"
  - "Makefile"
  - ".golangci.yml"
  - "**/go.mod"
---

# CI and tools

## One list of checks

- The checks are targets of the `Makefile`. CI runs `make check` and decides nothing
  else. Add a check to the `Makefile`, never to the workflow alone: a check that exists
  only in CI cannot be run before a push.
- Every target runs in each Go module, the core and `plugin/`. A nested module is not
  part of `./...` of the module above it.
- A check must be able to fail. Before you add one, run it on a deliberate mistake and
  see it fail, and say in the pull request what the mistake was.
- Never make a failing check pass by hiding it: no `|| true`, no `continue-on-error`,
  no check that is skipped on a condition, no output read through a pipe that drops the
  exit status.

## Pinned tools

- Every tool that `make check` runs has one pinned version, in the `Makefile`. Never run a tool at `@latest`.
- `golangci-lint` is installed as its release binary, in the version the `Makefile`
  pins. `make lint` stops when the installed version differs.
- Both `go.mod` files carry a `toolchain` line. It names a patch release of Go, because
  Go has no way to ask for the newest one. Raise it in both files together, in a pull
  request of its own, when a newer patch release fixes a vulnerability. The sign is a
  `govulncheck` failure on your machine that CI does not show: CI installs the newest
  patch release.
- To move a pin, change the version in a pull request of its own, run `make check`, and
  list in the description any finding that appeared or went away.
- To add or drop a linter, or to change a limit, ask the project owner first. Every
  linter in `.golangci.yml` was chosen by the owner.

## Workflow files

- Pin every action to a full commit SHA, with the version in a comment beside it. A tag
  can be moved to other code; a SHA cannot. `docs/architecture.md`, under Threat model
  and release integrity, has the rule.
- Give the workflow `permissions: contents: read`. A job that needs more asks for it in
  its own `permissions:` block, with the reason in a comment.
- Never use the `pull_request_target` trigger. It runs with the repository's secrets on
  code from a pull request.
- Check out with `persist-credentials: false`.
- Pull-request CI uses no secret and no cloud credentials. Its tests run on made-up
  data.
- Name the runner's version, such as `ubuntu-24.04`, and not `ubuntu-latest`.
- The repository is private, so GitHub meters the minutes of every run. Ask the project
  owner before you add a runner, a job or a schedule.
