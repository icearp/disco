package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/icearp/disco/internal/app"
)

// scanColumns are the columns of a scan. A list shows the first six in a table.
func scanColumns() []column[app.ScanRow] {
	return []column[app.ScanRow]{
		{"ScanId", func(s app.ScanRow) string { return strconv.FormatInt(s.ScanId, 10) }, true},
		{"ServiceProviderName", func(s app.ScanRow) string { return s.ServiceProviderName }, true},
		{"PrincipalId", func(s app.ScanRow) string { return s.PrincipalId }, true},
		{"State", func(s app.ScanRow) string { return string(s.State) }, true},
		{"ScanStart", func(s app.ScanRow) string { return timeText(s.ScanStart) }, true},
		{"ScanEnd", func(s app.ScanRow) string {
			if s.ScanEnd == nil {
				return ""
			}
			return timeText(*s.ScanEnd)
		}, true},
		{"Heartbeat", func(s app.ScanRow) string { return timeText(s.Heartbeat) }, false},
		{"PluginVersion", func(s app.ScanRow) string { return orEmpty(s.PluginVersion) }, false},
		{"PluginSHA256", func(s app.ScanRow) string { return s.PluginSHA256 }, false},
		{"RulesSHA256", func(s app.ScanRow) string { return orEmpty(s.RulesSHA256) }, false},
		{"Options", func(s app.ScanRow) string { return string(s.Options) }, false},
	}
}

func unitColumns() []column[app.UnitRow] {
	return []column[app.UnitRow]{
		{"ScanId", func(u app.UnitRow) string { return strconv.FormatInt(u.ScanId, 10) }, false},
		{"ServiceProviderName", func(u app.UnitRow) string { return u.ServiceProviderName }, false},
		{"Outcome", func(u app.UnitRow) string { return string(u.Outcome) }, true},
		{"SubAccountId", func(u app.UnitRow) string { return u.SubAccountId }, true},
		{"RegionId", func(u app.UnitRow) string { return orEmpty(u.RegionId) }, true},
		{"CollectorId", func(u app.UnitRow) string { return u.CollectorId }, true},
		{"RecordCount", func(u app.UnitRow) string { return strconv.Itoa(u.RecordCount) }, true},
		{"UnreadCount", func(u app.UnitRow) string { return strconv.Itoa(u.UnreadCount) }, true},
		{"Attempts", func(u app.UnitRow) string { return strconv.Itoa(u.Attempts) }, true},
		{"UnitStart", func(u app.UnitRow) string { return timeText(u.UnitStart) }, false},
		{"UnitEnd", func(u app.UnitRow) string { return timeText(u.UnitEnd) }, false},
		{"Error", func(u app.UnitRow) string { return orEmpty(u.Error) }, true},
	}
}

func (p *program) scanList() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List the scans, the latest first", Args: cobra.NoArgs,
		RunE: p.reads([]string{asTable, asJSON, asJSONLines, asCSV}, func(ctx context.Context, database *app.Database, _ []string) error {
			scans, err := database.Scans(ctx)
			if err != nil {
				return err //nolint:wrapcheck // it says what was read
			}
			return printList(p, scans, scanColumns())
		}),
	}
}

func (p *program) scanUnits() *cobra.Command {
	var outcomes []string
	var units *cobra.Command
	units = &cobra.Command{
		Use: "units <scan>", Short: "List what became of each unit of a scan",
		RunE: p.reads([]string{asTable, asJSON, asJSONLines, asCSV}, func(ctx context.Context, database *app.Database, args []string) error {
			if units.Flags().Changed("outcome") && len(outcomes) == 0 {
				return errors.New("--outcome is given with no outcome; name at least one, as in --outcome denied, or leave it out")
			}
			only, err := app.ParseOutcomes(outcomes)
			if err != nil {
				return fmt.Errorf("--outcome: %w", err)
			}
			scanId, err := scanNumber(args)
			if err != nil {
				return err
			}
			scan, rows, err := database.Units(ctx, scanId, only)
			if err != nil {
				return err //nolint:wrapcheck // it names the scan and the database
			}
			p.noteUnfinished(scan)
			return printList(p, rows, unitColumns())
		}),
	}
	units.Flags().StringSliceVar(&outcomes, "outcome", nil, "list only the units with one of these `OUTCOMES`, as in denied,partial")
	return units
}

// shownScan is a scan with its counts, as JSON.
type shownScan struct {
	app.ScanRow

	Units, Changes map[string]int
}

func (p *program) scanShow() *cobra.Command {
	return &cobra.Command{
		Use: "show <scan>", Short: "Show a scan, with its units and changes counted",
		RunE: p.reads([]string{asTable, asJSON}, func(ctx context.Context, database *app.Database, args []string) error {
			scanId, err := scanNumber(args)
			if err != nil {
				return err
			}
			scan, counts, err := database.Scan(ctx, scanId)
			if err != nil {
				return err //nolint:wrapcheck // it names the scan and the database
			}
			p.noteUnfinished(scan)
			return p.showScan(scan, counts)
		}),
	}
}

// noteUnfinished says that the units of a scan are not all there.
func (p *program) noteUnfinished(scan app.ScanRow) {
	if scan.State != app.ScanEnded {
		p.say("note: scan %d has not run to its end, and its units that have not ended are left out", scan.ScanId)
	}
}

func (p *program) showScan(scan app.ScanRow, counts app.ScanCounts) error {
	if p.globals.output.value == asJSON {
		if err := printJSON(p.stdout, shownScan{scan, byName(counts.Units), byName(counts.Changes)}); err != nil {
			return fmt.Errorf("print the scan: %w", err)
		}
		return nil
	}
	var lines [][]string
	for _, one := range scanColumns() {
		lines = append(lines, []string{one.name, one.text(scan)})
	}
	lines = append(lines, []string{"Units", listed(counts.Units)}, []string{"Changes", listed(counts.Changes)})
	if err := printAligned(p.stdout, lines); err != nil {
		return fmt.Errorf("print the scan: %w", err)
	}
	return nil
}

// reads returns the run of a command that reads the database, and can print the forms.
func (p *program) reads(forms []string, read func(context.Context, *app.Database, []string) error) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, args []string) (err error) {
		if err = p.globals.settle(command.InheritedFlags()); err != nil {
			return err
		}
		if err = p.globals.checkOutput(forms...); err != nil {
			return err
		}
		if p.log, err = p.newLog(); err != nil {
			return err
		}
		path, err := p.databasePath()
		if err != nil {
			return err
		}
		database, err := app.OpenToRead(command.Context(), path)
		if err != nil {
			return err //nolint:wrapcheck // it names the database
		}
		defer func() { err = errors.Join(err, database.Close()) }()
		return read(command.Context(), database, args)
	}
}

// scanNumber returns the ScanId that is the one argument of a command.
func scanNumber(args []string) (int64, error) {
	if len(args) != 1 {
		return 0, fmt.Errorf("give the number of one scan, and not %d words; disco scan list has the numbers", len(args))
	}
	scanId, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is no number of a scan; disco scan list has the numbers", args[0])
	}
	return scanId, nil
}
