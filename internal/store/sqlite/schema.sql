-- The schema of a disco database, version 1. docs/architecture.md, under Data model,
-- has the tables. A table of the design that nothing writes yet is not here.

CREATE TABLE Scan (
  ScanId              INTEGER PRIMARY KEY,
  ServiceProviderName TEXT NOT NULL,
  PrincipalId         TEXT NOT NULL,      -- the identity the scan runs under
  PluginVersion       TEXT NOT NULL,
  PluginSHA256        TEXT NOT NULL,      -- of the plugin's executable, as its caller gave it
  RulesSHA256         TEXT NOT NULL,      -- of the redaction rules in use; empty when nothing was redacted
  Options             TEXT NOT NULL,      -- the scan's plan, as its caller wrote it
  State               TEXT NOT NULL,      -- Running, Ended or Interrupted
  ScanStart           TEXT NOT NULL,
  Heartbeat           TEXT NOT NULL,      -- when the scan last said that it runs
  ScanEnd             TEXT                -- null while the scan runs
) STRICT;

-- The Sub Accounts that a running scan holds. No other scan ends a unit of them.
CREATE TABLE ScanLock (
  ServiceProviderName TEXT NOT NULL,
  SubAccountId        TEXT NOT NULL,
  ScanId              INTEGER NOT NULL REFERENCES Scan,
  Heartbeat           TEXT NOT NULL,      -- when the scan last said that it runs
  PRIMARY KEY (ServiceProviderName, SubAccountId)
) STRICT, WITHOUT ROWID;

-- One row per unit and scan. A unit that is tried again keeps its row.
CREATE TABLE ScanUnit (
  ScanUnitKey         INTEGER PRIMARY KEY,
  ScanId              INTEGER NOT NULL REFERENCES Scan,
  ServiceProviderName TEXT NOT NULL,
  CollectorId         TEXT NOT NULL,
  SubAccountId        TEXT NOT NULL,
  RegionId            TEXT,               -- null for a collector that is not regional
  Outcome             TEXT NOT NULL,      -- Complete | Partial | Denied | NotEnabled | Unsupported | Failed | NotRun
  Attempts            INTEGER NOT NULL,
  RecordCount         INTEGER NOT NULL,   -- of the attempt that gave the outcome
  UnreadCount         INTEGER NOT NULL,   -- the unread calls of that attempt's records
  Error               TEXT,
  UnitStart           TEXT NOT NULL,      -- of the first attempt
  UnitEnd             TEXT NOT NULL       -- of the attempt that gave the outcome
) STRICT;

CREATE UNIQUE INDEX ScanUnit_Unit
  ON ScanUnit (ScanId, ServiceProviderName, CollectorId, SubAccountId, COALESCE(RegionId, ''));

-- Finds a later scan that has written a Sub Account.
CREATE INDEX ScanUnit_SubAccount
  ON ScanUnit (ServiceProviderName, SubAccountId, ScanId);

-- Finds the earlier complete runs of a unit.
CREATE INDEX ScanUnit_Complete
  ON ScanUnit (ServiceProviderName, CollectorId, SubAccountId, COALESCE(RegionId, ''), ScanId)
  WHERE Outcome = 'Complete';

-- The lists are JSON lists of paths, which start inside Properties.
CREATE TABLE CollectorSchema (
  CollectorSchemaKey  INTEGER PRIMARY KEY,
  ServiceProviderName TEXT NOT NULL,
  CollectorId         TEXT NOT NULL,
  SchemaHash          TEXT NOT NULL,
  Fields              TEXT NOT NULL,
  Volatile            TEXT NOT NULL,
  SecretPaths         TEXT NOT NULL,
  Ordered             TEXT NOT NULL,
  ReferencePaths      TEXT NOT NULL,
  UNIQUE (ServiceProviderName, CollectorId, SchemaHash)
) STRICT;

