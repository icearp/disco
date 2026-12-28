package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/plugin"
)

// defaultConcurrency is how many units a scan runs at once where --concurrency is not
// given. docs/architecture.md has the measurements, under "API pressure".
const defaultConcurrency = 32

// lookAgain is the time between two looks at a lock that a scan waits for.
const lookAgain = 2 * time.Second

// texts is the value of a flag that can be given more than once.
type texts []string

func (t *texts) String() string { return strings.Join(*t, ",") }

func (t *texts) Set(value string) error {
	*t = append(*t, value)
	return nil
}

// Type is how the help names the value.
func (t *texts) Type() string { return "string" }

// asked is what the command line of a scan asks for.
type asked struct {
	subAccounts, regions, services, resourceTypes texts

	concurrency int
	unitTimeout time.Duration
	wait        bool
	failOn      []string

	// options holds the values of the plugin's own flags, by name.
	options map[string]*texts

	// repeated is the name of the option that is repeated, for one scan for each value.
	repeated string
}

func (a *asked) add(flags *pflag.FlagSet) {
	flags.Var(&a.subAccounts, "sub-account", "scan only the Sub Account with this `ID`; can be repeated")
	flags.Var(&a.regions, "region", "scan only the Region with this `ID`, and what is in no Region; can be repeated")
	flags.Var(&a.services, "service", "scan only the service with this `NAME`; can be repeated")
	flags.Var(&a.resourceTypes, "resource-type", "scan only this `TYPE` of resource; can be repeated")
	flags.IntVar(&a.concurrency, "concurrency", defaultConcurrency, "how many units, each one list in one place, run at once")
	flags.DurationVar(&a.unitTimeout, "unit-timeout", 0, "how long a unit may send nothing before disco gives it up, as in 90s or 10m (default: no limit)")
	flags.BoolVar(&a.wait, "wait", false, "wait while another scan has a Sub Account locked")
	flags.StringSliceVar(&a.failOn, "fail-on", nil, "exit with 3 when a unit ends with one of these `OUTCOMES`, as in denied,partial,failed")
}

// addOptions adds the plugin's own flags to those of a command, and returns their values by
// name. The help of a flag that selects the identity ends with the text of forIdentity.
func addOptions(flags *pflag.FlagSet, key string, options []plugin.Option, forIdentity string) (map[string]*texts, error) {
	values := make(map[string]*texts, len(options))
	for _, option := range options {
		if flags.Lookup(option.Name) != nil {
			return nil, fmt.Errorf("the plugin %s has an option --%s, which is a flag of disco; the plugin needs a fix", key, option.Name)
		}
		help := option.Help
		if option.Identity {
			help += forIdentity
		}
		values[option.Name] = &texts{}
		flags.Var(values[option.Name], option.Name, help)
	}
	return values, nil
}

func (a *asked) addOptions(flags *pflag.FlagSet, key string, options []plugin.Option) (err error) {
	a.options, err = addOptions(flags, key, options, "; repeat it for one scan for each")
	return err
}

func (p *program) scanStart() *cobra.Command {
	var ask asked
	start := &cobra.Command{
		Use:   "start <key> [provider options]",
		Short: "Scan the accounts that a plugin finds",
		Long: "Scan the accounts that a plugin finds, and record what is new, changed and gone.\n\n" +
			"The key names the plugin, such as aws. Give it with --help to list the provider's own options.",
		// A plugin adds flags of its own, and only a running plugin can say which, so
		// start reads the command line itself.
		DisableFlagParsing: true,
		RunE:               func(command *cobra.Command, args []string) error { return p.start(command, &ask, args) },
	}
	ask.add(start.Flags())
	return start
}

