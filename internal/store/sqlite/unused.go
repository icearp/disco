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
		return dropAll(ctx, tx, scanId, now)
	})
	if err != nil {
		return fmt.Errorf("drop what no resource of scan %d refers to: %w", scanId, err)
	}
	return nil
}

// dropAll drops in rounds. A round can leave a marked resource that only a dropped one
// referred to, so the rounds go on until one finds nothing.
func dropAll(ctx context.Context, tx *sql.Tx, scanId int64, now time.Time) error {
	for {
		unused, err := unreferenced(ctx, tx, scanId)
		if err != nil || len(unused) == 0 {
			return err
		}
		for _, resource := range unused {
			if err := drop(ctx, tx, resource, scanId, now); err != nil {
				return err
			}
		}
	}
}

// namesIt is the condition that a version v names the resource r with its unique ID, as
// the whole of a text in its properties. The properties are canonical JSON, so such a
// text stands there as json_quote writes it. A member's name counts too: that keeps a
// resource which could go, and never drops one that is in use.
const namesIt = "instr(v.Properties, json_quote(r.UniqueId)) > 0"

// unreferenced returns the marked resources, of the Sub Accounts whose locks the scan
// holds, that the current version of no resource of another type refers to. A reference
// is an edge, or the resource's unique ID in a resource of its own Sub Account and Region:
// such an ID, as vpc-1, says nothing of either.
func unreferenced(ctx context.Context, tx *sql.Tx, scanId int64) ([]dropped, error) {
	const find = `
SELECT r.ResourceKey, r.ResourceId, EXISTS (
  SELECT 1 FROM Change c
  WHERE c.ScanId = ?1 AND c.ResourceId = r.ResourceId AND c.ResourceKey = r.ResourceKey
    AND c.ChangeType IN ('Created', 'Discovered'))
FROM Resource r
JOIN ScanLock l ON l.ServiceProviderName = r.ServiceProviderName AND l.SubAccountId = r.SubAccountId AND l.ScanId = ?1
WHERE r.KeepIfReferenced AND r.DeletedScanId IS NULL AND NOT EXISTS (
  SELECT 1 FROM Relationship e
  JOIN ResourceVersion v ON v.ResourceKey = e.ResourceKey AND v.VersionNumber = e.VersionNumber AND v.ValidToScanId IS NULL
  JOIN Resource source ON source.ResourceKey = e.ResourceKey
  WHERE e.TargetResourceId = r.ResourceId AND source.ResourceType <> r.ResourceType)
AND NOT EXISTS (
  SELECT 1 FROM Resource source
  JOIN ResourceVersion v ON v.ResourceKey = source.ResourceKey AND v.ValidToScanId IS NULL
  WHERE source.DeletedScanId IS NULL AND source.ServiceProviderName = r.ServiceProviderName
    AND source.SubAccountId = r.SubAccountId AND COALESCE(source.RegionId, '') = COALESCE(r.RegionId, '')
    AND source.ResourceType <> r.ResourceType AND ` + namesIt + `)
ORDER BY r.ResourceKey`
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
		"DELETE FROM Change WHERE ScanId = ?2 AND ResourceKey = ?1",
		"DELETE FROM ResourceVersion WHERE ResourceKey = ?1",
		"DELETE FROM Resource WHERE ResourceKey = ?1",
	}
	// The change period starts when the last reference to the resource was last seen.
	// Where the reference went in an earlier scan, one that was cut short, the start is
	// that of the scan which first saw the resource: the store has no closer time.
	closeIt := []string{
		`INSERT INTO Change (ScanId, ChangePeriodStart, ChangePeriodEnd, ChangeType, EntityType, ResourceKey, ResourceId)
SELECT ?2, COALESCE(
  (SELECT MAX(c.ChangePeriodStart) FROM Change c
   JOIN ResourceVersion v ON v.ResourceKey = c.ResourceKey AND v.ValidToScanId = ?2
   WHERE c.ScanId = ?2 AND c.ResourceKey <> r.ResourceKey AND (` + namesIt + ` OR EXISTS (
     SELECT 1 FROM Relationship e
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
