package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"slices"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

// batch is the number of resources the rules are handed from one read. A read ends
// before the rules write, so no statement reads rows that another is changing.
const batch = 500

// stagedColumns are the columns of a staged record s, in the order of
// versionRow.columns.
const stagedColumns = `
  s.ResourceId, s.ResourceType, s.SubAccountId, s.RegionId, s.ParentResourceId, s.UniqueId, s.CreatedTime,
  s.ResourceName, s.AvailabilityZone, COALESCE(s.Tags, ''), s.Properties, s.Relationships, COALESCE(s.Unread, ''),
  s.ContentHash`

// storedColumns are the columns of a resource r with a version v of it: those of
// versionRow.columns, then the key of the resource, which is 0 where there is none,
// whether it is live, and the key of the version's schema. They can be read where a
// left join found no resource.
const storedColumns = `
  COALESCE(r.ResourceId, ''), COALESCE(r.ResourceType, ''), COALESCE(r.SubAccountId, ''), COALESCE(r.RegionId, ''),
  COALESCE(r.ParentResourceId, ''), COALESCE(r.UniqueId, ''), COALESCE(r.CreatedTime, ''),
  COALESCE(v.ResourceName, ''), COALESCE(v.AvailabilityZone, ''), COALESCE(v.Tags, ''), COALESCE(v.Properties, ''),
  (SELECT json_group_array(json_object(
     'PropertyPath', e.PropertyPath, 'RelationshipType', e.RelationshipType, 'TargetResourceId', e.TargetResourceId)
     ORDER BY e.PropertyPath, e.TargetResourceId)
   FROM Relationship e WHERE e.ResourceKey = v.ResourceKey AND e.VersionNumber = v.VersionNumber),
  COALESCE(v.Unread, ''), v.ContentHash,
  COALESCE(r.ResourceKey, 0), COALESCE(r.DeletedScanId IS NULL, 0), COALESCE(v.CollectorSchemaKey, 0)`

// storedRow receives storedColumns.
type storedRow struct {
	versionRow

	key       int64
	live      bool
	schemaKey int64
}

func (r *storedRow) columns() []any {
	return append(r.versionRow.columns(), &r.key, &r.live, &r.schemaKey)
}

// view is the inventory as the change rules see it while they work on one unit. It
// lives inside the unit's transaction.
type view struct {
	tx      *sql.Tx
	staging *staging

	// ending is how the unit ended.
	ending store.End

	// schemaKey is the key of the unit's collector schema.
	schemaKey int64

	// noted says that the database has what this unit's records were redacted with.
	noted bool

	// schemas holds the collector schemas read so far, by key.
	schemas map[int64]change.Schema

	// earlier is the start of the unit's last complete run in an earlier scan, where
	// there is one.
	earlier sql.NullString

	// starts holds the times that lastSighting has read.
	starts map[sightingOf]sql.NullString

	// statements holds the statements prepared so far, by their text. They are closed
	// with the transaction.
	statements map[string]*sql.Stmt
}

func newView(ctx context.Context, tx *sql.Tx, staging *staging, end store.End) (*view, error) {
	v := &view{
		tx: tx, staging: staging, ending: end,
		schemas: map[int64]change.Schema{}, starts: map[sightingOf]sql.NullString{}, statements: map[string]*sql.Stmt{},
	}
	if err := v.registerSchema(ctx); err != nil {
		return nil, err
	}
	const lastComplete = `
SELECT UnitStart FROM ScanUnit
WHERE ServiceProviderName = ? AND CollectorId = ? AND SubAccountId = ? AND COALESCE(RegionId, '') = ?
  AND Outcome = 'Complete' AND ScanId < ?
ORDER BY ScanId DESC LIMIT 1`
	err := v.row(ctx, lastComplete, append(v.identity(), staging.unit.ScanId)...).Scan(&v.earlier)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read the earlier runs of the unit of %s: %w", staging.unit.CollectorId, err)
	}
	return v, nil
}

// identity returns what names the unit in every scan.
func (v *view) identity() []any {
	unit := v.staging.unit
	return []any{unit.ServiceProviderName, unit.CollectorId, unit.SubAccountId, unit.RegionId}
}

