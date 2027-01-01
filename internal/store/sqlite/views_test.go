package sqlite_test

import (
	"database/sql"
	"encoding/json/jsontext"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/focus"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
)

// viewed returns the path of a database that two scans have written. In the first, a
// unit of the service provider Test sends five things. In the second, thing/a has a
// new name, new properties and new edges, thing/b is as it was, thing/c is gone,
// thing/d comes back as thing/e with a new name, thing/f is new, and thing/g was
// replaced, so that two rows have its ResourceId. In the second scan a second collector
// of Test sends thing/o. Two other service providers have things under the ResourceId
// thing/b, which Test has too, and under thing/none, which an edge of thing/a names and
// Test does not have. Zeta, whose name sorts last, writes its things before any other
// provider does, in both scans, and Other writes its things in the second scan. The
// first collector of Test names another service in the second scan, so that the rows
// it makes then differ from the earlier ones in a column of their scope.
func viewed(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	schema := change.Schema{Hash: "v1"}
	thing := func(resourceId, name string, size int, edit ...func(*store.Record)) store.Record {
		record := store.Record{}
		record.ResourceId, record.ResourceType, record.SubAccountId = resourceId, "T::Thing", "111122223333"
		record.RegionId, record.ResourceName = "us-east-1", name
		record.Properties = jsontext.Value(fmt.Sprintf(`{"Size":%d}`, size))
		for _, change := range edit {
			change(&record)
		}
		record.ContentHash, err = schema.ContentHash(record.Version)
		if err != nil {
			t.Fatalf("ContentHash gave the error %v", err)
		}
		return record
	}
	edges := func(pairs ...string) func(*store.Record) {
		return func(record *store.Record) {
			for at := 0; at < len(pairs); at += 2 {
				record.Relationships = append(record.Relationships,
					change.Edge{PropertyPath: pairs[at], RelationshipType: "References", TargetResourceId: pairs[at+1]})
			}
		}
	}
	described := func(record *store.Record) {
		record.AvailabilityZone, record.Tags = "us-east-1a", map[string]string{"env": "dev"}
		record.ParentResourceId, record.UniqueId, record.CreatedTime = "thing/p", "u-a", "2026-11-30T00:00:00Z"
		record.Unread = jsontext.Value(`["t:GetThing"]`)
		record.ManagedBy, record.OwnerAccountId, record.OwnerAccountName = "OtherAccount", "444455556666", "Vendor"
	}
	unique := func(uniqueId string) func(*store.Record) {
		return func(record *store.Record) { record.UniqueId = uniqueId }
	}
	typed := func(resourceType string) func(*store.Record) {
		return func(record *store.Record) { record.ResourceType = resourceType }
	}
	hour := time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC)
	last := sentUnit{"Zeta", "Zeta Service", "z.thing", "Z::Thing", []store.Record{
		thing("thing/b", "zeta-b", 1, typed("Z::Thing")), thing("thing/none", "zeta-none", 1, typed("Z::Thing")),
	}}
	for _, units := range [][]sentUnit{
		{
			last,
			{"Test", "Test Service", "t.thing", "T::Thing", []store.Record{
				thing("thing/a", "web", 1, described, edges("Old", "thing/b")),
				thing("thing/b", "db", 1), thing("thing/c", "old", 1), thing("thing/d", "x", 1, unique("u-d")),
				thing("thing/g", "r", 1, unique("u-g")),
			}},
		},
		{
			last,
			{"Test", "Test Service 2", "t.thing", "T::Thing", []store.Record{
				thing("thing/a", "web-2", 2, described,
					edges("Target", "thing/b", "Gone", "thing/c", "Elsewhere", "thing/none", "Absent", "thing/absent", "Short", "u-d")),
				thing("thing/b", "db", 1), thing("thing/e", "x-2", 1, unique("u-d")), thing("thing/f", "", 1),
				thing("thing/g", "r", 1, unique("u-g-2")),
			}},
			{"Test", "Test Service", "t.other", "T::Other", []store.Record{thing("thing/o", "", 1, typed("T::Other"))}},
			{"Other", "Other Service", "o.thing", "O::Thing", []store.Record{
				thing("thing/b", "other-b", 1, typed("O::Thing")), thing("thing/none", "elsewhere", 1, typed("O::Thing")),
			}},
		},
	} {
		scanId, err := database.BeginScan(t.Context(), store.NewScan{Started: hour})
		if err != nil {
			t.Fatalf("BeginScan gave the error %v", err)
		}
		for _, unit := range units {
			unit.play(t, database, scanId, schema, hour)
		}
		hour = hour.Add(time.Hour)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	return path
}

