# Research write-ups

These seven files are the research behind `docs/architecture.md`. They were written while
the design was worked out, and they are records: they are not kept up to date.

- **The design wins.** Where a write-up and `docs/architecture.md` differ, the design is
  right. A write-up shows how a figure was measured and what was tried on the way.
- **They keep their history.** Unlike the design, a write-up says who decided what and
  when. "The user" is the project owner. "I" is the Claude session that did the work.
- **Paths that are not in this repository.** The write-ups came from a research folder
  called the handoff folder. `findings/` there is this folder. `findings/raw/`,
  `scripts/`, `poc/`, `inputs/`, `architecture-snapshot.md` and `HANDOFF.md` exist
  only in the handoff folder: raw output from the test accounts is never committed, and
  the scripts and prototypes are throwaway code.
- **Nothing private.** No account ID of the project owner's appears here. The 12-digit
  numbers are documentation examples or public AWS accounts. One AWS profile name and
  one test role name were taken out of `generator-spike.md` when it was copied. The
  profile name `sandbox` is still there: it is the name of a disposable test account's
  profile and a generic word.

| File | What it holds |
| --- | --- |
| `generator-spike.md` | The throwaway Python generator: its rules, each pass, and every measurement against the sandbox account |
| `resource-id-options.md` | The options weighed for one ResourceId format |
| `plugin-signing.md` | What verifying a Sigstore attestation costs in binary size, and a review of the plugin trust design |
| `relationship-types.md` | What was measured about relationships between resources, and what the predecessor tool's typing showed. The detailed review of that private repository was left out |
| `cloudcontrol-poc.md` | Measurements of AWS Cloud Control as a scan source |
| `aws-source-checks.md` | Live checks of the AWS source map |
| `cli-library.md` | Size, linker pruning and parsing of eleven command-line libraries, measured against the core's other dependencies |
