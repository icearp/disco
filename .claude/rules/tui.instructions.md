---
paths:
  - "internal/tui/**"
---

# The terminal interface (TUI)

The TUI is built on Bubble Tea v2, Bubbles v2 and Lip Gloss v2, from Charm. The import
paths are `charm.land/bubbletea/v2`, `charm.land/bubbles/v2` and `charm.land/lipgloss/v2`.
The three are upgraded together.

The API names below were read from Charm's documentation on December 12, 2026, when the
latest Bubble Tea was v2.3.0. Check a name against the version `go.mod` pins before you
rely on it. The last section says where each rule comes from.

## What the design fixes

`docs/architecture.md`, sections "TUI" and "Diagram export", has the detail.

- The TUI calls `internal/app` only. It never reaches the store, the engine or a plugin
  directly, so it cannot drift from the command line.
- Every action maps to one CLI command, and the TUI can show that command. A test runs
  each one.
- Browsing keeps working while a scan writes.
- The relationship diagram stays readable in a terminal of 80 columns by 24 rows.

## Versions

- Require Bubble Tea v2.1.3 or later. That release fixed a crash on a malformed escape
  sequence, and its notes say to upgrade "if you render untrusted text". This TUI shows
  names and tags written by whoever can write to the account.
- A release note that names a security fix is a reason to upgrade now, not at the next
  convenient moment.

## The update loop

Bubble Tea runs one loop: a message arrives, `Update` returns a new model and maybe a
command, then `View` draws. The interface is only as fast as `Update` and `View`.

- `Update` and `View` do no I/O and never block. No database read, no file read, no
  network call, no sleep, no wait on a channel or a lock.
- I/O goes in a command (`tea.Cmd`): a function that does the work and returns a
  message. Bubble Tea runs it in its own goroutine. Do the work inside the innermost
  function, because that is the part that runs off the loop.
- Every call into `internal/app` is I/O. Make it from a command.
- Change the model only in `Update`, and return the changed model. Never change it from
  a goroutine or from inside a command: that is a data race, and `View` may draw the old
  state.
- `tea.Batch` runs commands at the same time and promises no order of results. Where
  order matters, use `tea.Sequence`, or write the code so that order does not matter.
  Never rely on two batched results arriving in the order they were started.
- Scan progress comes from the application layer as a stream of events. Read it with a
  command that waits for the next event, returns it as a message, and is issued again
  from `Update`. `Program.Send` is for code outside the program; do not use it to pass a
  message between parts of the TUI.
- Do not use a command only to send a message to another part of the model. Call the
  function.
- A command takes the context it needs and stops when the context is cancelled.

## Drawing

- `View` returns a `tea.View`. The alternate screen, the mouse mode, the cursor and the
  window title are fields set on it each time. There are no commands or program options
  for them in v2.
- `View` is a pure function of the model. It reads nothing else and changes nothing.
- Keep the size from `tea.WindowSizeMsg` in the model. It arrives once at the start and
  again on every resize. Pass the size down to every child that draws.
- Never hard-code the height or width of something another piece of code draws. Measure
  the rendered block with `lipgloss.Height`, `lipgloss.Width` or `lipgloss.Size`, and
  size the rest from that. A border or a wrapped line changes the answer.
- Give a Bubbles component its size with `SetWidth` and `SetHeight`.
- Handle a terminal smaller than the layout needs. Draw less; never panic and never draw
  past the edge.

## Text from the account

- Strip control characters and escape sequences from every name, tag and property value
  before it reaches a style, a table cell or a diagram label. Do it in one function that
  every view calls.
- Measure such text with Lip Gloss, not with `len`. A wide character takes two cells.
- Truncate by cells, after stripping, and show that the text was cut.

## Keys and help

- Match key presses on `tea.KeyPressMsg`.
- Define each binding once, with `key.NewBinding`, in a key map. Match with
  `key.Matches`. Never compare key strings scattered through `Update`.
- The help line is generated from the key map with the Bubbles `help` component, so the
  help cannot disagree with the keys.
- `ctrl+c` always quits. `q` and `esc` go back or quit unless a text field has the
  focus.

## Colour and style

