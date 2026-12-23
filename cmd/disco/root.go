package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/icearp/disco/internal/app"
)

// The forms of what a command prints on stdout.
const (
	asTable     = "table"
	asJSON      = "json"
	asJSONLines = "jsonl"
	asCSV       = "csv"
)

// globals are the values of the global flags.
type globals struct {
	database        path
	allowUnverified bool
	output          string
	csvRaw          bool
	quiet           bool
	logLevel        string
	logFormat       string
}

// path is the value of a flag that takes a path. An empty one is an error: a script gives
// it for a variable that is not set, and disco would work on another file than the one
// that was meant.
type path string

func (p *path) String() string { return string(*p) }

func (p *path) Set(value string) error {
	if value == "" {
		return errors.New("it takes a path, and this one is empty")
	}
	*p = path(value)
	return nil
}

// Type is how the help names the value.
func (p *path) Type() string { return "string" }

// add adds the global flags to a set. The names of those that change what a scan does
// are in forScan.
func (g *globals) add(flags *pflag.FlagSet) {
	flags.Var(&g.database, "db", "the database `PATH` (default: disco.db in disco's data folder)")
	flags.BoolVar(&g.allowUnverified, "allow-unverified-plugins", false, "run a plugin that disco cannot verify as first-party")
	flags.StringVar(&g.output, "output", asTable, "the `FORM` of what is printed: table, json, jsonl or csv")
	flags.BoolVar(&g.csvRaw, "csv-raw", false, "leave a CSV cell as it is that a spreadsheet would run as a formula")
	flags.BoolVar(&g.quiet, "quiet", false, "print no progress")
	flags.StringVar(&g.logLevel, "log-level", "warn", "the lowest `LEVEL` that is logged: debug, info, warn or error")
	flags.StringVar(&g.logFormat, "log-format", "text", "the `FORM` of the log: text or json")
}

// checkOutput refuses a form of output that a command does not have.
func (g *globals) checkOutput(forms ...string) error {
	if !slices.Contains(forms, g.output) {
		return fmt.Errorf("--output is %q, and takes %s here", g.output, strings.Join(forms, ", "))
	}
	return nil
}

// forScan names the global flags that change what a scan does. The command to run a
// scan again carries them.
func forScan() []string { return []string{"db", "allow-unverified-plugins"} }

// fromEnvironment gives each flag that the command line does not have the value of its
// environment variable, as DISCO_LOG_LEVEL is that of --log-level. The flag does not
// count as given then.
func fromEnvironment(flags *pflag.FlagSet) error {
	var failed error
	flags.VisitAll(func(flag *pflag.Flag) {
		variable := "DISCO_" + strings.ToUpper(strings.ReplaceAll(flag.Name, "-", "_"))
		value := os.Getenv(variable)
		if flag.Changed || value == "" {
			return
		}
		if err := flag.Value.Set(value); err != nil {
			failed = errors.Join(failed, fmt.Errorf("the environment variable %s is %q, which --%s does not take: %w", variable, value, flag.Name, err))
		}
	})
	return failed
}

// root returns the tree of commands.
func (p *program) root() *cobra.Command {
	root := &cobra.Command{
		Use:           "disco",
		Short:         "Inventory the resources of cloud accounts",
		SilenceErrors: true, // execute prints them
		SilenceUsage:  true, // an error says what to do, and the usage would bury it
	}
	root.SetOut(p.stdout)
	root.SetErr(p.stderr)
	p.globals.add(root.PersistentFlags())
	root.AddCommand(group("scan", "Scan accounts, and read what scans did", p.scanStart(), p.scanList(), p.scanShow(), p.scanUnits()))
	return root
}

// group returns a command that only holds others. Alone it prints its help. By default
// cobra does that also for a name that none of them has, and exits with 0.
func group(name, short string, commands ...*cobra.Command) *cobra.Command {
	made := &cobra.Command{
		Use: name, Short: short,
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("%q is no command of %s; run %s --help for those it has", args[0], command.CommandPath(), command.CommandPath())
			}
			return command.Help()
		},
	}
	made.AddCommand(commands...)
	return made
}

// startPlugin starts the plugin with the key. The caller closes it.
func (p *program) startPlugin(ctx context.Context, key string, rules *app.Rules) (*app.Plugin, error) {
	log, err := p.newLog()
	if err != nil {
		return nil, err
	}
	p.log = log
	data, err := app.DataFolder()
	if err != nil {
		return nil, err //nolint:wrapcheck // it says what to do
	}
	return app.Plugins{ //nolint:wrapcheck // it names the plugin
		Folder: filepath.Join(data, "plugins"), AllowUnverified: p.globals.allowUnverified, Redact: rules.Redact, Log: log,
		Warn: func(key, executable string) {
			p.say("warning: the plugin %s is not verified as first-party: %s", key, executable)
		},
	}.Start(ctx, key)
}

// databasePath returns the path that --db names, or that of the database in disco's data
// folder.
func (p *program) databasePath() (string, error) {
	if p.globals.database != "" {
		return string(p.globals.database), nil
	}
	data, err := app.DataFolder()
	if err != nil {
		return "", err //nolint:wrapcheck // it says what to do
	}
	return filepath.Join(data, "disco.db"), nil
}

// openDatabase opens the database to scan into, which is made where there is none. The
// caller closes it. Disco's data folder is there, because the plugin was started from it.
func (p *program) openDatabase(ctx context.Context) (*app.Database, error) {
	path, err := p.databasePath()
	if err != nil {
		return nil, err
	}
	return app.OpenDatabase(ctx, path) //nolint:wrapcheck // it names the database
}

// newLog returns the log, which goes to stderr.
func (p *program) newLog() (*slog.Logger, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(p.globals.logLevel)); err != nil {
		return nil, fmt.Errorf("--log-level is %q, and takes debug, info, warn or error", p.globals.logLevel)
	}
	options := &slog.HandlerOptions{Level: level}
	switch p.globals.logFormat {
	case "text":
		return slog.New(slog.NewTextHandler(p.stderr, options)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(p.stderr, options)), nil
	}
	return nil, fmt.Errorf("--log-format is %q, and takes text or json", p.globals.logFormat)
}
