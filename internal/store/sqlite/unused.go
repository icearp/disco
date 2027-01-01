package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

// dropped is a resource that DropUnreferenced takes out of the inventory.
type dropped struct {
	key        int64
	resourceId string

	// arrived says that the scan itself logged the resource as new.
	arrived bool

	// since is when the last reference to the resource was last seen. It is null where
	// the scan ended none.
	since sql.NullString
}

// DropUnreferenced takes out the resources marked KeepIfReferenced that no other
// resource refers to.
func (s *Store) DropUnreferenced(ctx context.Context, scanId int64, now time.Time) error {
	err := s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var locks int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM ScanLock WHERE ScanId = ?", scanId).Scan(&locks); err != nil {
			return fmt.Errorf("read the scan's locks: %w", err)
		}
		if locks == 0 {
			return store.ErrNoLock
		}
		unused, err := unreferenced(ctx, tx, scanId)
		if err != nil {
			return err
		}
		if err := lastReferred(ctx, tx, unused, scanId); err != nil {
			return err
		}
		for _, resource := range unused {
			if err := drop(ctx, tx, resource, scanId, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("drop what no resource of scan %d refers to: %w", scanId, err)
	}
	return nil
}

// references starts a query with two tables: Marked, the marked resources that exist, and
// Reference, which says what refers to them. A source is a resource of another type with a
// version that meets the condition.
//
// A reference is an edge, a parent, or the unique ID as the whole of a text in the
// properties of a resource of the same Region: such an ID, as vpc-1, names no Region. That
// holds for an edge with a unique ID too. The
// Sub Accounts can differ, because an item that several of them use is stored once. The
// query reads the properties of a Region that has a marked item once, however many marked
// items there are.
func references(condition string) string {
	return `
WITH RECURSIVE Marked AS MATERIALIZED (
  SELECT ResourceKey, ServiceProviderName, SubAccountId, COALESCE(RegionId, '') AS RegionId, ResourceType, ResourceId, UniqueId
  FROM Resource WHERE KeepIfReferenced AND DeletedScanId IS NULL
), Found AS MATERIALIZED (
  SELECT m.ResourceKey AS Target, v.ResourceKey AS Source
  FROM Marked m
  JOIN Relationship e ON e.TargetResourceId = m.ResourceId
  JOIN ResourceVersion v ON v.ResourceKey = e.ResourceKey AND v.VersionNumber = e.VersionNumber AND ` + condition + `
  UNION
  SELECT m.ResourceKey, v.ResourceKey
  FROM Marked m
  JOIN Relationship e ON e.TargetResourceId = m.UniqueId
  JOIN Resource r ON r.ResourceKey = e.ResourceKey AND r.ServiceProviderName = m.ServiceProviderName AND COALESCE(r.RegionId, '') = m.RegionId
  JOIN ResourceVersion v ON v.ResourceKey = e.ResourceKey AND v.VersionNumber = e.VersionNumber AND ` + condition + `
  UNION
  SELECT m.ResourceKey, v.ResourceKey
  FROM Resource r
  JOIN Marked m ON m.ServiceProviderName = r.ServiceProviderName AND m.ResourceId = r.ParentResourceId
  JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey AND ` + condition + `
  UNION
  SELECT m.ResourceKey, v.ResourceKey
  FROM Resource r
  JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey AND ` + condition + `
  CROSS JOIN json_tree(v.Properties) t
  CROSS JOIN Marked m ON m.UniqueId = t.value AND m.ServiceProviderName = r.ServiceProviderName AND m.RegionId = COALESCE(r.RegionId, '')
  WHERE t.type = 'text'
    AND (r.ServiceProviderName, COALESCE(r.RegionId, '')) IN (SELECT ServiceProviderName, RegionId FROM Marked WHERE UniqueId IS NOT NULL)
), Reference AS MATERIALIZED (
  SELECT f.Target, f.Source, source.ResourceId AS SourceId, source.KeepIfReferenced AS ByMarked
  FROM Found f
  JOIN Resource source ON source.ResourceKey = f.Source
  JOIN Marked m ON m.ResourceKey = f.Target AND m.ResourceType <> source.ResourceType
)`
}