// rulesUnit returns the unit as the change rules need to know it.
func (v *view) rulesUnit() change.Unit {
	return change.Unit{
		Complete:        v.ending.Outcome == store.Complete,
		CompletedBefore: v.earlier.Valid,
		Schema:          v.staging.unit.Schema,
		Replacement:     v.staging.unit.Replacement,
	}
}

// prepare makes sure the statement of a text is prepared. A statement is prepared
// once for the transaction, which closes it when it ends.
func (v *view) prepare(ctx context.Context, text string) error {
	if _, ok := v.statements[text]; ok {
		return nil
	}
	statement, err := v.tx.PrepareContext(ctx, text) //nolint:sqlclosecheck // database/sql closes a transaction's statements when it ends
	if err != nil {
		return fmt.Errorf("prepare a statement: %w", err)
	}
	v.statements[text] = statement
	return nil
}

// exec runs a statement and returns the number of rows it changed.
func (v *view) exec(ctx context.Context, text string, args ...any) (int64, error) {
	if err := v.prepare(ctx, text); err != nil {
		return 0, err
	}
	result, err := v.statements[text].ExecContext(ctx, args...)
	if err != nil {
		return 0, err //nolint:wrapcheck // each caller says what the statement was for
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return 0, err //nolint:wrapcheck // each caller says what the statement was for
	}
	return changed, nil
}

// row runs a query for one row. A statement that cannot be prepared gives its error at
// Scan.
func (v *view) row(ctx context.Context, text string, args ...any) oneRow {
	if err := v.prepare(ctx, text); err != nil {
		return oneRow{failed: err}
	}
	return oneRow{row: v.statements[text].QueryRowContext(ctx, args...)}
}

// oneRow is the row of a query, or the error that kept the query from running.
type oneRow struct {
	row    *sql.Row
	failed error
}

// Scan reads the row, as sql.Row.Scan does.
func (r oneRow) Scan(into ...any) error {
	if r.failed != nil {
		return r.failed
	}
	return r.row.Scan(into...) //nolint:wrapcheck // each caller says what the query was for
}

// rows runs a query for any number of rows.
func (v *view) rows(ctx context.Context, text string, args ...any) (*sql.Rows, error) {
	if err := v.prepare(ctx, text); err != nil {
		return nil, err
	}
	return v.statements[text].QueryContext(ctx, args...) //nolint:wrapcheck // each caller says what the query was for
}

