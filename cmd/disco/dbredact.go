package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/icearp/disco/internal/app"
)

func (p *program) dbRedact() *cobra.Command {
	var command *cobra.Command
	command = &cobra.Command{
		Use: "redact", Short: "Redact again what is stored, with the rules and secret paths of now",
		Long: "Redact again every stored version of a resource and every change, with the redaction rules of\n" +
			"this disco and the secret paths that each plugin declared last. It logs no change. It then\n" +
			"rewrites the database file, which can need free disk space of twice the size of the file.",
		Args: cobra.NoArgs,
		RunE: p.reads([]string{asTable, asJSON}, func(ctx context.Context, database *app.Database, _ []string) error {
			rules, err := app.LoadRules()
			if err != nil {
				return err //nolint:wrapcheck // it says what failed
			}
			redacted, err := database.Redact(ctx, rules)
			if err != nil {
				return p.notRedacted(ctx, err, redactCommand(command.Flags()))
			}
			return p.sayRedacted(redacted)
		}),
	}
	return command
}

// redactCommand returns the command that redacts the database of a command line.
func redactCommand(flags *pflag.FlagSet) string {
	return app.ShellCommand(append([]string{"disco", "db", "redact"}, given(flags, "db", "config")...))
}

// notRedacted says why db redact did not get to its end, and sets the exit code. again
// is the command to run it again.
func (p *program) notRedacted(ctx context.Context, err error, again string) error {
	kept := "Nothing was changed. To redact, run:\n  "
	if errors.Is(err, app.ErrUnfinished) {
		kept = "The secrets are replaced, but unused parts of the database file can still hold copies of them. To remove those, run:\n  "
	}
	kept += again
	if scan, runs := errors.AsType[*app.RunningError](err); runs {
		p.say("error: scan %d runs, and was last heard of at %s. Nothing was changed. Run this when that scan has ended:\n  %s",
			scan.ScanId, scan.Heartbeat.Format(time.RFC3339), again)
		p.code = exitLocked
		return nil
	}
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		p.say("Interrupted. %s", kept)
		p.code = exitInterrupted
		return nil
	}
	p.sayError("", err, kept)
	p.code = exitError
	return nil
}

func (p *program) sayRedacted(redacted app.Redacted) error {
	if p.globals.output.value == asJSON {
		if err := printJSON(p.stdout, redacted); err != nil {
			return fmt.Errorf("print what was redacted: %w", err)
		}
		return nil
	}
	_, err := fmt.Fprintf(p.stdout, "Versions: %s of %s changed\nDiffs: %s of %s changed\n",
		grouped(redacted.VersionsChanged), grouped(redacted.Versions), grouped(redacted.DiffsChanged), grouped(redacted.Diffs))
	if err != nil {
		return fmt.Errorf("print what was redacted: %w", err)
	}
	return nil
}

// warnOfOldRedaction says so where something stored was redacted with other rules, or
// with fewer secret paths, than a record is now.
func (p *program) warnOfOldRedaction(ctx context.Context, database *app.Database, rules *app.Rules, flags *pflag.FlagSet) error {
	// An interrupt ends the scan, and not the look at what it left.
	needed, err := database.NeedsRedaction(context.WithoutCancel(ctx), rules)
	if err != nil {
		return fmt.Errorf("see whether what is stored needs to be redacted again: %w", err)
	}
	if needed {
		p.say("warning: the database can hold secrets that disco would redact now, from before its rules or a plugin's secret paths changed. To redact them, run:\n  %s",
			redactCommand(flags))
	}
	return nil
}
