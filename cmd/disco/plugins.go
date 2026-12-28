package main

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/icearp/disco/internal/app"
)

func (p *program) install() *cobra.Command {
	var from path
	install := &cobra.Command{
		Use: "install <key>", Short: "Install the plugin that scans a service provider",
		Long: "Install the plugin that scans a service provider.\n\n" +
			"The key names the plugin, such as aws. The files manifest.json and manifest.json.sig of the release must be in the folder of the archive.",
		RunE: p.changesPlugin(&from, func(command *cobra.Command, plugins app.Plugins, key string) error {
			made, err := plugins.Install(command.Context(), key, string(from))
			if err != nil {
				return err //nolint:wrapcheck // it names the plugin
			}
			p.say("The plugin %s %s is installed.", made.Key, made.Version)
			return nil
		}),
	}
	addFrom(install, &from)
	return install
}

func (p *program) upgrade() *cobra.Command {
	var from path
	var downgrade bool
	upgrade := &cobra.Command{
		Use: "upgrade <key>", Short: "Replace an installed plugin by another release of it",
		Long: "Replace an installed plugin by another release of it.\n\n" +
			"The key names the plugin, such as aws. The files manifest.json and manifest.json.sig of the release must be in the folder of the archive. This command does not upgrade disco itself.",
		RunE: p.changesPlugin(&from, func(command *cobra.Command, plugins app.Plugins, key string) error {
			done, err := plugins.Upgrade(command.Context(), key, string(from), downgrade)
			if err != nil {
				return err //nolint:wrapcheck // it names the plugin
			}
			if done.Already {
				p.say("The plugin %s %s is already installed and verified, so nothing was changed.", key, done.Is.Version)
				return nil
			}
			if done.Was == "" {
				done.Was = "one with no version that disco knows"
			}
			p.say("The plugin %s %s is installed, in place of %s.", key, done.Is.Version, done.Was)
			return nil
		}),
	}
	addFrom(upgrade, &from)
	upgrade.Flags().BoolVar(&downgrade, "allow-downgrade", false, "install the release also where it is older than the installed plugin")
	return upgrade
}

func addFrom(command *cobra.Command, from *path) {
	command.Flags().Var(from, "from", "the `FILE` that is the archive of the release")
}

// changesPlugin returns the run of a command that installs a plugin from an archive.
func (p *program) changesPlugin(from *path, change func(*cobra.Command, app.Plugins, string) error) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, args []string) error {
		plugins, err := p.plugins(command)
		if err != nil {
			return err
		}
		key, err := oneKey(command, args)
		if err != nil && command.Name() == "upgrade" {
			return fmt.Errorf("%w; to upgrade disco itself, install its newer version as you installed this one", err)
		}
		if err != nil {
			return err
		}
		if *from == "" {
			return fmt.Errorf("give --from with the path of the archive of a release, as in %s %s --from disco-%s.tar.gz; disco does not download one", command.CommandPath(), app.Printable(key), app.Printable(key))
		}
		return change(command, plugins, key)
	}
}

func (p *program) uninstall() *cobra.Command {
	return &cobra.Command{
		Use: "uninstall <key>", Short: "Remove an installed plugin, and nothing that it scanned",
		RunE: func(command *cobra.Command, args []string) error {
			plugins, err := p.plugins(command)
			if err != nil {
				return err
			}
			key, err := oneKey(command, args)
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
		Source: orNull(one.Source()), SHA256: orNull(one.SHA256), Executable: one.Executable,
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
		Warn: func(key, path string, reason error) {
			p.say("warning: the plugin %s is not verified as first-party: %s: %s", key, path, app.Plain(reason))
		},
	}, nil
}
