package main

import (
	"context"
	"errors"
	"strings"

	"github.com/spf13/cobra"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/plugin"
)

func (p *program) coverage() *cobra.Command {
	return &cobra.Command{
		Use: "coverage [<key>]", Short: "Show how many of a provider's resource types the plugins collect",
		Long: "Show how many of a provider's resource types the plugins collect.\n\n" +
			"The key names one plugin, such as aws. Without it every installed plugin is shown. The table has the services with something collected. " +
			"The other forms of --output have a row for each resource type, with the reason where it is known why a type is not collected.",
		RunE: func(command *cobra.Command, args []string) error {
			plugins, err := p.plugins(command)
			if err != nil {
				return err
			}
			keys, err := p.keysOf(command, plugins, args)
			if err != nil {
				return err
			}
			covered, failed := p.coverageOf(command.Context(), keys)
			if ended := command.Context().Err(); ended != nil {
				return errors.Join(failed, ended)
			}
			if err = p.printCoverage(covered); err != nil {
				return errors.Join(failed, err)
			}
			return errors.Join(failed, p.sayCoverage(command.Context(), covered))
		},
	}
}

// keysOf returns the key that is the one argument of a command, or those of all installed
// plugins where there is no argument.
func (p *program) keysOf(command *cobra.Command, plugins app.Plugins, args []string) ([]string, error) {
	if len(args) > 0 {
		key, err := oneKey(command, args)
		return []string{key}, err
	}
	all, err := plugins.List()
	if err != nil {
		return nil, err //nolint:wrapcheck // it says what was read
	}
	if len(all) == 0 {
		p.say("No plugin is installed in %s.", plugins.Folder)
	}
	var keys []string
	for _, one := range all {
		keys = append(keys, one.Key)
	}
	return keys, nil
}

// coverageOf asks each plugin. One that cannot answer does not keep the others from it.
func (p *program) coverageOf(ctx context.Context, keys []string) (covered []app.Coverage, failed error) {
	for _, key := range keys {
		failed = errors.Join(failed, p.withPlugin(ctx, key, func(running *app.Plugin, _ app.Redactor, _ []plugin.Option) error {
			one, err := running.Coverage()
			if err != nil {
				return err //nolint:wrapcheck // it names the plugin
			}
			covered = append(covered, one)
			return nil
		}))
	}
	return covered, failed
}

func (p *program) printCoverage(covered []app.Coverage) error {
	if p.globals.output.value != asTable {
		types := []app.TypeRow{}
		for _, one := range covered {
			types = append(types, one.Types...)
		}
		return printList(p, types, typeColumns())
	}
	var services []app.ServiceCoverage
	for _, one := range covered {
		for _, service := range one.Services() {
			if service.Collected+service.InAnother > 0 {
				services = append(services, service)
			}
		}
	}
	return printList(p, services, serviceColumns())
}

func typeColumns() []column[app.TypeRow] {
	return []column[app.TypeRow]{
		{"ServiceProviderName", func(r app.TypeRow) string { return r.ServiceProviderName }, true},
		{"ResourceType", func(r app.TypeRow) string { return r.ResourceType }, true},
		{"Collected", func(r app.TypeRow) string { return yesOrNo(r.Collected) }, true},
		{"FoundIn", func(r app.TypeRow) string { return orEmpty(r.FoundIn) }, true},
		{"Reason", func(r app.TypeRow) string { return orEmpty(r.Reason) }, true},
	}
}

func serviceColumns() []column[app.ServiceCoverage] {
	return []column[app.ServiceCoverage]{
		{"Service", func(r app.ServiceCoverage) string { return r.Service }, true},
		{"Types", func(r app.ServiceCoverage) string { return grouped(r.Types) }, true},
		{"Collected", func(r app.ServiceCoverage) string { return grouped(r.Collected) }, true},
		{"InAnother", func(r app.ServiceCoverage) string { return grouped(r.InAnother) }, true},
		{"NotCollected", func(r app.ServiceCoverage) string { return grouped(r.NotCollected) }, true},
	}
}

// sayCoverage says the totals of each provider, and what its last scan met. The database is
// opened only where there is something to say.
func (p *program) sayCoverage(ctx context.Context, covered []app.Coverage) (err error) {
	if len(covered) == 0 {
		return nil
	}
	path, err := p.databasePath()
	if err != nil {
		return err
	}
	database, unread := app.OpenToRead(ctx, path)
	if unread == nil {
		defer func() { err = errors.Join(err, database.Close()) }()
	}
	noDatabase := errors.Is(unread, app.ErrNoDatabase)
	if noDatabase {
		unread = nil
	}
	for _, one := range covered {
		p.say("%s", totalsOf(one))
		switch {
		case noDatabase:
			p.sayNoScan(one.ServiceProviderName)
		case database != nil:
			unread = errors.Join(unread, p.sayLastScan(ctx, database, one.ServiceProviderName))
		}
	}
	return unread
}

func (p *program) sayNoScan(provider string) {
	p.say("No scan of %s to show the outcomes of.", app.Printable(provider))
}

func (p *program) sayLastScan(ctx context.Context, database *app.Database, provider string) error {
	scan, units, err := database.LastScan(ctx, provider)
	if errors.Is(err, app.ErrNoScan) {
		p.sayNoScan(provider)
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // it says what was read
	}
	p.say("Units of the last scan of %s, %d: %s.", app.Printable(provider), scan.ScanId, listed(units))
	p.noteUnfinished(scan)
	return nil
}

// totalsOf says how much of a provider's list is collected.
func totalsOf(covered app.Coverage) string {
	var total app.ServiceCoverage
	without := 0
	for _, service := range covered.Services() {
		total.Types += service.Types
		total.Collected += service.Collected + service.InAnother
		if service.Collected+service.InAnother == 0 {
			without++
		}
	}
	// Rounded down, so that 100.0% is all of them.
	tenths := total.Collected * 1000 / total.Types
	said := []string{
		app.Printable(covered.ServiceProviderName) + ": " + grouped(total.Collected) + " of " + grouped(total.Types) + " resource types (" + grouped(tenths/10) + "." + grouped(tenths%10) + "%)" +
			", by " + app.Printable(covered.List) + ".",
		"Services with nothing collected: " + grouped(without) + ".",
	}
	if covered.Unlisted > 0 {
		said = append(said, "Collected too, and not in that list: "+grouped(covered.Unlisted)+".")
	}
	said = append(said, "Hand-written exceptions: "+grouped(covered.Hints)+".", "Calls left out: "+grouped(covered.LeftOut)+".")
	return strings.Join(said, " ")
}
