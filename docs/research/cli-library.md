# Command-line library for the disco core

Measured on December 16, 2026, with Go 1.27.5 on Linux x86-64. The decision is at the end.
The design named cobra 1.9 or later; the user asked on December 16 for alternatives to be
weighed, `subcommands` and the standard `flag` package among them.

## Method

The programs are in `poc/cli-library/`. Each `cmd/<lib>/main.go` is the same small CLI,
written with one library:

- `disco scan start <key>` with a repeatable `--region`, `--concurrency` and `--unit-timeout`;
- `disco scan list`;
- a global `--db` that falls back to `DISCO_DB`.

Every program also calls `heavy.Run`, which links what the core will link anyway: SQLite
(`modernc.org/sqlite` v1.64.0, the version in the product's `go.mod`), Bubble Tea v2.4.1
and Lip Gloss v2.1.1. `cmd/none` links only that, so its size is the baseline.

- Size: `go build -trimpath -ldflags "-s -w"`, then the file size.
- Pruning: `go build -ldflags=-dumpdep | whydeadcode` (aarzilli/whydeadcode, commit
  8d908f77de3a). An empty result means the linker can still drop unused methods.
- Parsing: four command lines through each binary, with `DISCO_DB=env` set:
  `scan start aws --region a --region b --concurrency 3 --db x`,
  `--db x scan start --region a aws`, `scan list` and
  `scan start aws --unit-timeout 5s --db=y`.

## Results

Eleven libraries, with urfave/cli measured twice and cobra again with its doc generator below.

| Library | Version | Size added to the baseline | Pruning | Flags after `<key>`, global flag after the command |
| --- | --- | --- | --- | --- |
| standard `flag` | Go 1.27.5 | 53,248 bytes | kept | yes, with a 12-line loop and `--db` declared again on each command |
| `google/subcommands` | v1.2.0 (September 2019) | 90,112 | kept | **no** as written: `scan start aws --region a` prints the usage and fails. The review agent found that the same 12-line loop makes it pass |
| `spf13/pflag` alone | v1.1.0 | 114,688 | kept | yes, with `--db` declared again on each command |
| `peterbourgon/ff/v4` | v4.0.0-beta.1 (August 2025) | 241,664 | kept | **no**: its flag set stops at the first argument that is not a flag (`flag_set.go:158`) |
| `jessevdk/go-flags` | v1.6.1 | 249,856 | kept | yes |
| `alexflint/go-arg` | v1.6.1 | 327,680 | kept | yes |
| `spf13/cobra` | v1.10.2 (December 2025), with pflag v1.1.0, which the shared module selects; cobra alone requires v1.0.9 | 462,848 | kept | yes |
| `charmbracelet/fang` (wraps cobra) | v1.0.1 | 962,560 | kept | yes |
| `urfave/cli/v3`, built with the tag `urfave_cli_no_template` | v3.15.2 | 1,232,896 | kept | yes |
| `alecthomas/kong` | v1.17.0 | 2,478,080 | **lost**, through `kong.getMethod` from `Parse` | yes |
| `urfave/cli/v3`, built without the tag | v3.15.2 | 2,723,840 | **lost**, through `text/template` in `DefaultPrintHelpCustom` | yes |
| `alecthomas/kingpin/v2` | v2.4.0 | 2,908,160 | **lost**, through `text/template` | yes |

The baseline is 8,577,287 bytes. Built without the baseline, the whole stripped program
was 1,618,080 bytes with `flag` and 2,543,879 bytes with cobra.

`urfave/cli/v3` without the tag, measured again (`cmd/urfave-own-help`) with both
`cli.HelpPrinter` and `cli.HelpPrinterCustom` replaced in `main`: pruning was still lost,
through the same function. The package variables' initial values keep it reachable. The
tag `urfave_cli_no_template` is the documented fix: its README says the default help and
fish completion are then rendered without `text/template`, and that help templates can no
longer be customized. I missed it in my first pass; the review agent found it, and I
reproduced its result. kong and kingpin have no such tag: their only build constraints
are for terminal width, in both.

Not measured: fang v2 (`charm.land/fang/v2` v2.1.0, released December 7, 2026).

## What each library brings, read in its module source

Licences are named from the first lines of each licence file; the full text was not read.

| Library | Licence | Shell completions | Reference docs | Flag from an environment variable |
| --- | --- | --- | --- | --- |
| `flag`, `pflag` | BSD-style | none | none | none |
| `subcommands` | Apache-2.0 | none | none | none |
| `go-arg` | BSD-style | none | none | `env:` tag |
| `go-flags` | BSD-style | bash only, through `GO_FLAGS_COMPLETION=1` | man pages (`man.go`) | `env:` tag |
| cobra | Apache-2.0 | bash, zsh, fish, PowerShell, with values computed at run time (`ValidArgsFunction`, `RegisterFlagCompletionFunc`) | `cobra/doc`: Markdown, man, YAML, reST | none for flags; it reads `<ROOT>_ACTIVE_HELP` and `<ROOT>_COMPLETION_DESCRIPTIONS` itself |
| fang | MIT | cobra's | man pages, through `muesli/mango-cobra` | none |
| kong | MIT | none in the module | none in the module | `env:` tag |
| `urfave/cli/v3` | MIT | bash, zsh, fish, PowerShell, with values computed at run time (`ShellComplete`) | a separate module, `urfave/cli-docs/v3` (v3.2.0, October 2025) | `Sources: cli.EnvVars(...)` |

`go-flags` reads struct tags but also has `Group.AddOption` for options added at run time.
`ff/v4` reads `DISCO_` variables with `WithEnvVarPrefix`, and its only v4 release is a
beta. kingpin's own description on awesome-go says kong supersedes it.

cobra with `cobra/doc` linked, writing Markdown and man pages (`cmd/cobra-doc`): pruning
was kept, and it added 819,200 bytes to the baseline, 356,352 more than cobra alone. A
reference-page generator can be a separate program, so the core need not pay that.

## Screen of the awesome-go list

The user pointed to https://awesome-go.com/standard-cli/ (read December 16, 2026) and
asked that libraries without recent commits and with few GitHub stars be left out. My
thresholds, not the user's: a commit on the default branch after December 16, 2025, and
at least 1,000 stars. Stars and the last commit are from the GitHub API on December 16,
2026.

Three rows are not on the page: google/subcommands, which the user named; and ff and
fang, which I added.

| Library | Stars | Last commit | Kept |
| --- | --- | --- | --- |
| spf13/cobra | 44,965 | 2026-12-12 | yes |
| urfave/cli | 24,335 | 2026-12-16 | yes |
| alecthomas/kingpin | 3,566 | 2026-12-12 | yes |
| alecthomas/kong | 3,220 | 2026-12-11 | yes |
| spf13/pflag | 2,790 | 2026-12-12 | yes |
| jessevdk/go-flags | 2,693 | 2026-10-10 | yes |
| alexflint/go-arg | 2,301 | 2026-11-14 | yes |
| charmbracelet/fang (not on the page) | 1,970 | 2026-12-07 | yes |
| carapace-sh/carapace | 1,516 | 2026-12-15 | yes, but it adds completion to cobra and parses nothing |
| peterbourgon/ff (not on the page) | 1,445 | 2026-10-26 | yes |
| integrii/flaggy | 954 | 2025-10-04 | no |
| mow.cli, mkideal/cli, argparse, climax, clir, commandeer, acmd, cmdr, teris-io/cli, gocmd, go-getoptions, boa, mcli, posener/cmd, hashicorp/cli, orpheus, structcli, bobg/subcmd, flash-flags, getopt, goopt | 5 to 882 | 2020 to 2026 | no |
| google/subcommands (not on the page) | 799 | 2025-09-15 | no, and the repository is archived |

The list's other entries are not command-line parsers: line editors, shells, prompts and
applications. google/subcommands was measured before the screen.

## Where the measurements leave each library

- Out on pruning, each adding 2.5 to 2.9 MB to the core: kong and kingpin.
- Out on parsing: `ff/v4` refuses flags after `<key>`, which CLI surface writes as
  `scan start <key> [--region ID]...`.
- Out because its repository is archived: `subcommands`.
- Left: the standard `flag` package, `pflag`, `go-flags`, `go-arg`, cobra, fang and
  `urfave/cli/v3` with its tag. Of these, only cobra, fang and `urfave/cli/v3` complete
  in four shells.

## Inferred, not tested

- Provider options are generated at run time from the descriptor that the install
  cached (CLI surface). A library that builds commands in code can add those flags at
  start-up: `flag`, `pflag`, cobra, `urfave/cli`. A library that reads struct tags
  (`go-arg`, kong) has no natural place for flags that are known only at run time.
- Env-var fallback with cobra or `pflag` is one function: after parsing, set each flag
  that was not given from its `DISCO_` variable.
- The design accepts that Betterleaks, linked in build step 2, may switch off pruning in
  the core (Binary size). If it does, pruning stops telling the libraries apart. Their
  sizes would still differ.

## Decided on December 16, 2026

The user chose cobra twice, in two question dialogs.

1. The first dialog offered cobra, `pflag` with hand-written dispatch, the standard
   `flag` package and fang. It said, wrongly, that `urfave/cli` turns pruning off and
   adds 2.7 MB, and that only cobra completes in four shells with run-time values.
2. After the review agent's finding, the second dialog corrected both points and offered
   cobra or `urfave/cli/v3` with its tag. The user chose cobra again.

My recommendation both times was cobra. It is about 770 KB smaller than `urfave/cli/v3`.
It needs no build tag that a build could forget, and it writes reference pages from its
own module. Its cost is a hand-written fallback to the `DISCO_` environment variables.
The design's earlier reason, that cobra keeps the linker's pruning, was true but did not
set it apart from `flag`, `pflag`, `go-arg`, `go-flags` or `urfave/cli/v3` with its tag.
