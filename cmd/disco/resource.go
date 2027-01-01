package main

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/icearp/disco/internal/app"
)

// longestValue is how many characters of a value the table of a history shows.
const longestValue = 80

// uniqueIdToo is the help of a command about one resource on the ID that it takes.
const uniqueIdToo = "The ResourceId can also be the unique ID that the provider gave the resource, as sg-0123 in AWS."

func (p *program) resourceShow() *cobra.Command {
	var asOf filterText
	var history bool
	var show *cobra.Command
	show = &cobra.Command{
		Use: "show <ResourceId>", Short: "Show a resource, or what changed in it",
		Long: "Show a resource with its tags, the resources that it refers to, and its properties.\n\n" +
			uniqueIdToo,
		RunE: p.reads([]string{asTable, asJSON, asJSONLines, asCSV}, func(ctx context.Context, database *app.Database, args []string) error {
			id, err := oneResource(args)
			if err != nil {
				return err
			}
			if history {
				changes, historyErr := database.History(ctx, id)
				if historyErr != nil {
					return historyErr //nolint:wrapcheck // it names the resource
				}
				return p.showHistory(changes)
			}
			if err = p.globals.checkOutput(asTable, asJSON); err != nil {
				return err
			}
			scanId, err := p.scanAsOf(ctx, database, string(asOf))
			if err != nil {
				return err
			}
			resource, err := database.Resource(ctx, id, scanId)
			if err != nil {
				return withCommands(err, show.Flags())
			}
			return p.showResource(resource)
		}),
	}
	show.Flags().Var(&asOf, "as-of", "show the resource as it was once this `SCAN` had ended, given by its number, or the last scan that had ended at this time, as in 2026-12-24 (UTC) or 2026-12-24T18:00:00Z")
	show.Flags().BoolVar(&history, "history", false, "show what changed in the resource, the latest first; a table cuts long values, and --output json has them whole")
	show.MarkFlagsMutuallyExclusive("as-of", "history")
	return show
}

// oneResource returns the ID that a command about one resource was given.
func oneResource(args []string) (string, error) {
	if len(args) != 1 || args[0] == "" {
		return "", errors.New("give the ResourceId of one resource; disco resource list has them")
	}
	return args[0], nil
}

func (p *program) relationshipList() *cobra.Command {
	direction := oneOf{words: []string{"in", "out"}}
	var list *cobra.Command
	list = &cobra.Command{
		Use: "list <ResourceId>", Short: "List what a resource refers to, and what refers to it",
		Long: "List what a resource refers to, what refers to it, its parent and its children.\n\n" +
			"The Direction is out for a resource that this one refers to, and in for one that refers to this one.\n" +
			"A child is a resource that the provider lists under its parent, as a bucket policy under its bucket.\n\n" +
			uniqueIdToo,
		RunE: p.reads([]string{asTable, asJSON, asJSONLines, asCSV}, func(ctx context.Context, database *app.Database, args []string) error {
			id, err := oneResource(args)
			if err != nil {
				return err
			}
			related, err := database.Related(ctx, id, app.RelatedFilter{Out: direction.value != "in", In: direction.value != "out"})
			if err != nil {
				return withCommands(err, list.Flags())
			}
			if err := p.noteLatest(ctx, database); err != nil {
				return err
			}
			if len(related.Rows) == 0 {
				p.say("note: no relationship of this resource in %s matches", database.Path())
			}
			if p.globals.output.value == asTable {
				return printList(p, related.Rows, otherEnd())
			}
			return printRows(p, related)
		}),
	}
	list.Flags().Var(&direction, "direction", "list only one `DIRECTION`: out for what the resource refers to and its parent, in for what refers to it and its children")
	return list
}

// otherEnd returns the columns of a table of relationships, which shows of each the
// resource that is not the one asked for.
func otherEnd() []column[app.Row] {
	at := func(ofSource, ofTarget string) func(app.Row) string {
		return func(row app.Row) string {
			switch cellText(row.Value("Direction")) {
			case "out", "parent":
				return cellText(row.Value(ofTarget))
			default:
				return cellText(row.Value(ofSource))
			}
		}
	}
	return []column[app.Row]{
		{"Direction", at("Direction", "Direction"), true},
		{"RelatedResourceType", at("ResourceType", "TargetResourceType"), true},
		{"RelatedResourceId", at("ResourceId", "TargetResourceId"), true},
		{"PropertyPath", at("PropertyPath", "PropertyPath"), true},
	}
}

