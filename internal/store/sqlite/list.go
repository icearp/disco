package sqlite

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strings"

	"github.com/icearp/disco/internal/store"
)

// Resources returns the resources that exist, with columns of CurrentResource.
func (s *Store) Resources(ctx context.Context, filter store.ResourceFilter, columns ...string) (store.List, error) {
	const find = `
FROM CurrentResource
WHERE (?1 = '' OR SubAccountId = ?1) AND (?2 = '' OR RegionId = ?2) AND (?3 = '' OR ResourceType = ?3 COLLATE NOCASE)`
	const hasTag = `
  AND EXISTS (SELECT 1 FROM json_each(Tags) AS tag WHERE tag.key = ? AND tag.value = ?)`
	const order = `
ORDER BY ServiceProviderName, SubAccountId, RegionId, ResourceType, ResourceId`
	args := []any{filter.SubAccountId, filter.RegionId, filter.ResourceType}
	for _, tag := range filter.Tags {
		args = append(args, tag.Key, tag.Value)
	}
	return s.list(ctx, "the resources", selected(columns)+find+strings.Repeat(hasTag, len(filter.Tags))+order, args...)
}

// Quotas returns the quotas that exist, with columns of CurrentQuota.
func (s *Store) Quotas(ctx context.Context, filter store.QuotaFilter, columns ...string) (store.List, error) {
	// A limit of zero has no percentage. One that is passed is to be seen, so it counts as
	// used up. The usage is multiplied first, so that 29 of 100 is 29 percent and no less.
	const find = `
FROM (SELECT *, CASE WHEN QuotaLimit > 0 THEN QuotaUsage * 100.0 / QuotaLimit WHEN QuotaUsage > 0 THEN 100.0 ELSE QuotaUsage END AS Utilization
  FROM CurrentQuota)
WHERE ?1 IS NULL OR Utilization >= ?1
ORDER BY Utilization DESC NULLS LAST, ServiceProviderName, SubAccountId, RegionId, ApiService, QuotaId`
	if len(columns) == 0 {
		columns = []string{
			"ServiceProviderName", "SubAccountId", "RegionId", "ApiService", "QuotaId", "QuotaName", "QuotaLimit", "QuotaUsage",
			"QuotaUnit", "Adjustable", "LastSeenScanId", "LastSeenTime",
		}
	}
	return s.list(ctx, "the quotas", selected(columns)+find, filter.MinUtilization)
}

// ChangeLog returns changes, with columns of the view of that name.
func (s *Store) ChangeLog(ctx context.Context, filter store.ChangeFilter, columns ...string) (store.List, error) {
	const find = `
FROM ChangeLog
WHERE ScanId > ? AND ChangePeriodEnd >= ? AND ChangeType IN (SELECT value FROM json_each(?))
ORDER BY ChangeId DESC`
	types, err := jsonText(filter.Types)
	if err != nil {
		return store.List{}, err
	}
	from := ""
	if !filter.FoundFrom.IsZero() {
		from = timeText(filter.FoundFrom)
	}
	return s.list(ctx, "the changes", selected(columns)+find, filter.AfterScanId, from, types)
}

// selected returns the start of a query that reads the columns, or every column. They are
// names that the program holds, and never text of a user.
func selected(columns []string) string {
	if len(columns) == 0 {
		return "SELECT *"
	}
	return "SELECT " + strings.Join(columns, ", ")
}

// list returns the rows of a query, with the columns that the query gives.
func (s *Store) list(ctx context.Context, what, query string, args ...any) (store.List, error) {
	if err := s.open(); err != nil {
		return store.List{}, err
	}
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return store.List{}, fmt.Errorf("read %s: %w", what, err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	columns, err := rows.Columns()
	if err != nil {
		return store.List{}, fmt.Errorf("read the columns of %s: %w", what, err)
	}
	listed := store.List{Columns: columns}
	cells, into := make([]any, len(columns)), make([]any, len(columns))
	for at := range cells {
		into[at] = &cells[at]
	}
	for rows.Next() {
		if err = rows.Scan(into...); err != nil {
			return store.List{}, fmt.Errorf("read %s: %w", what, err)
		}
		values := make([]jsontext.Value, len(columns))
		for at, cell := range cells {
			if values[at], err = cellValue(columns[at], cell); err != nil {
				return store.List{}, fmt.Errorf("read the column %s of %s: %w", columns[at], what, err)
			}
		}
		listed.Rows = append(listed.Rows, store.Row{Columns: columns, Values: values})
	}
	if err := rows.Err(); err != nil {
		return store.List{}, fmt.Errorf("read %s: %w", what, err)
	}
	return listed, nil
}

// cellValue returns a cell of a view as JSON. The view's columns that hold JSON text give
// that JSON, and not a text with JSON in it.
func cellValue(column string, cell any) (jsontext.Value, error) {
	text, isText := cell.(string)
	if isText && slices.Contains([]string{"Tags", "Properties", "Unread", "Relationships", "Diff", "Adjustable"}, column) {
		return jsontext.Value(text), nil
	}
	value, err := jsonText(cell)
	return jsontext.Value(value), err
}
