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
	config          path
	output          oneOf
	csvRaw          bool
	quiet           bool
	logLevel        oneOf
	logFormat       oneOf

	// outputFrom says where the form of output is from, for an error about it.
	outputFrom string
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
	if value == "~" || strings.HasPrefix(value, "~/") {
		return errors.New("disco does not know ~, which a shell turns into the home folder; write the path in full")
	}
	*p = path(value)
	return nil
}

// Type is how the help names the value.
func (p *path) Type() string { return "string" }

// oneOf is the value of a flag that takes one of a few words.
type oneOf struct {
	value string
	words []string
}

func (o *oneOf) String() string { return o.value }

// Set takes the words in any letter case.
func (o *oneOf) Set(value string) error {
	value = strings.ToLower(value)
	if !slices.Contains(o.words, value) {
		return fmt.Errorf("it takes one of %s", strings.Join(o.words, ", "))
	}
	o.value = value
	return nil
}

// Type is how the help names the value.
func (o *oneOf) Type() string { return "string" }

// add adds the global flags to a set. The names of those that change what a scan does
// are in forScan.
func (g *globals) add(flags *pflag.FlagSet) {
	flags.Var(&g.database, "db", "the database `PATH` (default: disco.db in disco's data folder)")
	flags.BoolVar(&g.allowUnverified, "allow-unverified-plugins", false, "run a plugin that disco cannot verify as first-party")
	flags.Var(&g.config, "config", "the config file `PATH` (default: disco/config.toml in the user's config folder)")
	g.output = oneOf{asTable, []string{asTable, asJSON, asJSONLines, asCSV}}
	flags.Var(&g.output, "output", "the `FORM` of what is printed: table, json, jsonl or csv")
	flags.BoolVar(&g.csvRaw, "csv-raw", false, "leave a CSV cell as it is that a spreadsheet would run as a formula")
	flags.BoolVar(&g.quiet, "quiet", false, "print no progress")
	g.logLevel = oneOf{"warn", []string{"debug", "info", "warn", "error"}}
	flags.Var(&g.logLevel, "log-level", "the lowest `LEVEL` that is logged: debug, info, warn or error")
	g.logFormat = oneOf{"text", []string{"text", "json"}}
	flags.Var(&g.logFormat, "log-format", "the `FORM` of the log: text or json")
}

// checkOutput refuses a form of output that a command does not have.
func (g *globals) checkOutput(forms ...string) error {
	if !slices.Contains(forms, g.output.value) {
		return fmt.Errorf("this command does not print %s, which is from %s; give --output with one of %s", g.output.value, g.outputFrom, strings.Join(forms, ", "))
	}
	return nil
}

// forScan names the global flags that change what a scan does. The command to run a
// scan again carries them.
func forScan() []string { return []string{"db", "config", "allow-unverified-plugins"} }

// settle gives each global flag that the command line does not have the value of its
// environment variable, as DISCO_LOG_LEVEL is that of --log-level, or else that of the
// config file. The flag does not count as given then.
func (g *globals) settle(flags *pflag.FlagSet) error {
	config := flags.Lookup("config")
	if err := fromEnvironment(config); err != nil {
		return err
	}
	g.outputFrom = "--output"
	settings, path, err := app.ReadConfig(string(g.config))
	if err != nil {
		return err //nolint:wrapcheck // it names the file
	}
	// Each value is tried on flags of its own first, so that a wrong one is an error also
	// where a flag or a variable wins over it.
	tried := pflag.NewFlagSet("tried", pflag.ContinueOnError)
	new(globals).add(tried)
	for _, setting := range settings {
		if err := tried.Lookup(setting.Flag).Value.Set(setting.Value); err != nil {
			return fmt.Errorf("%s, %sthe setting %s is %q: %w", path, setting.Place, setting.Name, app.Printable(setting.Value), err)
		}
		flag := flags.Lookup(setting.Flag)
		if flag.Changed {
			continue
		}
		if err := flag.Value.Set(setting.Value); err != nil {
			return fmt.Errorf("%s, %sthe setting %s is %q: %w", path, setting.Place, setting.Name, app.Printable(setting.Value), err)
		}
		if setting.Flag == "output" {
			g.outputFrom = path
		}
	}
	var failed error
	flags.VisitAll(func(flag *pflag.Flag) { failed = errors.Join(failed, fromEnvironment(flag)) })
	if variable := variableOf("output"); !flags.Changed("output") && os.Getenv(variable) != "" {
		g.outputFrom = variable
	}
	return failed
}

// fromEnvironment gives a flag that the command line does not have the value of its
// environment variable, where that is set.
func fromEnvironment(flag *pflag.Flag) error {
	variable := variableOf(flag.Name)
	value := os.Getenv(variable)
	if flag.Changed || value == "" {
		return nil
	}
	if err := flag.Value.Set(value); err != nil {
		return fmt.Errorf("the environment variable %s is %q, which --%s does not take: %w", variable, value, flag.Name, err)
	}
	return nil
}

// variableOf returns the name of the environment variable that gives a flag its value.
func variableOf(flag string) string {
	return "DISCO_" + strings.ToUpper(strings.ReplaceAll(flag, "-", "_"))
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
	root.AddCommand(group("resource", "Read the resources that scans found", p.resourceList()))
	root.AddCommand(group("quota", "Read the limits of the accounts", p.quotaList()))
	root.AddCommand(group("change", "Read what changed between scans", p.changeList()))
	root.AddCommand(group("service-provider", "Look at the plugins that scan", p.policy()))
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
func (p *program) startPlugin(ctx context.Context, key string, redactor app.Redactor) (*app.Plugin, error) {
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
		Folder: filepath.Join(data, "plugins"), AllowUnverified: p.globals.allowUnverified, Redact: redactor.Text, Log: log,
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
	if err := level.UnmarshalText([]byte(p.globals.logLevel.value)); err != nil {
		return nil, fmt.Errorf("read --log-level: %w", err)
	}
	options := &slog.HandlerOptions{Level: level}
	if p.globals.logFormat.value == "json" {
		return slog.New(slog.NewJSONHandler(p.stderr, options)), nil
	}
	return slog.New(slog.NewTextHandler(p.stderr, options)), nil
}
