package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/icearp/disco/internal/store"
)

// BeginScan records a new scan, which runs, and returns its ScanId.
func (s *Store) BeginScan(ctx context.Context, scan store.NewScan) (int64, error) {
	const record = `
INSERT INTO Scan (ServiceProviderName, PrincipalId, PluginVersion, PluginSHA256, RulesSHA256, Options, State, ScanStart, Heartbeat)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, 'Running', ?7, ?7)`
	var scanId int64
	err := s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := markDead(ctx, tx, scan.Started); err != nil {
			return err
		}
		inserted, err := tx.ExecContext(ctx, record,
			scan.ServiceProviderName, scan.PrincipalId, scan.PluginVersion, scan.PluginSHA256, scan.RulesSHA256, scan.Options,
			timeText(scan.Started))
		if err != nil {
			return fmt.Errorf("record the scan: %w", err)
		}
		scanId, err = inserted.LastInsertId()
		if err != nil {
			return fmt.Errorf("read the new ScanId: %w", err)
		}
		return nil
	})
	return scanId, err
}

// markDead marks each scan as interrupted that says it runs and whose heartbeat is
// stale at now: its process died. Such a scan ended when it was last heard of.
func markDead(ctx context.Context, tx *sql.Tx, now time.Time) error {
	// The database holds every time as text of one width, in UTC, so two times
	// compare as their texts do. A heartbeat is stale as a scan lock's is: when it is
	// older than StaleAfter at now, rounded down to the second.
	const mark = "UPDATE Scan SET State = 'Interrupted', ScanEnd = Heartbeat WHERE State = 'Running' AND Heartbeat < ?"
	if _, err := tx.ExecContext(ctx, mark, timeText(now.Add(-store.StaleAfter))); err != nil {
		return fmt.Errorf("mark the scans that died: %w", err)
	}
	return nil
}

// ReadScan returns a scan's row.
func (s *Store) ReadScan(ctx context.Context, scanId int64) (store.Scan, bool, error) {
	if err := s.open(); err != nil {
		return store.Scan{}, false, err
	}
	return readScan(ctx, s.read, scanId)
}

// Scans returns the row of every scan, the latest first.
func (s *Store) Scans(ctx context.Context) ([]store.Scan, error) {
	if err := s.open(); err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, selectScan+" ORDER BY ScanId DESC")
	if err != nil {
		return nil, fmt.Errorf("read the rows of the scans: %w", err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	var scans []store.Scan
	for rows.Next() {
		scan, err := scanOf(rows)
		if err != nil {
			return nil, fmt.Errorf("read the rows of the scans: %w", err)
		}
		scans = append(scans, scan)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the rows of the scans: %w", err)
	}
	return scans, nil
}

// rowReader is a pool or a transaction.
type rowReader interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// readScan returns a scan's row, and whether the store holds it.
func readScan(ctx context.Context, from rowReader, scanId int64) (store.Scan, bool, error) {
	scan, err := scanOf(from.QueryRowContext(ctx, selectScan+" WHERE ScanId = ?", scanId))
	if errors.Is(err, sql.ErrNoRows) {
		return store.Scan{}, false, nil
	}
	if err != nil {
		return store.Scan{}, false, fmt.Errorf("read the row of scan %d: %w", scanId, err)
	}
	return scan, true, nil
}

// selectScan reads the columns that scanOf takes.
const selectScan = `
SELECT ScanId, ServiceProviderName, PrincipalId, PluginVersion, PluginSHA256, RulesSHA256, Options, State, ScanStart,
  Heartbeat, COALESCE(ScanEnd, '')
FROM Scan`

// scanOf returns the scan in a row of selectScan.
func scanOf(row interface{ Scan(into ...any) error }) (store.Scan, error) {
	var scan store.Scan
	var started, heartbeat, ended string
	err := row.Scan(&scan.ScanId, &scan.ServiceProviderName, &scan.PrincipalId,
		&scan.PluginVersion, &scan.PluginSHA256, &scan.RulesSHA256, &scan.Options, &scan.State, &started, &heartbeat, &ended)
	if err != nil {
		return store.Scan{}, err //nolint:wrapcheck // the callers say which scan
	}
	times := []struct {
		text string
		into *time.Time
	}{{started, &scan.Started}, {heartbeat, &scan.Heartbeat}, {ended, &scan.Ended}}
	for _, one := range times {
		if *one.into, err = readTime(one.text); err != nil {
			return store.Scan{}, err
		}
	}
	return scan, nil
}

// EndScan records that a scan ended at now.
func (s *Store) EndScan(ctx context.Context, scanId int64, state store.ScanState, now time.Time) error {
	if state != store.ScanEnded && state != store.ScanInterrupted {
		return fmt.Errorf("end scan %d as %q: %w", scanId, state, store.ErrScanState)
	}
	err := s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		ended, err := tx.ExecContext(ctx, "UPDATE Scan SET State = ?, ScanEnd = ? WHERE ScanId = ?", state, timeText(now), scanId)
		if err != nil {
			return fmt.Errorf("record its end: %w", err)
		}
		rows, err := ended.RowsAffected()
		if err != nil {
			return fmt.Errorf("count its rows: %w", err)
		}
		if rows == 0 {
			return store.ErrNoScan
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("end scan %d: %w", scanId, err)
	}
	return nil
}
