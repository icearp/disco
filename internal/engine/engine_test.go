package engine_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/engine"
	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/internal/redact"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
	"github.com/icearp/disco/plugin"
)

const (
	provider = "Test"

	// account is an account number that AWS keeps for documentation.
	account = "111122223333"

	thingType = "T::Thing"
)

// things is the catalog entry of the tests' collector.
func things() plugin.Collector {
	return plugin.Collector{
		CollectorId: "t.thing", ServiceName: "Things", ResourceTypes: []string{thingType},
		Replacement: map[string]string{thingType: "None"}, Level: plugin.PerSubAccount, Fields: []string{"Size"},
	}
}

// thing is a resource of the tests' collector.
func thing(name, properties string) plugin.Resource {
	return plugin.Resource{
		ResourceId: "thing/" + name, ResourceType: thingType, SubAccountId: account, Properties: []byte(properties),
	}
}

// scripted is a session whose units all give one stream: its records, and then its
// error or, with none, the complete claim where the script has one.
type scripted struct {
	plugin.Session

	records []plugin.Record
	end     error
	claim   bool

	// after runs each time the caller has taken a record, with the count of those
	// taken so far.
	after func(taken int)

	// yielded counts the records that the caller took.
	yielded *int

	// asked is set to the unit that the caller asked for.
	asked *plugin.Unit

	// silence is how long the provider waits before each record and before the end
	// of the stream. It is for a test in a synctest bubble, where the clock is fake.
	silence time.Duration

	// stalls makes the provider wait, after its records, until the caller cancels.
	stalls bool

	// deaf makes the provider sit out each silence whatever the caller does, and send
	// its next record after it.
	deaf bool
}

// silent waits for the script's silence. It reports whether the context ended
// meanwhile.
func (s scripted) silent(ctx context.Context) bool {
	if s.silence == 0 {
		return false
	}
	if s.deaf {
		<-time.After(s.silence)
		return false
	}
	select {
	case <-time.After(s.silence):
		return false
	case <-ctx.Done():
		return true
	}
}

func (s scripted) Collect(ctx context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	return func(yield func(plugin.Record, error) bool) {
		if s.asked != nil {
			*s.asked = unit
		}
		for taken, record := range s.records {
			if s.silent(ctx) {
				break
			}
			if !yield(record, nil) {
				return
			}
			if s.yielded != nil {
				*s.yielded++
			}
			if s.after != nil {
				s.after(taken + 1)
			}
		}
		s.silent(ctx)
		if s.stalls {
			<-ctx.Done()
		}
		switch {
		case s.end != nil:
			yield(nil, s.end)
		case ctx.Err() != nil:
			yield(nil, ctx.Err())
		case s.claim:
			yield(plugin.Complete{}, nil)
		}
	}
}

// hiding is a redactor that replaces one text wherever it stands, and keeps the paths
// that it was given.
type hiding struct {
	redact.None

	secret string
	paths  *redact.Paths
}

func (h hiding) Properties(stored jsontext.Value, paths redact.Paths) (jsontext.Value, error) {
	*h.paths = paths
	return bytes.ReplaceAll(stored, []byte(h.secret), []byte("[gone]")), nil
}

func (h hiding) Tags(tags map[string]string) map[string]string {
	hidden := map[string]string{}
	for key, value := range tags {
		hidden[key] = strings.ReplaceAll(value, h.secret, "[gone]")
	}
	return hidden
}

// played is one store and the scans a test plays into it.
type played struct {
	t      *testing.T
	store  store.Store
	scanId int64

	// ticks counts the calls of now. The units of a scan call it at once.
	ticks atomic.Int64

	// collector is the catalog entry of the units that run: things, unless a test
	// changes it.
	collector plugin.Collector
}

func play(t *testing.T) *played {
	t.Helper()

	inventory, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "disco.db"))
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	t.Cleanup(func() {
		if err := inventory.Close(); err != nil {
			t.Errorf("Close gave the error %v", err)
		}
	})
	return &played{t: t, store: inventory, collector: things()}
}

// now gives a later minute at each call.
func (p *played) now() time.Time {
	return time.Date(2026, time.December, 15, 12, int(p.ticks.Add(1)), 0, 0, time.UTC)
}

// begin begins a scan that holds no lock. The scan before it gives its locks up.
func (p *played) begin() int64 {
	p.t.Helper()

	if err := p.store.Unlock(p.t.Context(), p.scanId); err != nil {
		p.t.Fatalf("Unlock gave the error %v", err)
	}
	scanId, err := p.store.BeginScan(p.t.Context(), store.NewScan{Started: p.now()})
	if err != nil {
		p.t.Fatalf("BeginScan gave the error %v", err)
	}
	p.scanId = scanId
	return scanId
}

// scan begins a scan that holds the lock of the tests' Sub Account. The scan before
// it gives the lock up.
func (p *played) scan() int64 {
	p.t.Helper()

	scanId := p.begin()
	held := []store.SubAccount{{ServiceProviderName: provider, SubAccountId: account}}
	if err := p.store.Lock(p.t.Context(), scanId, held, p.now()); err != nil {
		p.t.Fatalf("Lock gave the error %v", err)
	}
	return scanId
}

// unit is the tests' unit in the scan that runs.
func (p *played) unit() engine.Unit {
	return engine.Unit{ScanId: p.scanId, ServiceProviderName: provider, Collector: p.collector, SubAccountId: account}
}

// run runs the tests' unit against a script.
func (p *played) run(ctx context.Context, script scripted) (engine.Ended, error) {
	return engineOf(p, script).RunUnit(ctx, p.unit())
}

// engineOf returns the engine that reads a script into the tests' store.
func engineOf(p *played, script scripted) engine.Runner {
	return engine.Runner{Redactor: redact.None{}, From: script, Into: p.store, Now: p.now}
}

// complete runs the tests' unit in a new scan with these resources and the complete
// claim.
func (p *played) complete(resources ...plugin.Resource) {
	p.t.Helper()

	p.scan()
	script := scripted{claim: true}
	for _, resource := range resources {
		script.records = append(script.records, resource)
	}
	if ended, err := p.run(p.t.Context(), script); err != nil || ended.Outcome != store.Complete {
		p.t.Fatalf("the unit that sets the scene ended as %+v with the error %v", ended, err)
	}
}

// current returns the properties of the resource of a name, and whether it exists.
func (p *played) current(name string) (string, bool) {
	p.t.Helper()

	record, found, err := p.store.Current(p.t.Context(), provider, "thing/"+name)
	if err != nil {
		p.t.Fatalf("Current gave the error %v", err)
	}
	return string(record.Properties), found
}

// row returns the outcome rows of the scan that runs.
func (p *played) rows() []store.UnitRun {
	p.t.Helper()

	rows, err := p.store.UnitRuns(p.t.Context(), p.scanId)
	if err != nil {
		p.t.Fatalf("UnitRuns gave the error %v", err)
	}
	return rows
}