// sentUnit is what one unit of the scans of viewed sends.
type sentUnit struct {
	provider, service, collector, resourceType string
	records                                    []store.Record
}

// play runs the unit in a scan: it starts a minute after the hour and ends a minute
// later.
func (u sentUnit) play(t *testing.T, database store.Store, scanId int64, schema change.Schema, hour time.Time) {
	t.Helper()

	// The scan an hour earlier never gave its lock up, and its heartbeat is stale.
	lockFor(t, database, scanId, u.provider, hour)
	staging, err := database.BeginUnit(t.Context(), store.Unit{
		ScanId: scanId, ServiceProviderName: u.provider, CollectorId: u.collector, ServiceName: u.service,
		SubAccountId: "111122223333", RegionId: "us-east-1", ResourceTypes: []string{u.resourceType}, Schema: schema,
		Replacement: map[string]string{"T::Thing": "UniqueId"}, Started: hour.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("BeginUnit gave the error %v", err)
	}
	for _, record := range u.records {
		if err := staging.Stage(t.Context(), record); err != nil {
			t.Fatalf("Stage gave the error %v", err)
		}
	}
	end := store.End{Outcome: store.Complete, Ended: hour.Add(2 * time.Minute)}
	if err := staging.Complete(t.Context(), end, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
}

// TestViewColumns covers the column lists of the design's section "The stable
// surface": each view has those columns, in that order, and no other.
func TestViewColumns(t *testing.T) {
	t.Parallel()

	path := viewed(t)
	for view, want := range map[string]string{
		"CurrentResource": "ServiceProviderName HostProviderName PartitionId BillingAccountId SubAccountId SubAccountName " +
			"RegionId RegionName AvailabilityZone ServiceName ServiceCategory ServiceSubcategory ApiService ResourceType " +
			"ResourceId ParentResourceId UniqueId ManagedBy OwnerAccountId OwnerAccountName ResourceName Tags Properties " +
			"Unread CreatedTime VersionNumber CollectorId FirstSeenScanId FirstSeenTime LastSeenScanId LastSeenTime",
		"CurrentRelationship": "ServiceProviderName SubAccountId RegionId ResourceId ResourceType RelationshipType " +
			"PropertyPath TargetResourceId TargetResourceType",
		"CurrentQuota": "ServiceProviderName SubAccountId RegionId ApiService QuotaId QuotaName QuotaLimit QuotaUsage " +
			"QuotaUnit Adjustable LastSeenScanId LastSeenTime",
		"ChangeLog": "ChangeId ScanId ChangePeriodStart ChangePeriodEnd ChangeType EntityType ServiceProviderName " +
			"SubAccountId RegionId ServiceName ResourceType ResourceId PreviousResourceId ResourceName QuotaId Diff",
	} {
		got := tableRows(t, path, "SELECT name FROM pragma_table_xinfo('"+view+"') ORDER BY cid")
		if !slices.Equal(got, strings.Fields(want)) {
			t.Errorf("the view %s has the columns\n%v\nwant\n%v", view, got, strings.Fields(want))
		}
	}
}

// TestCurrentViews covers "Views and queries" and "The stable surface" in the design's
// section "Data model", for the views of current state after two scans. A resource
// that exists has one row with its current version and the collector that sent it,
// and one that went has none. An edge of the current version has one row. Its target
// has a type only while a resource with that ResourceId exists, of whichever service
// provider: that of the edge's own provider where it has one, and else that of the
// provider whose name sorts first. The host provider is the service provider, unless
// the resource's row names another.
func TestCurrentViews(t *testing.T) {
	t.Parallel()

	path := viewed(t)
	// Nothing writes a host provider yet, so the test gives one resource a host.
	file, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open the file with the driver: %v", err)
	}
	if _, err = file.ExecContext(t.Context(), "UPDATE Resource SET HostProviderName = 'Host' WHERE ResourceId = 'thing/o'"); err != nil {
		t.Fatalf("give thing/o a host provider: %v", err)
	}
	if err = file.Close(); err != nil {
		t.Fatalf("close the file: %v", err)
	}
	first, second := "2026-12-01T06:00:00Z", "2026-12-01T07:00:00Z"
	scope, plain := "Test|Test|∅|∅|111122223333|∅|us-east-1|∅|", "|∅|∅|∅|∅|∅|"
	for _, view := range []struct {
		query string
		want  []string
	}{
		{
			"SELECT * FROM CurrentResource WHERE ServiceProviderName = 'Test' ORDER BY ResourceId",
			[]string{
				scope + `us-east-1a|Test Service|∅|∅|∅|T::Thing|thing/a|thing/p|u-a|OtherAccount|444455556666|Vendor|` +
					`web-2|{"env":"dev"}|{"Size":2}|["t:GetThing"]|2026-11-30T00:00:00Z|2|t.thing|1|` + first + "|2|" + second,
				scope + "∅|Test Service|∅|∅|∅|T::Thing|thing/b" + plain + `db|∅|{"Size":1}|∅|∅|1|t.thing|1|` + first + "|2|" + second,
				scope + "∅|Test Service 2|∅|∅|∅|T::Thing|thing/e|∅|u-d|∅|∅|∅|" + `x-2|∅|{"Size":1}|∅|∅|1|t.thing|2|` + second + "|2|" + second,
				scope + "∅|Test Service 2|∅|∅|∅|T::Thing|thing/f" + plain + `∅|∅|{"Size":1}|∅|∅|1|t.thing|2|` + second + "|2|" + second,
				scope + "∅|Test Service 2|∅|∅|∅|T::Thing|thing/g|∅|u-g-2|∅|∅|∅|" + `r|∅|{"Size":1}|∅|∅|1|t.thing|2|` + second + "|2|" + second,
				"Test|Host|∅|∅|111122223333|∅|us-east-1|∅|∅|Test Service|∅|∅|∅|T::Other|thing/o" + plain + `∅|∅|{"Size":1}|∅|∅|1|t.other|2|` + second + "|2|" + second,
			},
		},
		{
			"SELECT * FROM CurrentRelationship ORDER BY PropertyPath",
			[]string{
				"Test|111122223333|us-east-1|thing/a|T::Thing|References|Absent|thing/absent|∅",
				"Test|111122223333|us-east-1|thing/a|T::Thing|References|Elsewhere|thing/none|O::Thing",
				"Test|111122223333|us-east-1|thing/a|T::Thing|References|Gone|thing/c|∅",
				"Test|111122223333|us-east-1|thing/a|T::Thing|References|Short|thing/e|T::Thing",
				"Test|111122223333|us-east-1|thing/a|T::Thing|References|Target|thing/b|T::Thing",
			},
		},
		{
			`SELECT ServiceProviderName, HostProviderName, ServiceName, ResourceType, ResourceId, CollectorId FROM CurrentResource
			 WHERE ServiceProviderName <> 'Test' ORDER BY ServiceProviderName, ResourceId`,
			[]string{
				"Other|Other|Other Service|O::Thing|thing/b|o.thing", "Other|Other|Other Service|O::Thing|thing/none|o.thing",
				"Zeta|Zeta|Zeta Service|Z::Thing|thing/b|z.thing", "Zeta|Zeta|Zeta Service|Z::Thing|thing/none|z.thing",
			},
		},
		{"SELECT * FROM CurrentQuota", nil},
	} {
		if got := tableRows(t, path, view.query); !slices.Equal(got, view.want) {
			t.Errorf("%s gives\n%s\nwant\n%s", view.query, strings.Join(got, "\n"), strings.Join(view.want, "\n"))
		}
	}
}

// TestCurrentRelationshipByUniqueId covers when the view leaves a unique ID as it is: the
// resource with that ID is not the only one, is in another Region, is of another provider, is
// gone, or is a quota. TestCurrentViews has the case in which it finds the resource.
func TestCurrentRelationshipByUniqueId(t *testing.T) {
	t.Parallel()

	for name, edit := range map[string]string{
		"two resources":    "UPDATE Resource SET UniqueId = 'u-d' WHERE ServiceProviderName = 'Test' AND ResourceId = 'thing/f'",
		"another Region":   "UPDATE Resource SET RegionId = 'us-west-2' WHERE ResourceId = 'thing/e'",
		"no Region":        "UPDATE Resource SET RegionId = NULL WHERE ResourceId = 'thing/e'",
		"another provider": "UPDATE Resource SET ServiceProviderName = 'Other' WHERE ResourceId = 'thing/e'",
		"gone":             "UPDATE Resource SET DeletedScanId = 2 WHERE ResourceId = 'thing/e'",
		"a quota":          "UPDATE Resource SET ResourceType = 'Quota' WHERE ResourceId = 'thing/e'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := viewed(t)
			execute(t, path, edit)
			const short = "SELECT TargetResourceId, TargetResourceType FROM CurrentRelationship WHERE PropertyPath = 'Short'"
			if got, want := tableRows(t, path, short), []string{"u-d|∅"}; !slices.Equal(got, want) {
				t.Errorf("the edge is %v, want %v", got, want)
			}
		})
	}
}

