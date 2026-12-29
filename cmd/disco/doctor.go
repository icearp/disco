package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/plugin"
)

func (p *program) doctor() *cobra.Command {
	return &cobra.Command{
		Use: "doctor [<key> [provider options]]", Short: "Check the plugins, and the permissions of a scan",
		Long: "Check that the installed plugins run, and the permissions of a scan.\n\n" +
			"Without a key every installed plugin is checked, and disco does not sign in. With the key of a plugin, such as aws, disco signs in as a scan would " +
			"and asks the provider which permissions of a scan are missing. Give the key with --help to list the provider's own options.\n\n" +
			"The exit code is 1 where a permission is missing, a plugin does not run, or the question to the provider fails. A permission that the provider gives no clear answer for does not change it.",
		// As scan start does: only a running plugin can say which flags it adds.
		DisableFlagParsing: true,
		RunE: func(command *cobra.Command, args []string) error {
			key, helped, err := p.keyOrHelp(command, args, func(*pflag.FlagSet) {}, func(key string, options []plugin.Option) error {
				_, err := addOptions(command.Flags(), key, options, "")
				return err
			})
			if helped || err != nil {
				return err
			}
			if key == "" {
				return p.checkAll(command, args)
			}
			return p.checkOne(command, key, args)
		},
	}
}

// checkedPlugin is a plugin that doctor has looked at, as JSON.
type checkedPlugin struct {
	pluginRow

	// Runs says whether it starts, speaks disco's version of the contract, and has no flag that
	// scan start refuses.
	Runs bool
}

func checkedColumns() []column[checkedPlugin] {
	var columns []column[checkedPlugin]
	for _, one := range pluginColumns() {
		columns = append(columns, column[checkedPlugin]{one.name, func(r checkedPlugin) string { return one.text(r.pluginRow) }, one.inTable})
	}
	return append(columns, column[checkedPlugin]{"Runs", func(r checkedPlugin) string { return yesOrNo(r.Runs) }, true})
}

// checkAll checks that each installed plugin runs.
func (p *program) checkAll(command *cobra.Command, args []string) error {
	if err := command.Flags().Parse(args); err != nil {
		return fmt.Errorf("%w; a plugin's own flags need its key, as in disco doctor aws", err)
	}
	if given := command.Flags().Args(); len(given) > 0 {
		return fmt.Errorf("%q is no key of a plugin; give one, as in disco doctor aws, or none to check every plugin", given[0])
	}
	plugins, err := p.pluginsWith(app.NewRedactor())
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
	rows, failed := []checkedPlugin{}, error(nil)
	for _, one := range all {
		runs := false
		err = p.withPlugin(command.Context(), one.Key, func(_ *app.Plugin, _ app.Redactor, options []plugin.Option) error {
			refused := fitsScan(one.Key, options)
			runs = refused == nil
			return refused
		})
		if ended := command.Context().Err(); ended != nil {
			return errors.Join(err, ended)
		}
		rows = append(rows, checkedPlugin{rowOf(one), runs})
		failed = errors.Join(failed, err)
	}
	if err = printList(p, rows, checkedColumns()); err != nil {
		return errors.Join(failed, err)
	}
	for _, one := range all {
		p.sayBuildCheck(one)
	}
	return failed
}

// fitsScan gives an error where scan start would refuse the plugin's flags.
func fitsScan(key string, options []plugin.Option) error {
	flags := pflag.NewFlagSet("scan", pflag.ContinueOnError)
	new(globals).add(flags)
	new(asked).add(flags)
	flags.Bool("help", false, "")
	_, err := addOptions(flags, key, options, "")
	return err
}

func (p *program) sayBuildCheck(one app.Installed) {
	if check := one.BuildCheck(); check != "" {
		p.say("To check where the plugin %s was built, run:\n  %s", one.Key, check)
	}
}

// checkOne checks a plugin, and the permissions of the identity that its flags select.
func (p *program) checkOne(command *cobra.Command, key string, args []string) error {
	if err := p.globals.checkOutput(asTable, asJSON); err != nil {
		return err
	}
	plugins, err := p.pluginsWith(app.NewRedactor())
	if err != nil {
		return err
	}
	there, err := plugins.Inspect(key)
	if err != nil {
		return err //nolint:wrapcheck // it names the plugin
	}
	found := oneChecked{checkedPlugin: checkedPlugin{rowOf(there), false}}
	var misused error
	err = p.withPlugin(command.Context(), key, func(running *app.Plugin, _ app.Redactor, options []plugin.Option) error {
		if refused := fitsScan(key, options); refused != nil {
			return refused
		}
		found.Runs = true
		var chosen map[string]string
		if chosen, misused = chooseIdentity(command.Flags(), key, args, options); misused != nil {
			return misused
		}
		return p.askPermissions(command.Context(), running, chosen, &found)
	})
	if ended := command.Context().Err(); ended != nil {
		return errors.Join(err, ended)
	}
	if misused != nil {
		return err
	}
	if printed := p.printChecked(found); printed != nil {
		return errors.Join(err, printed)
	}
	// Only here, so that an interrupt has given its own exit code before.
	if found.Permissions != nil && found.Permissions.Count(app.PermissionMissing) > 0 {
		p.code = exitError
	}
	p.sayPermissions(found.Permissions)
	p.sayBuildCheck(there)
	return err
}