// TestACompleteUnitIsStored covers "Scan units" under "Scan and change semantics" in
// the design, and "Storage interface" under "Data model": the engine runs a unit of
// the fake provider, and the store holds its records, its changes and its outcome row.
func TestACompleteUnitIsStored(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanId, err := p.store.BeginScan(t.Context(), store.NewScan{Started: p.now()})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	fake, served := plugin.InProcess(fakeprovider.New())
	t.Cleanup(func() {
		if closed := served.Close(); closed != nil {
			t.Errorf("the in-process transport closed with the error %v", closed)
		}
	})
	held := []store.SubAccount{{ServiceProviderName: fake.Descriptor().ServiceProviderName, SubAccountId: fakeprovider.SubAccountId}}
	if err = p.store.Lock(t.Context(), scanId, held, p.now()); err != nil {
		t.Fatalf("Lock gave the error %v", err)
	}
	session, err := fake.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	unit := engine.Unit{
		ScanId: scanId, ServiceProviderName: held[0].ServiceProviderName, Collector: fake.Descriptor().Collectors[0],
		SubAccountId: fakeprovider.SubAccountId, RegionId: fakeprovider.RegionId,
	}

	ended, err := engine.Runner{Redactor: redact.None{}, From: session, Into: p.store, Now: p.now}.RunUnit(t.Context(), unit)
	if want := (engine.Ended{Outcome: store.Complete, Records: fakeprovider.ThingCount, Stored: true}); err != nil || ended != want {
		t.Fatalf("RunUnit gave %+v and the error %v, want %+v", ended, err, want)
	}
	wire := plugin.Unit{CollectorId: fakeprovider.Things, SubAccountId: fakeprovider.SubAccountId, RegionId: fakeprovider.RegionId}
	for number := range fakeprovider.ThingCount {
		sent := fakeprovider.Thing(wire, number)
		got, found, failed := p.store.Current(t.Context(), held[0].ServiceProviderName, sent.ResourceId)
		if failed != nil || !found || string(got.Properties) != string(sent.Properties) || got.ResourceName != sent.ResourceName {
			t.Errorf("the store has %+v (found %t, error %v) for %s, want what the provider sent", got.Version, found, failed, sent.ResourceId)
		}
	}
	logged, err := p.store.Changes(t.Context(), scanId)
	if err != nil || len(logged) != fakeprovider.ThingCount {
		t.Fatalf("the scan logged %d changes (error %v), want %d", len(logged), err, fakeprovider.ThingCount)
	}
	for _, one := range logged {
		if one.ChangeType != change.Discovered {
			t.Errorf("the scan logged %s for %s, want Discovered", one.ChangeType, one.ResourceId)
		}
	}
	rows, err := p.store.UnitRuns(t.Context(), scanId)
	if err != nil || len(rows) != 1 {
		t.Fatalf("the scan has %d outcome rows (error %v), want 1", len(rows), err)
	}
	// The clock gave minute 1 to the scan, 2 to the lock, 3 to the unit's start and 4
	// to its end.
	started := time.Date(2026, time.December, 15, 12, 3, 0, 0, time.UTC)
	want := store.UnitRun{
		ServiceProviderName: held[0].ServiceProviderName, CollectorId: fakeprovider.Things,
		SubAccountId: fakeprovider.SubAccountId, RegionId: fakeprovider.RegionId,
		Outcome: store.Complete, Attempts: 1, RecordCount: fakeprovider.ThingCount,
		Started: started, Ended: started.Add(time.Minute),
	}
	if rows[0] != want {
		t.Errorf("the outcome row is\n%+v\nwant\n%+v", rows[0], want)
	}
}

// watching is a store that notes the unit a caller begins.
type watching struct {
	store.Store

	began *store.Unit
}

func (w watching) BeginUnit(ctx context.Context, unit store.Unit) (store.Staging, error) {
	*w.began = unit
	return w.Store.BeginUnit(ctx, unit)
}

// TestTheStoreIsGivenTheUnit covers the `Store` interface under "Data model" in the
// design: the unit that the engine begins in the store carries the collector's service
// name, which no query of the store gives back yet.
func TestTheStoreIsGivenTheUnit(t *testing.T) {
	t.Parallel()

	p := play(t)
	p.scan()
	var began store.Unit
	if _, err := (engine.Runner{Redactor: redact.None{}, From: scripted{claim: true}, Into: watching{p.store, &began}, Now: p.now}).RunUnit(t.Context(), p.unit()); err != nil {
		t.Fatalf("RunUnit gave the error %v", err)
	}
	if began.ServiceName != "Things" || began.CollectorId != "t.thing" {
		t.Errorf("the store was given the unit of the collector %q with the service name %q, want t.thing and Things", began.CollectorId, began.ServiceName)
	}
}

// TestTheProviderIsAskedForTheUnit covers "Scan units" under "Scan and change
// semantics" in the design: the unit that the engine asks a provider for names the
// collector and the whole scope.
func TestTheProviderIsAskedForTheUnit(t *testing.T) {
	t.Parallel()

	p := play(t)
	p.scan()
	unit := p.unit()
	unit.PartitionId, unit.RegionId = "partition-1", "region-1"
	var asked plugin.Unit
	if _, err := (engine.Runner{Redactor: redact.None{}, From: scripted{claim: true, asked: &asked}, Into: p.store, Now: p.now}).RunUnit(t.Context(), unit); err != nil {
		t.Fatalf("RunUnit gave the error %v", err)
	}
	want := plugin.Unit{CollectorId: "t.thing", PartitionId: "partition-1", SubAccountId: account, RegionId: "region-1"}
	if asked != want {
		t.Errorf("the provider was asked for %+v, want %+v", asked, want)
	}
}

// TestARecordGoesInStoredForm covers "Canonical form, paths and diffs" in the design:
// what the store holds of a record is its stored form, whatever spacing, member order
// and number form the provider sent. The unread calls of a record are stored with it.
func TestARecordGoesInStoredForm(t *testing.T) {
	t.Parallel()

	p := play(t)
	sent := thing("a", `{ "b": [2, 1],  "a": 1.0 }`)
	sent.Unread = []plugin.Unread{{Operation: "GetB", Code: "AccessDenied"}}
	p.complete(sent)

	if got, found := p.current("a"); !found || got != `{"a":1,"b":[2,1]}` {
		t.Errorf("the store holds the properties %s (found %t), want them in stored form", got, found)
	}
	record, _, err := p.store.Current(t.Context(), provider, "thing/a")
	if err != nil || string(record.Unread) != `[{"Code":"AccessDenied","Operation":"GetB"}]` {
		t.Errorf("the store holds the unread calls %s (error %v), want the one that was sent, in stored form", record.Unread, err)
	}
	if rows := p.rows(); len(rows) != 1 || rows[0].UnreadCount != 1 {
		t.Errorf("the outcome rows are %+v, want one row with one unread call", rows)
	}
}

