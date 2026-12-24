---
paths:
  - "**/*.go"
  - "**/go.mod"
---

# Go

## Comments

- Every exported identifier has a doc comment in the form go.dev/doc/comment describes.
  It starts with the identifier's name and says what the thing does, not how. A
  function that returns a boolean "reports whether".
- A doc comment states what a caller cannot see in the signature: whether a type is safe
  for use by several goroutines, whether its zero value is usable, who closes what, and
  which errors a caller can test for.
- A doc comment that states a guarantee is a claim. A test must be able to fail when the
  guarantee is broken. Until one does, do not write the guarantee.
- Inside a function, write no comment unless it gives a reason the code cannot show.
  Never restate the code. Never write a count or a status that will change ("three
  callers", "not used yet"). A `TODO` is the one status allowed, in the form given below.
- A comment that gives a reason says one of three things: why this way and not the
  obvious way, what breaks if someone changes it, or which outside fact forces it. Name
  the fact and where it comes from, such as a section of `docs/architecture.md` or a
  provider's documented behaviour. Test it this way: if the comment were deleted, would
  a careful reader make a mistake? If not, delete it.

  ```go
  // Bad: says what the next line already says.
  // Open the database with immediate transactions.
  db, err := sql.Open("sqlite", path+"?_txlock=immediate")

  // Good: says what goes wrong otherwise, and where the fact comes from.
  // A transaction not marked read-only takes the write lock when it begins. One
  // that begins as a read and writes later fails with SQLITE_BUSY_SNAPSHOT when
  // another connection wrote in between
  // (https://www.sqlite.org/rescode.html#busy_snapshot), and by then half of the
  // scan unit has been read for nothing.
  db, err := sql.Open("sqlite", path+"?_txlock=immediate")
  ```

  The example shows the form of a comment. It does not decide how the store opens its
  database.

- A comment describes the code as it is now. How the code got here belongs in the commit
  message and the pull request: no "used to", "changed from", "fixed the bug where", no
  date of a change and no names. A measured figure still carries the date it was measured. The one exception is a workaround for a fault outside this
  repository: say what the fault is, link to its report, and say what to check before
  the workaround can go.
- A `TODO` is a status, and a status goes stale. Write one only with the number of an
  open issue, as `// TODO(#123): what is missing`, and put the detail in the issue. Do
  not write `FIXME`, `HACK` or `XXX`: fix it, or open the issue.

## Errors

- Check every returned error. `_ =` on an error needs a comment that says why the error
  cannot matter, and "cannot happen" is not a reason.
- Wrap with `%w` and add what this function was doing and with what:
  `fmt.Errorf("open store %q: %w", path, err)`. Do not repeat what the wrapped error
  already says.
- Callers tell errors apart with `errors.Is` and `errors.As`, on a sentinel, a type or a
  code. Never compare or search the message text.
- An error that crosses the plugin boundary carries one of the contract's error codes.
  The core decides what a scan unit's outcome is from the code, never from text.
- An empty result and a failed read are different values. Never turn a failed or partial
  read into an empty list. A unit that did not see everything must not say it did.
- Do not add a fallback or a retry for a case that should be an error. The doc says
  which failures are retried, and how often.
- Log the real cause where it is handled. What the user sees follows
  `error-messages.instructions.md`.

## Contexts and concurrency

- A function that does I/O or can block takes a `context.Context` as its first
  parameter and stops when it is cancelled. Where the design gives a signature in the
  provider contract, the design's signature stands. Do not store a context in a struct. The one exception is the TUI's model, because
  Bubble Tea's `Update` and its commands take no context parameter.
- Every goroutine has an owner that waits for it. Use `sync.WaitGroup.Go` or an
  `errgroup`; never start one that nothing waits for.
- Wait for a state, never for a length of time. No `time.Sleep` to let something finish.
- Run the tests with the race detector, through `make check` or `make check-full`. A
  bare `go test -race ./...` builds neither the crash test nor the million-resource
  test of `internal/endtoend`: the `Makefile` says why at its test targets.

## Style

- `any`, not `interface{}`.
- Return early. Keep the normal path at the left margin and no deeper than three levels.
- A function does one thing that fits in one sentence. Split it when it does not.
- Accept the narrowest interface that the function uses. Define an interface where it is
  used, and only when there is more than one implementation, a test needs one, or the
  design names it, as it does for `Store`.
- No package-level mutable state. Pass dependencies in. One exception, and no other: the
  one registry the design names, for transports.
- No option, flag or parameter that nothing uses.

## Dependencies

- The standard library first. A new module needs a reason that outweighs its size: every
  dependency is weighed against the binary's size budget.
- `plugin/` takes no dependency outside the standard library.
- JSON is put in the design's stored form by the standard library:
  `jsontext.Value.Canonicalize(jsontext.CanonicalizeRawInts(false))`. Write no code of
  disco's own for member order, the form of a number or the escapes of a string. The
  hash form's sorting of lists and the removal of volatile paths are disco's own.
- The option set to `false` keeps integers as written. Never leave it out, and never
  set it to `true`: an integer beyond 2^53 then loses digits. Measured on December 13,
  2026 on Go 1.27.5: 18446744073709551615 came back as 18446744073709552000.
- `Resource.Properties` arrives as raw JSON. Measured the same day: `encoding/json`,
  decoding it into `any` and encoding it again, kept one of two equal member names,
  replaced invalid UTF-8 and rounded that integer, each with no error.
- Not confirmed: where that call runs, and what happens to a duplicate name or invalid
  text in a record's other fields. The design holds candidates that the project owner
  has not confirmed. Ask before you change that code. The removal of volatile
  paths copies the bytes of every value it keeps, numbers included, and a redactor has to
  as well.
- Before a change adds a module to `go.mod`, read the module's licence yourself. Do the
  same for each indirect module the change adds. The allowed licences are MIT, 0BSD,
  BSD-2-Clause, BSD-3-Clause, ISC, Apache-2.0 and MPL-2.0. `make check` has a licence
  check as well, and it has gaps, so it does not replace your reading. It does not see
  an import that the build on the checking machine leaves out: a file for another
  operating system or architecture, a file behind a build tag, a file for cgo switched
  the other way. And it reads one file for a package, the nearest in which it
  recognises a licence, so it does not read another licence file beside or above it. It
  names a text by the licence that the text resembles, so a restriction added to a
  licence's text passes. And it skips a package whose import path ends in `.test`.
- When the licence check fails, ask the project owner. Do not change the `licences`
  target of the `Makefile` or its list. Do not move the import or the code to where the
  check does not look, such as a file for another operating system or a copy of the
  code inside this repository. The design names two exceptions, under
  Dependencies in "Threat model and release integrity". SQLite's own code, which the
  SQLite driver carries, is in the public domain. The check reads the driver's BSD
  `LICENSE` alone, so it says nothing about the code that the driver carries.
  The EPL-2.0 layout engine is allowed in 0.x only. The check has no entry for it yet,
  so ask for that one too.
- A tool that a check depends on is pinned to a version. Never `@latest`.
- When `modernc.org/sqlite` is added or raised, `modernc.org/libc` gets exactly the
  version that the driver's own `go.mod` names. The driver's documentation says so under
  "Fragile modernc.org/libc dependency".