// execute runs a statement that changes one row on a database file.
func execute(t *testing.T, path, statement string) {
	t.Helper()

	file, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open the file with the driver: %v", err)
	}
	result, err := file.ExecContext(t.Context(), statement)
	if err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		t.Fatalf("%s changed %d rows with the error %v, want 1", statement, changed, err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close the file: %v", err)
	}
}

// TestChangeLog covers "The stable surface" in the design's section "Data model", for
// the view of changes: one row per change, with the scope and
// type of its resource and the name the resource had when the change was found, so
// that a resource that went keeps its last name. The renamed thing has a new name
// too, so it logs Renamed and Modified. The scope is that of the row the change was
// logged for: the two rows of the replaced thing/g name different services.
func TestChangeLog(t *testing.T) {
	t.Parallel()

	path := viewed(t)
	of := "|Resource|Test|111122223333|us-east-1|Test Service|T::Thing|"
	ofLater := "|Resource|Test|111122223333|us-east-1|Test Service 2|T::Thing|"
	found, earlier, later := "2026-12-01T06:02:00Z", "2026-12-01T06:01:00Z", "2026-12-01T07:02:00Z"
	want := []string{
		"1|∅|" + found + "|Discovered" + of + "thing/a|∅|web|∅",
		"2|" + earlier + "|" + later + "|Modified" + of + "thing/a|∅|web-2|∅",
		"1|∅|" + found + "|Discovered" + of + "thing/b|∅|db|∅",
		"2|∅|" + later + "|Discovered|Resource|Other|111122223333|us-east-1|Other Service|O::Thing|thing/b|∅|other-b|∅",
		"1|∅|" + found + "|Discovered" + of + "thing/c|∅|old|∅",
		"2|" + earlier + "|" + later + "|Deleted" + of + "thing/c|∅|old|∅",
		"1|∅|" + found + "|Discovered" + of + "thing/d|∅|x|∅",
		"2|" + earlier + "|" + later + "|Renamed" + ofLater + "thing/e|thing/d|x-2|∅",
		"2|" + earlier + "|" + later + "|Modified" + ofLater + "thing/e|∅|x-2|∅",
		"2|" + earlier + "|" + later + "|Created" + ofLater + "thing/f|∅|∅|∅",
		"1|∅|" + found + "|Discovered" + of + "thing/g|∅|r|∅",
		"2|" + earlier + "|" + later + "|Replaced" + ofLater + "thing/g|∅|r|∅",
		"2|∅|" + later + "|Discovered|Resource|Other|111122223333|us-east-1|Other Service|O::Thing|thing/none|∅|elsewhere|∅",
		"2|∅|" + later + "|Discovered|Resource|Test|111122223333|us-east-1|Test Service|T::Other|thing/o|∅|∅|∅",
	}
	const columns = `SELECT ScanId, ChangePeriodStart, ChangePeriodEnd, ChangeType, EntityType, ServiceProviderName, SubAccountId,
	  RegionId, ServiceName, ResourceType, ResourceId, PreviousResourceId, ResourceName, QuotaId FROM ChangeLog
	  WHERE ServiceProviderName <> 'Zeta' ORDER BY ResourceId, ChangeId`
	if got := tableRows(t, path, columns); !slices.Equal(got, want) {
		t.Errorf("ChangeLog gives\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	const diffs = `SELECT l.ChangeType, count(*), sum(l.Diff IS c.Diff), sum(l.Diff IS NOT NULL)
	  FROM ChangeLog l JOIN Change c ON c.ChangeId = l.ChangeId GROUP BY l.ChangeType ORDER BY l.ChangeType`
	wantDiffs := []string{"Created|1|1|0", "Deleted|1|1|0", "Discovered|10|10|0", "Modified|2|2|2", "Renamed|1|1|0", "Replaced|1|1|0"}
	if got := tableRows(t, path, diffs); !slices.Equal(got, wantDiffs) {
		t.Errorf("the diffs of ChangeLog, by change type, are\n%v\nwant\n%v", got, wantDiffs)
	}
}

// TestCurrentRelationshipFindsItsTargetsByIndex covers the scale of the design's
// section "Data model", about a million resources: the view looks up the target of
// each edge in an index, and does not read every resource for every edge.
func TestCurrentRelationshipFindsItsTargetsByIndex(t *testing.T) {
	t.Parallel()

	plan := tableRows(t, viewed(t), "EXPLAIN QUERY PLAN SELECT * FROM CurrentRelationship")
	lookups, searches := map[string]bool{}, 0
	for _, step := range plan {
		parts := strings.SplitN(step, "|", 4)
		id, parent, detail := parts[0], parts[1], parts[3]
		if strings.Contains(detail, "SCALAR SUBQUERY") {
			lookups[id] = true
		}
		if lookups[parent] && strings.HasPrefix(detail, "SEARCH") && strings.Contains(detail, "USING INDEX") {
			searches++
		}
		if lookups[parent] && strings.HasPrefix(detail, "SCAN") {
			t.Errorf("the view reads every resource to find the target of an edge:\n%s", strings.Join(plan, "\n"))
		}
	}
	if len(lookups) != 3 || searches != 3 {
		t.Errorf("the plan of the view has %d lookups of a target and %d searches of an index, want 3 of each:\n%s",
			len(lookups), searches, strings.Join(plan, "\n"))
	}
}

// TestNoStagedColumnIsASynonym covers the test of the design's section "FOCUS mapping"
// for the one table that is not in the database file: the temporary table of staged
// records, which only the store's write connection sees.
func TestNoStagedColumnIsASynonym(t *testing.T) {
	t.Parallel()

	database, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "disco.db"))
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	}()
	columns, err := database.StagedColumns(t.Context())
	if err != nil {
		t.Fatalf("StagedColumns gave the error %v", err)
	}
	if !slices.Contains(columns, "SubAccountId") {
		t.Fatalf("the columns read are not those of the staged records: %v", columns)
	}
	for _, name := range columns {
		if columnId, isSynonym := focus.Synonym(name); isSynonym {
			t.Errorf("the column %s of the staged records has a synonym of a FOCUS term as its name: FOCUS calls it %s", name, columnId)
		}
	}
}