// TestAResourceIsStoredWhole covers the provider contract's record, under "Provider
// contract" in the design, and the tables of "Data model": every member of a resource
// that the store keeps reaches it, and the content hash is the one that the unit's
// schema gives.
func TestAResourceIsStoredWhole(t *testing.T) {
	t.Parallel()

	p := play(t)
	p.complete(plugin.Resource{
		ResourceId: "thing/whole", ResourceName: "Whole", ResourceType: thingType, SubAccountId: account, RegionId: "region-1",
		AvailabilityZone: "region-1a", Tags: map[string]string{"team": "a"}, CreatedTime: "2026-12-01T00:00:00Z",
		UniqueId: "unique-1", ParentResourceId: "thing/parent",
		ManagedBy: "OtherAccount", OwnerAccountId: "444455556666", OwnerAccountName: "Other", KeepIfReferenced: true,
		Properties: []byte(`{"Size":1,"Target":"thing/target"}`),
		Relationships: []plugin.Relationship{
			{RelationshipType: "References", PropertyPath: "Target", TargetResourceId: "thing/target"},
		},
	})

	want := store.Record{
		ResourceId: "thing/whole", ResourceName: "Whole", ResourceType: thingType, SubAccountId: account, RegionId: "region-1",
		AvailabilityZone: "region-1a", Tags: map[string]string{"team": "a"}, CreatedTime: "2026-12-01T00:00:00Z",
		UniqueId: "unique-1", ParentResourceId: "thing/parent",
		Properties: []byte(`{"Size":1,"Target":"thing/target"}`),
		Relationships: []change.Edge{
			{RelationshipType: "References", PropertyPath: "Target", TargetResourceId: "thing/target"},
		},
		ManagedBy: "OtherAccount", OwnerAccountId: "444455556666", OwnerAccountName: "Other", KeepIfReferenced: true,
	}
	size, err := canon.ParsePath("Size")
	if err != nil {
		t.Fatalf("ParsePath gave the error %v", err)
	}
	want.ContentHash, err = change.Schema{Fields: []canon.Path{size}}.ContentHash(want.Version)
	if err != nil {
		t.Fatalf("ContentHash gave the error %v", err)
	}
	got, found, err := p.store.Current(t.Context(), provider, "thing/whole")
	if err != nil || !found {
		t.Fatalf("Current found the resource: %t, with the error %v", found, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the store holds\n%+v\nwant\n%+v", got, want)
	}
}

// TestARecordIsRedactedBeforeItIsHashedAndStored covers change rule 6 under "Scan and
// change semantics" in the design: each record passes the redactor "before
// anything of it is hashed or written", its properties and its tags.
func TestARecordIsRedactedBeforeItIsHashedAndStored(t *testing.T) {
	t.Parallel()

	p := play(t)
	p.collector.SecretPaths, p.collector.Volatile, p.collector.Ordered = []string{"Pin"}, []string{"Seen"}, []string{"Steps"}
	const password = "Summer-2026-rain!"
	sent := thing("a", `{"Env":{"DB_PASSWORD":"`+password+`"},"Size":1}`)
	sent.Tags = map[string]string{"db_password": password, "team": "a"}
	p.scan()
	var paths redact.Paths
	runner := engine.Runner{
		Redactor: hiding{secret: password, paths: &paths}, From: scripted{records: []plugin.Record{sent}, claim: true}, Into: p.store, Now: p.now,
	}
	ended, err := runner.RunUnit(t.Context(), p.unit())
	if err != nil || ended.Outcome != store.Complete {
		t.Fatalf("the unit ended as %+v with the error %v", ended, err)
	}

	got, found, err := p.store.Current(t.Context(), provider, "thing/a")
	if err != nil || !found {
		t.Fatalf("Current found the resource: %t, with the error %v", found, err)
	}
	if want := `{"Env":{"DB_PASSWORD":"[gone]"},"Size":1}`; string(got.Properties) != want {
		t.Errorf("the store holds the properties\n%s\nwant\n%s", got.Properties, want)
	}
	if want := map[string]string{"db_password": "[gone]", "team": "a"}; !maps.Equal(got.Tags, want) {
		t.Errorf("the store holds the tags %v, want %v", got.Tags, want)
	}
	if given := fmt.Sprint(paths.Secret, paths.Volatile, paths.Ordered); given != "[Pin] [Seen] [Steps]" {
		t.Errorf("the redactor was given the secret, volatile and ordered paths %s", given)
	}
	hash, err := change.Schema{}.ContentHash(got.Version)
	if err != nil {
		t.Fatalf("ContentHash gave the error %v", err)
	}
	if got.ContentHash != hash {
		t.Error("the content hash is not over the redacted record")
	}
}

// TestARunnerWithoutARedactorRunsNoUnit covers change rule 6 under "Scan and change
// semantics" in the design: a caller cannot leave the redactor out by mistake.
func TestARunnerWithoutARedactorRunsNoUnit(t *testing.T) {
	t.Parallel()

	p := play(t)
	p.scan()
	runner := engine.Runner{From: scripted{records: []plugin.Record{thing("a", `{}`)}, claim: true}, Into: p.store, Now: p.now}
	if _, err := runner.RunUnit(t.Context(), p.unit()); !errors.Is(err, engine.ErrNoRedactor) {
		t.Errorf("RunUnit gave the error %v, want engine.ErrNoRedactor", err)
	}
	if _, found := p.current("a"); found {
		t.Error("the record is stored")
	}
}

// TestWhatACollectorDeclaresReachesTheRules covers change rules 2, 4 and 8 and the
// hash form, under "Scan and change semantics" in the design, as far as the engine
// carries them: the content hash of a record, and the volatile paths, the ordered
// lists, the fields, the reference paths, the schema hash and the sign of a replacement
// that its collector declares. A first scan stores one resource, and a second sends it again.
func TestWhatACollectorDeclaresReachesTheRules(t *testing.T) {
	t.Parallel()

	unique := func(properties, uniqueId string) plugin.Resource {
		resource := thing("a", properties)
		resource.UniqueId = uniqueId
		return resource
	}
	referring := thing("a", `{"Target":"thing/b"}`)
	referring.Relationships = []plugin.Relationship{{PropertyPath: "Target", RelationshipType: "References", TargetResourceId: "thing/b"}}
	cases := []struct {
		name string

		// declare changes the catalog entry of the first scan, and later that of the
		// second.
		declare func(*plugin.Collector)
		later   func(*plugin.Collector)

		first, second plugin.Resource

		// want is the change that the second scan logs, or empty for none.
		want change.Type
	}{
		{
			name:  "AChangedProperty",
			first: thing("a", `{"Size":1}`), second: thing("a", `{"Size":2}`), want: change.Modified,
		},
		{
			name:  "AListInAnotherOrder",
			first: thing("a", `{"List":[1,2]}`), second: thing("a", `{"List":[2,1]}`),
		},
		{
			name:    "AnOrderedListInAnotherOrder",
			declare: func(c *plugin.Collector) { c.Ordered = []string{"List"} },
			first:   thing("a", `{"List":[1,2]}`), second: thing("a", `{"List":[2,1]}`), want: change.Modified,
		},
		{
			name:    "AChangedVolatilePath",
			declare: func(c *plugin.Collector) { c.Volatile = []string{"Seen"} },
			first:   thing("a", `{"Seen":1}`), second: thing("a", `{"Seen":2}`),
		},
		{
			name:    "AFieldThatOnlyOneSchemaEmits",
			declare: func(c *plugin.Collector) { c.SchemaHash, c.Fields = "one", []string{"Size", "Old"} },
			later:   func(c *plugin.Collector) { c.SchemaHash, c.Fields = "two", []string{"Size", "New"} },
			first:   thing("a", `{"Size":1,"Old":"x"}`), second: thing("a", `{"Size":1,"New":"y"}`), want: change.Rebaselined,
		},
		{
			name:    "AReferencePathThatOnlyOneSchemaHas",
			declare: func(c *plugin.Collector) { c.SchemaHash, c.Fields = "one", []string{"Target"} },
			later:   func(c *plugin.Collector) { c.SchemaHash, c.References = "two", []string{"Target"} },
			first:   thing("a", `{"Target":"thing/b"}`), second: referring, want: change.Rebaselined,
		},
		{
			name:    "AnotherUniqueId",
			declare: func(c *plugin.Collector) { c.Replacement = map[string]string{thingType: "UniqueId"} },
			first:   unique(`{}`, "unique-1"), second: unique(`{}`, "unique-2"), want: change.Replaced,
		},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			if one.declare != nil {
				one.declare(&p.collector)
			}
			p.complete(one.first)
			if one.later != nil {
				one.later(&p.collector)
			}
			p.complete(one.second)

			logged, err := p.store.Changes(t.Context(), p.scanId)
			if err != nil {
				t.Fatalf("Changes gave the error %v", err)
			}
			if one.want == "" && len(logged) == 0 {
				return
			}
			if len(logged) != 1 || logged[0].ChangeType != one.want {
				t.Errorf("the second scan logged %+v, want one change of the type %q", logged, one.want)
			}
		})
	}
}

