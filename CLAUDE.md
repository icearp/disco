# disco

`disco` finds the resources in a cloud account, keeps them in one SQLite file, and
records what changed between scans. It only reads: it never writes to a cloud.

This repository is the core. It will build the `disco` executable: the command line, the
terminal interface (TUI), the scan engine and the store. It also holds `plugin/`, a Go
module of its own that every provider plugin imports. Each service provider (AWS, Azure,
Google Cloud) is a separate executable built in its own repository. Secret redaction is
not built, and release 0.1 waits for it.

## The design decides

`docs/architecture.md` is the design for this codebase, and the only copy that counts.
It gives the decisions, each with its reason where one was recorded, the order of the
build, and what is still open.
It is changed the way code is: on a branch, by pull request.

- Read the section that covers your task before writing code. Start with "How to read
  this doc" and "Decisions".
- Where the code and the doc disagree, the doc is right until the project owner says
  otherwise. Do not let the code drift from it quietly. Stop, say what differs and why,
  and ask.
- A design point is settled or altered by the project owner, not by a pull request that
  happens to need it. Once it is decided, the doc changes in the same pull request as
  the code.
- The doc states final decisions and reasons only: no dates of decisions, no superseded
  versions, no notes on who asked what. A measured figure keeps its date and its source.
- Its diagrams are Mermaid blocks. Change a diagram when the text beside it changes.
- "Candidate (not confirmed)" in the doc marks a proposal. Do not build on one as if it
  were decided. Ask first.
- The names and signatures of Go packages, types, functions and errors under
  `internal/`, and the layout of the tests there, are not candidates: choose them, and
  do not list them in the doc as candidates or under Open questions. Where the doc
  names one that you change, change the doc's text in the same pull request. A name
  that Decisions or Build order states is decided text: ask before you change it.
  What the code does stays a design point, also where the doc states it with such a
  name. The SQL schema and the `plugin` module are not internal in this sense.
- "Not verified", "Not measured", "Not tested", "Inferred" and "From memory" mark
  statements nobody has checked. If your work depends on one, check it first and record
  the result with its date and source.
- "Read second-hand" marks a page that an AI research agent read and reported on. Nobody
  checked the report against the page. If your work depends on one, read the page first.
- A Why cell that says "Not recorded" means no reason was written down. Do not invent
  one. If the reason matters to your change, ask.
- `disco-cli` is the predecessor of this tool. Port none of its code or conventions
  unless the project owner asks.

## Build one step at a time

The doc's "Build order" lists eight steps, and a check for each one. A step is done when
its check passes, not when its code exists.

- Work on the current step only. Do not add a command, a flag, an option or a package
  that a later step owns.
- Do not work out a later step in the doc either. Until the step begins, the doc gains
  only what the current step needs from it, what the project owner decides about it, and
  corrections of what is false.
- Code that talks to a real provider meets one early: run it against the sandbox account
  that the project owner named, as soon as it runs at all, before the review and before
  tests of rarer cases that the doc does not state. A real account shows in minutes what
  a made-up one cannot.
- Say plainly which parts of a step's check pass, which fail and which have not been
  run. "Not run" is a fine answer; "done" for an unrun check is not.
- Where the doc states what the code must do, write the test before the code. Read
  `.claude/rules/testing.instructions.md` before you write any Go file, not only a test:
  it says which parts this covers and what to do where the doc gives no expected result.

## Rules that hold everywhere in this repository

Each rule comes from the doc. The section named in brackets has the reason.

- **`plugin/` imports the standard library only.** [Provider contract, Transports]
- **The core links no cloud SDK.** A provider's code lives in its plugin. [Decisions]
- **A plugin depends on `plugin/` at a tagged version and never on the core.** A change
  to the contract is two steps: tag the module, then raise the version each plugin
  requires. No `go.work` file is committed. [System shape]
- **No `text/template` or `html/template` in any binary**, and nothing else that makes
  the linker keep unused methods. [Binary size]
- **SQL is written by hand.** No ORM. Everything one scan unit produces is written in
  one transaction. [Data model, Operations]
- **Names follow FOCUS** where FOCUS defines a term: `SubAccountId`, never `AccountId`.
  A test rejects the synonyms; do not weaken it to get a name through. [FOCUS mapping]
- **Every record passes the redactor before anything of it is hashed, stored or logged.**
  Plugin output on stderr does too. The redactor of today replaces nothing, so secrets are
  stored as they are. Keep the call, and put no value of a record in a log line, an error
  message or a line of progress. The commands that show resources do print them.
  [Secret redaction, Operations]
- **Never store a credential.** Not in the database, the config file or a log. The core
  stores the resolved identity only. [Decisions, Operations]
- **Text from an account is untrusted.** Names, tags and property values are written by
  whoever can write to the account. Follow the output rules for tables, CSV and the TUI.
  [Operations]
- **No telemetry and no update check.** The core uses the network only to install or
  upgrade a plugin. [Operations]
- **Exit codes are part of the interface.** Their meanings are fixed. [CLI surface]

## What counts as bad code here

In order, worst first. When one fix trades between two items, fix the earlier one.

1. **Code that lies about what happened.** It reports success after doing nothing or the
   wrong thing; it swallows an error; it reads an empty or unreadable result as "none
   exist". For this tool that last one is the worst bug there is: a scan unit that could
   not finish must never look like a complete one, because a complete unit is what lets
   the engine record a resource as deleted. The same goes for a test that passes whether
   the code is right or wrong, and for a comment, doc or name that says something the
   code does not do.
