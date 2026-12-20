package sqlite

import (
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/icearp/disco/internal/store"
)

// Changes returns the changes a scan has logged, in the order it logged them.
func (s *Store) Changes(ctx context.Context, scanId int64) ([]store.Change, error) {
	const find = `
SELECT ChangeType, COALESCE(ResourceId, ''), COALESCE(PreviousResourceId, ''), COALESCE(Diff, ''),
  COALESCE(ChangePeriodStart, ''), ChangePeriodEnd
FROM Change WHERE ScanId = ? ORDER BY ChangeId`
	if err := s.open(); err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, find, scanId)
	if err != nil {
		return nil, fmt.Errorf("read the changes of scan %d: %w", scanId, err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	var changes []store.Change
	for rows.Next() {
		var logged store.Change
		var diff, start, end string
		if err = rows.Scan(&logged.ChangeType, &logged.ResourceId, &logged.PreviousResourceId, &diff, &start, &end); err != nil {
			return nil, fmt.Errorf("read the changes of scan %d: %w", scanId, err)
		}
		if diff != "" {
			if err = json.Unmarshal([]byte(diff), &logged.Diff); err != nil {
				return nil, fmt.Errorf("read the diff of a change of %s: %w", logged.ResourceId, err)
			}
		}
		if logged.ChangePeriodStart, err = readTime(start); err != nil {
			return nil, err
		}
		if logged.ChangePeriodEnd, err = readTime(end); err != nil {
			return nil, err
		}
		changes = append(changes, logged)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the changes of scan %d: %w", scanId, err)
	}
	return changes, nil
}

// UnitRuns returns the outcome rows of a scan, in the order the units first ended.
func (s *Store) UnitRuns(ctx context.Context, scanId int64) ([]store.UnitRun, error) {
	const find = `
SELECT ServiceProviderName, CollectorId, SubAccountId, COALESCE(RegionId, ''), Outcome, Attempts, RecordCount,
  UnreadCount, COALESCE(Error, ''), COALESCE(LastAttemptOutcome, ''), COALESCE(LastAttemptError, ''), UnitStart, UnitEnd
FROM ScanUnit WHERE ScanId = ? ORDER BY ScanUnitKey`
	if err := s.open(); err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, find, scanId)
	if err != nil {
		return nil, fmt.Errorf("read the units of scan %d: %w", scanId, err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	var runs []store.UnitRun
	for rows.Next() {
		var run store.UnitRun
		var start, end string
		err := rows.Scan(&run.ServiceProviderName, &run.CollectorId, &run.SubAccountId, &run.RegionId, &run.Outcome,
			&run.Attempts, &run.RecordCount, &run.UnreadCount, &run.Error, &run.LastAttemptOutcome, &run.LastAttemptError,
			&start, &end)
		if err != nil {
			return nil, fmt.Errorf("read the units of scan %d: %w", scanId, err)
		}
		if run.Started, err = readTime(start); err != nil {
			return nil, err
		}
		if run.Ended, err = readTime(end); err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the units of scan %d: %w", scanId, err)
	}
	return runs, nil
}

// Current returns the resource that exists under a ResourceId, with its current
// version.
func (s *Store) Current(ctx context.Context, serviceProviderName, resourceId string) (store.Record, bool, error) {
	const find = `
SELECT` + storedColumns + `, COALESCE(r.ManagedBy, ''), COALESCE(r.OwnerAccountId, ''), COALESCE(r.OwnerAccountName, '')
FROM Resource r
JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey AND v.ValidToScanId IS NULL
WHERE r.ServiceProviderName = ? AND r.ResourceId = ? AND r.DeletedScanId IS NULL`
	if err := s.open(); err != nil {
		return store.Record{}, false, err
	}
	var row storedRow
	var record store.Record
	columns := append(row.columns(), &record.ManagedBy, &record.OwnerAccountId, &record.OwnerAccountName)
	err := s.read.QueryRowContext(ctx, find, serviceProviderName, resourceId).Scan(columns...)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Record{}, false, nil
	}
	if err != nil {
		return store.Record{}, false, fmt.Errorf("read the resource %s: %w", resourceId, err)
	}
	record.Version, err = row.decoded()
	if err != nil {
		return store.Record{}, false, err
	}
	return record, true, nil
}