CREATE TABLE Resource (
  ResourceKey         INTEGER PRIMARY KEY,
  ServiceProviderName TEXT NOT NULL,
  HostProviderName    TEXT,
  SubAccountId        TEXT NOT NULL,
  RegionId            TEXT,               -- null for global resources
  ServiceName         TEXT NOT NULL,      -- API model title until a FOCUS import supplies the billing name
  ResourceType        TEXT NOT NULL,      -- API-native type name, or Quota for a row that is a quota
  ResourceId          TEXT NOT NULL,
  ParentResourceId    TEXT,               -- set when the collector lists the resource under a parent
  UniqueId            TEXT,               -- the provider's own immutable ID, when it issues one
  ManagedBy           TEXT,               -- null for the account's own; ServiceProvider | OtherAccount
  OwnerAccountId      TEXT,               -- the owning account, only when it is another account's 12-digit ID
  OwnerAccountName    TEXT,               -- the list's name for that account
  KeepIfReferenced    INTEGER NOT NULL,   -- 1 where the row stays only while another resource refers to it
  CreatedTime         TEXT,               -- creation time as the provider reports it
  PreviousResourceKey INTEGER REFERENCES Resource,  -- the row this one was renamed from
  FirstSeenScanId     INTEGER NOT NULL REFERENCES Scan,
  LastSeenScanId      INTEGER NOT NULL REFERENCES Scan,
  DeletedScanId       INTEGER REFERENCES Scan     -- null while it exists
) STRICT;

-- At most one live row per ResourceId; a replacement closes the old row.
CREATE UNIQUE INDEX Resource_Live
  ON Resource (ServiceProviderName, ResourceId)
  WHERE DeletedScanId IS NULL;

-- Finds the live resources of a unit's scope, for the resources it did not send.
CREATE INDEX Resource_LiveScope
  ON Resource (ServiceProviderName, SubAccountId, COALESCE(RegionId, ''), ResourceType, ResourceKey)
  WHERE DeletedScanId IS NULL;

-- Finds the resource that an edge points to, whichever service provider has it.
CREATE INDEX Resource_LiveId
  ON Resource (ResourceId)
  WHERE DeletedScanId IS NULL;

-- Finds the resource that an edge names by its unique ID.
CREATE INDEX Resource_LiveUniqueId
  ON Resource (ServiceProviderName, UniqueId)
  WHERE DeletedScanId IS NULL AND UniqueId IS NOT NULL;

-- Finds the other half of a renamed resource.
CREATE INDEX Resource_UniqueId
  ON Resource (ServiceProviderName, ResourceType, UniqueId)
  WHERE UniqueId IS NOT NULL;

CREATE TABLE ResourceVersion (
  ResourceKey        INTEGER NOT NULL REFERENCES Resource,
  VersionNumber      INTEGER NOT NULL,
  ResourceName       TEXT,
  AvailabilityZone   TEXT,
  Tags               TEXT,               -- JSON object; null when there is none
  Properties         TEXT NOT NULL,      -- canonical JSON, as the scan's redactor left it
  Unread             TEXT,               -- JSON list of the calls that could not read it; null when none
  ContentHash        BLOB NOT NULL,      -- over the document as stored, and its edges
  CollectorSchemaKey INTEGER NOT NULL REFERENCES CollectorSchema,
  ValidFromScanId    INTEGER NOT NULL REFERENCES Scan,
  ValidToScanId      INTEGER REFERENCES Scan,      -- null = current
  PRIMARY KEY (ResourceKey, VersionNumber)
) STRICT;

-- An edge belongs to one version of its source and is never updated.
CREATE TABLE Relationship (
  ResourceKey      INTEGER NOT NULL,
  VersionNumber    INTEGER NOT NULL,
  RelationshipType TEXT NOT NULL,      -- References only, for now
  PropertyPath     TEXT NOT NULL,      -- the property that holds the reference
  TargetResourceId TEXT NOT NULL,      -- as the plugin sent it: a ResourceId, or a unique ID alone; resolved as of a scan
  PRIMARY KEY (ResourceKey, VersionNumber, PropertyPath, TargetResourceId),
  FOREIGN KEY (ResourceKey, VersionNumber) REFERENCES ResourceVersion
) STRICT;

