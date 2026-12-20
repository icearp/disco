package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
)

// fromStaged ends a statement that takes its values from one staged record s.
const fromStaged = `
FROM temp.Staged s WHERE s.UnitKey = ? AND s.ResourceId = ?`

// Apply carries out one step of the change rules.
func (v *view) Apply(ctx context.Context, step change.Step) error {
	switch step.Action {
	case change.Add:
		return v.add(ctx, step)
	case change.Keep:
		return v.keep(ctx, step.Record.ResourceId)
	case change.Revise:
		return v.revise(ctx, step)
	case change.Replace:
		return v.replace(ctx, step.Record.ResourceId)
	case change.Remove:
		return v.remove(ctx, step.From)
	case change.Follow:
		return v.follow(ctx, step)
	default:
		return fmt.Errorf("a step with the unknown action %q", step.Action)
	}
}

// one checks that a statement about one resource changed one row.
func one(changed int64, err error, what, resourceId string) error {
	if err != nil {
		return fmt.Errorf("%s %s: %w", what, resourceId, err)
	}
	if changed != 1 {
		return fmt.Errorf("%s %s: the statement changed %d rows, and one was meant", what, resourceId, changed)
	}
	return nil
}

func (v *view) add(ctx context.Context, step change.Step) error {
	resourceId := step.Record.ResourceId
	key, err := v.insertResource(ctx, resourceId)
	if err != nil {
		return err
	}
	if err := v.insertVersion(ctx, key, 1, resourceId); err != nil {
		return err
	}
	// A resource that is Created was absent when the unit last ran to its end. A
	// Discovered one has no earlier state, and its unit no such run.
	return v.log(ctx, entry{changeType: step.ChangeType, key: key, resourceId: resourceId, since: v.earlier})
}

// keep refreshes the stored copy of a resource that arrived as its current version has
// it: the volatile members of its properties, and the columns that are not content.
func (v *view) keep(ctx context.Context, resourceId string) error {
	found, err := v.live(ctx, resourceId)
	if err != nil {
		return err
	}
	key := found.key
	if err := v.seen(ctx, key, resourceId); err != nil {
		return err
	}
	const refresh = `
UPDATE ResourceVersion SET Properties = s.Properties` + fromStaged + `
  AND ResourceVersion.ResourceKey = ? AND ResourceVersion.ValidToScanId IS NULL AND ResourceVersion.Properties <> s.Properties`
	if _, err := v.exec(ctx, refresh, v.staging.key, resourceId, key); err != nil {
		return fmt.Errorf("refresh the stored copy of %s: %w", resourceId, err)
	}
	return nil
}

func (v *view) revise(ctx context.Context, step change.Step) error {
	resourceId := step.Record.ResourceId
	found, err := v.live(ctx, resourceId)
	if err != nil {
		return err
	}
	key := found.key
	var number int64
	const closeVersion = `
UPDATE ResourceVersion SET ValidToScanId = ? WHERE ResourceKey = ? AND ValidToScanId IS NULL RETURNING VersionNumber`
	if err = v.row(ctx, closeVersion, v.staging.unit.ScanId, key).Scan(&number); err != nil {
		return fmt.Errorf("close the current version of %s: %w", resourceId, err)
	}
	if err = v.insertVersion(ctx, key, number+1, resourceId); err != nil {
		return err
	}
	if err = v.seen(ctx, key, resourceId); err != nil {
		return err
	}
	since, err := v.lastSighting(ctx, found)
	if err != nil {
		return err
	}
	return v.log(ctx, entry{changeType: step.ChangeType, key: key, resourceId: resourceId, since: since, diff: step.Diff})
}

func (v *view) replace(ctx context.Context, resourceId string) error {
	old, err := v.live(ctx, resourceId)
	if err != nil {
		return err
	}
	if err = v.closeResource(ctx, old.key, resourceId); err != nil {
		return err
	}
	key, err := v.insertResource(ctx, resourceId)
	if err != nil {
		return err
	}
	if err = v.insertVersion(ctx, key, 1, resourceId); err != nil {
		return err
	}
	since, err := v.lastSighting(ctx, old)
	if err != nil {
		return err
	}
	return v.log(ctx, entry{changeType: change.Replaced, key: key, resourceId: resourceId, since: since})
}

func (v *view) remove(ctx context.Context, resourceId string) error {
	gone, err := v.live(ctx, resourceId)
	if err != nil {
		return err
	}
	if err = v.closeResource(ctx, gone.key, resourceId); err != nil {
		return err
	}
	since, err := v.lastSighting(ctx, gone)
	if err != nil {
		return err
	}
	return v.log(ctx, entry{changeType: change.Deleted, key: gone.key, resourceId: resourceId, since: since})
}