// start runs scan start. It reads the command line twice: first for the key and the
// global flags, which it needs to start the plugin, and then whole, with the plugin's
// own flags.
func (p *program) start(command *cobra.Command, ask *asked, args []string) error {
	// With no one who takes the signal, a write to a stderr whose reader has gone would
	// end disco on the spot, and leave the scan as one that runs.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	flags := command.Flags()
	key, helped, err := p.keyOrHelp(command, args, new(asked).add, func(key string, options []plugin.Option) error {
		return ask.addOptions(flags, key, options)
	})
	if helped || err != nil {
		return err
	}
	if key == "" {
		// A flag that is misspelt can have taken the key as its value.
		return errors.Join(errors.New("scan start needs the key of a plugin before the plugin's own flags, as in disco scan start aws"), flags.Parse(args))
	}
	if err = p.globals.checkOutput(asTable, asJSON); err != nil {
		return err
	}
	return p.withPlugin(command.Context(), key, func(running *app.Plugin, redactor app.Redactor, options []plugin.Option) (err error) {
		requests, failOn, err := ask.parse(flags, key, args, options)
		if err != nil {
			return err
		}
		database, err := p.openDatabase(command.Context())
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, database.Close()) }()
		p.say("warning: disco does not redact secrets yet, so passwords, keys and tokens are stored and logged as the plugin sends them. "+
			"Keep this file private, because it is not encrypted: %s", app.Printable(database.Path()))
		p.scans(command.Context(), database.Scanner(running, redactor), ask.scans(requests, key, flags), failOn, ask.wait)
		return nil
	})
}

// keyOrHelp takes the first look at the command line of a command whose plugin adds flags of
// its own: it settles the global flags and returns the plugin's key, which is empty where
// none is given. Where help is asked for it prints that and says so. The function known adds
// the command's own flags to a set, and add those of a plugin to the command.
func (p *program) keyOrHelp(
	command *cobra.Command, args []string, known func(*pflag.FlagSet), add func(string, []plugin.Option) error,
) (key string, helped bool, err error) {
	key, help, err := p.firstLook(args, known)
	if !help {
		return key, false, err
	}
	if err == nil && key != "" {
		// The help comes also where the plugin does not run, and without its flags.
		err = p.withPlugin(command.Context(), key, func(_ *app.Plugin, _ app.Redactor, options []plugin.Option) error {
			return add(key, options)
		})
	}
	return key, true, errors.Join(command.Help(), err)
}

// withPlugin starts the plugin with the key, calls use with it, and closes it.
func (p *program) withPlugin(ctx context.Context, key string, use func(*app.Plugin, app.Redactor, []plugin.Option) error) (err error) {
	redactor := app.NewRedactor()
	running, err := p.startPlugin(ctx, key, redactor)
	if err != nil {
		return err
	}
	p.running.Store(running)
	// An interrupt ends the scan, and the plugin still gets the time to end by itself.
	defer func() { err = errors.Join(err, running.Close(context.WithoutCancel(ctx))) }()
	options, err := running.Options()
	if err != nil {
		return err //nolint:wrapcheck // it says what is wrong with the plugin
	}
	return use(running, redactor, options)
}

// parse reads the whole command line, with the plugin's own flags, and returns the scans
// that it asks for.
func (a *asked) parse(flags *pflag.FlagSet, key string, args []string, options []plugin.Option) ([]app.Request, app.Outcomes, error) {
	if err := a.addOptions(flags, key, options); err != nil {
		return nil, nil, err
	}
	if err := flags.Parse(args); err != nil {
		return nil, nil, fmt.Errorf("%w; run disco scan start %s --help for the flags", err, key)
	}
	if left := flags.Args(); len(left) != 1 {
		return nil, nil, fmt.Errorf("scan start takes the key of one plugin, and not %q too", left[1:])
	}
	if flags.Changed("fail-on") && len(a.failOn) == 0 {
		return nil, nil, errors.New("--fail-on is given with no outcome; name at least one, as in --fail-on denied, or leave it out")
	}
	failOn, err := app.ParseFailOn(a.failOn)
	if err != nil {
		return nil, nil, fmt.Errorf("--fail-on: %w", err)
	}
	if a.concurrency < 1 || a.unitTimeout < 0 {
		return nil, nil, errors.New("--concurrency takes a number from 1 up, and --unit-timeout a time that is not below zero")
	}
	requests, err := a.requests(options)
	return requests, failOn, err
}