CREATE INDEX Relationship_Target ON Relationship (TargetResourceId);

CREATE TABLE Change (
  ChangeId           INTEGER PRIMARY KEY,
  ScanId             INTEGER NOT NULL REFERENCES Scan,
  ChangePeriodStart  TEXT,           -- not later than the last sighting of the earlier state; null for Discovered
  ChangePeriodEnd    TEXT NOT NULL,  -- when the new state was found
  ChangeType         TEXT NOT NULL,  -- Discovered | Created | Modified | Deleted | Replaced | Renamed | Moved | Rebaselined
  ResourceKey        INTEGER REFERENCES Resource,
  ResourceId         TEXT,
  PreviousResourceId TEXT,           -- the ResourceId before a Renamed or Moved change; null otherwise
  Diff               TEXT            -- JSON: a list of {Path, Before, After} entries; set for Modified
) STRICT;

-- Finds what a scan has logged for a resource.
CREATE INDEX Change_ScanResource ON Change (ScanId, ResourceId);

-- The four views are the stable surface: docs/architecture.md, under "The stable
-- surface", has their columns. A column whose table is not built yet is null. A
-- resource that exists is one with a current version: the row of a resource that went
-- has none, because its last version ended in the scan that closed the row.

CREATE VIEW CurrentResource AS
SELECT
  r.ServiceProviderName,
  COALESCE(r.HostProviderName, r.ServiceProviderName) AS HostProviderName,  -- nothing writes another host yet
  NULL AS PartitionId,          -- of the Sub Account, whose table is not built
  NULL AS BillingAccountId,     -- of the Sub Account
  r.SubAccountId,
  NULL AS SubAccountName,       -- of the Sub Account
  r.RegionId,
  NULL AS RegionName,           -- of the Region, whose table is not built
  v.AvailabilityZone,
  r.ServiceName,
  NULL AS ServiceCategory,      -- of the Service, whose table is not built
  NULL AS ServiceSubcategory,   -- of the Service
  NULL AS ApiService,           -- of the resource type's map, which is not built
  r.ResourceType,
  r.ResourceId,
  r.ParentResourceId,
  r.UniqueId,
  r.ManagedBy,
  r.OwnerAccountId,
  r.OwnerAccountName,
  v.ResourceName,
  v.Tags,
  v.Properties,
  v.Unread,
  r.CreatedTime,
  v.VersionNumber,
  s.CollectorId,                -- the collector that sent the current version
  r.FirstSeenScanId,
  f.ScanStart AS FirstSeenTime,
  r.LastSeenScanId,
  l.ScanStart AS LastSeenTime
FROM Resource r
JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey AND v.ValidToScanId IS NULL
JOIN CollectorSchema s ON s.CollectorSchemaKey = v.CollectorSchemaKey
JOIN Scan f ON f.ScanId = r.FirstSeenScanId
JOIN Scan l ON l.ScanId = r.LastSeenScanId
WHERE r.ResourceType <> 'Quota';

-- An edge's target is the resource that exists under the target's ResourceId. Where
-- two service providers each have one, it is that of the edge's own provider, and
-- else that of the provider whose name sorts first. Else it is the one resource with that
-- unique ID in the provider and the Region of the edge's source. The first two lookups are
-- apart because SQLite 3.46.1 refuses a column of the outer query in the ORDER BY of a subquery.
CREATE VIEW CurrentRelationship AS
SELECT
  r.ServiceProviderName,
  r.SubAccountId,
  r.RegionId,
  r.ResourceId,
  r.ResourceType,
  e.RelationshipType,
  e.PropertyPath,
  COALESCE(target.ResourceId, e.TargetResourceId) AS TargetResourceId,
  target.ResourceType AS TargetResourceType