// errBoom is an error that is not of the contract's closed set, as that of a plugin
// that died: its code is Internal.
var errBoom = errors.New("boom")

// TestTheTableOfUnitOutcomes covers the table under "Unit outcomes" in the design's
// section "Scan and change semantics", row by row, and the check of build step 1: "A
// stream that ends without the claim, or with a wrong record count, deletes nothing."
// Before each row a complete unit stored the resources a and b. The row's unit then
// sends a, changed, or nothing, and ends as the row says.
func TestTheTableOfUnitOutcomes(t *testing.T) {
	t.Parallel()

	rows := []struct {
		name    string
		sendsA  bool
		end     error
		claim   bool
		outcome store.Outcome
		again   bool
		cause   error
		reason  string
	}{
		{name: "TheClaim", sendsA: true, claim: true, outcome: store.Complete},
		{name: "NoClaimAndNoError", outcome: store.Failed, again: true, cause: engine.ErrNoClaim, reason: engine.ErrNoClaim.Error()},
		{name: "NoClaimAfterARecord", sendsA: true, outcome: store.Failed, again: true, cause: engine.ErrNoClaim, reason: engine.ErrNoClaim.Error()},
		{name: "AWrongRecordCount", sendsA: true, end: plugin.ErrRecordCount, outcome: store.Failed, again: true, cause: plugin.ErrRecordCount, reason: plugin.ErrRecordCount.Error()},
		{name: "AccessDenied", end: plugin.ErrAccessDenied, outcome: store.Denied, cause: plugin.ErrAccessDenied, reason: "AccessDenied"},
		{name: "AccessDeniedAfterARecord", sendsA: true, end: plugin.ErrAccessDenied, outcome: store.Partial, cause: plugin.ErrAccessDenied, reason: "AccessDenied"},
		{name: "NotEnabled", end: plugin.ErrNotEnabled, outcome: store.NotEnabled, cause: plugin.ErrNotEnabled, reason: "NotEnabled"},
		{name: "Unsupported", end: plugin.ErrUnsupported, outcome: store.Unsupported, cause: plugin.ErrUnsupported, reason: "Unsupported"},
		{name: "Throttled", end: plugin.ErrThrottled, outcome: store.Failed, again: true, cause: plugin.ErrThrottled, reason: "Throttled"},
		{name: "ThrottledAfterARecord", sendsA: true, end: plugin.ErrThrottled, outcome: store.Partial, again: true, cause: plugin.ErrThrottled, reason: "Throttled"},
		{name: "Unavailable", end: plugin.ErrUnavailable, outcome: store.Failed, again: true, cause: plugin.ErrUnavailable, reason: "Unavailable"},
		{name: "Internal", end: errBoom, outcome: store.Failed, again: true, cause: errBoom, reason: "Internal"},
		{name: "ATimeOut", end: context.DeadlineExceeded, outcome: store.Failed, again: true, cause: context.DeadlineExceeded, reason: "Internal"},
		{name: "RecordTooLarge", end: plugin.ErrRecordTooLarge, outcome: store.Failed, cause: plugin.ErrRecordTooLarge, reason: "RecordTooLarge"},
		{name: "RecordTooLargeAfterARecord", sendsA: true, end: plugin.ErrRecordTooLarge, outcome: store.Partial, cause: plugin.ErrRecordTooLarge, reason: "RecordTooLarge"},
		{name: "CredentialsExpired", end: plugin.ErrCredentialsExpired, outcome: store.Failed, cause: plugin.ErrCredentialsExpired, reason: "CredentialsExpired"},
		{name: "Canceled", end: context.Canceled, outcome: store.Failed, cause: context.Canceled, reason: "Canceled"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			p.complete(thing("a", `{"Size":1}`), thing("b", `{"Size":1}`))
			p.scan()
			script := scripted{end: row.end, claim: row.claim}
			if row.sendsA {
				script.records = []plugin.Record{thing("a", `{"Size":2}`)}
			}

			ended, err := p.run(t.Context(), script)
			if err != nil {
				t.Fatalf("RunUnit gave the error %v", err)
			}
			if ended.Outcome != row.outcome || ended.Again != row.again || !ended.Stored || !errors.Is(ended.Cause, row.cause) {
				t.Errorf("the unit ended as %+v, want the outcome %s, again %t, stored, and the cause %v", ended, row.outcome, row.again, row.cause)
			}
			if _, found := p.current("b"); found == (row.outcome == store.Complete) {
				t.Errorf("after a unit that ended %s and did not send it, the resource b exists: %t", row.outcome, found)
			}
			if got, _ := p.current("a"); row.sendsA && got != `{"Size":2}` {
				t.Errorf("the store holds %s for the resource the unit sent, want what it sent", got)
			}
			stored := p.rows()
			if len(stored) != 1 || stored[0].Outcome != row.outcome || stored[0].Error != row.reason {
				t.Errorf("the outcome rows are %+v, want one with the outcome %s and the error %q", stored, row.outcome, row.reason)
			}
		})
	}
}

