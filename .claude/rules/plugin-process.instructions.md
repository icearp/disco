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
- Where a fact leaves a choice open, the file says "Ask": the choice is the project
  owner's.

## The child process

- After `Start` succeeds, call `Wait` exactly once, from one goroutine. `Wait` "releases
  any resources associated with the Cmd" and "must not be called concurrently from
  multiple goroutines".
- `Wait` closes a pipe that came from `StdoutPipe` or `StderrPipe`. With those it is
  "incorrect to call Wait before all reads from the pipe have completed", and incorrect
  to use `Run`.
- `Wait` does not close a pipe that the caller made with `os.Pipe` and set as
  `Cmd.Stdout`: an `*os.File` is "connected directly to that file". The caller closes
  its own copy of the write end after `Start`. Measured: while the caller held that
  copy, a read never saw the end of the pipe.
- Shut down in the design's order: close the plugin's stdin, then read its stdout to
  the end. With a pipe from `StdoutPipe`, call `Wait` only after that.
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
  never finishes.
  The design decides what follows a broken stream: the engine derives a unit's outcome
  "from how the provider's record stream ended and the typed error it returned", and a
  plugin that stops answering "is killed and restarted". Not designed: how the host
  notices that a plugin has exited while a read is blocked, and how it ends that read,
  during a scan and at shutdown. Ask.
- Once that is answered, a test runs a fake plugin that exits in the middle of a
  request and leaves a child holding its stdout. It shows that the host returns, and
  that the request ends with an error and not with the complete claim.
- `Cmd.Cancel` runs only when the command's context is done. Under `CommandContext` the
  default one kills the process at once. After a `Cancel`, `Wait` returns an error even
  when the process exits with status 0, unless `Cancel` returned `os.ErrProcessDone`.
- `Process.Kill` "only kills the Process itself, not any other processes it may have
  started". Not designed: whether a plugin gets a process group of its own, and who
  receives a Ctrl-C typed at the terminal. Ask before you choose.

## Lines

- Never read the wire with a `bufio.Scanner` at its default size. Its largest token is
  `MaxScanTokenSize`, 64 KiB, and the design, under Open questions, records a measured
  record larger than that. "Scanning stops unrecoverably at EOF, the first I/O error,
  or a token too large to fit in the Scanner.Buffer."
- A reader that only limits bytes, such as `io.LimitedReader`, returns `io.EOF` at its
  limit. A line that is too long must be detected on purpose, and must never read as
  the end of the pipe.
- The design says `MaxRecordBytes` "caps one record", names `ErrRecordTooLarge` for a
  record over it, and sends an error code on the end line of a request's stream. A line
  is an envelope around a record, and a line too long to read its `id` belongs to no
  request. Not designed: the cap on a whole line, whether a line exactly at the cap
  passes, and what the host reports for a line over it. Ask before you write the
  reader.
- Once that is answered, a test feeds the reader a line on each side of the cap, and a
  pipe that closes in the middle of a line. The last gives an error and not a clean
  end.
- The design's check for build step 1 is that "A million fake resources scan twice in
  flat memory". Inferred: a reader that keeps every record of a request in memory
  cannot pass it.

## Signals

- `signal.NotifyContext` turns the first interrupt into a cancelled context. After
  that, "Future interrupts received will not trigger the default (exit) behavior until
  the returned stop function is called."
- The design, under Operations, says a second interrupt exits at once. Two ways give
  that: the code handles the second interrupt itself and exits with a code it chooses,
  or it calls `stop` after the first one, and the second then kills the process as an
  unhandled signal does. Not designed: which, because the design's exit code for an
  interrupt is under Open questions. Ask.
- Call the `stop` function when the work under that context is done, at the latest.