// unreferenced returns the marked resources, of the Sub Accounts whose locks the scan
// holds, that are not in use. One is in use when the current version of a resource refers
// to it, and that resource has no mark or is in use itself.
func unreferenced(ctx context.Context, tx *sql.Tx, scanId int64) ([]dropped, error) {
	find := references("v.ValidToScanId IS NULL") + //nolint:gosec // the parts are constants
		`, Used (ResourceKey) AS (
  SELECT Target FROM Reference WHERE NOT ByMarked
  UNION
  SELECT f.Target FROM Used u JOIN Reference f ON f.Source = u.ResourceKey
)
SELECT m.ResourceKey, m.ResourceId, EXISTS (
  SELECT 1 FROM Change c
  WHERE c.ScanId = ?1 AND c.ResourceId = m.ResourceId AND c.ResourceKey = m.ResourceKey
    AND c.ChangeType IN ('Created', 'Discovered'))
FROM Marked m
JOIN ScanLock l ON l.ServiceProviderName = m.ServiceProviderName AND l.SubAccountId = m.SubAccountId AND l.ScanId = ?1
WHERE m.ResourceKey NOT IN (SELECT ResourceKey FROM Used)
ORDER BY m.ResourceKey`
	rows, err := tx.QueryContext(ctx, find, scanId)
	if err != nil {
		return nil, fmt.Errorf("find what no resource refers to: %w", err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	var unused []dropped
	for rows.Next() {
		var found dropped
		if err := rows.Scan(&found.key, &found.resourceId, &found.arrived); err != nil {
			return nil, fmt.Errorf("find what no resource refers to: %w", err)
		}
		unused = append(unused, found)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("find what no resource refers to: %w", err)
	}
	return unused, nil
}

// lastReferred sets since on the resources that an earlier scan kept: the latest start of
// the change periods in which this scan ended a reference to them.
func lastReferred(ctx context.Context, tx *sql.Tx, unused []dropped, scanId int64) error {
	if !slices.ContainsFunc(unused, func(one dropped) bool { return !one.arrived }) {
		return nil
	}
	find := references("v.ValidToScanId = ?1") + //nolint:gosec // the parts are constants
		`
SELECT f.Target, MAX(c.ChangePeriodStart)
FROM Reference f
JOIN Change c ON c.ScanId = ?1 AND c.ResourceId = f.SourceId AND c.ResourceKey = f.Source
GROUP BY f.Target`
	rows, err := tx.QueryContext(ctx, find, scanId)
	if err != nil {
		return fmt.Errorf("find when the last references were seen: %w", err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	since := map[int64]sql.NullString{}
	for rows.Next() {
		var key int64
		var start sql.NullString
		if err := rows.Scan(&key, &start); err != nil {
			return fmt.Errorf("find when the last references were seen: %w", err)
		}
		since[key] = start
	}
	for at := range unused {
		unused[at].since = since[unused[at].key]
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("find when the last references were seen: %w", err)
	}
	return nil
}

// drop takes one resource out of the inventory. A resource that is new in this scan
// was never in use, so it leaves no trace. One that an earlier scan kept is closed, and
// logged as deleted.
func drop(ctx context.Context, tx *sql.Tx, resource dropped, scanId int64, now time.Time) error {
	forget := []string{
		"DELETE FROM Relationship WHERE ResourceKey = ?1",
		"DELETE FROM Change WHERE ScanId = ?2 AND ResourceKey = ?1 AND ResourceId = (SELECT ResourceId FROM Resource WHERE ResourceKey = ?1)",
		"DELETE FROM ResourceVersion WHERE ResourceKey = ?1",
		"DELETE FROM Resource WHERE ResourceKey = ?1",
	}
	// The change period starts when the last reference to the resource was last seen.
	// Where that is not found, the start is that of the scan which first saw the resource.
	// The reference went in an earlier scan, one that was cut short, or it was that of
	// another item which this scan drops.
	closeIt := []string{
		`INSERT INTO Change (ScanId, ChangePeriodStart, ChangePeriodEnd, ChangeType, ResourceKey, ResourceId)
SELECT ?2, COALESCE(?5, f.ScanStart), ?3, ?4, r.ResourceKey, r.ResourceId
FROM Resource r JOIN Scan f ON f.ScanId = r.FirstSeenScanId WHERE r.ResourceKey = ?1`,
		"UPDATE ResourceVersion SET ValidToScanId = ?2 WHERE ResourceKey = ?1 AND ValidToScanId IS NULL",
		"UPDATE Resource SET DeletedScanId = ?2 WHERE ResourceKey = ?1",
	}
	statements := closeIt
	if resource.arrived {
		statements = forget
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement, resource.key, scanId, timeText(now), change.Deleted, resource.since); err != nil {
			return fmt.Errorf("drop the resource %s: %w", resource.resourceId, err)
		}
	}
	return nil
}

// leaveToOwner takes the records out of the unit whose resource the owner's Sub Account has
// already, where the unit is of another one. Accounts that share an item each send it with
// the one ResourceId, and the inventory has one row for that. The owner's record says the
// most of it, and has no mark. The unit's unread calls are counted first, those of the
// records that go included.
func (v *view) leaveToOwner(ctx context.Context) error {
	const count = "SELECT COALESCE(SUM(json_array_length(Unread)), 0) FROM temp.Staged WHERE UnitKey = ?"
	if err := v.row(ctx, count, v.staging.key).Scan(&v.unread); err != nil {
		return fmt.Errorf("count the unread calls of %s: %w", v.staging.unit.CollectorId, err)
	}
	const leave = `
DELETE FROM temp.Staged WHERE UnitKey = ?1 AND OwnerAccountId NOT IN ('', ?3) AND EXISTS (
  SELECT 1 FROM Resource r
  WHERE r.ServiceProviderName = ?2 AND r.ResourceId = Staged.ResourceId AND r.DeletedScanId IS NULL AND r.SubAccountId = Staged.OwnerAccountId)`
	if _, err := v.exec(ctx, leave, v.staging.key, v.staging.unit.ServiceProviderName, v.staging.unit.SubAccountId); err != nil {
		return fmt.Errorf("leave shared items to the Sub Account that owns them: %w", err)
	}
	return nil
}
