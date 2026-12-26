package sqlite

import (
	"context"
	"database/sql"
	"fmt"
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

// unreferenced returns the marked resources, of the Sub Accounts whose locks the scan
// holds, that are not in use. One is in use when the current version of a resource of
// another type refers to it, and that resource has no mark or is in use itself.
//
// A reference is an edge, a parent, or the unique ID as the whole of a text in the
// properties of a resource of the same Region: such an ID, as vpc-1, names no Region. The
// Sub Accounts can differ, because an item that several of them use is stored once. The
// query reads the properties of each Region that has a marked item once, however many
// marked items it has.
func unreferenced(ctx context.Context, tx *sql.Tx, scanId int64) ([]dropped, error) {
	const find = `
WITH RECURSIVE Marked AS MATERIALIZED (
  SELECT ResourceKey, ServiceProviderName, COALESCE(RegionId, '') AS RegionId, ResourceType, ResourceId, UniqueId
  FROM Resource WHERE KeepIfReferenced AND DeletedScanId IS NULL
), Reference AS MATERIALIZED (
  SELECT m.ResourceKey AS Target, e.ResourceKey AS Source
  FROM Marked m
  JOIN Relationship e ON e.TargetResourceId = m.ResourceId
  JOIN ResourceVersion v ON v.ResourceKey = e.ResourceKey AND v.VersionNumber = e.VersionNumber AND v.ValidToScanId IS NULL
  UNION
  SELECT m.ResourceKey, r.ResourceKey
  FROM Resource r
  JOIN Marked m ON m.ServiceProviderName = r.ServiceProviderName AND m.ResourceId = r.ParentResourceId
  WHERE r.DeletedScanId IS NULL
  UNION
  SELECT m.ResourceKey, r.ResourceKey
  FROM Resource r
  JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey AND v.ValidToScanId IS NULL
  CROSS JOIN json_tree(v.Properties) t
  CROSS JOIN Marked m ON m.UniqueId = t.value AND m.ServiceProviderName = r.ServiceProviderName AND m.RegionId = COALESCE(r.RegionId, '')
  WHERE r.DeletedScanId IS NULL AND t.type = 'text'
    AND (r.ServiceProviderName, COALESCE(r.RegionId, '')) IN (SELECT ServiceProviderName, RegionId FROM Marked WHERE UniqueId IS NOT NULL)
), FromAnotherType AS MATERIALIZED (
  SELECT f.Target, f.Source, source.KeepIfReferenced AS ByMarked
  FROM Reference f
  JOIN Resource source ON source.ResourceKey = f.Source
  JOIN Marked m ON m.ResourceKey = f.Target AND m.ResourceType <> source.ResourceType
), Used (ResourceKey) AS (
  SELECT Target FROM FromAnotherType WHERE NOT ByMarked
  UNION
  SELECT f.Target FROM Used u JOIN FromAnotherType f ON f.Source = u.ResourceKey
)
SELECT m.ResourceKey, m.ResourceId, EXISTS (
  SELECT 1 FROM Change c
  WHERE c.ScanId = ?1 AND c.ResourceId = m.ResourceId AND c.ResourceKey = m.ResourceKey
    AND c.ChangeType IN ('Created', 'Discovered'))
FROM Marked m
JOIN Resource r ON r.ResourceKey = m.ResourceKey
JOIN ScanLock l ON l.ServiceProviderName = r.ServiceProviderName AND l.SubAccountId = r.SubAccountId AND l.ScanId = ?1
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
		`INSERT INTO Change (ScanId, ChangePeriodStart, ChangePeriodEnd, ChangeType, EntityType, ResourceKey, ResourceId)
SELECT ?2, COALESCE(
  (SELECT MAX(c.ChangePeriodStart) FROM Change c
   JOIN ResourceVersion v ON v.ResourceKey = c.ResourceKey AND v.ValidToScanId = ?2
   JOIN Resource source ON source.ResourceKey = c.ResourceKey
   WHERE c.ScanId = ?2 AND c.ResourceKey <> r.ResourceKey AND (
     source.ParentResourceId = r.ResourceId
     OR EXISTS (SELECT 1 FROM json_tree(v.Properties) t WHERE t.type = 'text' AND t.value = r.UniqueId)
     OR EXISTS (SELECT 1 FROM Relationship e
       WHERE e.ResourceKey = v.ResourceKey AND e.VersionNumber = v.VersionNumber AND e.TargetResourceId = r.ResourceId))),
  f.ScanStart), ?3, ?4, 'Resource', r.ResourceKey, r.ResourceId
FROM Resource r JOIN Scan f ON f.ScanId = r.FirstSeenScanId WHERE r.ResourceKey = ?1`,
		"UPDATE ResourceVersion SET ValidToScanId = ?2 WHERE ResourceKey = ?1 AND ValidToScanId IS NULL",
		"UPDATE Resource SET DeletedScanId = ?2 WHERE ResourceKey = ?1",
	}
	statements := closeIt
	if resource.arrived {
		statements = forget
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement, resource.key, scanId, timeText(now), change.Deleted); err != nil {
			return fmt.Errorf("drop the resource %s: %w", resource.resourceId, err)
		}
	}
	return nil
}

// leaveToOthers takes the marked records out of a unit whose resource another Sub Account
// has already. Accounts that share an item each send it with the one ResourceId, and the
// inventory has one row for that. The row stays with the account that has it, so that it
// does not move at each scan, and so that the owner's row never gets a mark.
func leaveToOthers(ctx context.Context, tx *sql.Tx, unitKey int64, unit store.Unit) error {
	const leave = `
DELETE FROM temp.Staged WHERE UnitKey = ?1 AND KeepIfReferenced AND EXISTS (
  SELECT 1 FROM Resource r
  WHERE r.ServiceProviderName = ?2 AND r.ResourceId = Staged.ResourceId AND r.DeletedScanId IS NULL AND r.SubAccountId <> ?3)`
	if _, err := tx.ExecContext(ctx, leave, unitKey, unit.ServiceProviderName, unit.SubAccountId); err != nil {
		return fmt.Errorf("leave shared items to the Sub Account that has them: %w", err)
	}
	return nil
}