// TestAnErrorAfterTheClaim covers the table under "Unit outcomes" in the design: the
// claim makes a unit Complete only when the stream then ends with no error.
func TestAnErrorAfterTheClaim(t *testing.T) {
	t.Parallel()

	p := play(t)
	p.complete(thing("a", `{}`), thing("b", `{}`))
	p.scan()
	ended, err := p.run(t.Context(), scripted{records: []plugin.Record{plugin.Complete{}}, end: plugin.ErrThrottled})
	if err != nil {
		t.Fatalf("RunUnit gave the error %v", err)
	}
	if ended.Outcome != store.Failed || !ended.Again || !errors.Is(ended.Cause, plugin.ErrThrottled) {
		t.Errorf("the unit ended as %+v, want Failed, again, with the cause plugin.ErrThrottled", ended)
	}
	if _, found := p.current("b"); !found {
		t.Error("the resource that the stream did not send is gone, want it kept")
	}
}

// TestARecordTheCoreRefuses covers the row "A record that the core cannot put in
// stored form" of the table under "Unit outcomes" in the design, and what "What the
// engine leaves open" adds to it: the core leaves the stream, the refused record and
// any after it are not stored, and the unit is not tried again.
func TestARecordTheCoreRefuses(t *testing.T) {
	t.Parallel()

	elsewhere := thing("refused", `{}`)
	elsewhere.SubAccountId = "444455556666"
	nowhere := thing("refused", `{}`)
	nowhere.SubAccountId = ""
	nameless := thing("refused", `{}`)
	nameless.ResourceId = ""
	// A name and a tag that are not valid UTF-8 cannot be put in stored form.
	misnamed := thing("refused", `{}`)
	misnamed.ResourceName = "hunter2\xff"
	mistagged := thing("refused", `{}`)
	mistagged.Tags = map[string]string{"team": "hunter2\xff"}
	unreadable := thing("refused", `{}`)
	unreadable.Unread = []plugin.Unread{{Operation: "GetB", Code: "hunter2\xff"}}
	pathless := thing("refused", `{}`)
	pathless.Relationships = []plugin.Relationship{{RelationshipType: "References", PropertyPath: "a..b", TargetResourceId: "thing/target"}}
	refusals := []struct {
		name   string
		record plugin.Record
		cause  error
		// ofQuotas runs the case with a collector of quotas.
		ofQuotas bool
	}{
		{"NotStorable", thing("refused", `{"Secret":"hunter2","Secret":"again"}`), canon.ErrNotStorable, false},
		{"WithANameThatIsNotStorable", misnamed, canon.ErrNotStorable, false},
		{"WithATagThatIsNotStorable", mistagged, canon.ErrNotStorable, false},
		{"WithAnUnreadCallThatIsNotStorable", unreadable, canon.ErrNotStorable, false},
		{"WithAnEdgeWhosePathIsNoPath", pathless, canon.ErrNotStorable, false},
		{"OfAnotherSubAccount", elsewhere, engine.ErrOtherSubAccount, false},
		{"OfNoSubAccount", nowhere, engine.ErrOtherSubAccount, false},
		{"WithoutAResourceId", nameless, store.ErrNoResourceId, false},
		{"AQuotaOfACollectorOfResources", plugin.Quota{QuotaId: "refused", SubAccountId: account}, engine.ErrMisplacedQuota, false},
		{"AQuotaOfAnotherSubAccount", plugin.Quota{QuotaId: "refused", SubAccountId: "444455556666"}, engine.ErrOtherSubAccount, true},
		{"AQuotaWithoutAnId", plugin.Quota{SubAccountId: account}, store.ErrNoResourceId, true},
		{"AQuotaWithALimitThatIsNoNumber", plugin.Quota{QuotaId: "refused", SubAccountId: account, QuotaLimit: math.NaN()}, canon.ErrNotStorable, true},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name+"First", func(t *testing.T) {
			t.Parallel()

			p := play(t)
			if refusal.ofQuotas {
				p.collector.ResourceTypes = nil
			}
			p.scan()
			ended, err := p.run(t.Context(), scripted{records: []plugin.Record{refusal.record, thing("after", `{}`)}, claim: true})
			if err != nil {
				t.Fatalf("RunUnit gave the error %v", err)
			}
			if ended.Outcome != store.Failed || ended.Again || !errors.Is(ended.Cause, refusal.cause) {
				t.Errorf("the unit ended as %+v, want Failed, not again, with the cause %v", ended, refusal.cause)
			}
		})
		t.Run(refusal.name+"AfterARecord", func(t *testing.T) {
			t.Parallel()

			p := play(t)
			if refusal.ofQuotas {
				p.collector.ResourceTypes = nil
			}
			p.scan()
			var taken int
			script := scripted{records: []plugin.Record{thing("before", `{}`), refusal.record, thing("after", `{}`)}, claim: true, yielded: &taken}
			ended, err := p.run(t.Context(), script)
			if err != nil {
				t.Fatalf("RunUnit gave the error %v", err)
			}
			if ended.Outcome != store.Partial || ended.Again || !errors.Is(ended.Cause, refusal.cause) {
				t.Errorf("the unit ended as %+v, want Partial, not again, with the cause %v", ended, refusal.cause)
			}
			if taken != 1 {
				t.Errorf("the core took %d records before it left the stream, want 1", taken)
			}
			_, before := p.current("before")
			_, refused := p.current("refused")
			_, after := p.current("after")
			if !before || refused || after {
				t.Errorf("the store has the record before (%t), the refused one (%t) and the one after (%t), want only the first", before, refused, after)
			}
			stored := p.rows()
			if len(stored) != 1 || stored[0].RecordCount != 1 || stored[0].Error != refusal.cause.Error() {
				t.Fatalf("the outcome rows are %+v, want one row with one record and the error %q", stored, refusal.cause)
			}
			if strings.Contains(stored[0].Error, "hunter2") {
				t.Errorf("the outcome row's error quotes the record: %s", stored[0].Error)
			}
		})
	}
}

// busy is a store whose units cannot be written: another process keeps the database
// locked.
type busy struct{ store.Store }

func (b busy) BeginUnit(ctx context.Context, unit store.Unit) (store.Staging, error) {
	staging, err := b.Store.BeginUnit(ctx, unit)
	return busyStaging{staging}, err
}

type busyStaging struct{ store.Staging }

func (b busyStaging) Complete(ctx context.Context, _ store.End, _ store.Rules) error {
	return errors.Join(fmt.Errorf("end the unit: %w", store.ErrBusy), b.Discard(ctx))
}