// scanAsOf returns the number of the scan that --as-of names, and app.Latest without it. It
// notes what the state of a resource as of that scan can lack.
func (p *program) scanAsOf(ctx context.Context, database *app.Database, asOf string) (int64, error) {
	gaps, err := database.WithGaps(ctx, "")
	if err != nil {
		return 0, fmt.Errorf("find the scans that did not read all: %w", err)
	}
	noteGap := func(scanId int64) {
		p.say("note: scan %d did not read all that it was to read, so the state can be that of an earlier scan; disco scan show %d says more", scanId, scanId)
	}
	if asOf == "" {
		scans, scansErr := database.Scans(ctx)
		if scansErr != nil {
			return 0, scansErr //nolint:wrapcheck // it says what was read
		}
		if len(scans) > 0 && slices.Contains(gaps, scans[0].ScanId) {
			noteGap(scans[0].ScanId)
		}
		return app.Latest, nil
	}
	scan, err := database.AsOf(ctx, asOf)
	if err != nil {
		return 0, fmt.Errorf("--as-of: %w", err)
	}
	p.say("note: as of scan %d, which began at %s", scan.ScanId, timeText(scan.ScanStart))
	p.noteUnfinished(scan)
	if scan.State == app.ScanEnded && slices.Contains(gaps, scan.ScanId) {
		noteGap(scan.ScanId)
	}
	return scan.ScanId, nil
}

// withCommands adds to an error about a resource that is not there now, or was not there
// then, the commands that show what the database has of it.
func withCommands(err error, flags *pflag.FlagSet) error {
	show := func(resourceId string, more ...string) string {
		words := append([]string{"resource", "show", resourceId}, more...)
		for _, name := range []string{"db", "config"} {
			if flag := flags.Lookup(name); flag.Changed {
				words = append(words, "--"+name, flag.Value.String())
			}
		}
		return "\n  " + app.CommandLine(words...)
	}
	var gone *app.GoneError
	var notThen *app.NotThenError
	switch {
	case errors.As(err, &gone) && gone.NextResourceId != "":
		return fmt.Errorf("%w. To see it:%s", err, show(gone.NextResourceId))
	case errors.As(err, &gone) && gone.LastScanId != 0:
		return fmt.Errorf("%w. To see its last state, and what changed in it:%s%s", err,
			show(gone.LastResourceId, "--as-of", fmt.Sprint(gone.LastScanId)), show(gone.ResourceId, "--history"))
	case gone != nil:
		return fmt.Errorf("%w. To see what changed in it:%s", err, show(gone.ResourceId, "--history"))
	case errors.As(err, &notThen):
		var commands strings.Builder
		for _, resourceId := range notThen.Then {
			commands.WriteString(show(resourceId, "--as-of", fmt.Sprint(notThen.ScanId)))
		}
		if commands.Len() > 0 {
			return fmt.Errorf("%w. To see it:%s", err, commands.String())
		}
		for _, resourceId := range notThen.Known {
			commands.WriteString(show(resourceId, "--history"))
		}
		return fmt.Errorf("%w. To see when it was:%s", err, commands.String())
	}
	return err
}

// showResource prints a resource with the columns of the view CurrentResource and its
// Relationships.
func (p *program) showResource(resource app.Row) error {
	var err error
	if p.globals.output.value == asJSON {
		err = printJSON(p.stdout, resource, jsontext.WithIndent("  "))
	} else {
		err = printResource(p.stdout, resource)
	}
	if err != nil {
		return fmt.Errorf("print the resource: %w", err)
	}
	return nil
}

// printResource prints a resource for a person: the facts that there are, and then what
// can be long.
func printResource(to io.Writer, resource app.Row) error {
	var facts [][]string
	for _, name := range []string{
		"ResourceId", "ResourceType", "ResourceName", "ServiceProviderName", "SubAccountId", "RegionId", "AvailabilityZone",
		"ServiceName", "ParentResourceId", "UniqueId", "ManagedBy", "OwnerAccountId", "OwnerAccountName", "CreatedTime",
		"FirstSeenScanId", "FirstSeenTime", "LastSeenScanId", "LastSeenTime", "VersionNumber",
	} {
		if text := cellText(resource.Value(name)); text != "" {
			facts = append(facts, []string{name, text})
		}
	}
	if err := printAligned(to, facts); err != nil {
		return err
	}
	sections, err := sectionsOf(resource)
	if err != nil {
		return err
	}
	for _, section := range sections {
		if len(section.lines) == 0 {
			continue
		}
		if _, err := fmt.Fprintf(to, "\n%s\n", section.title); err != nil {
			return err //nolint:wrapcheck // the caller says what was printed
		}
		if err := printAligned(to, section.lines); err != nil {
			return err
		}
	}
	return printProperties(to, resource.Value("Properties"))
}

// section is a part of a resource that has a title and lines of its own.
type section struct {
	title string
	lines [][]string
}