// follow links the resource To to the resource From, which it was, and puts one change
// with both ResourceIds where this scan logged that From went and that To is new.
func (v *view) follow(ctx context.Context, step change.Step) error {
	arrived, err := v.live(ctx, step.To)
	if err != nil {
		return err
	}
	to := arrived.key
	since, err := v.left(ctx, step.FromRow, step.From)
	if err != nil {
		return err
	}
	const forgetNew = `DELETE FROM Change WHERE ScanId = ? AND ResourceKey = ? AND ChangeType IN ('Created', 'Discovered')`
	if _, err = v.exec(ctx, forgetNew, v.staging.unit.ScanId, to); err != nil {
		return fmt.Errorf("take back the change that says %s is new: %w", step.To, err)
	}
	linked, err := v.exec(ctx, `UPDATE Resource SET PreviousResourceKey = ? WHERE ResourceKey = ?`, step.FromRow, to)
	if err = one(linked, err, "link to its earlier row the resource", step.To); err != nil {
		return err
	}
	followed := entry{changeType: step.ChangeType, key: to, resourceId: step.To, previous: step.From, since: since}
	if err := v.log(ctx, followed); err != nil {
		return err
	}
	if len(step.Diff) == 0 {
		return nil
	}
	return v.log(ctx, entry{changeType: change.Modified, key: to, resourceId: step.To, since: since, diff: step.Diff})
}

// left makes sure the row of a resource that became another is closed, and returns
// when the resource was last seen under its old ResourceId. A live row is closed. A
// closed one has a Deleted change of this scan, which is taken back.
func (v *view) left(ctx context.Context, key int64, resourceId string) (since sql.NullString, err error) {
	from, err := v.sighting(ctx, resourceId, `ResourceKey = ?`, key)
	if err != nil {
		return since, err
	}
	if from.live {
		if err = v.closeResource(ctx, key, resourceId); err != nil {
			return since, err
		}
		return v.lastSighting(ctx, from)
	}
	const forgetGone = `
DELETE FROM Change WHERE ScanId = ? AND ResourceKey = ? AND ChangeType = 'Deleted' RETURNING ChangePeriodStart`
	if err = v.row(ctx, forgetGone, v.staging.unit.ScanId, key).Scan(&since); err != nil {
		return since, fmt.Errorf("take back the change that says %s is gone: %w", resourceId, err)
	}
	return since, nil
}

// sighted is a resource row as a step finds it, before the step changes it.
type sighted struct {
	key      int64
	lastSeen int64
	live     bool

	// ofUnit says that the row is in the unit's scope and of one of its resource
	// types, so that a run of this unit saw the resource last.
	ofUnit bool
}

// live returns the row of the live resource with a ResourceId.
func (v *view) live(ctx context.Context, resourceId string) (sighted, error) {
	return v.sighting(ctx, resourceId, `ServiceProviderName = ? AND ResourceId = ? AND DeletedScanId IS NULL`,
		v.staging.unit.ServiceProviderName, resourceId)
}

// sighting reads the one resource row that a condition names.
func (v *view) sighting(ctx context.Context, resourceId, condition string, args ...any) (sighted, error) {
	const find = `
SELECT ResourceKey, LastSeenScanId, DeletedScanId IS NULL, SubAccountId, COALESCE(RegionId, ''), ResourceType
FROM Resource WHERE `
	var found sighted
	var subAccountId, regionId, resourceType string
	err := v.row(ctx, find+condition, args...).Scan(&found.key, &found.lastSeen, &found.live, &subAccountId, &regionId, &resourceType)
	if err != nil {
		return sighted{}, fmt.Errorf("find the row of the resource %s: %w", resourceId, err)
	}
	unit := v.staging.unit
	found.ofUnit = subAccountId == unit.SubAccountId && regionId == unit.RegionId && slices.Contains(unit.ResourceTypes, resourceType)
	return found, nil
}

// insertResource writes the row of a staged record's resource and returns its key.
func (v *view) insertResource(ctx context.Context, resourceId string) (int64, error) {
	const insert = `
INSERT INTO Resource (
  ServiceProviderName, ServiceName, SubAccountId, RegionId, ResourceType, ResourceId, ParentResourceId, UniqueId,
  ManagedBy, OwnerAccountId, OwnerAccountName, CreatedTime, FirstSeenScanId, LastSeenScanId)
SELECT ?, ?, s.SubAccountId, NULLIF(s.RegionId, ''), s.ResourceType, s.ResourceId, NULLIF(s.ParentResourceId, ''),
  NULLIF(s.UniqueId, ''), NULLIF(s.ManagedBy, ''), NULLIF(s.OwnerAccountId, ''), NULLIF(s.OwnerAccountName, ''),
  NULLIF(s.CreatedTime, ''), ?, ?` + fromStaged + `
RETURNING ResourceKey`
	unit := v.staging.unit
	var key int64
	err := v.row(ctx, insert, unit.ServiceProviderName, unit.ServiceName, unit.ScanId, unit.ScanId, v.staging.key, resourceId).Scan(&key)
	if err != nil {
		return 0, fmt.Errorf("write the resource %s: %w", resourceId, err)
	}
	return key, nil
}