// TestAUnitWhoseWriteCouldNotStart covers the row of the table under "Unit outcomes"
// in the design for a database that another process held too long: the unit is Failed
// and tried again, unless its stream ended with expired credentials or a cancellation,
// and nothing of it is stored.
func TestAUnitWhoseWriteCouldNotStart(t *testing.T) {
	t.Parallel()

	rows := []struct {
		name  string
		end   error
		again bool
	}{
		{"AfterTheClaim", nil, true},
		{"AfterThrottled", plugin.ErrThrottled, true},
		{"AfterAccessDenied", plugin.ErrAccessDenied, true},
		{"AfterCredentialsExpired", plugin.ErrCredentialsExpired, false},
		{"AfterCanceled", context.Canceled, false},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			p.scan()
			script := scripted{records: []plugin.Record{thing("a", `{}`)}, end: row.end, claim: true}
			ended, err := engine.Runner{Redactor: redact.None{}, From: script, Into: busy{p.store}, Now: p.now}.RunUnit(t.Context(), p.unit())
			if err != nil {
				t.Fatalf("RunUnit gave the error %v", err)
			}
			if ended.Outcome != store.Failed || ended.Again != row.again || ended.Stored || !errors.Is(ended.Cause, store.ErrBusy) {
				t.Errorf("the unit ended as %+v, want Failed, again %t, not stored, with the cause store.ErrBusy", ended, row.again)
			}
			if row.end != nil && !errors.Is(ended.Cause, row.end) {
				t.Errorf("the cause is %v, want it to hold what ended the stream too, %v", ended.Cause, row.end)
			}
			if _, found := p.current("a"); found || len(p.rows()) != 0 {
				t.Errorf("the store has the unit's record (%t) and %d outcome rows, want nothing of the unit", found, len(p.rows()))
			}
		})
	}
}

// TestACancelledUnitHasItsOutcomeRow covers "Cancellation" under "Operations" in the
// design: a unit in flight that is cancelled is recorded, Partial where records had
// arrived. The write happens after the context has ended. In the second case the
// provider sends one more record before it sees the cancellation, which the store then
// does not stage.
func TestACancelledUnitHasItsOutcomeRow(t *testing.T) {
	t.Parallel()

	streams := map[string][]plugin.Record{
		"AtTheEndOfTheStream": {thing("a", `{}`)},
		"BeforeARecord":       {thing("a", `{}`), thing("late", `{}`)},
	}
	for name, records := range streams {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			p.scan()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			script := scripted{records: records, claim: true, after: func(taken int) {
				if taken == 1 {
					cancel()
				}
			}}

			ended, err := p.run(ctx, script)
			if err != nil {
				t.Fatalf("RunUnit gave the error %v", err)
			}
			if ended.Outcome != store.Partial || ended.Again || !ended.Stored || !errors.Is(ended.Cause, context.Canceled) {
				t.Errorf("the unit ended as %+v, want Partial, not again, stored, with the cause context.Canceled", ended)
			}
			stored := p.rows()
			if len(stored) != 1 || stored[0].Outcome != store.Partial || stored[0].Error != "Canceled" || stored[0].RecordCount != 1 {
				t.Errorf("the outcome rows are %+v, want one Partial row with one record and the error Canceled", stored)
			}
			if _, found := p.current("a"); !found {
				t.Error("the record that arrived before the cancellation is not stored")
			}
		})
	}
}

// TestAUnitWhoseDeadlinePasses covers "Time-outs" under "Operations" in the design and
// the row of a time-out in the table under "Unit outcomes": a unit whose context ends
// by its deadline is recorded, Partial where records had arrived, and tried again. The
// provider sends one more record after the deadline, which the store then does not
// stage. The clock is fake.
func TestAUnitWhoseDeadlinePasses(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		p := play(t)
		p.scan()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		script := scripted{records: []plugin.Record{thing("a", `{}`), thing("late", `{}`)}, claim: true, after: func(taken int) {
			if taken == 1 {
				<-ctx.Done()
				// The contexts made from ctx end on the goroutine of its timer.
				synctest.Wait()
			}
		}}

		ended, err := p.run(ctx, script)
		if err != nil {
			t.Fatalf("RunUnit gave the error %v", err)
		}
		if ended.Outcome != store.Partial || !ended.Again || !ended.Stored || !errors.Is(ended.Cause, context.DeadlineExceeded) {
			t.Errorf("the unit ended as %+v, want Partial, again, stored, with the cause context.DeadlineExceeded", ended)
		}
		if stored := p.rows(); len(stored) != 1 || stored[0].Outcome != store.Partial || stored[0].RecordCount != 1 {
			t.Errorf("the outcome rows are %+v, want one Partial row with one record", stored)
		}
	})
}

// errDisk is a fault of a store, as a full disk gives.
var errDisk = errors.New("no space left on device")

// faulty is a store whose units cannot stage the record thing/bad.
type faulty struct {
	store.Store

	discarded *bool
}

func (f faulty) BeginUnit(ctx context.Context, unit store.Unit) (store.Staging, error) {
	staging, err := f.Store.BeginUnit(ctx, unit)
	return faultyStaging{staging, f.discarded}, err
}

type faultyStaging struct {
	store.Staging

	discarded *bool
}

func (f faultyStaging) Stage(ctx context.Context, record store.Record) error {
	if record.ResourceId == "thing/bad" {
		return errDisk
	}
	return f.Staging.Stage(ctx, record)
}

func (f faultyStaging) Discard(ctx context.Context) error {
	*f.discarded = true
	return f.Staging.Discard(ctx)
}

