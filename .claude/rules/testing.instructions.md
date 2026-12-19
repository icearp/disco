---
paths:
  - "**/*_test.go"
  - "**/testdata/**"
---

# Testing

## Write the test first where the design gives the answer

Where `docs/architecture.md` states what the code must do, the test is written before
the code. This holds for the change rules, the canonical form, the wire protocol and the
contract's error codes, the store, and each line of a build step's "Done when" check.

1. Write the test from the design's text, not from code you have in mind. Name the
   section it comes from in the test's doc comment.
2. Run it and see it fail for the reason you expect. A test that fails only because it
   does not compile has not been seen to fail yet: add the empty function, and run it
   again.
3. Write the least code that makes it pass.
4. Tidy the code with the test passing.

Why: a test written after the code tends to repeat what the code does, mistakes
included. A test written from the design is a second, independent statement of the rule.

- If the design does not say what the result should be, do not guess one into a test.
  Stop and ask: it is a gap in the design.
- Where no expected result can be stated up front, explore first. This covers the
  diagram layout and how the TUI looks. Build a throwaway spike, learn what the result
  should be, discard the spike, then write the tests before the real code. Spike code is
  never merged.
- A bug fix starts with a test that fails because of the bug.

## What a test must prove

- See every new test fail once before you trust it. Break the code it guards, or write
  the test first, and check that it fails for the reason you expect.
- A behaviour change comes with a test that fails when the change is taken out.
- Test what a caller can observe: a returned value, a stored row, a line of output, an
  exit code. Do not pin a test to internals that a harmless refactor would move.
- Assert on an error's type or code with `errors.Is` or `errors.As`, never on its text.
- Test the refusal as well as the success. For each rule, one case where it applies and
  one where it must not. In this codebase the cases that must not happen matter most: a
  stream that ends without its complete claim, or with a wrong record count, deletes
  nothing.
- Assert the whole result where it is small. A check for one field passes while the
  others are wrong.
- A test that cannot fail is worse than no test. Watch for an assertion inside a loop
  that never runs, a check that some text is absent when that text no longer exists
  anywhere, and a subject replaced by its own mock.

## Fakes and mocks

- Replace only what the test cannot own: a cloud, the network, the clock. The core's
  tests use the fake provider, in-process, and need no credentials. A test that must
  kill or restart a plugin runs the same fake provider as a plugin executable.
- Use the real SQLite store. Do not mock the `Store` interface.
- The golden tests for the change rules run twice. They run against `internal/change`
  alone, which needs no store. They also run through the `Store` conformance suite, so
  a second backend must pass the same tests.
- One conformance suite runs against every transport. A new transport passes the same
  suite, unchanged.

## Golden files

- A golden file is reviewed like code. Read the diff before you accept a regenerated
  file, and say in the change what moved and why.
- Never regenerate a golden file to make a failing test pass without knowing why it
  failed.
- A tool that writes a file can replace a JSON escape, a backslash and `u` with four
  hex digits, by the character it stands for. The input then tests nothing about
  escapes. Measured on December 13, 2026: four inputs of a probe lost their escapes this
  way. A test whose input must hold an escape asserts that the bytes it feeds in hold
  a backslash. A search of the source file is not enough: Go's own string syntax can
  hold the escape while the bytes do not.
- Nothing from a real account goes into `testdata/`. Test data is made up. Account
  numbers are the ones AWS uses in its own documentation: `123456789012`, `111122223333`
  and `444455556666`.

## Time, order and chance

- No `time.Sleep`. Wait for a state with a deadline, or inject a clock.
- A test does not depend on map order, on the order tests run in, or on another test's
  leftovers. Use `t.TempDir()` for files.
- A test that uses random input logs its seed, so a failure can be run again.
- CI speed is a goal of the project. Every test runs in full: on every pull request,
  or on every push to main for the tests that `.claude/rules/ci.instructions.md` names
  under Speed, but for those that need the live sandbox or a platform disco is not yet
  built for. Prefer the faster way to the same proof, and never cut what a test proves
  to save time.
- The crash test kills the core and the plugin at random points many times. A failure
  there is a real bug until proven otherwise. Do not rerun it until it passes. It tests
  a crash of the process, never a power cut: `.claude/rules/sqlite.instructions.md`,
  under What a test can prove, gives SQLite's own words.

## Reading results

- Read a test run's exit status directly. Do not pipe the run through `tail` or `grep`
  and then trust what is left.
- An exit status of 0 does not show that a test ran. A package with no test files
  prints `?` and `[no test files]`. A run whose `-run` pattern matches nothing prints
  `ok` and `[no tests to run]`. A package whose every test was skipped prints `ok`.
  Check that the tests you wrote ran: run them with `-v` and look for their names. A
  result marked `(cached)` is an earlier run; use `-count=1` when you need a new one.
- Report skipped tests as skipped, with the reason.
