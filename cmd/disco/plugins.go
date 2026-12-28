package main

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/icearp/disco/internal/app"
)

func (p *program) install() *cobra.Command {
	var from release
	install := &cobra.Command{
		Use: "install <key>|<OWNER/REPO>", Short: "Install the plugin that scans a service provider",
		Long: "Install the plugin that scans a service provider.\n\n" +
			"A key, such as aws, names a plugin of disco's own project. OWNER/REPO names the GitHub repository of another publisher's plugin, which disco cannot verify.",
		RunE: func(command *cobra.Command, args []string) error {
			plugins, name, err := p.pluginsAndKey(command, args)
			if err != nil {
				return err
			}
			made, err := plugins.Install(command.Context(), name, from.from())
			if err != nil {
				return err //nolint:wrapcheck // it names the plugin
			}
			p.say("The plugin %s %s is installed.", made.Key, made.Version)
			return nil
		},
	}
	from.addFlags(install)
	return install
}

func (p *program) upgrade() *cobra.Command {
	var from release
	var downgrade bool
	upgrade := &cobra.Command{
		Use: "upgrade <key>", Short: "Replace an installed plugin by another release of it",
		Long: "Replace an installed plugin by another release of it.\n\n" +
			"The key names the plugin, such as aws. This command does not upgrade disco itself.",
		RunE: func(command *cobra.Command, args []string) error {
			plugins, key, err := p.pluginsAndKey(command, args)
			if err != nil && len(args) == 0 {
				return fmt.Errorf("%w; to upgrade disco itself, install its newer version as you installed this one", err)
			}
			if err != nil {
				return err
			}
			done, err := plugins.Upgrade(command.Context(), key, from.from(), downgrade)
			if err != nil {
				return err //nolint:wrapcheck // it names the plugin
			}
			p.say("%s", whatUpgradeDid(done))
			return nil
		},
	}
	from.addFlags(upgrade)
	upgrade.Flags().BoolVar(&downgrade, "allow-downgrade", false, "install the release also where it is older than the installed plugin")
	return upgrade
}

func whatUpgradeDid(done app.Upgraded) string {
	switch {
	case done.Already:
		return fmt.Sprintf("The plugin %s %s is already installed and verified, so nothing was changed.", done.Is.Key, done.Is.Version)
	case done.Was == "":
		return fmt.Sprintf("The plugin %s %s is installed, in place of one with no version that disco knows.", done.Is.Key, done.Is.Version)
	default:
		return fmt.Sprintf("The plugin %s %s is installed, in place of %s.", done.Is.Key, done.Is.Version, done.Was)
	}
}

// release holds the flags that say which release to install.
type release struct {
	file    path
	version version
}

// version is the value of a flag that names a version. Empty text is refused, because it
// would mean the latest release, and a shell gives it for a variable that is not set.
type version string

func (v *version) String() string { return string(*v) }

func (v *version) Set(value string) error {
	if value == "" {
		return errors.New("it takes a version, and this one is empty")
	}
	*v = version(value)
	return nil
}

func (v *version) Type() string { return "string" }

func (r *release) from() app.From { return app.From{File: string(r.file), Version: string(r.version)} }

func (r *release) addFlags(command *cobra.Command) {
	command.Flags().Var(&r.file, "from", "install from the archive at `FILE`, with the manifest.json and manifest.json.sig of its release in the same folder, and download nothing")
	command.Flags().Var(&r.version, "version", "download the release `VERSION`, such as 1.2.3, in place of the latest one")
	command.MarkFlagsMutuallyExclusive("from", "version")
}

// pluginsAndKey returns the plugins for a command, and its one argument.
func (p *program) pluginsAndKey(command *cobra.Command, args []string) (app.Plugins, string, error) {
	plugins, err := p.plugins(command)
	if err != nil {
		return app.Plugins{}, "", err
	}
	key, err := oneKey(command, args)
	return plugins, key, err
}

func (p *program) uninstall() *cobra.Command {
	return &cobra.Command{
		Use: "uninstall <key>", Short: "Remove an installed plugin, and nothing that it scanned",
		RunE: func(command *cobra.Command, args []string) error {
			plugins, key, err := p.pluginsAndKey(command, args)
			if err != nil {
				return err
			}
			if err = plugins.Uninstall(key); err != nil {
				return err //nolint:wrapcheck // it names the plugin
			}
			p.say("The plugin %s is uninstalled. The database keeps everything that it scanned.", key)
			return nil
		},
	}
}