// sectionsOf returns the parts of a resource between the facts and the properties. A part
// that the resource does not have has no lines.
func sectionsOf(resource app.Row) ([]section, error) {
	var parts struct {
		Tags          map[string]string
		Relationships []struct {
			PropertyPath, TargetResourceId string
			TargetResourceType             *string
		}
		Unread []struct{ Operation, Code string }
	}
	for name, into := range map[string]any{"Tags": &parts.Tags, "Relationships": &parts.Relationships, "Unread": &parts.Unread} {
		if err := json.Unmarshal(resource.Value(name), into); err != nil {
			return nil, fmt.Errorf("read the %s: %w", name, err)
		}
	}
	tags, references, unread := section{title: "Tags"}, section{title: "Relationships"}, section{title: "Unread"}
	for _, key := range slices.Sorted(maps.Keys(parts.Tags)) {
		tags.lines = append(tags.lines, []string{"  " + key, parts.Tags[key]})
	}
	for _, edge := range parts.Relationships {
		references.lines = append(references.lines, []string{"  " + edge.PropertyPath, orEmpty(edge.TargetResourceType), edge.TargetResourceId})
	}
	for _, call := range parts.Unread {
		unread.lines = append(unread.lines, []string{"  " + call.Operation, call.Code})
	}
	return []section{tags, references, unread}, nil
}

// printProperties prints the properties as JSON. JSON may hold the control characters
// from U+007F on as they are, and a terminal can obey them, so they are printed as escapes.
func printProperties(to io.Writer, properties jsontext.Value) error {
	indented := properties.Clone()
	if err := indented.Indent(jsontext.WithIndent("  ")); err != nil {
		return fmt.Errorf("read the Properties: %w", err)
	}
	var text strings.Builder
	for _, r := range string(indented) {
		if r > unicode.MaxASCII-1 && unicode.IsControl(r) {
			fmt.Fprintf(&text, `\u%04x`, r)
			continue
		}
		text.WriteRune(r)
	}
	_, err := fmt.Fprintf(to, "\nProperties\n%s\n", text.String())
	return err //nolint:wrapcheck // the caller says what was printed
}

// showHistory prints the changes of a resource. The forms other than a table have the
// columns of the view ChangeLog.
func (p *program) showHistory(changes app.List) error {
	if p.globals.output.value != asTable {
		return printRows(p, changes)
	}
	for at, change := range changes.Rows {
		if at > 0 {
			if _, err := fmt.Fprintln(p.stdout); err != nil {
				return fmt.Errorf("print the changes: %w", err)
			}
		}
		if err := printChange(p.stdout, change); err != nil {
			return fmt.Errorf("print the changes: %w", err)
		}
	}
	return nil
}

// printChange prints a change with a line for each property that changed.
func printChange(to io.Writer, change app.Row) error {
	text := func(name string) string { return app.Printable(cellText(change.Value(name))) }
	if _, err := fmt.Fprintf(to, "Scan %s  %s  %s\n", text("ScanId"), text("ChangePeriodEnd"), text("ChangeType")); err != nil {
		return err //nolint:wrapcheck // the caller says what was printed
	}
	var lines [][]string
	if previous := text("PreviousResourceId"); previous != "" {
		lines = append(lines, []string{"  ResourceId", previous + " -> " + text("ResourceId")})
	}
	var entries []struct {
		Path          string
		Before, After jsontext.Value
	}
	if err := json.Unmarshal(change.Value("Diff"), &entries); err != nil {
		return fmt.Errorf("read the Diff: %w", err)
	}
	for _, entry := range entries {
		var what string
		switch {
		case entry.Before == nil:
			what = "added    " + shownValue(entry.Path, entry.After)
		case entry.After == nil:
			what = "removed  " + shownValue(entry.Path, entry.Before)
		case entry.Before.Kind() != entry.After.Kind():
			what = cut(string(entry.Before)) + " -> " + cut(string(entry.After)) // "5" and 5 look the same without quotes
		default:
			what = shownValue(entry.Path, entry.Before) + " -> " + shownValue(entry.Path, entry.After)
		}
		lines = append(lines, []string{"  " + entry.Path, what})
	}
	return printAligned(to, lines)
}

// shownValue returns a value of a Diff for a table: a relationship as its property and its
// target, a text without its quotes, and any other value as its JSON. A relationship is not
// cut, because a part of a ResourceId names nothing.
func shownValue(path string, value jsontext.Value) string {
	var edge struct{ PropertyPath, TargetResourceId string }
	if path == "Relationships[*]" && json.Unmarshal(value, &edge) == nil {
		return edge.PropertyPath + " -> " + edge.TargetResourceId
	}
	text := cellText(value)
	if text == "" {
		text = string(value) // null, or a text with nothing in it
	}
	return cut(text)
}

// cut returns a text as a table shows it where it is long.
func cut(text string) string {
	if utf8.RuneCountInString(text) <= longestValue {
		return text
	}
	return string([]rune(text)[:longestValue]) + "…"
}
