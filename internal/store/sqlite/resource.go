package sqlite

import (
	"context"
	"fmt"

	"github.com/icearp/disco/internal/store"
)

// Known returns the resources that have or had an ID. No index holds a unique ID alone or
// the ResourceId of a resource that is gone, so it reads the whole table.
func (s *Store) Known(ctx context.Context, id string) ([]store.Known, error) {
	const find = `
SELECT 0, ResourceKey, ServiceProviderName, ResourceId, FirstSeenScanId, LastSeenScanId, COALESCE(DeletedScanId, 0)
FROM Resource
WHERE (ResourceId = ?1 OR UniqueId = ?1) AND ResourceType <> 'Quota'
ORDER BY ResourceKey`
	found, err := s.known(ctx, find, id)
	return found[0], err
}

// Renames returns the rows that renames and moves join with each of the resources. Their
// order is that of the links, not of the keys: a retried unit can store the row that a
// resource had before a move after the one that it moved to. The links make no circle,
// because one is set only from a row that is closed to one that is live.
func (s *Store) Renames(ctx context.Context, resourceKeys []int64) (map[int64][]store.Known, error) {
	const find = `
WITH RECURSIVE Link AS MATERIALIZED (
  SELECT PreviousResourceKey AS Before, ResourceKey AS After FROM Resource WHERE PreviousResourceKey IS NOT NULL),
Earlier AS (
  SELECT value AS Asked, 0 AS Place, value AS ResourceKey FROM json_each(?1)
  UNION
  SELECT e.Asked, e.Place - 1, l.Before FROM Earlier e JOIN Link l ON l.After = e.ResourceKey),
Later AS (
  SELECT value AS Asked, 0 AS Place, value AS ResourceKey FROM json_each(?1)
  UNION
  SELECT e.Asked, e.Place + 1, l.After FROM Later e JOIN Link l ON l.Before = e.ResourceKey)
SELECT j.Asked, r.ResourceKey, r.ServiceProviderName, r.ResourceId, r.FirstSeenScanId, r.LastSeenScanId, COALESCE(r.DeletedScanId, 0)
FROM (SELECT * FROM Earlier UNION SELECT * FROM Later) j JOIN Resource r ON r.ResourceKey = j.ResourceKey
ORDER BY j.Asked, j.Place`
	keys, err := jsonText(resourceKeys)
	if err != nil {
		return nil, err
	}
	return s.known(ctx, find, keys)
}

