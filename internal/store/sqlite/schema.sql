-- The schema of a disco database, version 1. docs/architecture.md, under Data model,
-- has the tables. A table of the design that nothing writes yet is not here.

CREATE TABLE Scan (
  ScanId    INTEGER PRIMARY KEY,
  ScanStart TEXT NOT NULL
) STRICT;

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
  RecordCount         INTEGER NOT NULL,   -- of the last attempt
  UnreadCount         INTEGER NOT NULL,   -- the unread calls of the last attempt's records
  Error               TEXT,
  UnitStart           TEXT NOT NULL,      -- of the first attempt
  UnitEnd             TEXT NOT NULL       -- of the last attempt
) STRICT;

CREATE UNIQUE INDEX ScanUnit_Unit
  ON ScanUnit (ScanId, ServiceProviderName, CollectorId, SubAccountId, COALESCE(RegionId, ''));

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
  ResourceType        TEXT NOT NULL,      -- API-native type name
  ResourceId          TEXT NOT NULL,
  ParentResourceId    TEXT,               -- set when the collector lists the resource under a parent
  UniqueId            TEXT,               -- the provider's own immutable ID, when it issues one
  ManagedBy           TEXT,               -- null for the account's own; ServiceProvider | OtherAccount
  OwnerAccountId      TEXT,               -- the owning account, only when it is another account's 12-digit ID
  OwnerAccountName    TEXT,               -- the list's name for that account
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
  Properties         TEXT NOT NULL,      -- canonical JSON, secret values redacted
  Unread             TEXT,               -- JSON list of the calls that could not read it; null when none
  ContentHash        BLOB NOT NULL,      -- over the redacted document and its edges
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
  TargetResourceId TEXT NOT NULL,      -- resolved to a resource as of a scan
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
  EntityType         TEXT NOT NULL,  -- Resource | Quota
  ResourceKey        INTEGER REFERENCES Resource,
  ResourceId         TEXT,
  PreviousResourceId TEXT,           -- the ResourceId before a Renamed or Moved change; null otherwise
  Diff               TEXT            -- JSON: a list of {Path, Before, After} entries; set for Modified
) STRICT;

-- Finds what a scan has logged for a resource.
CREATE INDEX Change_ScanResource ON Change (ScanId, ResourceId);