FROM Resource r
JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey AND v.ValidToScanId IS NULL
JOIN Relationship e ON e.ResourceKey = v.ResourceKey AND e.VersionNumber = v.VersionNumber
LEFT JOIN Resource target ON target.ResourceKey = COALESCE(   -- the rule of targetKey in resource.go
    (SELECT t.ResourceKey FROM Resource t
     WHERE t.ServiceProviderName = r.ServiceProviderName AND t.ResourceId = e.TargetResourceId
       AND t.DeletedScanId IS NULL),
    (SELECT t.ResourceKey FROM Resource t
     WHERE t.ResourceId = e.TargetResourceId AND t.DeletedScanId IS NULL
     ORDER BY t.ServiceProviderName LIMIT 1),
    (SELECT CASE WHEN count(*) = 1 THEN max(t.ResourceKey) END FROM Resource t
     WHERE t.ServiceProviderName = r.ServiceProviderName AND t.UniqueId = e.TargetResourceId
       AND COALESCE(t.RegionId, '') = COALESCE(r.RegionId, '') AND t.ResourceType <> 'Quota'
       AND t.DeletedScanId IS NULL));

-- A quota is a row of Resource, with what the provider says of it in Properties.
CREATE VIEW CurrentQuota AS
SELECT
  r.ServiceProviderName,
  r.SubAccountId,
  r.RegionId,
  v.Properties ->> 'ApiService' AS ApiService,
  v.Properties ->> 'QuotaId' AS QuotaId,
  v.ResourceName AS QuotaName,
  v.Properties ->> 'QuotaLimit' AS QuotaLimit,
  v.Properties ->> 'QuotaUsage' AS QuotaUsage,
  NULLIF(v.Properties ->> 'QuotaUnit', '') AS QuotaUnit,
  v.Properties -> 'Adjustable' AS Adjustable,  -- true or false
  r.LastSeenScanId,
  l.ScanStart AS LastSeenTime
FROM Resource r
JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey AND v.ValidToScanId IS NULL
JOIN Scan l ON l.ScanId = r.LastSeenScanId
WHERE r.ResourceType = 'Quota';

-- ResourceName is the name of the resource's last version that began in the change's
-- scan or before it. That is the name the resource had when the change was found,
-- unless the same scan gave the resource another version after the change. For a quota it
-- is the quota's name, and the paths of its Diff do not start with Properties.
CREATE VIEW ChangeLog AS
SELECT
  c.ChangeId,
  c.ScanId,
  c.ChangePeriodStart,
  c.ChangePeriodEnd,
  c.ChangeType,
  CASE r.ResourceType WHEN 'Quota' THEN 'Quota' ELSE 'Resource' END AS EntityType,
  r.ServiceProviderName,
  r.SubAccountId,
  r.RegionId,
  r.ServiceName,
  NULLIF(r.ResourceType, 'Quota') AS ResourceType,
  CASE WHEN r.ResourceType IS NOT 'Quota' THEN c.ResourceId END AS ResourceId,
  c.PreviousResourceId,
  (SELECT v.ResourceName FROM ResourceVersion v
   WHERE v.ResourceKey = c.ResourceKey AND v.ValidFromScanId <= c.ScanId
   ORDER BY v.VersionNumber DESC LIMIT 1) AS ResourceName,
  CASE r.ResourceType WHEN 'Quota' THEN
    (SELECT v.Properties ->> 'QuotaId' FROM ResourceVersion v WHERE v.ResourceKey = c.ResourceKey LIMIT 1) END AS QuotaId,
  CASE r.ResourceType WHEN 'Quota' THEN replace(c.Diff, '"Path":"Properties.', '"Path":"') ELSE c.Diff END AS Diff
FROM Change c
LEFT JOIN Resource r ON r.ResourceKey = c.ResourceKey;