2. **Code that hides or mishandles a failure.** It replaces the real cause with a vague
   message and never logs the cause, or it shows a stack trace, SQL or a raw vendor
   error to the user.
3. **A behaviour change with no test that fails when the change is removed.**
4. **Logic copied into two places that must then agree.** Code that only looks alike,
   and has its own reasons to change, is not a copy.
5. **Code that is hard to read.** Nesting deeper than three levels, a function whose
   purpose does not fit in one sentence, a clever one-liner, a comment that repeats the
   code, a surprising decision with no reason written down.
6. **More than was asked.** A feature, flag or setting nobody requested; dead code; a
   guard that cannot fire; a fallback or retry for a case that should be an error.
7. **Obvious waste.** A query per row, or quadratic work on input with no bound.

Apply this to code you write or change. If you see bad code outside your task, report it
with `file:line` and the item it breaks. Do not fix it unasked.

## Topic rules

| File | Applies to | Covers |
| --- | --- | --- |
| `.claude/rules/pull-requests.instructions.md` | Every pull request | What a description holds, what it leaves out, and its length |
| `.claude/rules/go.instructions.md` | Go source | Doc comments, errors, contexts, concurrency, dependencies |
| `.claude/rules/testing.instructions.md` | Tests | When the test comes first, what a test must prove, golden files, conformance suites, the fake provider |
| `.claude/rules/sqlite.instructions.md` | `internal/store/` | Facts about SQLite and its driver that the store must respect, and the tests that prove it |
| `.claude/rules/plugin-process.instructions.md` | `internal/host/`, `plugin/`, `cmd/` | The child process, reading long lines, signals |
| `.claude/rules/error-messages.instructions.md` | Text shown to a user | What a message must say, and what it must never show |
| `.claude/rules/ci.instructions.md` | `.github/`, `Makefile`, `.golangci.yml` | Where a check lives, pinned tools, what a workflow file may do, speed |
| `.claude/rules/tui.instructions.md` | `internal/tui/` | Bubble Tea: the update loop, drawing, text from the account, keys, colour, logs, tests |

## Branches, commits and pull requests

- Every change is made on a branch cut from `main`: `feature/` for a new capability,
  `bug/` for a fix, `chore/` for everything else (docs, tests, dependencies, tooling).
  It lands by pull request only. Never commit or merge to `main` locally. The one
  exception is the first commit of the repository, which has no branch to come from.
  It holds documents and no Go code, so step 1 below has nothing to run for it.
- Commit subjects follow Conventional Commits, such as `feat(store): add the scan lock`,
  in 50 characters or fewer. The type says what the commit does: `feat:` for a new
  capability, `fix:` for a bug fix, and `docs:`, `test:`, `refactor:`, `build:`, `ci:` or
  `chore:` for the rest.
- Commit or push only when the project owner asks.
- Before every commit, in this order:
  1. `make check` passes. It runs, in both Go modules: a check that `go.mod` is tidy
     and that the modules match `go.sum`, `golangci-lint` with `.golangci.yml`, the
     build, the tests with the race detector, `govulncheck`, and the licence check. And it
     checks the core's size against its budget. Two tests differ in `make check-full`,
     which CI runs on every push to main:
     `.claude/rules/ci.instructions.md`, under Speed, names them. The
     `Makefile` pins the version of each tool. The complexity limit is 15 per function, and nothing outside
     test files is exempt: never silence `gocyclo`, `gocognit` or `funlen` with `nolint`.
     Not in `make check`: `whydeadcode` on each binary, which the design requires of CI.
  2. An adversarial review, described below, has run on the diff. If the review leads
     to a change, run step 1 again before you commit.

## Review before every commit

The project owner asked for this on December 12, 2026, as a standing request. It
allows starting one review agent at a time, for each commit, without asking each time. It does not allow
a workflow, or more agents than the review needs: ask first for those.

- Every change qualifies: code, tests, configuration and docs.
- The reviewer is a fresh agent that is given the change and told to attack it. It is
  not given your conclusion. It may not edit files in the repository.
- The reviewer gets the brief in `.claude/review-brief.md`, with its bracketed parts
  filled and nothing else added. The brief names the verdicts to ask for and the form
  of the report.
- The project owner chose the subjects of the brief's verdicts. When a review should
  ask for more, propose a change to the brief; do not reword one review. A change to
  the brief is reviewed with the brief as it is on `main`.
- A report that skips a verdict, or gives "no issues" with no evidence, is not a pass.
  Send the same brief again.
- A finding is a hypothesis. Reproduce it before you accept it or dismiss it.
- Fix what is real. Report what you dismissed and why.
- Stop when a round finds nothing that changes behaviour or text a user reads. Two
  rounds at most, unless the second finds a serious defect.

## Bugs

- A bug that is reported and that you have confirmed gets a GitHub issue before any fix.
  Confirm first: reproduce it or find it in the code. If it is not a bug, say so.
- The issue stands alone: what was seen, what was expected, how to reproduce it, and the
  cause with its `file:line`.
- The fix is made on a `bug/` branch, and its pull request says `Fixes #n`. Never put a
  closing word beside an issue number you do not mean to close.
- A defect you come across while doing other work is reported, not fixed in the branch
  you are on. It gets an issue once it is confirmed.

## Reporting

- Say what you measured, what you inferred and what you guessed, and keep them apart.
- Never invent a fact, a source or a number. A figure carries its date and how it was
  measured.
- Report a failing check with its output. Do not read a result through a pipe that hides
  the exit status.