// known reads rows of Resource, each after the key that it is to be found under.
func (s *Store) known(ctx context.Context, query string, args ...any) (map[int64][]store.Known, error) {
	if err := s.open(); err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("look for the resource: %w", err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	found := map[int64][]store.Known{}
	for rows.Next() {
		var under int64
		var one store.Known
		err = rows.Scan(&under, &one.ResourceKey, &one.ServiceProviderName, &one.ResourceId, &one.FirstSeenScanId, &one.LastSeenScanId, &one.DeletedScanId)
		if err != nil {
			return nil, fmt.Errorf("look for the resource: %w", err)
		}
		found[under] = append(found[under], one)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("look for the resource: %w", err)
	}
	return found, nil
}

// targetKey returns SQL for the key of the resource that an edge leads to, which is null for
// none. The edge is a row e with a TargetResourceId, and r is the row of its source. from is
// the table or the query that has the resources which exist.
//
// The target is the resource with that ResourceId: that of the source's own service provider
// before that of another one. Else it is the one with that unique ID, in the source's service
// provider and Region: a provider can name a resource by that ID alone, as vpc-1, which says
// neither the Region nor the account. Of several with that ID it is none, because nothing says
// which one is meant.
func targetKey(from, exists string) string {
	return `COALESCE(
    (SELECT t.ResourceKey FROM ` + from + ` t
     WHERE t.ServiceProviderName = r.ServiceProviderName AND t.ResourceId = e.TargetResourceId AND ` + exists + `),
    (SELECT t.ResourceKey FROM ` + from + ` t
     WHERE t.ResourceId = e.TargetResourceId AND ` + exists + `
     ORDER BY t.ServiceProviderName LIMIT 1),
    (SELECT CASE WHEN count(*) = 1 THEN max(t.ResourceKey) END FROM ` + from + ` t
     WHERE t.ServiceProviderName = r.ServiceProviderName AND t.UniqueId = e.TargetResourceId
       AND COALESCE(t.RegionId, '') = COALESCE(r.RegionId, '') AND t.ResourceType <> 'Quota' AND ` + exists + `))`
}

// ResourceAsOf returns a resource as it was once a scan had ended. Its columns are those of
// the view CurrentResource, which cannot be used: it holds only the current versions, and
// reads all of them to find one ResourceId.
func (s *Store) ResourceAsOf(ctx context.Context, resourceKey, scanId int64) (store.List, error) {
	find := `
WITH Version AS MATERIALIZED (
  SELECT * FROM ResourceVersion
  WHERE ResourceKey = ?1 AND ValidFromScanId <= ?2 AND (ValidToScanId IS NULL OR ValidToScanId > ?2)),
Edge AS MATERIALIZED (
  SELECT e.* FROM Version v JOIN Relationship e ON e.ResourceKey = v.ResourceKey AND e.VersionNumber = v.VersionNumber),
Target AS MATERIALIZED (
  SELECT ResourceKey, ServiceProviderName, RegionId, ResourceId, UniqueId, ResourceType FROM Resource
  WHERE (ResourceId IN (SELECT TargetResourceId FROM Edge) OR UniqueId IN (SELECT TargetResourceId FROM Edge))
    AND FirstSeenScanId <= ?2 AND (DeletedScanId IS NULL OR DeletedScanId > ?2)),
Resolved AS MATERIALIZED (
  SELECT e.PropertyPath, e.RelationshipType, COALESCE(t.ResourceId, e.TargetResourceId) AS TargetResourceId,
    t.ResourceType AS TargetResourceType
  FROM Edge e JOIN Resource r ON r.ResourceKey = e.ResourceKey
  LEFT JOIN Resource t ON t.ResourceKey = ` + targetKey("Target", "TRUE") + `)
SELECT
  r.ServiceProviderName, COALESCE(r.HostProviderName, r.ServiceProviderName) AS HostProviderName, NULL AS PartitionId,
  NULL AS BillingAccountId, r.SubAccountId, NULL AS SubAccountName, r.RegionId, NULL AS RegionName, v.AvailabilityZone,
  r.ServiceName, NULL AS ServiceCategory, NULL AS ServiceSubcategory, NULL AS ApiService, r.ResourceType, r.ResourceId,
  r.ParentResourceId, r.UniqueId, r.ManagedBy, r.OwnerAccountId, r.OwnerAccountName, v.ResourceName, v.Tags, v.Properties,
  v.Unread, r.CreatedTime, v.VersionNumber, s.CollectorId, r.FirstSeenScanId, f.ScanStart AS FirstSeenTime,
  l.ScanId AS LastSeenScanId, l.ScanStart AS LastSeenTime,
  (SELECT json_group_array(json_object(
      'PropertyPath', e.PropertyPath, 'RelationshipType', e.RelationshipType, 'TargetResourceId', e.TargetResourceId,
      'TargetResourceType', e.TargetResourceType)
      ORDER BY e.PropertyPath, e.TargetResourceId)
   FROM Resolved e) AS Relationships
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
	find := `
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
  JOIN Relationship e ON e.TargetResourceId IN (Self.ResourceId, Self.UniqueId)
  JOIN ResourceVersion v ON v.ResourceKey = e.ResourceKey AND v.VersionNumber = e.VersionNumber AND v.ValidToScanId IS NULL
  WHERE ?3
  UNION ALL
  SELECT 4, 'child', c.ResourceKey, NULL AS RelationshipType, NULL AS PropertyPath, c.ParentResourceId
  FROM Self
  JOIN Resource c ON c.ParentResourceId = Self.ResourceId AND c.DeletedScanId IS NULL
  WHERE ?3),
Resolved AS (
  SELECT e.*, ` + targetKey("Resource", "t.DeletedScanId IS NULL") + ` AS TargetKey
  FROM Related e JOIN Resource r ON r.ResourceKey = e.ResourceKey)
SELECT d.Direction, r.ServiceProviderName, r.SubAccountId, r.RegionId, r.ResourceId, r.ResourceType,
  d.RelationshipType, d.PropertyPath, COALESCE(t.ResourceId, d.TargetResourceId) AS TargetResourceId, t.ResourceType AS TargetResourceType
FROM Resolved d
JOIN Resource r ON r.ResourceKey = d.ResourceKey
LEFT JOIN Resource t ON t.ResourceKey = d.TargetKey
WHERE d.Place <= 2 OR d.TargetKey = ?1
ORDER BY d.Place, CASE WHEN d.Place <= 2 THEN t.ResourceType ELSE r.ResourceType END,
  CASE WHEN d.Place <= 2 THEN COALESCE(t.ResourceId, d.TargetResourceId) ELSE r.ResourceId END, d.PropertyPath, r.ServiceProviderName`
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
