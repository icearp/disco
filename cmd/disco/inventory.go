package main

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/icearp/disco/internal/app"
)

// filterText is the value of a flag that filters a list. An empty one is an error: a
// script gives it for a variable that is not set, and the list would leave nothing out.
type filterText string

func (f *filterText) String() string { return string(*f) }

func (f *filterText) Set(value string) error {
	if value == "" {
		return errors.New("it is given with nothing in it; give a value, or leave the flag out")
	}
	if *f != "" {
		return errors.New("it is given twice; give it once")
	}
	*f = filterText(value)
	return nil
}

// Type is how the help names the value.
func (f *filterText) Type() string { return "string" }

func (p *program) resourceList() *cobra.Command {
	var subAccount, region, resourceType filterText
	var tags []string
	list := &cobra.Command{
		Use: "list", Short: "List the resources that exist, as the last scan of each found them", Args: cobra.NoArgs,
		RunE: p.reads([]string{asTable, asJSON, asJSONLines, asCSV}, func(ctx context.Context, database *app.Database, _ []string) error {
			wanted, err := app.ParseTags(tags)
			if err != nil {
				return fmt.Errorf("--tag: %w", err)
			}
			resources, err := database.Resources(ctx, app.ResourceFilter{
				SubAccountId: string(subAccount), RegionId: string(region), ResourceType: string(resourceType), Tags: wanted,
			}, p.columnsFor("SubAccountId", "RegionId", "ResourceType", "ResourceId", "ResourceName")...)
			if err != nil {
				return err //nolint:wrapcheck // it says what was read
			}
			if err := p.noteLatest(ctx, database); err != nil {
				return err
			}
			if len(resources.Rows) == 0 {
				p.say("note: no resource in %s matches", database.Path())
			}
			return printRows(p, resources)
		}),
	}
	list.Flags().Var(&subAccount, "sub-account", "list only the resources of the Sub Account with this `ID`")
	list.Flags().Var(&region, "region", "list only the resources of the Region with this `ID`, which leaves out the global ones")
	list.Flags().Var(&resourceType, "resource-type", "list only the resources of this `TYPE`, as in AWS::IAM::Role")
	list.Flags().StringArrayVar(&tags, "tag", nil, "list only the resources with this tag, written `KEY=VALUE`; give it again for a further tag that they must have too")
	return list
}

func (p *program) quotaList() *cobra.Command {
	const flag = "min-utilization"
	var percent float64
	var list *cobra.Command
	list = &cobra.Command{
		Use: "list", Short: "List the limits that providers set, the most used first", Args: cobra.NoArgs,
		RunE: p.reads([]string{asTable, asJSON, asJSONLines, asCSV}, func(ctx context.Context, database *app.Database, _ []string) error {
			var filter app.QuotaFilter
			if list.Flags().Changed(flag) {
				if percent < 0 || math.IsNaN(percent) {
					return fmt.Errorf("--%s is %v; give a percentage of at least 0, as in 80", flag, percent)
				}
				filter.MinUtilization = &percent
			}
			quotas, err := database.Quotas(ctx, filter,
				p.columnsFor("SubAccountId", "RegionId", "ApiService", "QuotaId", "QuotaName", "QuotaLimit", "QuotaUsage")...)
			if err != nil {
				return err //nolint:wrapcheck // it says what was read
			}
			if err := p.noteLatest(ctx, database); err != nil {
				return err
			}
			if len(quotas.Rows) == 0 {
				p.say("note: no quota in %s matches", database.Path())
			}
			return printRows(p, quotas)
		}),
	}
	list.Flags().Float64Var(&percent, flag, 0, "list only the quotas of whose limit at least this `PERCENT` is used, which leaves out those whose usage the provider does not report")
	return list
}