// TestAFaultThatStopsTheScan covers "Crash safety" under "Operations" in the design,
// "A full disk fails the unit cleanly and stops the scan", and the scan lock under
// "What the store leaves open": a fault of the store, a lost scan lock and a catalog
// entry that is wrong are errors of RunUnit and no outcome of the unit. So is a stream
// that breaks the contract of Collect.
func TestAFaultThatStopsTheScan(t *testing.T) {
	t.Parallel()

	t.Run("TheStoreCannotStage", func(t *testing.T) {
		t.Parallel()

		p := play(t)
		p.scan()
		var discarded bool
		script := scripted{records: []plugin.Record{thing("bad", `{}`)}, claim: true}
		_, err := engine.Runner{Redactor: redact.None{}, From: script, Into: faulty{p.store, &discarded}, Now: p.now}.RunUnit(t.Context(), p.unit())
		if !errors.Is(err, errDisk) {
			t.Errorf("RunUnit gave the error %v, want the store's", err)
		}
		if !discarded || len(p.rows()) != 0 {
			t.Errorf("the staging was discarded: %t, and the scan has %d outcome rows, want it discarded and no row", discarded, len(p.rows()))
		}
	})
	t.Run("TheStoreCannotStageAfterACancellation", func(t *testing.T) {
		t.Parallel()

		p := play(t)
		p.scan()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var discarded bool
		script := scripted{records: []plugin.Record{thing("a", `{}`), thing("bad", `{}`)}, claim: true, after: func(int) { cancel() }}
		_, err := engine.Runner{Redactor: redact.None{}, From: script, Into: faulty{p.store, &discarded}, Now: p.now}.RunUnit(ctx, p.unit())
		if !errors.Is(err, errDisk) || errors.Is(err, context.Canceled) {
			t.Errorf("RunUnit gave the error %v, want the store's fault alone: the cancellation did not cause it, and the staging is discarded after it", err)
		}
		if !discarded || len(p.rows()) != 0 {
			t.Errorf("the staging was discarded: %t, and the scan has %d outcome rows, want it discarded and no row", discarded, len(p.rows()))
		}
	})
	t.Run("ARecordAfterTheClaim", func(t *testing.T) {
		t.Parallel()

		p := play(t)
		p.complete(thing("a", `{}`), thing("b", `{}`))
		p.scan()
		_, err := p.run(t.Context(), scripted{records: []plugin.Record{plugin.Complete{}, thing("a", `{}`)}})
		if !errors.Is(err, engine.ErrBrokenStream) {
			t.Errorf("RunUnit gave the error %v, want engine.ErrBrokenStream", err)
		}
		if _, found := p.current("b"); !found || len(p.rows()) != 0 {
			t.Errorf("the resource that the stream did not send exists: %t, and the scan has %d outcome rows, want it kept and no row", found, len(p.rows()))
		}
	})
	t.Run("TheScanHoldsNoLock", func(t *testing.T) {
		t.Parallel()

		p := play(t)
		p.scan()
		if err := p.store.Unlock(t.Context(), p.scanId); err != nil {
			t.Fatalf("Unlock gave the error %v", err)
		}
		_, err := p.run(t.Context(), scripted{records: []plugin.Record{thing("a", `{}`)}, claim: true})
		if !errors.Is(err, store.ErrNoLock) {
			t.Errorf("RunUnit gave the error %v, want store.ErrNoLock", err)
		}
	})
	t.Run("ASignOfAReplacementThatIsUnknown", func(t *testing.T) {
		t.Parallel()

		p := play(t)
		p.complete(thing("a", `{}`))
		p.scan()
		p.collector.Replacement = map[string]string{thingType: "Sometimes"}
		_, err := p.run(t.Context(), scripted{records: []plugin.Record{thing("a", `{}`)}, claim: true})
		if !errors.Is(err, change.ErrUnknownReplacement) {
			t.Errorf("RunUnit gave the error %v, want change.ErrUnknownReplacement", err)
		}
	})
	t.Run("ARecordThatIsNone", func(t *testing.T) {
		t.Parallel()

		p := play(t)
		p.scan()
		_, err := p.run(t.Context(), scripted{records: []plugin.Record{nil}, claim: true})
		if !errors.Is(err, engine.ErrBrokenStream) {
			t.Errorf("RunUnit gave the error %v, want engine.ErrBrokenStream", err)
		}
		if len(p.rows()) != 0 {
			t.Errorf("the scan has %d outcome rows, want none", len(p.rows()))
		}
	})
	paths := map[string]func(*plugin.Collector){
		"AVolatilePathThatIsNoPath":    func(c *plugin.Collector) { c.Volatile = []string{"a..b"} },
		"AFieldThatIsNoPath":           func(c *plugin.Collector) { c.Fields = []string{"a..b"} },
		"AVolatilePathThatHasAnIndex":  func(c *plugin.Collector) { c.Volatile = []string{"List[0]"} },
		"AnOrderedPathThatHasAnIndex":  func(c *plugin.Collector) { c.Ordered = []string{"List[0]"} },
		"ASecretPathThatIsNoPath":      func(c *plugin.Collector) { c.SecretPaths = []string{"a..b"} },
		"ASecretPathThatHasAnIndex":    func(c *plugin.Collector) { c.SecretPaths = []string{"List[0]"} },
		"AReferencePathThatHasAnIndex": func(c *plugin.Collector) { c.References = []string{"List[0]"} },
	}
	for name, declare := range paths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			p.scan()
			declare(&p.collector)
			_, err := p.run(t.Context(), scripted{records: []plugin.Record{thing("a", `{"List":[1]}`)}, claim: true})
			if !errors.Is(err, canon.ErrBadPath) {
				t.Errorf("RunUnit gave the error %v, want canon.ErrBadPath", err)
			}
			if len(p.rows()) != 0 {
				t.Errorf("the scan has %d outcome rows, want none", len(p.rows()))
			}
		})
	}
}

// slow is a store whose units take a while to stage each record.
type slow struct {
	store.Store

	each time.Duration
}

func (s slow) BeginUnit(ctx context.Context, unit store.Unit) (store.Staging, error) {
	staging, err := s.Store.BeginUnit(ctx, unit)
	return slowStaging{staging, s.each}, err
}

type slowStaging struct {
	store.Staging

	each time.Duration
}

func (s slowStaging) Stage(ctx context.Context, record store.Record) error {
	<-time.After(s.each)
	return s.Staging.Stage(ctx, record)
}

// TestAUnitThatOutlivesItsTimeOut covers "Time-outs" under "Operations" in the design
// and the row of a time-out in the table under "Unit outcomes": a unit whose provider
// stays silent for the time-out is cancelled, recorded as Failed, or Partial where
// records had arrived, and tried again, also when its write could not start. The
// clock of each case is fake.
func TestAUnitThatOutlivesItsTimeOut(t *testing.T) {
	t.Parallel()

	const timeout = time.Minute
	cases := []struct {
		name    string
		records []plugin.Record
		busy    bool
		outcome store.Outcome
		rows    int
	}{
		{name: "BeforeARecord", outcome: store.Failed, rows: 1},
		{name: "AfterARecord", records: []plugin.Record{thing("a", `{}`)}, outcome: store.Partial, rows: 1},
		{name: "WithADatabaseThatStaysBusy", records: []plugin.Record{thing("a", `{}`)}, busy: true, outcome: store.Failed},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				p := play(t)
				p.scan()
				into := p.store
				if one.busy {
					into = busy{p.store}
				}
				began := time.Now()

				runner := engine.Runner{Redactor: redact.None{}, From: scripted{records: one.records, stalls: true}, Into: into, Now: p.now, UnitTimeout: timeout}
				ended, err := runner.RunUnit(t.Context(), p.unit())
				if err != nil {
					t.Fatalf("RunUnit gave the error %v", err)
				}
				if ended.Outcome != one.outcome || !ended.Again || !errors.Is(ended.Cause, engine.ErrUnitTimedOut) {
					t.Errorf("the unit ended as %+v, want %s, again, with the cause engine.ErrUnitTimedOut", ended, one.outcome)
				}
				if errors.Is(ended.Cause, context.Canceled) {
					t.Errorf("the cause %v is context.Canceled too, want a time-out that no caller reads as a cancellation", ended.Cause)
				}
				if waited := time.Since(began); waited != timeout {
					t.Errorf("the unit was cancelled after %s, want %s", waited, timeout)
				}
				stored := p.rows()
				if len(stored) != one.rows || (one.rows == 1 && (stored[0].Outcome != one.outcome || stored[0].Error != engine.ErrUnitTimedOut.Error())) {
					t.Errorf("the outcome rows are %+v, want %d with the outcome %s and the error %q", stored, one.rows, one.outcome, engine.ErrUnitTimedOut)
				}
			})
		})
	}
}

