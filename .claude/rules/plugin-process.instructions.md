---
paths:
  - "internal/host/**"
  - "plugin/**"
  - "cmd/**"
---

# Starting a plugin and reading its lines

`docs/architecture.md`, under Provider contract and Transports, decides what crosses the
pipes and in what order. This file holds facts about Go's standard library that the
code must respect, and the tests those facts demand.

- The quotations are from the documentation of Go 1.27.5, read with `go doc` on
  December 12, 2026.
- "Measured" means measured on December 13, 2026 with Go 1.27.5 on Linux.
- "The design decides" marks a choice that a fact left open and that
  `docs/architecture.md` settles. Where a fact leaves a choice open that the design
  does not settle, ask the project owner.

## The child process

- After `Start` succeeds, call `Wait` exactly once, from one goroutine. `Wait` "releases
  any resources associated with the Cmd" and "must not be called concurrently from
  multiple goroutines".
- `Wait` closes a pipe that came from `StdoutPipe` or `StderrPipe`. With those it is
  "incorrect to call Wait before all reads from the pipe have completed", and incorrect
  to use `Run`. The host uses neither: the design has it make its own pipes.
- `Wait` does not close a pipe that the caller made with `os.Pipe` and set as
  `Cmd.Stdout`: an `*os.File` is "connected directly to that file". The caller closes
  its own copy of the write end after `Start`. Measured: while the caller held that
  copy, a read never saw the end of the pipe.
- Shut down in the design's order: close the plugin's stdin and wait for the plugin
  to exit. Only then stop reading its stdout: when it ends, or when the drain time
  below has passed. Not designed: how long that wait for the exit may last before the
  host kills the plugin's group. Ask.
- The plugin's stdin is a pipe too, never another kind of `io.Reader`. For that kind
  "Wait does not complete until the goroutine stops copying".
- When the host closes its own end of a pipe, a read blocked on it fails: pending reads
  "return immediately with an ErrClosed error" (`os.File.Close`). A read that fails is
  a broken pipe. Never treat it as the clean end of the pipe.
- A plugin that starts a process of its own can exit and leave that process holding the
  write end. A read then sees no end until that process closes it, or the host closes
  its own end. Measured with both kinds of pipe.
- When `Cmd` copies a stream itself, as it does for a `Stderr` that is not an
  `*os.File`, `Wait` "does not complete until the goroutine reaches EOF or encounters
  an error or a nonzero WaitDelay expires". The design sends plugin stderr through the
  redactor. Measured with a child left holding the pipes: with `WaitDelay` zero, `Wait`
  returned only when that child exited, and with `WaitDelay` set it returned
  `ErrWaitDelay` after the delay.
- `WaitDelay` by itself ends no read. Its timer "starts when either the associated
  Context is done or a call to Wait observes that the child process has exited".
  Measured with a pipe from `StdoutPipe` and no call to `Wait`: a done context and the
  delay ended the blocked read only when `Cmd` was also copying a stream.
- So with a child left holding stdout, reading to the end and then calling `Wait`
  never finishes. The design decides, under Transports: the host makes the stdout and
  stderr pipes itself with `os.Pipe`, one goroutine calls `Wait`, and after the plugin's
  exit the host closes its ends once a short drain time has passed. The requests still
  open then end as for a plugin that died.
- A test runs a fake plugin that exits in the middle of a request and leaves a child
  holding its stdout. It shows that the host returns, and that the request ends with an
  error and not with the complete claim.
- `Cmd.Cancel` runs only when the command's context is done. Under `CommandContext` the
  default one kills the process at once. After a `Cancel`, `Wait` returns an error even
  when the process exits with status 0, unless `Cancel` returned `os.ErrProcessDone`.
- `Process.Kill` "only kills the Process itself, not any other processes it may have
  started". The design decides: each plugin starts in a process group of its own, a
  kill goes to the whole group, and on a second interrupt the core kills every
  plugin's group before it exits. A test shows that a process the fake plugin started
  is gone after the host has killed the plugin.

## Lines

- Never read the wire with a `bufio.Scanner` at its default size. Its largest token is
  `MaxScanTokenSize`, 64 KiB, and the design, under Open questions, records a measured
  record larger than that. "Scanning stops unrecoverably at EOF, the first I/O error,
  or a token too large to fit in the Scanner.Buffer."
- A reader that only limits bytes, such as `io.LimitedReader`, returns `io.EOF` at its
  limit. A line that is too long must be detected on purpose, and must never read as
  the end of the pipe.
- The design says `MaxRecordBytes` "caps one record", and a line is an envelope around
  a record. The design decides, under Transports: the `plugin` module checks a record
  against `MaxRecordBytes` before it sends one, and the host accepts a line of up to
  `MaxRecordBytes` plus an allowance for the envelope, that length included. A longer
  line belongs to no request, so the host kills the plugin.
- A test feeds the reader a line of exactly that length, which passes, and a line one
  byte longer, for which the reader returns its own error for a line too long. A pipe
  that closes in the middle of a line gives an error and not a clean end.
- A test of the `plugin` module shows that a record over `MaxRecordBytes` is not sent,
  and that its request ends with `RecordTooLarge`.
- The design's check for build step 1 is that "A million fake resources scan twice in
  flat memory". Inferred: a reader that keeps every record of a request in memory
  cannot pass it.

## Signals

- `signal.NotifyContext` turns the first interrupt into a cancelled context. After
  that, "Future interrupts received will not trigger the default (exit) behavior until
  the returned stop function is called."
- The design decides, under Operations: the core handles the second interrupt itself,
  kills every plugin's process group and exits. A run that an interrupt stopped exits
  with code 130 after either interrupt. Never call `stop` to let a second interrupt
  kill the process.
- Call the `stop` function only when the work under that context is done and every
  plugin is gone. After `stop`, an interrupt kills the core at once, and no plugin's
  group is killed.