// insertVersion writes a staged record as a version of a resource, with its edges. An
// edge that the record holds twice is written once.
func (v *view) insertVersion(ctx context.Context, key, number int64, resourceId string) error {
	const insert = `
INSERT INTO ResourceVersion (
  ResourceKey, VersionNumber, ResourceName, AvailabilityZone, Tags, Properties, Unread, ContentHash,
  CollectorSchemaKey, ValidFromScanId)
SELECT ?, ?, NULLIF(s.ResourceName, ''), NULLIF(s.AvailabilityZone, ''), s.Tags, s.Properties, s.Unread, s.ContentHash, ?, ?` + fromStaged
	changed, err := v.exec(ctx, insert, key, number, v.schemaKey, v.staging.unit.ScanId, v.staging.key, resourceId)
	if err = one(changed, err, "write a version of", resourceId); err != nil {
		return err
	}
	const edges = `
INSERT OR IGNORE INTO Relationship (ResourceKey, VersionNumber, RelationshipType, PropertyPath, TargetResourceId)
SELECT ?, ?, e.value ->> 'RelationshipType', e.value ->> 'PropertyPath', e.value ->> 'TargetResourceId'
FROM temp.Staged s, json_each(s.Relationships) e WHERE s.UnitKey = ? AND s.ResourceId = ?`
	if _, err := v.exec(ctx, edges, key, number, v.staging.key, resourceId); err != nil {
		return fmt.Errorf("write the edges of %s: %w", resourceId, err)
	}
	return nil
}

// seen marks a resource as seen by this scan, and gives its row what the staged record
// says of the columns that are not content. The service name stays: a FOCUS import may
// have put the billed name there.
func (v *view) seen(ctx context.Context, key int64, resourceId string) error {
	const update = `
UPDATE Resource SET
  LastSeenScanId = ?, SubAccountId = s.SubAccountId, RegionId = NULLIF(s.RegionId, ''),
  ResourceType = s.ResourceType, ParentResourceId = NULLIF(s.ParentResourceId, ''), UniqueId = NULLIF(s.UniqueId, ''),
  ManagedBy = NULLIF(s.ManagedBy, ''), OwnerAccountId = NULLIF(s.OwnerAccountId, ''),
  OwnerAccountName = NULLIF(s.OwnerAccountName, ''), CreatedTime = NULLIF(s.CreatedTime, '')` + fromStaged + `
  AND Resource.ResourceKey = ?`
	changed, err := v.exec(ctx, update, v.staging.unit.ScanId, v.staging.key, resourceId, key)
	return one(changed, err, "mark as seen the resource", resourceId)
}

// closeResource closes the row of a resource and its current version.
func (v *view) closeResource(ctx context.Context, key int64, resourceId string) error {
	scanId := v.staging.unit.ScanId
	changed, err := v.exec(ctx, `UPDATE Resource SET DeletedScanId = ? WHERE ResourceKey = ?`, scanId, key)
	if err = one(changed, err, "close the row of", resourceId); err != nil {
		return err
	}
	changed, err = v.exec(ctx, `UPDATE ResourceVersion SET ValidToScanId = ? WHERE ResourceKey = ? AND ValidToScanId IS NULL`, scanId, key)
	return one(changed, err, "close the current version of", resourceId)
}

// lastSighting returns a time that is not later than the last sighting of a resource,
// for the start of a change period: the start of this unit's first try in the scan
// that last saw the resource. Where another unit saw it last, or this unit has no
// outcome row in that scan, it is the start of that scan: the store does not keep
// which unit saw a resource.
func (v *view) lastSighting(ctx context.Context, found sighted) (sql.NullString, error) {
	asked := sightingOf{scanId: found.lastSeen, ofUnit: found.ofUnit}
	if start, ok := v.starts[asked]; ok {
		return start, nil
	}
	var start sql.NullString
	const find = `
SELECT COALESCE(
  (SELECT UnitStart FROM ScanUnit
   WHERE ?6 AND ServiceProviderName = ?1 AND CollectorId = ?2 AND SubAccountId = ?3 AND COALESCE(RegionId, '') = ?4
     AND ScanId = ?5),
  (SELECT ScanStart FROM Scan WHERE ScanId = ?5))`
	if err := v.row(ctx, find, append(v.identity(), asked.scanId, asked.ofUnit)...).Scan(&start); err != nil {
		return start, fmt.Errorf("read when scan %d last saw a resource of %s: %w", asked.scanId, v.staging.unit.CollectorId, err)
	}
	v.starts[asked] = start
	return start, nil
}