// TestTheTimeOutCountsOnlyTheProvidersSilence covers "Time-outs measure the plugin"
// under "Transports" in the design and "The clock runs only while the core is ready
// to read" under "Operations": the time that the core takes over a record does not
// count, the silences of the provider add up over the unit, and a unit with no
// time-out waits. The clock of each case is fake.
func TestTheTimeOutCountsOnlyTheProvidersSilence(t *testing.T) {
	t.Parallel()

	const timeout = time.Minute
	two := []plugin.Record{thing("a", `{}`), thing("b", `{}`)}
	cases := []struct {
		name string

		// silence is how long the provider waits before each of its two records and
		// before the claim, and staging how long the core takes over each record.
		silence, staging time.Duration
		timeout          time.Duration

		outcome store.Outcome
		records int
	}{
		{name: "TheCoreIsSlow", staging: 3 * timeout, timeout: timeout, outcome: store.Complete, records: 2},
		{name: "ThreeSilencesWithinTheTimeOut", silence: timeout / 4, timeout: timeout, outcome: store.Complete, records: 2},
		{name: "ThreeSilencesThatAddUpToMore", silence: 2 * timeout / 5, timeout: timeout, outcome: store.Partial, records: 2},
		{name: "TwoSilencesThatAddUpToMore", silence: 3 * timeout / 5, timeout: timeout, outcome: store.Partial, records: 1},
		{name: "NoTimeOut", silence: 100 * timeout, outcome: store.Complete, records: 2},
		{name: "ATimeOutBelowZero", silence: timeout, timeout: -timeout, outcome: store.Complete, records: 2},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				p := play(t)
				p.scan()
				runner := engine.Runner{
					Redactor: redact.None{}, From: scripted{records: two, claim: true, silence: one.silence},
					Into: slow{p.store, one.staging}, Now: p.now, UnitTimeout: one.timeout,
				}
				ended, err := runner.RunUnit(t.Context(), p.unit())
				if err != nil {
					t.Fatalf("RunUnit gave the error %v", err)
				}
				if ended.Outcome != one.outcome || errors.Is(ended.Cause, engine.ErrUnitTimedOut) != (one.outcome != store.Complete) {
					t.Errorf("the unit ended as %+v, want %s, and a time-out only where it is not Complete", ended, one.outcome)
				}
				if stored := p.rows(); len(stored) != 1 || stored[0].RecordCount != one.records {
					t.Errorf("the outcome rows are %+v, want one with %d records", stored, one.records)
				}
			})
		})
	}
}

// causing is a store whose units give up staging in one of the two ways of the SQLite
// store: with the cause of the context's end, as when it waits for its writer, or with
// the context's error, as Go's database/sql does. The SQLite store takes either at random
// when its writer is free and the context has ended, because Go's select does.
type causing struct {
	store.Store

	// with gives the error that the staging gives up with.
	with func(context.Context) error
}

func (c causing) BeginUnit(ctx context.Context, unit store.Unit) (store.Staging, error) {
	staging, err := c.Store.BeginUnit(ctx, unit)
	return causingStaging{staging, c.with}, err
}

type causingStaging struct {
	store.Staging

	with func(context.Context) error
}

func (c causingStaging) Stage(ctx context.Context, record store.Record) error {
	if ctx.Err() != nil {
		return fmt.Errorf("give up the staging: %w", c.with(ctx))
	}
	return c.Staging.Stage(ctx, record)
}

// TestARecordThatComesAfterTheTimeOut covers "Time-outs" under "Operations" in the
// design: when a provider sends a record after the engine has cancelled its unit, and
// the store gives up the staging with the time-out as its reason, the unit ends as
// timed out and the scan goes on. The clock is fake.
func TestARecordThatComesAfterTheTimeOut(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		p := play(t)
		p.scan()
		runner := engine.Runner{
			Redactor: redact.None{}, From: scripted{records: []plugin.Record{thing("late", `{}`)}, claim: true, silence: 2 * time.Minute, deaf: true},
			Into: causing{p.store, context.Cause}, Now: p.now, UnitTimeout: time.Minute,
		}
		ended, err := runner.RunUnit(t.Context(), p.unit())
		if err != nil {
			t.Fatalf("RunUnit gave the error %v", err)
		}
		if ended.Outcome != store.Failed || !ended.Again || !errors.Is(ended.Cause, engine.ErrUnitTimedOut) {
			t.Errorf("the unit ended as %+v, want Failed, again, with the cause engine.ErrUnitTimedOut", ended)
		}
		if _, found := p.current("late"); found {
			t.Error("the record that came after the time-out is stored")
		}
	})
}

// TestACancellationWithACauseOfItsOwn covers "Cancellation" under "Operations" in the
// design, whose first interrupt comes through a context that Go's signal.NotifyContext
// cancels with a cause: when the store gives up the staging of a record, with that
// cause or with the context's error, the unit is recorded as cancelled.
func TestACancellationWithACauseOfItsOwn(t *testing.T) {
	t.Parallel()

	ways := []struct {
		name string
		with func(context.Context) error

		// keeps says that the unit's cause holds the caller's own cause, which the
		// store gave up with.
		keeps bool
	}{
		{"TheStoreGivesUpWithTheCause", context.Cause, true},
		{"TheStoreGivesUpWithTheContextsError", context.Context.Err, false},
	}
	for _, way := range ways {
		t.Run(way.name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			p.scan()
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			script := scripted{records: []plugin.Record{thing("a", `{}`), thing("late", `{}`)}, claim: true, after: func(int) { cancel(errBoom) }}

			ended, err := engine.Runner{Redactor: redact.None{}, From: script, Into: causing{p.store, way.with}, Now: p.now}.RunUnit(ctx, p.unit())
			if err != nil {
				t.Fatalf("RunUnit gave the error %v", err)
			}
			if ended.Outcome != store.Partial || ended.Again || !errors.Is(ended.Cause, context.Canceled) {
				t.Errorf("the unit ended as %+v, want Partial, not again, with the cause context.Canceled", ended)
			}
			if errors.Is(ended.Cause, errBoom) != way.keeps {
				t.Errorf("the cause %v holds the caller's own cause: %t, want %t", ended.Cause, !way.keeps, way.keeps)
			}
			if stored := p.rows(); len(stored) != 1 || stored[0].Error != "Canceled" || stored[0].RecordCount != 1 {
				t.Errorf("the outcome rows are %+v, want one with one record and the error Canceled", stored)
			}
		})
	}
}