// stored reads every row of a query for storedColumns. The rows may hold columns
// before those, which the caller reads into before.
func (v *view) stored(ctx context.Context, text string, before func() []any, args ...any) ([]change.Stored, error) {
	rows, err := v.rows(ctx, text, args...)
	if err != nil {
		return nil, fmt.Errorf("read the inventory: %w", err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	var read []change.Stored
	for rows.Next() {
		var row storedRow
		if err := rows.Scan(append(before(), row.columns()...)...); err != nil {
			return nil, fmt.Errorf("read the inventory: %w", err)
		}
		resource, err := v.decoded(ctx, row)
		if err != nil {
			return nil, err
		}
		read = append(read, resource)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the inventory: %w", err)
	}
	return read, nil
}

// decoded returns the resource a row holds, with the schema of its version. A row of
// a left join that found no resource gives the zero value.
func (v *view) decoded(ctx context.Context, row storedRow) (change.Stored, error) {
	if row.key == 0 {
		return change.Stored{}, nil
	}
	version, err := row.decoded()
	if err != nil {
		return change.Stored{}, err
	}
	schema, err := v.schema(ctx, row.schemaKey)
	if err != nil {
		return change.Stored{}, err
	}
	return change.Stored{Version: version, Schema: schema, Live: row.live, Row: row.key}, nil
}

// registerSchema finds the row of the unit's collector schema, and writes it when the
// database has none. The row says that this scan used the schema, also for a unit that was
// denied or sent nothing: its secret paths count for what is stored.
func (v *view) registerSchema(ctx context.Context) error {
	unit := v.staging.unit
	lists := make([]any, 0, 5)
	for _, paths := range [][]string{
		pathTexts(unit.Schema.Fields), pathTexts(unit.Schema.Volatile), pathTexts(unit.Schema.Secret),
		pathTexts(unit.Schema.Ordered), pathTexts(unit.Schema.References),
	} {
		list, err := jsonText(paths)
		if err != nil {
			return err
		}
		lists = append(lists, list)
	}
	const insert = `
INSERT INTO CollectorSchema (
  ServiceProviderName, CollectorId, SchemaHash, Fields, Volatile, SecretPaths, Ordered, ReferencePaths, LastUsedScanId)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (ServiceProviderName, CollectorId, SchemaHash) DO UPDATE SET LastUsedScanId = MAX(LastUsedScanId, excluded.LastUsedScanId)`
	key := []any{unit.ServiceProviderName, unit.CollectorId, unit.Schema.Hash}
	if _, err := v.exec(ctx, insert, append(append(slices.Clone(key), lists...), unit.ScanId)...); err != nil {
		return fmt.Errorf("write the collector schema of %s: %w", unit.CollectorId, err)
	}
	const find = `
SELECT CollectorSchemaKey FROM CollectorSchema WHERE ServiceProviderName = ? AND CollectorId = ? AND SchemaHash = ?`
	if err := v.row(ctx, find, key...).Scan(&v.schemaKey); err != nil {
		return fmt.Errorf("find the collector schema of %s: %w", unit.CollectorId, err)
	}
	v.schemas[v.schemaKey] = unit.Schema
	return nil
}

// schema returns a collector schema by its key.
func (v *view) schema(ctx context.Context, key int64) (change.Schema, error) {
	if schema, ok := v.schemas[key]; ok {
		return schema, nil
	}
	var lists [5]string
	schema := change.Schema{}
	const find = `SELECT SchemaHash, Fields, Volatile, SecretPaths, Ordered, ReferencePaths FROM CollectorSchema WHERE CollectorSchemaKey = ?`
	if err := v.row(ctx, find, key).Scan(&schema.Hash, &lists[0], &lists[1], &lists[2], &lists[3], &lists[4]); err != nil {
		return change.Schema{}, fmt.Errorf("read the collector schema %d: %w", key, err)
	}
	for i, into := range []*[]canon.Path{&schema.Fields, &schema.Volatile, &schema.Secret, &schema.Ordered, &schema.References} {
		paths, err := readPaths(lists[i])
		if err != nil {
			return change.Schema{}, err
		}
		*into = paths
	}
	v.schemas[key] = schema
	return schema, nil
}

// pages yields what fetch returns, read after read, until a read is short of a full
// batch. It reports whether the consumer wants more.
func pages[T any](yield func(T, error) bool, fetch func() ([]T, error)) bool {
	for {
		read, err := fetch()
		if err != nil {
			var none T
			yield(none, err)
			return false
		}
		for _, one := range read {
			if !yield(one, nil) {
				return false
			}
		}
		if len(read) < batch {
			return true
		}
	}
}

// Arrivals yields each record the unit sent, in the order of the ResourceIds, so that
// what a scan logs does not depend on the order in which a plugin sent its records.
func (v *view) Arrivals(ctx context.Context) iter.Seq2[change.Arrival, error] {
	const next = `
SELECT` + stagedColumns + `,` + storedColumns + `
FROM temp.Staged s
LEFT JOIN Resource r ON r.ServiceProviderName = ? AND r.ResourceId = s.ResourceId AND r.DeletedScanId IS NULL
LEFT JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey AND v.ValidToScanId IS NULL
WHERE s.UnitKey = ? AND s.ResourceId > ?
ORDER BY s.ResourceId LIMIT ?`
	return func(yield func(change.Arrival, error) bool) {
		after := ""
		pages(yield, func() ([]change.Arrival, error) {
			var records []versionRow
			before := func() []any {
				records = append(records, versionRow{})
				return records[len(records)-1].columns()
			}
			lives, err := v.stored(ctx, next, before, v.staging.unit.ServiceProviderName, v.staging.key, after, batch)
			if err != nil {
				return nil, err
			}
			arrivals := make([]change.Arrival, 0, len(lives))
			for i, live := range lives {
				record, err := records[i].decoded()
				if err != nil {
					return nil, err
				}
				arrival := change.Arrival{Record: record}
				if live.Live {
					arrival.Live = &live
				}
				arrivals = append(arrivals, arrival)
				after = record.ResourceId
			}
			return arrivals, nil
		})
	}
}

// Missing yields each live resource of the unit's resource types and scope that the
// unit did not send.
func (v *view) Missing(ctx context.Context) iter.Seq2[change.Stored, error] {
	const next = `
SELECT r.ResourceKey,` + storedColumns + `
FROM Resource r
JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey AND v.ValidToScanId IS NULL
WHERE r.ServiceProviderName = ? AND r.SubAccountId = ? AND COALESCE(r.RegionId, '') = ? AND r.ResourceType = ?
  AND r.DeletedScanId IS NULL AND r.ResourceKey > ?
  AND NOT EXISTS (SELECT 1 FROM temp.Staged s WHERE s.UnitKey = ? AND s.ResourceId = r.ResourceId)
ORDER BY r.ResourceKey LIMIT ?`
	unit := v.staging.unit
	return func(yield func(change.Stored, error) bool) {
		for _, resourceType := range unit.ResourceTypes {
			var after int64
			more := pages(yield, func() ([]change.Stored, error) {
				return v.stored(ctx, next, func() []any { return []any{&after} },
					unit.ServiceProviderName, unit.SubAccountId, unit.RegionId, resourceType, after, v.staging.key, batch)
			})
			if !more {
				return
			}
		}
	}
}

// NewOrGone returns the resources of a type and a unique ID that this scan made new or
// gone, each with its last version: the live ones whose row has a Discovered or
// Created change of this scan, and the closed ones whose row has a Deleted one.
func (v *view) NewOrGone(ctx context.Context, resourceType, uniqueId string) ([]change.Stored, error) {
	const find = `
SELECT` + storedColumns + `
FROM Resource r
JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey
  AND v.VersionNumber = (SELECT MAX(VersionNumber) FROM ResourceVersion WHERE ResourceKey = r.ResourceKey)
WHERE r.ServiceProviderName = ?1 AND r.ResourceType = ?2 AND r.UniqueId = ?3
  AND EXISTS (
    SELECT 1 FROM Change c WHERE c.ScanId = ?4 AND c.ResourceKey = r.ResourceKey AND (
      (r.DeletedScanId IS NULL AND c.ChangeType IN ('Discovered', 'Created')) OR
      (r.DeletedScanId IS NOT NULL AND c.ChangeType = 'Deleted')))
ORDER BY r.ResourceKey`
	unit := v.staging.unit
	return v.stored(ctx, find, func() []any { return nil }, unit.ServiceProviderName, resourceType, uniqueId, unit.ScanId)
}

// Logged returns the changes this scan has logged for a ResourceId, without their
// diffs.
func (v *view) Logged(ctx context.Context, resourceId string) ([]change.Change, error) {
	const find = `
SELECT c.ChangeType, c.ResourceId, COALESCE(c.PreviousResourceId, '')
FROM Change c
JOIN Resource r ON r.ResourceKey = c.ResourceKey
WHERE c.ScanId = ? AND c.ResourceId = ? AND r.ServiceProviderName = ?
ORDER BY c.ChangeId`
	rows, err := v.rows(ctx, find, v.staging.unit.ScanId, resourceId, v.staging.unit.ServiceProviderName)
	if err != nil {
		return nil, fmt.Errorf("read the changes of %s: %w", resourceId, err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	var logged []change.Change
	for rows.Next() {
		var entry change.Change
		if err := rows.Scan(&entry.ChangeType, &entry.ResourceId, &entry.PreviousResourceId); err != nil {
			return nil, fmt.Errorf("read the changes of %s: %w", resourceId, err)
		}
		logged = append(logged, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the changes of %s: %w", resourceId, err)
	}
	return logged, nil
}
