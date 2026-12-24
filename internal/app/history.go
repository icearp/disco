package app

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"time"

	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
)

// The errors of a reading command.
var (
	// ErrNoDatabase is the error for a database file that is not there.
	ErrNoDatabase = errors.New("there is no database")

	// ErrNoScan is the error for a scan that the database does not hold.
	ErrNoScan = errors.New("there is no such scan")
)

// OpenToRead opens the database file at a path to read what it holds. It gives
// ErrNoDatabase where there is no file, or one that no scan has written to, because a new
// database would read as an inventory with no scans. The caller closes it.
func OpenToRead(ctx context.Context, path string) (*Database, error) {
	database, err := openDatabase(ctx, path, sqlite.OpenExisting)
	if errors.Is(err, store.ErrNothingThere) {
		return nil, fmt.Errorf("%w at %s: the file is not there or has nothing in it; a scan makes one, and --db names another", ErrNoDatabase, path)
	}
	return database, err
}

// ScanRow is a scan as disco shows it. The fields are named as the columns are, and one
// that is nil has no value.
type ScanRow struct {
	ScanId              int64
	ServiceProviderName string
	PrincipalId         string
	PluginVersion       *string
	PluginSHA256        string
	RulesSHA256         *string
	Options             jsontext.Value
	State               store.ScanState
	ScanStart           time.Time
	Heartbeat           time.Time
	ScanEnd             *time.Time
}

// UnitRow is what became of a unit of a scan, as disco shows it.
type UnitRow struct {
	ScanId              int64
	ServiceProviderName string
	CollectorId         string
	SubAccountId        string
	RegionId            *string
	Outcome             store.Outcome
	Attempts            int
	RecordCount         int
	UnreadCount         int
	Error               *string
	UnitStart           time.Time
	UnitEnd             time.Time
}

// ScanCounts counts the units of a scan by outcome and its changes by type.
type ScanCounts struct{ Units, Changes []Count }

// Scans returns every scan, the latest first. One whose process died is shown as
// interrupted, as the next scan will mark it.
func (d *Database) Scans(ctx context.Context) ([]ScanRow, error) {
	scans, err := d.store.Scans(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // it says what was read
	}
	rows := make([]ScanRow, 0, len(scans))
	for _, scan := range scans {
		rows = append(rows, scanRow(scan.AsOf(time.Now())))
	}
	return rows, nil
}

func scanRow(scan store.Scan) ScanRow {
	row := ScanRow{
		ScanId: scan.ScanId, ServiceProviderName: scan.ServiceProviderName, PrincipalId: scan.PrincipalId,
		PluginVersion: orNil(scan.PluginVersion), PluginSHA256: scan.PluginSHA256, RulesSHA256: orNil(scan.RulesSHA256),
		Options: jsontext.Value(scan.Options), State: scan.State, ScanStart: scan.Started, Heartbeat: scan.Heartbeat,
	}
	if !scan.Ended.IsZero() {
		row.ScanEnd = &scan.Ended
	}
	return row
}

// orNil returns nil for an empty text.
func orNil(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

// Scan returns a scan and its counts. The counts of a scan that runs are those so far.
func (d *Database) Scan(ctx context.Context, scanId int64) (ScanRow, ScanCounts, error) {
	scan, err := d.scan(ctx, scanId)
	if err != nil {
		return ScanRow{}, ScanCounts{}, err
	}
	runs, err := d.store.UnitRuns(ctx, scanId)
	if err != nil {
		return ScanRow{}, ScanCounts{}, err //nolint:wrapcheck // it says what was read
	}
	changes, err := d.store.CountChanges(ctx, scanId)
	if err != nil {
		return ScanRow{}, ScanCounts{}, err //nolint:wrapcheck // it says what was read
	}
	units := map[string]int{}
	for _, run := range runs {
		units[string(run.Outcome)]++
	}
	return scanRow(scan.AsOf(time.Now())), ScanCounts{Units: countedUnits(units), Changes: countedChanges(changes)}, nil
}

// scan returns a scan, or ErrNoScan.
func (d *Database) scan(ctx context.Context, scanId int64) (store.Scan, error) {
	scan, found, err := d.store.ReadScan(ctx, scanId)
	if err != nil {
		return store.Scan{}, err //nolint:wrapcheck // it says what was read
	}
	if !found {
		return store.Scan{}, fmt.Errorf("%w as %d in %s; disco scan list has those that it holds", ErrNoScan, scanId, d.path)
	}
	return scan, nil
}

// Units returns a scan and what became of its units, in the order in which they ended
// first. With outcomes it returns only the units that ended with one of them. A unit that
// has not ended is not among them: the database does not hold it.
func (d *Database) Units(ctx context.Context, scanId int64, only Outcomes) (ScanRow, []UnitRow, error) {
	scan, err := d.scan(ctx, scanId)
	if err != nil {
		return ScanRow{}, nil, err
	}
	runs, err := d.store.UnitRuns(ctx, scanId)
	if err != nil {
		return ScanRow{}, nil, err //nolint:wrapcheck // it says what was read
	}
	rows := []UnitRow{}
	for _, run := range runs {
		if len(only) > 0 && !only[run.Outcome] {
			continue
		}
		rows = append(rows, UnitRow{
			ScanId: scanId, ServiceProviderName: run.ServiceProviderName, CollectorId: run.CollectorId, SubAccountId: run.SubAccountId,
			RegionId: orNil(run.RegionId), Outcome: run.Outcome, Attempts: run.Attempts, RecordCount: run.RecordCount,
			UnreadCount: run.UnreadCount, Error: orNil(run.Error), UnitStart: run.Started, UnitEnd: run.Ended,
		})
	}
	return scanRow(scan.AsOf(time.Now())), rows, nil
}