// chooseIdentity reads the whole command line and returns the plugin's options that it gives.
func chooseIdentity(flags *pflag.FlagSet, key string, args []string, options []plugin.Option) (map[string]string, error) {
	given, err := addOptions(flags, key, options, "")
	if err != nil {
		return nil, err
	}
	if err = flags.Parse(args); err != nil {
		return nil, fmt.Errorf("%w; run disco doctor %s --help for the flags", err, key)
	}
	if left := flags.Args(); len(left) != 1 {
		return nil, fmt.Errorf("doctor takes the key of one plugin, and not %q too", left[1:])
	}
	chosen := map[string]string{}
	for _, option := range options {
		values := *given[option.Name]
		if len(values) > 1 {
			return nil, fmt.Errorf("--%s is given %d times, and doctor checks one identity; run it once for each", option.Name, len(values))
		}
		if len(values) == 1 {
			chosen[option.Name] = values[0]
		}
	}
	return chosen, nil
}

// askPermissions fills in the permissions, as far as they could be checked.
func (p *program) askPermissions(ctx context.Context, running *app.Plugin, chosen map[string]string, found *oneChecked) error {
	permissions, err := running.CheckPermissions(ctx, chosen)
	if permissions != nil {
		found.Permissions = &shownPermissions{*permissions, running.Provider.Descriptor().ServiceProviderName}
	}
	return err //nolint:wrapcheck // it says what was asked
}

// oneChecked is what doctor finds about one plugin, as JSON. Permissions is null where they
// were not checked.
type oneChecked struct {
	checkedPlugin

	Permissions *shownPermissions
}

type shownPermissions struct {
	app.Permissions

	provider string
}

func permissionColumns() []column[app.PermissionRow] {
	return []column[app.PermissionRow]{
		{"SubAccountId", func(r app.PermissionRow) string { return r.SubAccountId }, true},
		{"Permission", func(r app.PermissionRow) string { return r.Permission }, true},
		{"Answer", func(r app.PermissionRow) string { return r.Answer }, true},
		{"Reason", func(r app.PermissionRow) string { return orEmpty(r.Reason) }, true},
	}
}

func (p *program) printChecked(found oneChecked) error {
	if p.globals.output.value == asJSON {
		if err := printJSON(p.stdout, found); err != nil {
			return fmt.Errorf("print the check: %w", err)
		}
		return nil
	}
	if err := printAligned(p.stdout, linesOf(found.checkedPlugin, shownOnly(checkedColumns()))); err != nil {
		return fmt.Errorf("print the check: %w", err)
	}
	if found.Permissions == nil || len(found.Permissions.NotHeld) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(p.stdout); err != nil {
		return fmt.Errorf("print the check: %w", err)
	}
	return printList(p, found.Permissions.NotHeld, permissionColumns())
}

// sayPermissions sums the permissions up. It never says that nothing is missing where a
// permission could not be checked.
func (p *program) sayPermissions(checked *shownPermissions) {
	if checked == nil {
		return
	}
	who := app.Printable(checked.PrincipalId)
	for _, one := range checked.NotChecked {
		p.say("warning: the permissions of %s in the Sub Account %s could not be checked, because %s", who, app.Printable(one.SubAccountId), one.Reason)
	}
	switch {
	case len(checked.NotHeld) > 0:
		without := ""
		if count := len(checked.NotChecked); count > 0 {
			without = " Sub Accounts not checked: " + grouped(count) + "."
		}
		p.say("Permissions of %s. Missing: %s. Could not check: %s.%s", who, grouped(checked.Count(app.PermissionMissing)), grouped(checked.Count(app.PermissionUnknown)), without)
	case len(checked.NotChecked) == 0:
		p.say("%s reports no missing permission of %s.", app.Printable(checked.provider), who)
	}
	for _, limit := range checked.Limits {
		p.say("note: %s", app.Printable(limit))
	}
}