// sightingOf names a time that lastSighting has read.
type sightingOf struct {
	scanId int64
	ofUnit bool
}

// entry is one change to log.
type entry struct {
	changeType change.Type
	key        int64
	resourceId string

	// previous is the ResourceId before a Renamed or Moved change.
	previous string

	// since is when the earlier state was last seen, where there is one.
	since sql.NullString

	// diff holds the entries of a Modified change.
	diff []canon.Entry
}

// log writes one change of the unit.
func (v *view) log(ctx context.Context, logged entry) error {
	var diff sql.NullString
	if len(logged.diff) > 0 {
		text, err := jsonText(logged.diff)
		if err != nil {
			return err
		}
		diff = sql.NullString{String: text, Valid: true}
	}
	const insert = `
INSERT INTO Change (
  ScanId, ChangePeriodStart, ChangePeriodEnd, ChangeType, EntityType, ResourceKey, ResourceId, PreviousResourceId, Diff)
VALUES (?, ?, ?, ?, 'Resource', ?, ?, NULLIF(?, ''), ?)`
	changed, err := v.exec(ctx, insert, v.staging.unit.ScanId, logged.since, timeText(v.ending.Ended),
		logged.changeType, logged.key, logged.resourceId, logged.previous, diff)
	return one(changed, err, "log the change of", logged.resourceId)
}

// finish writes the unit's outcome and removes its staged records. A unit that is
// tried again keeps the start of its first try: a change period starts there, and a
// later start would be after the sighting of a resource that only an earlier try saw.
//
// A unit that was Complete in the scan and ends otherwise in a later try keeps the row
// of its complete run, with one attempt more. That run's records and deletions are
// stored, and a later scan looks for it by the outcome. The row then shows the outcome
// and the error of that later try as its last attempt, until a complete run takes it.
func (v *view) finish(ctx context.Context) error {
	unit := v.staging.unit
	// kept is true of a row that holds a complete run when the attempt that ends is
	// not one. SQLite reads every right-hand side of SET from the row as it was.
	const kept = `ScanUnit.Outcome = 'Complete' AND excluded.Outcome <> 'Complete'`
	const outcome = `
INSERT INTO ScanUnit (
  ServiceProviderName, CollectorId, SubAccountId, RegionId, ScanId, Outcome, Attempts, RecordCount, UnreadCount, Error,
  UnitStart, UnitEnd)
VALUES (?1, ?2, ?3, NULLIF(?4, ''), ?5, ?6, 1, ?7,
  (SELECT COALESCE(SUM(json_array_length(s.Unread)), 0) FROM temp.Staged s WHERE s.UnitKey = ?11),
  NULLIF(?8, ''), ?9, ?10)
ON CONFLICT (ScanId, ServiceProviderName, CollectorId, SubAccountId, COALESCE(RegionId, '')) DO UPDATE SET
  Attempts = Attempts + 1,
  Outcome = iif(` + kept + `, Outcome, excluded.Outcome),
  RecordCount = iif(` + kept + `, RecordCount, excluded.RecordCount),
  UnreadCount = iif(` + kept + `, UnreadCount, excluded.UnreadCount),
  Error = iif(` + kept + `, Error, excluded.Error),
  LastAttemptOutcome = iif(` + kept + `, excluded.Outcome, NULL),
  LastAttemptError = iif(` + kept + `, excluded.Error, NULL),
  UnitEnd = iif(` + kept + `, UnitEnd, excluded.UnitEnd)`
	changed, err := v.exec(ctx, outcome, append(v.identity(), unit.ScanId, string(v.ending.Outcome), v.staging.staged,
		v.ending.Error, timeText(unit.Started), timeText(v.ending.Ended), v.staging.key)...)
	if err = one(changed, err, "write the outcome of the unit of", unit.CollectorId); err != nil {
		return err
	}
	if _, err := v.exec(ctx, `DELETE FROM temp.Staged WHERE UnitKey = ?`, v.staging.key); err != nil {
		return fmt.Errorf("remove the staged records of %s: %w", unit.CollectorId, err)
	}
	return nil
}
