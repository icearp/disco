---
paths:
  - "cmd/**"
  - "internal/app/**"
  - "internal/tui/**"
  - "internal/host/**"
---

# Messages shown to a user

This covers every line a person reads: errors, warnings, refusals and prompts, on the
command line and in the TUI.

## What a message says

A message answers three questions, in this order:

1. **What happened**, in terms of what the user asked for.
2. **What caused it**, as far as disco knows: the file, the plugin, the Sub Account or
   the setting involved, by name.
3. **What to do next.** Where a command fixes it, print that command in full, ready to
   run. A refusal names the setting or flag that would allow the action.

Examples of the shape, from rules the design sets:

- Expired credentials: name the identity, say that the finished units are kept, and
  print the `scan start` line of the scan, with the flags of `scan start` that it was
  given, to run after signing in again.
- A plugin that speaks another major version of the contract: say which side to
  upgrade.
- A plugin signed with a key the core does not embed: name the plugin upgrade command.

## Rules

- Use the words the user sees elsewhere: the command names, the flag names and the FOCUS
  terms. No internal names of packages, functions or tables.
- A message about bad input names the rule the input broke and shows the value given.
- Never show a stack trace, SQL, or a provider's raw error text as the message. Put the
  cause in the log, where `--log-level` reaches it.
- Never print a secret or a credential, in a message or in a log. Text that came from a
  plugin passes through the redactor first, which replaces nothing until redaction is
  built: do not take text that has passed it for safe.
- Text from an account is untrusted. Strip control characters before printing it.
- Say only what the code knows. "Not found" and "could not read" are different facts: do
  not print one for the other. Do not guess at a cause.
- A message is a claim about the code. When the behaviour changes, change the message in
  the same commit, and check each command a message prints by running it.
- On the command line, errors and warnings go to stderr. Output a script may parse goes
  to stdout, and an error never changes its shape. While the TUI runs, a message is
  drawn in the TUI and nothing is written to stdout or stderr:
  `.claude/rules/tui.instructions.md` says why.
- The exit code matches the message. The codes and their meanings are fixed in the
  design.

## Tests

- A test asserts the error's type or code and the exit status, not the wording.
- Where a message prints a command, a test runs that command.