// firstLook reads the global flags, the key and whether help is asked for, and passes
// over every flag that it does not know. It says that also where it gives the error of a
// config file.
func (p *program) firstLook(args []string, known func(*pflag.FlagSet)) (key string, help bool, err error) {
	global := pflag.NewFlagSet("global", pflag.ContinueOnError)
	p.globals.add(global)
	first := pflag.NewFlagSet("first", pflag.ContinueOnError)
	first.AddFlagSet(global)
	known(first)
	first.BoolVarP(&help, "help", "h", false, "")
	first.ParseErrorsAllowlist.UnknownFlags = true
	if err := first.Parse(args); err != nil {
		return "", false, err //nolint:wrapcheck // it names the flag
	}
	return first.Arg(0), help, p.globals.settle(global)
}

// scans returns the scans of the requests.
func (a *asked) scans(requests []app.Request, key string, flags *pflag.FlagSet) []oneScan {
	var scans []oneScan
	for _, request := range requests {
		one := oneScan{request: request, again: func() string { return again(key, request, flags) }}
		if len(requests) > 1 {
			one.named = "--" + a.repeated + " " + app.Printable(request.Options[a.repeated]) + ": "
		}
		scans = append(scans, one)
	}
	return scans
}

// scans runs scans in sequence. One that does not succeed does not keep the others from
// running, and an interrupt does. The exit code is that of the interrupt, or of the
// first scan that did not succeed.
func (p *program) scans(ctx context.Context, scanner app.Scanner, scans []oneScan, failOn app.Outcomes, wait bool) {
	for index, one := range scans {
		ended := p.scan(ctx, scanner, one, failOn, wait)
		if ended == exitInterrupted {
			if left := len(scans) - index - 1; left > 0 {
				p.say("Scans that did not run: %d.", left)
			}
			p.code = ended
			return
		}
		if p.code == 0 {
			p.code = ended
		}
	}
}

// requests returns a request for each value of the option that names an identity.
func (a *asked) requests(options []plugin.Option) ([]app.Request, error) {
	request := app.Request{Options: map[string]string{}, Concurrency: a.concurrency, UnitTimeout: a.unitTimeout}
	request.Only.SubAccounts, request.Only.Regions = a.subAccounts, a.regions
	request.Only.Services, request.Only.ResourceTypes = a.services, a.resourceTypes
	for _, option := range options {
		values := *a.options[option.Name]
		switch {
		case len(values) == 0:
		case len(values) == 1:
			request.Options[option.Name] = values[0]
		case !option.Identity:
			return nil, fmt.Errorf("--%s is given %d times, and takes one value", option.Name, len(values))
		case a.repeated != "":
			return nil, fmt.Errorf("--%s and --%s are both repeated; repeat one, and run disco again for the other", a.repeated, option.Name)
		default:
			a.repeated = option.Name
		}
	}
	if a.repeated == "" {
		return []app.Request{request}, nil
	}
	var requests []app.Request
	for _, value := range *a.options[a.repeated] {
		one := request
		one.Options = maps.Clone(request.Options)
		one.Options[a.repeated] = value
		requests = append(requests, one)
	}
	return requests, nil
}

// again returns the command that runs one scan of the command line again. It has the
// flags that change the scan, and of those only the ones that were given: what comes
// from the environment is still there.
func again(key string, request app.Request, flags *pflag.FlagSet) string {
	if !flags.Changed("concurrency") {
		request.Concurrency = 0
	}
	var more []string
	for _, name := range append([]string{"fail-on", "wait"}, forScan()...) {
		flag := flags.Lookup(name)
		isBool := flag.Value.Type() == "bool"
		switch {
		case !flag.Changed:
		case isBool && flag.Value.String() == "true":
			more = append(more, "--"+name)
		case isBool:
			more = append(more, "--"+name+"="+flag.Value.String())
		case flag.Value.Type() == "stringSlice":
			more = append(more, "--"+name, strings.Trim(flag.Value.String(), "[]"))
		default:
			more = append(more, "--"+name, flag.Value.String())
		}
	}
	return app.StartCommand(key, request, more...)
}
