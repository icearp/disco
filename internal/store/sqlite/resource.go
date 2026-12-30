package sqlite

import (
	"context"
	"fmt"

	"github.com/icearp/disco/internal/store"
)

// Known returns the resources that have or had an ID. No index holds the rows of those
// that are gone, or a row by the one that follows it, so it reads the whole table for each
// of the two. That number does not depend on how many resources had the ID.
func (s *Store) Known(ctx context.Context, id string) (found []store.Known, err error) {
	if err = s.open(); err != nil {
		return nil, err
	}
	const find = `
WITH Found AS MATERIALIZED (
  SELECT * FROM Resource WHERE (ResourceId = ?1 OR UniqueId = ?1) AND ResourceType <> 'Quota'),
Next AS MATERIALIZED (
  SELECT PreviousResourceKey, ResourceId FROM Resource WHERE PreviousResourceKey IN (SELECT ResourceKey FROM Found))
SELECT f.ResourceKey, f.ServiceProviderName, f.ResourceId, f.FirstSeenScanId, f.LastSeenScanId, COALESCE(f.DeletedScanId, 0),
  COALESCE(n.ResourceId, ''), COALESCE(p.ResourceId, '')
FROM Found f
LEFT JOIN Next n ON n.PreviousResourceKey = f.ResourceKey
LEFT JOIN Resource p ON p.ResourceKey = f.PreviousResourceKey
ORDER BY f.ResourceKey`
	rows, err := s.read.QueryContext(ctx, find, id)
	if err != nil {
		return nil, fmt.Errorf("look for the resource: %w", err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	for rows.Next() {
		var one store.Known
		err = rows.Scan(&one.ResourceKey, &one.ServiceProviderName, &one.ResourceId, &one.FirstSeenScanId, &one.LastSeenScanId,
			&one.DeletedScanId, &one.NextResourceId, &one.PreviousResourceId)
		if err != nil {
			return nil, fmt.Errorf("look for the resource: %w", err)
		}
		found = append(found, one)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("look for the resource: %w", err)
	}
	return found, nil
}

// ResourceAsOf returns a resource as it was once a scan had ended. Its columns are those of
// the view CurrentResource, which cannot be used: it holds only the current versions, and
// reads all of them to find one ResourceId.
func (s *Store) ResourceAsOf(ctx context.Context, resourceKey, scanId int64) (store.List, error) {
	const find = `
WITH Version AS MATERIALIZED (
  SELECT * FROM ResourceVersion
  WHERE ResourceKey = ?1 AND ValidFromScanId <= ?2 AND (ValidToScanId IS NULL OR ValidToScanId > ?2)),
Edge AS MATERIALIZED (
  SELECT e.* FROM Version v JOIN Relationship e ON e.ResourceKey = v.ResourceKey AND e.VersionNumber = v.VersionNumber),
Target AS MATERIALIZED (
  SELECT ServiceProviderName, ResourceId, ResourceType FROM Resource
  WHERE ResourceId IN (SELECT TargetResourceId FROM Edge)
    AND FirstSeenScanId <= ?2 AND (DeletedScanId IS NULL OR DeletedScanId > ?2))
SELECT
  r.ServiceProviderName, COALESCE(r.HostProviderName, r.ServiceProviderName) AS HostProviderName, NULL AS PartitionId,
  NULL AS BillingAccountId, r.SubAccountId, NULL AS SubAccountName, r.RegionId, NULL AS RegionName, v.AvailabilityZone,
  r.ServiceName, NULL AS ServiceCategory, NULL AS ServiceSubcategory, NULL AS ApiService, r.ResourceType, r.ResourceId,
  r.ParentResourceId, r.UniqueId, r.ManagedBy, r.OwnerAccountId, r.OwnerAccountName, v.ResourceName, v.Tags, v.Properties,
  v.Unread, r.CreatedTime, v.VersionNumber, s.CollectorId, r.FirstSeenScanId, f.ScanStart AS FirstSeenTime,
  l.ScanId AS LastSeenScanId, l.ScanStart AS LastSeenTime,
  (SELECT json_group_array(json_object(
      'PropertyPath', e.PropertyPath, 'RelationshipType', e.RelationshipType, 'TargetResourceId', e.TargetResourceId,
      'TargetResourceType',
      (SELECT t.ResourceType FROM Target t WHERE t.ResourceId = e.TargetResourceId
       ORDER BY t.ServiceProviderName <> r.ServiceProviderName, t.ServiceProviderName LIMIT 1))
      ORDER BY e.PropertyPath, e.TargetResourceId)
   FROM Edge e) AS Relationships
FROM Resource r
JOIN Version v ON v.ResourceKey = r.ResourceKey
JOIN CollectorSchema s ON s.CollectorSchemaKey = v.CollectorSchemaKey
JOIN Scan f ON f.ScanId = r.FirstSeenScanId
LEFT JOIN Scan l ON l.ScanId = r.LastSeenScanId AND l.ScanId <= ?2
WHERE r.ResourceKey = ?1`
	return s.list(ctx, "the resource", find, resourceKey, scanId)
}

// Related returns the relationships of a resource that exists. An edge's target is
// resolved as the view CurrentRelationship does it, and an edge to another provider's
// resource with the same ResourceId is left out.
func (s *Store) Related(ctx context.Context, resourceKey int64, filter store.RelatedFilter) (store.List, error) {
	const find = `
WITH Self AS (SELECT * FROM Resource WHERE ResourceKey = ?1 AND DeletedScanId IS NULL),
Related AS (
  SELECT 1 AS Place, 'parent' AS Direction, ResourceKey, NULL AS RelationshipType, NULL AS PropertyPath,
    ParentResourceId AS TargetResourceId
  FROM Self WHERE ?2 AND ParentResourceId IS NOT NULL
  UNION ALL
  SELECT 2, 'out', e.ResourceKey, e.RelationshipType, e.PropertyPath, e.TargetResourceId
  FROM Self
  JOIN ResourceVersion v ON v.ResourceKey = Self.ResourceKey AND v.ValidToScanId IS NULL
  JOIN Relationship e ON e.ResourceKey = v.ResourceKey AND e.VersionNumber = v.VersionNumber
  WHERE ?2
  UNION ALL
  SELECT 3, 'in', e.ResourceKey, e.RelationshipType, e.PropertyPath, e.TargetResourceId
  FROM Self
  JOIN Relationship e ON e.TargetResourceId = Self.ResourceId
  JOIN ResourceVersion v ON v.ResourceKey = e.ResourceKey AND v.VersionNumber = e.VersionNumber AND v.ValidToScanId IS NULL
  WHERE ?3
  UNION ALL
  SELECT 4, 'child', c.ResourceKey, NULL AS RelationshipType, NULL AS PropertyPath, c.ParentResourceId
  FROM Self
  JOIN Resource c ON c.ParentResourceId = Self.ResourceId AND c.DeletedScanId IS NULL
  WHERE ?3),
Resolved AS (
  SELECT d.*, COALESCE(
    (SELECT t.ResourceKey FROM Resource t
     WHERE t.ServiceProviderName = r.ServiceProviderName AND t.ResourceId = d.TargetResourceId AND t.DeletedScanId IS NULL),
    (SELECT t.ResourceKey FROM Resource t
     WHERE t.ResourceId = d.TargetResourceId AND t.DeletedScanId IS NULL
     ORDER BY t.ServiceProviderName LIMIT 1)) AS TargetKey
  FROM Related d JOIN Resource r ON r.ResourceKey = d.ResourceKey)
SELECT d.Direction, r.ServiceProviderName, r.SubAccountId, r.RegionId, r.ResourceId, r.ResourceType,
  d.RelationshipType, d.PropertyPath, d.TargetResourceId, t.ResourceType AS TargetResourceType
FROM Resolved d
JOIN Resource r ON r.ResourceKey = d.ResourceKey
LEFT JOIN Resource t ON t.ResourceKey = d.TargetKey
WHERE d.Place <= 2 OR d.TargetKey = ?1
ORDER BY d.Place, CASE WHEN d.Place <= 2 THEN t.ResourceType ELSE r.ResourceType END,
  CASE WHEN d.Place <= 2 THEN d.TargetResourceId ELSE r.ResourceId END, d.PropertyPath, r.ServiceProviderName`
	return s.list(ctx, "the relationships", find, resourceKey, filter.Out, filter.In)
}

// History returns the changes of resources.
func (s *Store) History(ctx context.Context, resourceKeys []int64) (store.List, error) {
	const find = `
WITH RECURSIVE Asked AS (SELECT value AS ResourceKey FROM json_each(?)),
Row AS (
  SELECT ResourceKey FROM Asked
  UNION
  SELECT r.PreviousResourceKey FROM Row JOIN Resource r ON r.ResourceKey = Row.ResourceKey WHERE r.PreviousResourceKey IS NOT NULL)
SELECT * FROM ChangeLog
WHERE ChangeId IN (
  SELECT ChangeId FROM Change WHERE ResourceKey IN (SELECT ResourceKey FROM Row)
  UNION ALL
  SELECT c.ChangeId FROM Resource r JOIN Change c ON c.ResourceKey = r.ResourceKey AND c.ChangeType IN ('Renamed', 'Moved')
  WHERE r.PreviousResourceKey IN (SELECT ResourceKey FROM Asked))
ORDER BY ChangeId DESC`
	keys, err := jsonText(resourceKeys)
	if err != nil {
		return store.List{}, err
	}
	return s.list(ctx, "the changes of the resource", find, keys)
}
