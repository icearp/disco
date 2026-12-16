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
INSERT INTO Scan (ServiceProviderName, PrincipalId, PluginVersion, Options, State, ScanStart, Heartbeat)
VALUES (?1, ?2, ?3, ?4, 'Running', ?5, ?5)`
	var scanId int64
	err := s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := markDead(ctx, tx, scan.Started); err != nil {
			return err
		}
		inserted, err := tx.ExecContext(ctx, record,
			scan.ServiceProviderName, scan.PrincipalId, scan.PluginVersion, scan.Options, timeText(scan.Started))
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
	const find = `
SELECT ServiceProviderName, PrincipalId, PluginVersion, Options, State, ScanStart, Heartbeat, COALESCE(ScanEnd, '')
FROM Scan WHERE ScanId = ?`
	if err := s.open(); err != nil {
		return store.Scan{}, false, err
	}
	scan := store.Scan{ScanId: scanId}
	var started, heartbeat, ended string
	err := s.read.QueryRowContext(ctx, find, scanId).Scan(&scan.ServiceProviderName, &scan.PrincipalId,
		&scan.PluginVersion, &scan.Options, &scan.State, &started, &heartbeat, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Scan{}, false, nil
	}
	if err != nil {
		return store.Scan{}, false, fmt.Errorf("read the row of scan %d: %w", scanId, err)
	}
	times := []struct {
		text string
		into *time.Time
	}{{started, &scan.Started}, {heartbeat, &scan.Heartbeat}, {ended, &scan.Ended}}
	for _, one := range times {
		if *one.into, err = readTime(one.text); err != nil {
			return store.Scan{}, false, fmt.Errorf("read the row of scan %d: %w", scanId, err)
		}
	}
	return scan, true, nil
}

// ResumeScan has a scan that does not run, run again from now.
func (s *Store) ResumeScan(ctx context.Context, scanId int64, now time.Time) error {
	err := s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := markDead(ctx, tx, now); err != nil {
			return err
		}
		var state store.ScanState
		err := tx.QueryRowContext(ctx, "SELECT State FROM Scan WHERE ScanId = ?", scanId).Scan(&state)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return store.ErrNoScan
		case err != nil:
			return fmt.Errorf("read its state: %w", err)
		case state == store.ScanRunning:
			return store.ErrScanRuns
		}
		// The scan runs from now, and the locks it still holds are heard of with it:
		// a scan has one heartbeat.
		_, err = heard(ctx, tx, scanId, now)
		return err
	})
	if err != nil {
		return fmt.Errorf("resume scan %d: %w", scanId, err)
	}
	return nil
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
