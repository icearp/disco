---
paths:
  - ".github/**"
  - "Makefile"
  - ".golangci.yml"
  - "**/go.mod"
---

# CI and tools

## One list of checks

- The checks are targets of the `Makefile`. CI runs `make check` for a pull request
  and `make check-full` for a push to main, and decides nothing else. If CI is ever
  split into jobs, the jobs together run every part of the target that the event runs.
  Add a check to the `Makefile`, never to the workflow alone: a check that exists only
  in CI cannot be run before a push.
- Every target runs in each Go module, the core and `plugin/`, but for `size`: only the
  core has an executable. A nested module is not part of `./...` of the module above it.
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
- Every job runs on a Ubicloud runner, and none on a runner that GitHub hosts. The
  project owner decided it for every job, those with a secret, cloud credentials or the
  `id-token` permission included. The design plans such jobs, for release signing, build
  provenance and the sandbox scan.
- Not verified: that a job on a Ubicloud runner can get GitHub's identity token, which
  release signing and build provenance need, and whether GitHub counts the runner as
  self-hosted. So the first job that asks for `id-token: write` is a probe, and no
  other job asks for it before the probe has run. Ask the project owner before you add
  the probe, as for any job. It is started by hand, reads the token's
  `runner_environment` claim and prints that claim, never the token. It needs no public
  repository and no release: do not publish anything to make it. Take it out again
  after its run.
- Tell the project owner what the probe showed: whether a token came, and the value of
  the claim. Whatever it shows, do not move a job to a GitHub runner: the owner decides
  what follows.
- Ubicloud's quickstart names Linux runners only, on x64 and arm64. The design intends
  macOS and Windows after release 0.1, and the decision covers their jobs too. How such
  a job can run on Ubicloud is not designed. Ask the project owner before you write a
  job for either. Do not put it on a GitHub runner on your own.
- Name the Ubuntu version in the label, as in `ubicloud-standard-2-ubuntu-2604`. Never
  use a label without one, such as `ubicloud-standard-2` or `ubuntu-latest`: it is an
  alias, and its owner can point it at a newer Ubuntu.
- Copy a label from Ubicloud's
  [`github_runner_labels.yml`](https://github.com/ubicloud/ubicloud/blob/main/config/github_runner_labels.yml):
  an entry with `boot_image`, not one with `alias_for`. Inferred, not tested: a job
  whose label Ubicloud does not know gets no runner and waits in the queue until GitHub
  cancels it. Not checked: whether `timeout-minutes` counts that wait.
- Ubicloud bills runner time by the minute, and a larger runner costs more per minute.
  Ask the project owner before you add a job or a schedule, or change the runner.

## Speed

- The project owner wants pull-request CI as fast as reasonably possible. It is a goal
  with no target and no limit. The measure is the time a developer waits for the
  result, not the runner time that is billed.
- When you add or change a check, look for the faster way to the same proof. A repeat
  that is part of the proof stays, such as the golden tests that run twice.
- Never buy speed with proof: no short form of a test, and no check skipped to save
  time. Every test runs in full in one of two tiers, which the project owner decided.
  `make check` runs on every pull request and before every commit. `make check-full`
  is `make check` with the slow tests, and runs on every push to main. Two tests differ
  between the tiers, both in `internal/endtoend`:
  - The crash test, `TestAScanKilledAtRandomPoints`, runs without the race detector in
    `make check` and with it in `make check-full`. With it, it takes minutes.
  - The million-resource test, `TestAMillionResourcesInFlatMemory`, runs in
    `make check-full` only, and never with the race detector. Without it, it takes
    minutes. With it, inferred and not measured, it would take more than an hour: the
    race detector made the crash test's scans about 18 times slower.
- Every other test runs in `make check`, with the race detector. Ask the project owner
  before you move a test out of `make check`. Two more exceptions: a test that needs
  the live sandbox needs credentials and is run by hand, after each change to the plugin
  and before each release, and a test that needs a platform disco is not yet built for
  waits for that platform.
- A failure of `make check-full` on main comes after the merge. After every merge,
  wait for the run of main to end, and read its result before you merge anything else.
  Look into a failure as a real defect, starting from the change just merged, and fix
  it in the next pull request, before other work. The cause can be older: the crash
  test's kills are random, and `govulncheck` reads the newest database.
- The crash test's units hold 100 resources each. The project owner chose that size
  over 300: with 300, and with the race detector, the test did not end within 10
  minutes. The cost is a smaller commit for a kill to land in. It is not a cut to put
  back.
- Do not take `-count=1` or `-race` out of the `Makefile` to save time. A cached test
  result is not a run. The caches of the Go toolchain, modules, build and linter stay.
- A second job is worth it only when it shortens the wait by more than the start-up it
  adds. Ask the project owner before you try one, as the rule on billed runner time
  says. Then measure both, from the times GitHub records for the run and the job. The
  time a job waits for a runner is part of the wait.
- The job's `timeout-minutes` guards against a hang. It is not a limit on speed. When
  a test that is still making progress reaches it, raise it and tell the project
  owner. Never shrink the test or take it off the pull request. A test that hangs is a
  defect: do not raise the timeout for it.