func (p *program) changeList() *cobra.Command {
	var since filterText
	var typeNames []string
	var exitCode bool
	var list *cobra.Command
	list = &cobra.Command{
		Use: "list", Short: "List what changed, the latest first", Args: cobra.NoArgs,
		RunE: p.reads([]string{asTable, asJSON, asJSONLines, asCSV}, func(ctx context.Context, database *app.Database, _ []string) error {
			if list.Flags().Changed("change-type") && len(typeNames) == 0 {
				return errors.New("--change-type is given with no type; name at least one, as in --change-type deleted, or leave it out")
			}
			types, err := app.ParseChangeTypes(typeNames)
			if err != nil {
				return fmt.Errorf("--change-type: %w", err)
			}
			changes, err := database.Changes(ctx, string(since), types,
				p.columnsFor("ScanId", "ChangePeriodEnd", "ChangeType", "RegionId", "ResourceType", "ResourceId", "QuotaId", "ResourceName", "Diff")...)
			if err != nil {
				return fmt.Errorf("list the changes: %w", err)
			}
			gaps, err := database.WithGaps(ctx, string(since))
			if err != nil {
				return fmt.Errorf("find the scans that did not read all: %w", err)
			}
			p.noteGaps(gaps)
			if err := printRows(p, changes); err != nil {
				return err
			}
			if exitCode && len(changes.Rows) > 0 {
				p.code = exitChanges
			}
			return nil
		}),
	}
	list.Flags().Var(&since, "since", "list only the changes of the scans after this `SCAN`, given by its number, or those found at this time or later, as in 2026-12-24 (UTC) or 2026-12-24T18:00:00Z")
	list.Flags().StringSliceVar(&typeNames, "change-type", nil, "list only the changes of these `TYPES`, as in created,deleted (default: all but rebaselined)")
	list.Flags().BoolVar(&exitCode, "exit-code", false, "exit with 2 when a change is listed")
	return list
}

// noteLatest says that the list of resources can lack something, where the latest scan did
// not read all that it was to read.
func (p *program) noteLatest(ctx context.Context, database *app.Database) error {
	scans, err := database.Scans(ctx)
	if err != nil {
		return err //nolint:wrapcheck // it says what was read
	}
	gaps, err := database.WithGaps(ctx, "")
	if err != nil {
		return fmt.Errorf("find the scans that did not read all: %w", err)
	}
	if len(gaps) > 0 && gaps[0] == scans[0].ScanId {
		p.noteGaps(gaps[:1])
	}
	return nil
}

// noteGaps says that a list can lack something because of the scans, the latest first.
func (p *program) noteGaps(scans []int64) {
	if len(scans) == 0 {
		return
	}
	var numbers []string
	for _, scanId := range scans {
		numbers = append(numbers, strconv.FormatInt(scanId, 10))
	}
	p.say("note: the list can lack something, because these scans did not read all that they were to read: %s; disco scan show %d says more of the latest",
		strings.Join(numbers, ", "), scans[0])
}

// columnsFor returns the columns to read for the form that is printed: those that are
// named for a table, and none for any other form, which means every column.
func (p *program) columnsFor(table ...string) []string {
	if p.globals.output.value == asTable {
		return table
	}
	return nil
}

// printRows prints rows of a view. A table shows of a Diff which properties changed, and
// the other forms have it whole.
func printRows(p *program, list app.List) error {
	asPaths := p.globals.output.value == asTable
	columns := make([]column[app.Row], 0, len(list.Columns))
	for _, name := range list.Columns {
		text := func(row app.Row) string { return cellText(row.Value(name)) }
		if name == "Diff" && asPaths {
			text = func(row app.Row) string { return changedPaths(row.Value(name)) }
		}
		columns = append(columns, column[app.Row]{name, text, true})
	}
	return printList(p, list.Rows, columns)
}

// cellText returns a JSON value as a cell: a text without its quotes, nothing for null,
// and any other value as its JSON.
func cellText(value jsontext.Value) string {
	if value.Kind() == jsontext.KindNull {
		return ""
	}
	var text string
	if err := json.Unmarshal(value, &text); err != nil {
		return string(value) // it is no text
	}
	return text
}

// changedPaths returns the paths of a Diff's entries, each once.
func changedPaths(diff jsontext.Value) string {
	var entries []struct{ Path string }
	if err := json.Unmarshal(diff, &entries); err != nil {
		return string(diff)
	}
	var paths []string
	for _, entry := range entries {
		if !slices.Contains(paths, entry.Path) {
			paths = append(paths, entry.Path)
		}
	}
	return strings.Join(paths, ", ")
}