- A Lip Gloss style is a plain value. There is no global renderer. Build the styles in
  one place and pass them down.
- Bubble Tea lowers colours to what the terminal supports, and removes them when the
  output is not a terminal. Do not detect the colour profile by hand.
- For light and dark terminals, return `tea.RequestBackgroundColor` from `Init`, and
  rebuild the styles when `tea.BackgroundColorMsg` arrives, from `msg.IsDark()`.
- Never carry meaning by colour alone. An outcome such as `Failed` or `Denied` also
  shows as a word or a symbol, so that `--no-color` loses nothing.

## Models

- The root model routes messages and composes the screen. Each view of the design (Home,
  Scan, Resources, Changes, Quotas) is a child model with its own `Init`, `Update` and
  `View`.
- The root handles global keys and the window size first, sends a key to the view that
  has the focus, and sends the window size to every child.
- A child reports what happened with a message. It does not reach into its parent or a
  sibling.

## Logs and the terminal

- While the program runs it owns the terminal. Nothing else may write to stdout or
  stderr: no `fmt.Print`, no logger aimed at the terminal. A stray write corrupts the
  screen.
- Where logs go while the TUI runs is not decided: `docs/architecture.md` lists it under
  Open questions, for build step 5. Until then, do not pick a place. Ask.
- To debug, write messages to a file and follow it from a second terminal. Attach a
  debugger in headless mode, because the program holds stdin and stdout.

## Leaving

- `Program.Run` returns an error for an interrupt (`tea.ErrInterrupted`), a kill or a
  cancelled context (`tea.ErrProgramKilled`) and a recovered panic
  (`tea.ErrProgramPanic`). Tell them apart with `errors.Is`. The design gives code 130
  to a run that an interrupt signal stopped. It gives none yet for a kill, for a panic,
  or for quitting the TUI with `ctrl+c`, which is a key there and no signal:
  `docs/architecture.md` lists these under Open questions. Ask before you choose one.
- Leave panic catching on. It is what restores the terminal.
- A scan that is running when the user quits is cancelled the way the design says, not
  abandoned.

## Tests

`testing.instructions.md` applies. These are the points special to a TUI.

- Test logic without a terminal: build the model, call `Update` with a message, and
  assert on the returned model and command.
- Test a whole flow with `teatest` (`github.com/charmbracelet/x/exp/teatest/v2`): send
  keys with `Send` and `Type`, wait for text with `WaitFor`, then check `FinalModel` or
  `FinalOutput`. The package is experimental and may change without notice, so pin its
  version.
- Make output the same on every machine. Fix the size with `tea.WithWindowSize` and the
  colour profile with `tea.WithColorProfile`. Test at 80 by 24, the size the design
  names.
- Wait for text with `WaitFor`, with a deadline. Never sleep.
- A golden file of a screen is reviewed like code. Mark golden files in `.gitattributes`
  with `*.golden -text`, so that Git does not rewrite their line endings.
- Test the refusals: a terminal too small, a store read that fails, an empty inventory,
  a name full of escape sequences.

## Where these rules come from

- **Charm's documentation**: the commands, `tea.Batch` and `tea.Sequence`,
  `Program.Send`, `tea.View`, the window size message, measuring with Lip Gloss, key
  bindings and help, styles and colour, the errors of `Run`, panic catching, logging to
  a file, the debugger, the test options and `teatest`, and the security fixes.
  Pages: the Bubble Tea README, its v2 upgrade guide, its commands tutorial, its package
  reference and its release notes; the Lip Gloss and Bubbles READMEs and upgrade guides.
- **The design**: the first section, stripping control characters, and the exit codes.
- **A community article**, "Tips for building Bubble Tea programs" (2024, written for
  v1): the tree of models, changing the model only in `Update`, and measuring instead of
  hard-coding sizes.
- **Not from any of those; proposed here and not confirmed by the project owner**: the
  quit keys, never carrying meaning by colour alone, one function that strips account
  text, truncation by cells, the event-stream pattern for scan progress, testing `Update`
  directly, and the list of refusals to test.
- **From a copy of a Charm blog post written for v1**: the `.gitattributes` line. The
  post on Charm's own site could not be loaded.