// pluginRow is an installed plugin as JSON.
type pluginRow struct {
	Key        string
	Version    *string
	Verified   bool
	Source     *string
	Reason     *string
	SHA256     *string
	Executable string
}

func rowOf(one app.Installed) pluginRow {
	row := pluginRow{
		Key: one.Key, Version: orNull(one.Version), Verified: one.Unverified == nil,
		Source: orNull(one.Source), SHA256: orNull(one.SHA256), Executable: one.Executable,
	}
	if one.Unverified != nil {
		row.Reason = orNull(app.Plain(one.Unverified))
	}
	return row
}

// orNull returns no text for an empty one.
func orNull(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

// pluginColumns are the columns of an installed plugin. A list shows the first four in a
// table.
func pluginColumns() []column[pluginRow] {
	return []column[pluginRow]{
		{"Key", func(r pluginRow) string { return r.Key }, true},
		{"Version", func(r pluginRow) string { return orEmpty(r.Version) }, true},
		{"Verified", func(r pluginRow) string {
			if r.Verified {
				return "yes"
			}
			return "no"
		}, true},
		{"Source", func(r pluginRow) string { return orEmpty(r.Source) }, true},
		{"Reason", func(r pluginRow) string { return orEmpty(r.Reason) }, false},
		{"SHA256", func(r pluginRow) string { return orEmpty(r.SHA256) }, false},
		{"Executable", func(r pluginRow) string { return r.Executable }, false},
	}
}

func (p *program) pluginList() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List the installed plugins", Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			plugins, err := p.plugins(command)
			if err != nil {
				return err
			}
			all, err := plugins.List()
			if err != nil {
				return err //nolint:wrapcheck // it says what was read
			}
			if len(all) == 0 {
				p.say("No plugin is installed in %s.", plugins.Folder)
			}
			rows := []pluginRow{}
			for _, one := range all {
				rows = append(rows, rowOf(one))
			}
			return printList(p, rows, pluginColumns())
		},
	}
}

func (p *program) pluginShow() *cobra.Command {
	return &cobra.Command{
		Use: "show <key>", Short: "Show an installed plugin, and why it is not verified where it is not",
		RunE: func(command *cobra.Command, args []string) error {
			plugins, err := p.plugins(command)
			if err != nil {
				return err
			}
			if err = p.globals.checkOutput(asTable, asJSON); err != nil {
				return err
			}
			key, err := oneKey(command, args)
			if err != nil {
				return err
			}
			one, err := plugins.Inspect(key)
			if err != nil {
				return err //nolint:wrapcheck // it names the plugin
			}
			if p.globals.output.value == asJSON {
				err = printJSON(p.stdout, rowOf(one))
			} else {
				err = printAligned(p.stdout, linesOf(rowOf(one), pluginColumns()))
			}
			if err != nil {
				return fmt.Errorf("print the plugin: %w", err)
			}
			return nil
		},
	}
}

// oneKey returns the key that is the one argument of a command.
func oneKey(command *cobra.Command, args []string) (string, error) {
	if len(args) != 1 {
		return "", fmt.Errorf("give the key of one plugin, as in %s aws, and not %d words", command.CommandPath(), len(args))
	}
	return args[0], nil
}

// plugins settles the global flags and returns the plugins in disco's data folder.
func (p *program) plugins(command *cobra.Command) (app.Plugins, error) {
	if err := p.globals.settle(command.InheritedFlags()); err != nil {
		return app.Plugins{}, err
	}
	return p.pluginsWith(app.NewRedactor())
}

// pluginsWith returns the plugins in disco's data folder, for global flags that are
// settled.
func (p *program) pluginsWith(redactor app.Redactor) (app.Plugins, error) {
	log, err := p.newLog()
	if err != nil {
		return app.Plugins{}, err
	}
	p.log = log
	data, err := app.DataFolder()
	if err != nil {
		return app.Plugins{}, err //nolint:wrapcheck // it says what to do
	}
	return app.Plugins{
		Folder: filepath.Join(data, "plugins"), AllowUnverified: p.globals.allowUnverified, Keys: p.keys, Redact: redactor.Text, Log: log,
		Downloading: func(repository, version string) {
			p.say("Downloading %s from https://github.com/%s", version, repository)
		},
		Warn: func(key, path string, reason error) {
			p.say("warning: the plugin %s is not verified as first-party: %s: %s", key, path, app.Plain(reason))
		},
	}, nil
}
