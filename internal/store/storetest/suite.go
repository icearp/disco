package storetest

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/canon/canontest"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/change/changetest"
	"github.com/icearp/disco/internal/store"
)

// Run runs the conformance suite against a backend. newStore returns a new, empty
// store, and closes it when the test ends.
func Run(t *testing.T, newStore func(t *testing.T) store.Store) {
	t.Helper()

	t.Run("GoldenScenarios", func(t *testing.T) {
		t.Parallel()

		changetest.Run(t, func(t *testing.T) changetest.Ledger {
			t.Helper()

			return &ledger{store: newStore(t)}
		})
	})
	t.Run("GeneratedDiffs", func(t *testing.T) {
		t.Parallel()

		changetest.RunGenerated(t, &ledger{store: newStore(t)})
	})
	unitTests := map[string]func(*testing.T, *played){
		"ChangePeriods":               changePeriods,
		"ACheckOfWhatScansWrote":      checkOfWhatScansWrote,
		"ChangePeriodOfAMove":         changePeriodOfAMove,
		"AUnitIsAllThereOrAbsent":     allOrNothing,
		"AFailedUnitDeletesNothing":   failedUnitDeletesNothing,
		"AUnitTriedAgainHasOneRow":    unitTriedAgain,
		"ACompleteUnitStaysComplete":  completeUnitStaysComplete,
		"TheStoredCopyIsRefreshed":    storedCopyIsRefreshed,
		"ARecordIsReadBackAsStaged":   readBackAsStaged,
		"AbsentPartsAreAbsent":        absentParts,
		"AUnitLargerThanOneRead":      largeUnit,
		"CollectorsAreApart":          collectorsAreApart,
		"StoredFormVectors":           storedFormVectors,
		"AResourceAnotherUnitSaw":     resourceAnotherUnitSaw,
		"ChangePeriodAfterASecondTry": changePeriodAfterASecondTry,
		"TwoGoneUnderOneResourceId":   twoGoneUnderOneResourceId,
		"ProvidersLoseOneResourceId":  providersLoseOneResourceId,
		"RecordsInResourceIdOrder":    resourceIdOrder,
		"AUnitWhoseCallerGivesUp":     callerGivesUp,
		"ACallAfterClose":             afterClose,
		"TheCurrentVersionIsRead":     currentVersion,
		"UnitsInFlightAreApart":       unitsInFlight,
		"AStageWhileAUnitEnds":        stageWhileAUnitEnds,
		"AResourceIdUsedAgain":        resourceIdUsedAgain,
		"ASecondTryInTheFirstScan":    secondTryInTheFirstScan,
		"ProvidersWithOneResourceId":  providersWithOneResourceId,
		"ARecordStagedTwice":          stagedTwice,
		"AStagingThatHasEnded":        endedStaging,
		"ARecordWithNoResourceId":     noResourceId,
		"ARecordOfAnotherSubAccount":  otherSubAccount,
		"ProvidersAreApart":           providersAreApart,
	}
	for _, tests := range []map[string]func(*testing.T, *played){unitTests, lockTests(), scanTests()} {
		for name, test := range tests {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				test(t, &played{t: t, store: newStore(t)})
			})
		}
	}
}

// elsewhere is a time zone that is not UTC. The suite hands a store its times in it,
// and wants them back in UTC.
func elsewhere() *time.Location { return time.FixedZone("elsewhere", 5*60*60+30*60) }

// errRules is the error of change rules that a test makes fail.
var errRules = errors.New("the change rules fail here")

// played is a store with what a test needs to play units into it.
type played struct {
	t     *testing.T
	store store.Store
	clock clock

	// scanId is the scan that the suite began last.
	scanId int64
}

// run is one unit of a test, and how it ends.
type run struct {
	provider string

	// collector is t.thing, which vouches for the type T::Thing, unless a test names
	// another one. That one vouches for the type T::Other. The suite's other collector
	// has a name that sorts after t.thing, so that a backend which reads the runs of
	// any collector meets the wrong one first.
	collector string

	// subAccount is the unit's Sub Account: 111122223333 unless a test names another.
	subAccount string
	region     string
	outcome    store.Outcome
	failure    string
	rules      store.Rules
	records    []store.Record

	// unlocked is set by a test that takes the scan locks itself. For any other unit
	// the suite takes the lock of the unit's Sub Account as the unit begins.
	unlocked bool

	// started and ended are set when the unit is played.
	started time.Time
	ended   time.Time
}

func (p *played) schema() change.Schema {
	p.t.Helper()

	seen, err := canon.ParsePath("Seen")
	if err != nil {
		p.t.Fatalf("ParsePath gave the error %v", err)
	}
	return change.Schema{Hash: "v1", Volatile: []canon.Path{seen}}
}

// thing returns a record of the suite's one resource type, with its content hash.
func (p *played) thing(resourceId, properties string, edit ...func(*store.Record)) store.Record {
	p.t.Helper()

	record := store.Record{}
	record.ResourceId, record.ResourceType, record.SubAccountId = resourceId, "T::Thing", "111122223333"
	record.Properties = jsontext.Value(properties)
	for _, change := range edit {
		change(&record)
	}
	hash, err := p.schema().ContentHash(record.Version)
	if err != nil {
		p.t.Fatalf("ContentHash gave the error %v", err)
	}
	record.ContentHash = hash
	return record
}

func (p *played) scan() int64 {
	p.t.Helper()

	scanId, _ := p.scanAt()
	return scanId
}

// scanAt begins a scan and returns when it began, too. The scan before it gives up its
// scan locks, as a scan does when it ends.
func (p *played) scanAt() (int64, time.Time) {
	p.t.Helper()

	if err := p.store.Unlock(p.t.Context(), p.scanId); err != nil {
		p.t.Fatalf("Unlock gave the error %v", err)
	}
	started := p.clock.next()
	scanId, err := p.store.BeginScan(p.t.Context(), store.NewScan{Started: started})
	if err != nil {
		p.t.Fatalf("BeginScan gave the error %v", err)
	}
	p.scanId = scanId
	return scanId, started
}

// begin opens the staging of the suite's one collector in a scan.
func (p *played) begin(scanId int64, unit *run) store.Staging {
	p.t.Helper()

	if unit.provider == "" {
		unit.provider = provider
	}
	resourceType := "T::Other"
	if unit.collector == "" {
		unit.collector, resourceType = "t.thing", "T::Thing"
	}
	if unit.subAccount == "" {
		unit.subAccount = "111122223333"
	}
	unit.started = p.clock.next()
	if !unit.unlocked {
		p.lock(scanId, unit.started, store.SubAccount{ServiceProviderName: unit.provider, SubAccountId: unit.subAccount})
	}
	staging, err := p.store.BeginUnit(p.t.Context(), store.Unit{
		ScanId: scanId, ServiceProviderName: unit.provider, CollectorId: unit.collector, ServiceName: "Test Service",
		SubAccountId: unit.subAccount, RegionId: unit.region, ResourceTypes: []string{resourceType},
		Schema: p.schema(), Replacement: map[string]string{"T::Thing": "UniqueId"}, Started: unit.started.In(elsewhere()),
	})
	if err != nil {
		p.t.Fatalf("BeginUnit gave the error %v", err)
	}
	return staging
}

// unit plays one unit into a scan and returns the error of its end.
func (p *played) unit(scanId int64, unit *run) error {
	p.t.Helper()

	staging := p.begin(scanId, unit)
	for _, record := range unit.records {
		record.RegionId = unit.region
		if err := staging.Stage(p.t.Context(), record); err != nil {
			p.t.Fatalf("Stage gave the error %v", err)
		}
	}
	if unit.outcome == "" {
		unit.outcome = store.Complete
	}
	if unit.rules == nil {
		unit.rules = change.Apply
	}
	unit.ended = p.clock.next()
	end := store.End{Outcome: unit.outcome, Ended: unit.ended.In(elsewhere()), Error: unit.failure}
	if err := staging.Complete(p.t.Context(), end, unit.rules); err != nil {
		return fmt.Errorf("end the unit: %w", err)
	}
	return nil
}

// complete plays a unit that must end without an error.
func (p *played) complete(scanId int64, unit *run) {
	p.t.Helper()

	if err := p.unit(scanId, unit); err != nil {
		p.t.Fatalf("Complete gave the error %v", err)
	}
}

// period is a change with its period, as a test compares it.
type period struct {
	changeType change.Type
	resourceId string
	previous   string
	start      time.Time
	end        time.Time
}

func (p *played) periods(scanId int64) []period {
	p.t.Helper()

	logged, err := p.store.Changes(p.t.Context(), scanId)
	if err != nil {
		p.t.Fatalf("Changes gave the error %v", err)
	}
	periods := make([]period, 0, len(logged))
	for _, entry := range logged {
		periods = append(periods, period{entry.ChangeType, entry.ResourceId, entry.PreviousResourceId, entry.ChangePeriodStart, entry.ChangePeriodEnd})
	}
	return periods
}

func (p *played) wantPeriods(scanId int64, want ...period) {
	p.t.Helper()

	if got := p.periods(scanId); !slices.Equal(got, want) {
		p.t.Errorf("scan %d logged\n%v\nwant\n%v", scanId, got, want)
	}
}

func (p *played) current(serviceProvider, resourceId string) (store.Record, bool) {
	p.t.Helper()

	record, found, err := p.store.Current(p.t.Context(), serviceProvider, resourceId)
	if err != nil {
		p.t.Fatalf("Current gave the error %v", err)
	}
	return record, found
}

func withUniqueId(uniqueId string) func(*store.Record) {
	return func(record *store.Record) { record.UniqueId = uniqueId }
}

// checkOfWhatScansWrote covers point 4 of "Crash safety" under "Operations" in the
// design: the check finds no damage in a store that scans have written, with versions,
// changes and a deleted resource in it.
func checkOfWhatScansWrote(t *testing.T, p *played) {
	t.Helper()

	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/a", `{"Size":1}`), p.thing("thing/b", `{"Size":1}`)}})
	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/a", `{"Size":2}`)}})
	if _, found := p.current(provider, "thing/b"); found {
		t.Fatal("the resource that the second scan did not see still exists")
	}

	if err := p.store.Check(t.Context()); err != nil {
		t.Errorf("Check gave the error %v", err)
	}
}

// changePeriods covers the stable surface's change period: a change happened between
// the start of the unit run that last saw the earlier state and the end of the run
// that found the new one.
func changePeriods(t *testing.T, p *played) {
	t.Helper()

	var never time.Time
	first := run{records: []store.Record{p.thing("thing/a", `{"Size":1}`), p.thing("thing/b", `{"Size":1}`, withUniqueId("u-1"))}}
	one := p.scan()
	p.complete(one, &first)
	p.wantPeriods(one,
		period{change.Discovered, "thing/a", "", never, first.ended},
		period{change.Discovered, "thing/b", "", never, first.ended})

	// A unit that does not end Complete is no run in which a resource was seen absent.
	partial := run{outcome: store.Partial, records: []store.Record{p.thing("thing/a", `{"Size":1}`)}}
	two := p.scan()
	p.complete(two, &partial)
	p.wantPeriods(two)

	second := run{records: []store.Record{
		p.thing("thing/a", `{"Size":2}`), p.thing("thing/c", `{"Size":1}`), p.thing("thing/d", `{"Size":1}`, withUniqueId("u-1")),
	}}
	three := p.scan()
	p.complete(three, &second)
	p.wantPeriods(three,
		period{change.Modified, "thing/a", "", partial.started, second.ended},
		period{change.Created, "thing/c", "", first.started, second.ended},
		period{change.Renamed, "thing/d", "thing/b", first.started, second.ended})

	// A resource that is Created was absent in the unit's last complete run.
	third := run{records: []store.Record{
		p.thing("thing/a", `{"Size":2}`), p.thing("thing/d", `{"Size":1}`, withUniqueId("u-2")), p.thing("thing/e", `{"Size":1}`),
	}}
	four := p.scan()
	p.complete(four, &third)
	p.wantPeriods(four,
		period{change.Replaced, "thing/d", "", second.started, third.ended},
		period{change.Created, "thing/e", "", second.started, third.ended},
		period{change.Deleted, "thing/c", "", second.started, third.ended})
}

// providersWithOneResourceId covers two service providers whose resources have the
// same ResourceIds and unique IDs: a change, a rename and a comparison in one of them
// leave the other's resources alone.
func providersWithOneResourceId(t *testing.T, p *played) {
	t.Helper()

	size := func(got store.Record, found bool) string {
		if !found {
			return "not found"
		}
		return string(got.Properties)
	}
	others := func(c string) []store.Record {
		return []store.Record{p.thing("thing/c", c), p.thing("thing/p", `{"Size":5}`, withUniqueId("u-7")), p.thing("thing/y", `{"Size":50}`, withUniqueId("u-5"))}
	}
	one := p.scan()
	first := run{records: []store.Record{
		p.thing("thing/c", `{"Size":1}`), p.thing("thing/p", `{"Size":1}`, withUniqueId("u-7")), p.thing("thing/x", `{"Size":1}`, withUniqueId("u-5")),
	}}
	p.complete(one, &first)
	p.complete(one, &run{provider: "Other", records: others(`{"Size":9}`)})

	// Here one resource is modified and two are renamed, one of them to a ResourceId
	// that the other provider has.
	two := p.scan()
	otherSecond := run{provider: "Other", records: others(`{"Size":9}`)}
	p.complete(two, &otherSecond)
	second := run{records: []store.Record{
		p.thing("thing/c", `{"Size":2}`), p.thing("thing/r", `{"Size":1}`, withUniqueId("u-7")), p.thing("thing/y", `{"Size":1}`, withUniqueId("u-5")),
	}}
	p.complete(two, &second)
	p.wantPeriods(two,
		period{change.Modified, "thing/c", "", first.started, second.ended},
		period{change.Renamed, "thing/r", "thing/p", first.started, second.ended},
		period{change.Renamed, "thing/y", "thing/x", first.started, second.ended})

	// There one resource is modified.
	three := p.scan()
	otherThird := run{provider: "Other", records: others(`{"Size":10}`)}
	p.complete(three, &otherThird)
	p.wantPeriods(three, period{change.Modified, "thing/c", "", otherSecond.started, otherThird.ended})

	for _, resource := range []struct{ provider, resourceId, want string }{
		{provider, "thing/c", `{"Size":2}`},
		{provider, "thing/p", "not found"},
		{provider, "thing/y", `{"Size":1}`},
		{"Other", "thing/c", `{"Size":10}`},
		{"Other", "thing/p", `{"Size":5}`},
		{"Other", "thing/y", `{"Size":50}`},
	} {
		if got := size(p.current(resource.provider, resource.resourceId)); got != resource.want {
			t.Errorf("%s of the provider %s is %s, want %s", resource.resourceId, resource.provider, got, resource.want)
		}
	}
}

// changePeriodOfAMove covers a resource that one unit misses before another unit sends
// it under a new ResourceId: the one change keeps the period start of the resource's
// last sighting, and has the end of the run that found it again.
func changePeriodOfAMove(t *testing.T, p *played) {
	t.Helper()

	one := p.scan()
	p.complete(one, &run{region: "us-east-1", records: []store.Record{p.thing("east/thing", `{"Size":1}`, withUniqueId("u-1"))}})
	p.complete(one, &run{region: "us-west-2", records: []store.Record{p.thing("west/other", `{"Size":1}`)}})
	two := p.scan()
	east := run{region: "us-east-1", records: []store.Record{p.thing("east/thing", `{"Size":2}`, withUniqueId("u-1"))}}
	p.complete(two, &east)
	west := run{region: "us-west-2", records: []store.Record{p.thing("west/other", `{"Size":1}`)}}
	p.complete(two, &west)

	gone := run{region: "us-east-1"}
	arrived := run{region: "us-west-2", records: []store.Record{
		p.thing("west/other", `{"Size":2}`), p.thing("west/thing", `{"Size":3}`, withUniqueId("u-1")),
	}}
	three := p.scan()
	p.complete(three, &gone)
	p.wantPeriods(three, period{change.Deleted, "east/thing", "", east.started, gone.ended})
	p.complete(three, &arrived)
	p.wantPeriods(three,
		period{change.Modified, "west/other", "", west.started, arrived.ended},
		period{change.Moved, "west/thing", "east/thing", east.started, arrived.ended},
		period{change.Modified, "west/thing", "", east.started, arrived.ended})

	// The resource is compared with the last version it had under its old ResourceId.
	logged, err := p.store.Changes(t.Context(), three)
	if err != nil || len(logged) != 3 {
		t.Fatalf("Changes gave %d changes and the error %v, want 3 changes", len(logged), err)
	}
	want := []canon.Entry{{Path: "Properties.Size", Before: jsontext.Value("2"), After: jsontext.Value("3")}}
	if !reflect.DeepEqual(logged[2].Diff, want) {
		t.Errorf("the diff of the moved resource is %+v, want %+v", logged[2].Diff, want)
	}
}

// currentVersion covers a resource with more than one version: the store gives back the
// current one, with its own edges.
func currentVersion(t *testing.T, p *played) {
	t.Helper()

	to := func(target string) func(*store.Record) {
		return func(record *store.Record) {
			record.Relationships = []change.Edge{{PropertyPath: "Target", RelationshipType: "References", TargetResourceId: target}}
		}
	}
	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/a", `{"Size":1,"Target":"thing/b"}`, to("thing/b"))}})
	revised := p.thing("thing/a", `{"Size":2,"Target":"thing/c"}`, to("thing/c"))
	p.complete(p.scan(), &run{records: []store.Record{revised}})

	if got, found := p.current(provider, "thing/a"); !found || !reflect.DeepEqual(got, revised) {
		t.Errorf("the store gave back\n%+v\nwant the record as it last arrived\n%+v", got, revised)
	}
}

// unitsInFlight covers two units that hold records at once: what one has staged is not
// what the other sent.
func unitsInFlight(t *testing.T, p *played) {
	t.Helper()

	first := run{region: "us-east-1", records: []store.Record{p.thing("thing/a", `{"Size":1}`)}}
	p.complete(p.scan(), &first)

	// The unit of another Region holds a record with the ResourceId while this unit
	// ends without it.
	scanId := p.scan()
	west := run{region: "us-west-2"}
	inFlight := p.begin(scanId, &west)
	held := p.thing("thing/a", `{"Size":1}`, func(record *store.Record) {
		record.RegionId, record.Unread = "us-west-2", jsontext.Value(`[{"Code":"AccessDenied"}]`)
	})
	if err := inFlight.Stage(t.Context(), held); err != nil {
		t.Fatalf("Stage gave the error %v", err)
	}
	east := run{region: "us-east-1"}
	p.complete(scanId, &east)
	if runs, err := p.store.UnitRuns(t.Context(), scanId); err != nil || len(runs) != 1 || runs[0].UnreadCount != 0 {
		t.Errorf("UnitRuns gave %+v and the error %v, want one row with no unread call", runs, err)
	}
	ended := p.clock.next()
	if err := inFlight.Complete(t.Context(), store.End{Outcome: store.Complete, Ended: ended}, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
	p.wantPeriods(scanId,
		period{change.Deleted, "thing/a", "", first.started, east.ended},
		period{change.Discovered, "thing/a", "", time.Time{}, ended})
}

// stageWhileAUnitEnds covers a record that one unit stages while another unit's end is
// running and then fails: the record is not part of that end, so it stays.
func stageWhileAUnitEnds(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	beside := run{region: "us-west-2"}
	inFlight := p.begin(scanId, &beside)
	staged := make(chan error, 1)
	failing := func(ctx context.Context, inventory change.Inventory, unit change.Unit) error {
		go func() { staged <- inFlight.Stage(context.WithoutCancel(ctx), p.thing("thing/beside", `{}`)) }()
		if err := change.Apply(ctx, inventory, unit); err != nil {
			return fmt.Errorf("run the change rules: %w", err)
		}
		return errRules
	}
	const things = 300
	records := make([]store.Record, 0, things)
	for number := range things {
		records = append(records, p.thing(fmt.Sprintf("thing/%04d", number), `{}`))
	}
	if err := p.unit(scanId, &run{rules: failing, records: records}); !errors.Is(err, errRules) {
		t.Fatalf("Complete gave %v, want the error of the rules", err)
	}
	if err := <-staged; err != nil {
		t.Fatalf("Stage gave the error %v", err)
	}

	ended := p.clock.next()
	if err := inFlight.Complete(t.Context(), store.End{Outcome: store.Complete, Ended: ended}, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
	p.wantPeriods(scanId, period{change.Discovered, "thing/beside", "", time.Time{}, ended})
}

// resourceIdUsedAgain covers a ResourceId that has had more than one resource: only the
// newest of them can be the one that went or was renamed in this scan.
func resourceIdUsedAgain(t *testing.T, p *played) {
	t.Helper()

	east := func(records ...store.Record) *run { return &run{region: "us-east-1", records: records} }
	first := east(p.thing("thing/b", `{}`, withUniqueId("u-1")))
	p.complete(p.scan(), first)
	second := east(p.thing("thing/b", `{}`, withUniqueId("u-2")))
	p.complete(p.scan(), second)

	// The resource that went had the unique ID u-2. The one that had u-1 under the
	// same ResourceId went a scan ago, so the new resource with u-1 was not it.
	three := p.scan()
	gone := east()
	p.complete(three, gone)
	other := run{region: "us-west-2", records: []store.Record{p.thing("thing/y", `{}`, withUniqueId("u-1"))}}
	p.complete(three, &other)
	p.wantPeriods(three,
		period{change.Deleted, "thing/b", "", second.started, gone.ended},
		period{change.Discovered, "thing/y", "", time.Time{}, other.ended})

	again := east(p.thing("thing/b", `{}`, withUniqueId("u-9")))
	p.complete(p.scan(), again)
	five := p.scan()
	renamed := east(p.thing("thing/r", `{}`, withUniqueId("u-9")))
	p.complete(five, renamed)
	p.wantPeriods(five, period{change.Renamed, "thing/r", "thing/b", again.started, renamed.ended})
}

// secondTryInTheFirstScan covers a unit that is Complete twice in its first scan: a
// resource that only the second try sends is Discovered, because the unit was not
// Complete in an earlier scan.
func secondTryInTheFirstScan(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	first := run{records: []store.Record{p.thing("thing/a", `{}`)}}
	p.complete(scanId, &first)
	second := run{records: []store.Record{p.thing("thing/a", `{}`), p.thing("thing/b", `{}`)}}
	p.complete(scanId, &second)
	p.wantPeriods(scanId,
		period{change.Discovered, "thing/a", "", time.Time{}, first.ended},
		period{change.Discovered, "thing/b", "", time.Time{}, second.ended})
}

// allOrNothing covers a unit whose end fails: nothing of it is stored.
func allOrNothing(t *testing.T, p *played) {
	t.Helper()

	failing := func(ctx context.Context, inventory change.Inventory, unit change.Unit) error {
		if err := change.Apply(ctx, inventory, unit); err != nil {
			return fmt.Errorf("run the change rules: %w", err)
		}
		return errRules
	}
	scanId := p.scan()
	records := []store.Record{p.thing("thing/a", `{"Size":1}`)}
	if err := p.unit(scanId, &run{rules: failing, records: records}); !errors.Is(err, errRules) {
		t.Fatalf("Complete gave %v, want the error of the rules", err)
	}
	p.wantPeriods(scanId)
	if _, found := p.current(provider, "thing/a"); found {
		t.Error("the store holds a resource of the unit whose end failed, want none")
	}
	runs, err := p.store.UnitRuns(t.Context(), scanId)
	if err != nil || len(runs) != 0 {
		t.Errorf("UnitRuns gave %v and the error %v, want no outcome row", runs, err)
	}

	// The store takes the unit when it is tried again.
	again := run{records: records}
	p.complete(scanId, &again)
	p.wantPeriods(scanId, period{change.Discovered, "thing/a", "", time.Time{}, again.ended})
}

// callerGivesUp covers a unit whose context ends while the rules run: nothing of it is
// stored, a unit in flight beside it keeps its records, and the store goes on.
func callerGivesUp(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	beside := run{region: "us-west-2"}
	inFlight := p.begin(scanId, &beside)
	if err := inFlight.Stage(t.Context(), p.thing("thing/beside", `{"Size":1}`)); err != nil {
		t.Fatalf("Stage gave the error %v", err)
	}

	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	abandoned := p.begin(scanId, &run{})
	if err := abandoned.Stage(ctx, p.thing("thing/a", `{"Size":1}`)); err != nil {
		t.Fatalf("Stage gave the error %v", err)
	}
	rules := func(ctx context.Context, inventory change.Inventory, unit change.Unit) error {
		giveUp()
		return change.Apply(ctx, inventory, unit)
	}
	err := abandoned.Complete(ctx, store.End{Outcome: store.Complete, Ended: p.clock.next()}, rules)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Complete gave %v, want an error that is context.Canceled", err)
	}
	p.wantPeriods(scanId)

	ended := p.clock.next()
	if err := inFlight.Complete(t.Context(), store.End{Outcome: store.Complete, Ended: ended}, change.Apply); err != nil {
		t.Fatalf("Complete of the unit beside it gave the error %v", err)
	}
	p.wantPeriods(scanId, period{change.Discovered, "thing/beside", "", time.Time{}, ended})
}

// afterClose covers a store that was closed: each call gives store.ErrClosed, and a
// second Close gives no error.
func afterClose(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	staging := p.begin(scanId, &run{})
	if err := p.store.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	if err := p.store.Close(); err != nil {
		t.Errorf("a second Close gave the error %v", err)
	}

	if _, err := p.store.BeginScan(t.Context(), store.NewScan{Started: p.clock.next()}); !errors.Is(err, store.ErrClosed) {
		t.Errorf("BeginScan gave %v, want store.ErrClosed", err)
	}
	if err := p.store.Check(t.Context()); !errors.Is(err, store.ErrClosed) {
		t.Errorf("Check gave %v, want store.ErrClosed", err)
	}
	if _, _, err := p.store.ReadScan(t.Context(), scanId); !errors.Is(err, store.ErrClosed) {
		t.Errorf("ReadScan gave %v, want store.ErrClosed", err)
	}
	if _, err := p.store.ResumeScan(t.Context(), scanId, p.clock.next()); !errors.Is(err, store.ErrClosed) {
		t.Errorf("ResumeScan gave %v, want store.ErrClosed", err)
	}
	if err := p.store.EndScan(t.Context(), scanId, store.ScanEnded, p.clock.next()); !errors.Is(err, store.ErrClosed) {
		t.Errorf("EndScan gave %v, want store.ErrClosed", err)
	}
	if _, err := p.store.BeginUnit(t.Context(), store.Unit{ScanId: scanId}); !errors.Is(err, store.ErrClosed) {
		t.Errorf("BeginUnit gave %v, want store.ErrClosed", err)
	}
	if err := staging.Stage(t.Context(), p.thing("thing/a", `{}`)); !errors.Is(err, store.ErrClosed) {
		t.Errorf("Stage gave %v, want store.ErrClosed", err)
	}
	end := store.End{Outcome: store.Complete, Ended: p.clock.next()}
	if err := staging.Complete(t.Context(), end, change.Apply); !errors.Is(err, store.ErrClosed) {
		t.Errorf("Complete gave %v, want store.ErrClosed", err)
	}
	if _, err := p.store.Changes(t.Context(), scanId); !errors.Is(err, store.ErrClosed) {
		t.Errorf("Changes gave %v, want store.ErrClosed", err)
	}
	if _, err := p.store.UnitRuns(t.Context(), scanId); !errors.Is(err, store.ErrClosed) {
		t.Errorf("UnitRuns gave %v, want store.ErrClosed", err)
	}
	if _, _, err := p.store.Current(t.Context(), provider, "thing/a"); !errors.Is(err, store.ErrClosed) {
		t.Errorf("Current gave %v, want store.ErrClosed", err)
	}
}

// resourceIdOrder covers the order in which the rules get a unit's records: that of
// the ResourceIds, whatever order they were staged in.
func resourceIdOrder(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	unit := run{records: []store.Record{p.thing("thing/b", `{}`), p.thing("thing/c", `{}`), p.thing("thing/a", `{}`), p.thing("thing/B", `{}`)}}
	p.complete(scanId, &unit)
	var never time.Time
	p.wantPeriods(scanId,
		period{change.Discovered, "thing/B", "", never, unit.ended},
		period{change.Discovered, "thing/a", "", never, unit.ended},
		period{change.Discovered, "thing/b", "", never, unit.ended},
		period{change.Discovered, "thing/c", "", never, unit.ended})
}

// failedUnitDeletesNothing covers a unit that ends Failed after records arrived: what
// arrived is stored, nothing is read as gone, and the outcome row says how it ended.
func failedUnitDeletesNothing(t *testing.T, p *played) {
	t.Helper()

	first := run{records: []store.Record{p.thing("thing/a", `{"Size":1}`), p.thing("thing/b", `{"Size":1}`)}}
	p.complete(p.scan(), &first)

	unread := func(record *store.Record) {
		record.Unread = jsontext.Value(`[{"Code":"AccessDenied","Operation":"GetA"},{"Code":"AccessDenied","Operation":"GetB"}]`)
	}
	failed := run{outcome: store.Failed, failure: "the stream ended without the complete claim", records: []store.Record{p.thing("thing/a", `{"Size":2}`, unread)}}
	scanId := p.scan()
	p.complete(scanId, &failed)
	p.wantPeriods(scanId, period{change.Modified, "thing/a", "", first.started, failed.ended})
	if _, found := p.current(provider, "thing/b"); !found {
		t.Error("the resource that the failed unit did not send is gone, want it kept")
	}

	runs, err := p.store.UnitRuns(t.Context(), scanId)
	if err != nil {
		t.Fatalf("UnitRuns gave the error %v", err)
	}
	want := []store.UnitRun{{
		ServiceProviderName: provider, CollectorId: "t.thing", SubAccountId: "111122223333", Outcome: store.Failed, Attempts: 1,
		RecordCount: 1, UnreadCount: 2, Error: failed.failure, Started: failed.started, Ended: failed.ended,
	}}
	if !slices.Equal(runs, want) {
		t.Errorf("the outcome rows are\n%+v\nwant\n%+v", runs, want)
	}
}

// unitTriedAgain covers a unit that ends twice in one scan: it keeps one outcome row,
// with the second outcome and a count of the attempts. A complete run after a complete
// one takes the row too. A unit that fails twice shows no last attempt beside its
// outcome: the row is of that attempt already.
func unitTriedAgain(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	first := run{region: "us-east-1", outcome: store.Failed, failure: "Throttled", records: []store.Record{
		p.thing("thing/b", `{"Size":1}`, func(record *store.Record) { record.Unread = jsontext.Value(`[{"Code":"AccessDenied"}]`) }),
	}}
	second := run{region: "us-east-1", records: []store.Record{p.thing("thing/a", `{"Size":1}`)}}
	p.complete(scanId, &first)
	p.complete(scanId, &second)

	runs, err := p.store.UnitRuns(t.Context(), scanId)
	if err != nil {
		t.Fatalf("UnitRuns gave the error %v", err)
	}
	want := []store.UnitRun{{
		ServiceProviderName: provider, CollectorId: "t.thing", SubAccountId: "111122223333", RegionId: "us-east-1",
		Outcome: store.Complete, Attempts: 2, RecordCount: 1, Started: first.started, Ended: second.ended,
	}}
	if !slices.Equal(runs, want) {
		t.Errorf("the outcome rows are\n%+v\nwant\n%+v", runs, want)
	}

	third := run{region: "us-east-1", records: []store.Record{p.thing("thing/a", `{"Size":1}`), p.thing("thing/b", `{"Size":1}`)}}
	p.complete(scanId, &third)
	if runs, err = p.store.UnitRuns(t.Context(), scanId); err != nil {
		t.Fatalf("UnitRuns gave the error %v", err)
	}
	want[0].Attempts, want[0].RecordCount, want[0].Ended = 3, 2, third.ended
	if !slices.Equal(runs, want) {
		t.Errorf("after a second complete run the outcome rows are\n%+v\nwant\n%+v", runs, want)
	}

	failing := p.scan()
	once := run{region: "us-east-1", outcome: store.Failed, failure: "Throttled"}
	twice := run{region: "us-east-1", outcome: store.Failed, failure: "ServiceUnavailable"}
	p.complete(failing, &once)
	p.complete(failing, &twice)
	if runs, err = p.store.UnitRuns(t.Context(), failing); err != nil {
		t.Fatalf("UnitRuns gave the error %v", err)
	}
	want = []store.UnitRun{{
		ServiceProviderName: provider, CollectorId: "t.thing", SubAccountId: "111122223333", RegionId: "us-east-1",
		Outcome: store.Failed, Attempts: 2, Error: "ServiceUnavailable", Started: once.started, Ended: twice.ended,
	}}
	if !slices.Equal(runs, want) {
		t.Errorf("after two failed runs the outcome rows are\n%+v\nwant\n%+v", runs, want)
	}
}

// completeUnitStaysComplete covers "Retries" under "Operations" in the design, where
// a resume runs units of a scan again: a unit that was Complete in a scan, and ends
// otherwise when the scan runs it again, keeps the row of its complete run with one
// attempt more, and the row shows the outcome and the error of that last attempt
// beside it. A later scan still has that run as the unit's last complete one. A
// complete run after it takes the row, which then shows no last attempt.
func completeUnitStaysComplete(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	complete := run{records: []store.Record{p.thing("thing/a", `{"Size":1}`), p.thing("thing/b", `{"Size":1}`)}}
	p.complete(scanId, &complete)
	unread := func(record *store.Record) { record.Unread = jsontext.Value(`[{"Code":"AccessDenied"}]`) }
	p.complete(scanId, &run{outcome: store.Failed, failure: "Throttled"})
	p.complete(scanId, &run{
		outcome: store.Partial, failure: "the stream ended early", records: []store.Record{p.thing("thing/a", `{"Size":1}`, unread)},
	})

	runs, err := p.store.UnitRuns(t.Context(), scanId)
	if err != nil {
		t.Fatalf("UnitRuns gave the error %v", err)
	}
	want := []store.UnitRun{{
		ServiceProviderName: provider, CollectorId: "t.thing", SubAccountId: "111122223333",
		Outcome: store.Complete, Attempts: 3, RecordCount: 2, Started: complete.started, Ended: complete.ended,
		LastAttemptOutcome: store.Partial, LastAttemptError: "the stream ended early",
	}}
	if !slices.Equal(runs, want) {
		t.Errorf("the outcome rows are\n%+v\nwant\n%+v", runs, want)
	}

	again := run{records: []store.Record{p.thing("thing/a", `{"Size":1}`, unread), p.thing("thing/b", `{"Size":1}`)}}
	p.complete(scanId, &again)
	if runs, err = p.store.UnitRuns(t.Context(), scanId); err != nil {
		t.Fatalf("UnitRuns gave the error %v", err)
	}
	want[0].Attempts, want[0].UnreadCount, want[0].Ended = 4, 1, again.ended
	want[0].LastAttemptOutcome, want[0].LastAttemptError = "", ""
	if !slices.Equal(runs, want) {
		t.Errorf("after a complete run the outcome rows are\n%+v\nwant\n%+v", runs, want)
	}

	later := run{records: []store.Record{
		p.thing("thing/a", `{"Size":1}`, unread), p.thing("thing/b", `{"Size":1}`), p.thing("thing/c", `{"Size":1}`),
	}}
	next := p.scan()
	p.complete(next, &later)
	p.wantPeriods(next, period{change.Created, "thing/c", "", complete.started, later.ended})
}

// storedCopyIsRefreshed covers a record that arrives as its current version has it:
// the volatile members and the columns that are not content are overwritten in place,
// with no new version and no change.
func storedCopyIsRefreshed(t *testing.T, p *played) {
	t.Helper()

	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/a", `{"Seen":1,"Size":1}`)}})

	moved := p.thing("thing/a", `{"Seen":2,"Size":1}`, func(record *store.Record) {
		record.ResourceType, record.SubAccountId, record.RegionId = "T::Other", "444455556666", "us-east-1"
		record.ParentResourceId, record.UniqueId, record.CreatedTime = "thing/parent", "u-1", "2026-11-30T00:00:00Z"
		record.ManagedBy, record.OwnerAccountId, record.OwnerAccountName = "ServiceProvider", "444455556666", "shared"
	})
	scanId := p.scan()
	p.complete(scanId, &run{subAccount: "444455556666", region: "us-east-1", records: []store.Record{moved}})
	p.wantPeriods(scanId)
	got, found := p.current(provider, "thing/a")
	if !found || !reflect.DeepEqual(got, moved) {
		t.Errorf("the stored copy is\n%+v\nwant the record as it last arrived\n%+v", got, moved)
	}

	// A record with other content gives the row the same columns.
	revised := p.thing("thing/a", `{"Seen":3,"Size":2}`, func(record *store.Record) {
		record.ResourceType, record.SubAccountId, record.RegionId = "T::Third", "111122223333", "us-west-2"
		record.ParentResourceId, record.UniqueId, record.CreatedTime = "thing/other", "", "2026-11-29T00:00:00Z"
		record.ManagedBy, record.OwnerAccountId, record.OwnerAccountName = "OtherAccount", "123456789012", "other"
	})
	p.complete(p.scan(), &run{region: "us-west-2", records: []store.Record{revised}})
	if got, found = p.current(provider, "thing/a"); !found || !reflect.DeepEqual(got, revised) {
		t.Errorf("the stored copy is\n%+v\nwant the revised record\n%+v", got, revised)
	}
}

// providersLoseOneResourceId covers two service providers that each lose a resource
// with the same ResourceId and unique ID in one scan: the one that turns up again,
// under a new ResourceId, is joined to the row of its own provider.
func providersLoseOneResourceId(t *testing.T, p *played) {
	t.Helper()

	east := func(serviceProvider string, records ...store.Record) *run {
		return &run{provider: serviceProvider, region: "us-east-1", records: records}
	}
	one := p.scan()
	mine := east(provider, p.thing("thing/q", `{}`, withUniqueId("u-1")))
	p.complete(one, mine)
	theirs := east("Other", p.thing("thing/q", `{}`, withUniqueId("u-1")))
	p.complete(one, theirs)

	two := p.scan()
	p.complete(two, east(provider))
	theirsGone := east("Other")
	p.complete(two, theirsGone)
	found := run{region: "us-west-2", records: []store.Record{p.thing("thing/z", `{}`, withUniqueId("u-1"))}}
	p.complete(two, &found)
	p.wantPeriods(two,
		period{change.Deleted, "thing/q", "", theirs.started, theirsGone.ended},
		period{change.Moved, "thing/z", "thing/q", mine.started, found.ended})
}

// changePeriodAfterASecondTry covers a resource that only the first try of a unit saw:
// a later change of it has a period that starts with that try, and not with the later
// try that did not see it.
func changePeriodAfterASecondTry(t *testing.T, p *played) {
	t.Helper()

	one := p.scan()
	sawIt := run{outcome: store.Partial, records: []store.Record{p.thing("thing/a", `{"Size":1}`)}}
	p.complete(one, &sawIt)
	p.complete(one, &run{outcome: store.Failed, failure: "Throttled"})

	two := p.scan()
	edited := run{records: []store.Record{p.thing("thing/a", `{"Size":2}`)}}
	p.complete(two, &edited)
	p.wantPeriods(two, period{change.Modified, "thing/a", "", sawIt.started, edited.ended})
}

// twoGoneUnderOneResourceId covers two resources that went under one ResourceId in a
// scan, of which the first turns up under a new ResourceId: it is joined to its own
// row, so its change has the period of its own last sighting, and the changes of the
// second resource stay.
func twoGoneUnderOneResourceId(t *testing.T, p *played) {
	t.Helper()

	east := func(outcome store.Outcome, records ...store.Record) *run {
		return &run{region: "us-east-1", outcome: outcome, records: records}
	}
	first := east(store.Complete, p.thing("thing/b", `{}`, withUniqueId("u-1")))
	p.complete(p.scan(), first)

	two := p.scan()
	gone := east(store.Complete)
	p.complete(two, gone)
	other := east(store.Partial, p.thing("thing/b", `{}`, withUniqueId("u-9")))
	p.complete(two, other)
	goneAgain := east(store.Complete)
	p.complete(two, goneAgain)
	found := run{region: "us-west-2", records: []store.Record{p.thing("thing/y", `{}`, withUniqueId("u-1"))}}
	p.complete(two, &found)
	p.wantPeriods(two,
		period{change.Created, "thing/b", "", first.started, other.ended},
		period{change.Deleted, "thing/b", "", gone.started, goneAgain.ended},
		period{change.Moved, "thing/y", "thing/b", first.started, found.ended})
}

// resourceAnotherUnitSaw covers a resource that one unit saw last and another unit
// sends changed: the store does not keep which unit saw a resource, so the change
// period starts with the scan of the last sighting, which is not later than it. That
// holds where the unit that sends it ran in that scan after the sighting, and where it
// did not run in it.
func resourceAnotherUnitSaw(t *testing.T, p *played) {
	t.Helper()

	in := func(region, properties string) *run {
		return &run{region: region, records: []store.Record{p.thing("thing/a", properties)}}
	}
	one, oneStarted := p.scanAt()
	p.complete(one, in("us-east-1", `{"Size":1}`))
	p.complete(one, &run{region: "us-west-2"})

	two, twoStarted := p.scanAt()
	west := in("us-west-2", `{"Size":2}`)
	p.complete(two, west)
	p.wantPeriods(two, period{change.Modified, "thing/a", "", oneStarted, west.ended})

	three, threeStarted := p.scanAt()
	south := in("sa-east-1", `{"Size":3}`)
	p.complete(three, south)
	p.wantPeriods(three, period{change.Modified, "thing/a", "", twoStarted, south.ended})

	// A unit of another Sub Account, and a record that names another type than its
	// unit, each leave a row outside the scope and types of the unit of sa-east-1, so
	// that unit does not count as the one that saw the resource. The unit of another
	// Sub Account is another unit than the one that saw the resource last, so its
	// change starts with that unit's scan. The unit of sa-east-1 runs after it in the
	// same scan and lists nothing: the row is not in its scope any more, so it logs no
	// deletion, and its start in that scan is not where the next change starts.
	for _, outside := range []struct {
		subAccount string
		record     func(*store.Record)
		since      func() time.Time
	}{
		{"444455556666", func(record *store.Record) { record.SubAccountId = "444455556666" }, func() time.Time { return threeStarted }},
		{"", func(record *store.Record) { record.ResourceType = "T::Else" }, func() time.Time { return south.started }},
	} {
		four, fourStarted := p.scanAt()
		odd := run{subAccount: outside.subAccount, region: "sa-east-1", records: []store.Record{p.thing("thing/a", `{"Size":4}`, outside.record)}}
		p.complete(four, &odd)
		if outside.subAccount != "" {
			p.complete(four, &run{region: "sa-east-1"})
		}
		p.wantPeriods(four, period{change.Modified, "thing/a", "", outside.since(), odd.ended})

		five := p.scan()
		south = in("sa-east-1", `{"Size":3}`)
		p.complete(five, south)
		p.wantPeriods(five, period{change.Modified, "thing/a", "", fourStarted, south.ended})
	}
}

// storedFormVectors covers the golden vectors of the stored form: the store gives the
// properties of a version back byte for byte, with every digit of a large number and
// every character as it was, and a second scan of the same text logs nothing. A third
// scan empties each resource, and the store gives back each diff as the rules made it.
func storedFormVectors(t *testing.T, p *played) {
	t.Helper()

	vectors := canontest.StoredVectors()
	records := make([]store.Record, 0, len(vectors))
	for number, vector := range vectors {
		records = append(records, p.thing(fmt.Sprintf("thing/%02d", number), vector.Stored))
	}
	p.complete(p.scan(), &run{records: records})
	for number, vector := range vectors {
		got, found := p.current(provider, records[number].ResourceId)
		if !found || string(got.Properties) != vector.Stored {
			t.Errorf("%s: the store gives back\n     %s\nwant %s", vector.Name, got.Properties, vector.Stored)
		}
	}

	again := p.scan()
	p.complete(again, &run{records: records})
	p.wantPeriods(again)

	emptied := p.scan()
	for number := range records {
		records[number] = p.thing(records[number].ResourceId, `{}`)
	}
	p.complete(emptied, &run{records: records})
	p.wantVectorDiffs(emptied, vectors, records)
}

// wantVectorDiffs fails the test unless a scan logged, for each vector's resource, the
// diff from the vector's stored form to no properties, with each value byte for byte.
// So a store that writes a diff's values as numbers of its own fails here.
func (p *played) wantVectorDiffs(scanId int64, vectors []canontest.Vector, records []store.Record) {
	p.t.Helper()

	logged, err := p.store.Changes(p.t.Context(), scanId)
	if err != nil {
		p.t.Fatalf("Changes gave the error %v", err)
	}
	diffs := map[string][]canon.Entry{}
	for _, entry := range logged {
		diffs[entry.ResourceId] = append(diffs[entry.ResourceId], entry.Diff...)
	}
	schema := p.schema()
	empty := canontest.HashForm(p.t, json.RawMessage(`{}`), schema.Volatile, schema.Ordered)
	for number, vector := range vectors {
		before := canontest.HashForm(p.t, json.RawMessage(vector.Stored), schema.Volatile, schema.Ordered)
		want, err := canon.Diff(before, empty, canontest.InDocument(schema.Ordered))
		if err != nil {
			p.t.Fatalf("%s: Diff gave the error %v", vector.Name, err)
		}
		if len(want) == 0 {
			p.t.Fatalf("%s: the vector has no member, so its diff tests nothing", vector.Name)
		}
		same := func(a, b canon.Entry) bool {
			return a.Path == b.Path && string(a.Before) == string(b.Before) && string(a.After) == string(b.After)
		}
		if got := diffs[records[number].ResourceId]; !slices.EqualFunc(got, want, same) {
			p.t.Errorf("%s: the store gives back the diff\n%v\nwant\n%v", vector.Name, got, want)
		}
	}
}

// collectorsAreApart covers two collectors in one scope: each has its own earlier runs,
// so a collector that was never Complete discovers, and a change period starts with a
// run of the collector that logs the change.
func collectorsAreApart(t *testing.T, p *played) {
	t.Helper()

	other := func(resourceId, properties string) store.Record {
		return p.thing(resourceId, properties, func(record *store.Record) { record.ResourceType = "T::Other" })
	}
	things := []store.Record{p.thing("thing/a", `{"Size":1}`)}
	p.complete(p.scan(), &run{records: things})

	two := p.scan()
	p.complete(two, &run{records: things})
	first := run{collector: "u.other", records: []store.Record{other("other/a", `{"Size":1}`)}}
	p.complete(two, &first)
	p.wantPeriods(two, period{change.Discovered, "other/a", "", time.Time{}, first.ended})

	three := p.scan()
	second := run{collector: "u.other", records: []store.Record{other("other/a", `{"Size":2}`)}}
	p.complete(three, &second)
	p.wantPeriods(three, period{change.Modified, "other/a", "", first.started, second.ended})

	// The outcome rows of a scan are in the order in which its units first ended.
	p.complete(three, &run{records: things})
	runs, err := p.store.UnitRuns(t.Context(), three)
	if err != nil {
		t.Fatalf("UnitRuns gave the error %v", err)
	}
	collectors := make([]string, 0, len(runs))
	for _, unit := range runs {
		collectors = append(collectors, unit.CollectorId)
	}
	if want := []string{"u.other", "t.thing"}; !slices.Equal(collectors, want) {
		t.Errorf("the outcome rows are of the collectors %q, want %q", collectors, want)
	}
}

// readBackAsStaged covers every part of a record: the store gives back what was
// staged, with an edge that the record held twice written once.
func readBackAsStaged(t *testing.T, p *played) {
	t.Helper()

	edge := change.Edge{PropertyPath: "Target", RelationshipType: "References", TargetResourceId: "thing/b"}
	other := change.Edge{PropertyPath: "Other[*]", RelationshipType: "References", TargetResourceId: "thing/c"}
	staged := p.thing("thing/a", `{"Big":1e400,"Other":["thing/c"],"Target":"thing/b","Text":"<&> é"}`, func(record *store.Record) {
		record.RegionId, record.ParentResourceId, record.UniqueId = "", "thing/parent", "u-1"
		record.CreatedTime, record.ResourceName, record.AvailabilityZone = "2026-11-30T00:00:00Z", "a <thing>", "z1"
		record.Tags = map[string]string{"env": "dev", "a&b": "<c>"}
		record.Relationships = []change.Edge{other, edge, edge}
		record.Unread = jsontext.Value(`[{"Code":"AccessDenied","Operation":"GetThing"}]`)
		record.ManagedBy, record.OwnerAccountId, record.OwnerAccountName = "OtherAccount", "444455556666", "shared"
	})
	p.complete(p.scan(), &run{records: []store.Record{staged}})

	want := staged
	want.Relationships = []change.Edge{other, edge}
	got, found := p.current(provider, "thing/a")
	if !found || !reflect.DeepEqual(got, want) {
		t.Errorf("the store gave back\n%+v\nwant\n%+v", got, want)
	}
}

// stagedTwice covers a ResourceId that a unit sends twice: the later record takes the
// place of the earlier one, and both count as records of the unit.
func stagedTwice(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	twice := run{records: []store.Record{p.thing("thing/a", `{"Size":1}`), p.thing("thing/a", `{"Size":2}`)}}
	p.complete(scanId, &twice)
	p.wantPeriods(scanId, period{change.Discovered, "thing/a", "", time.Time{}, twice.ended})
	if got, _ := p.current(provider, "thing/a"); string(got.Properties) != `{"Size":2}` {
		t.Errorf("the stored properties are %s, want those of the record staged last", got.Properties)
	}
	runs, err := p.store.UnitRuns(t.Context(), scanId)
	if err != nil || len(runs) != 1 || runs[0].RecordCount != 2 {
		t.Errorf("UnitRuns gave %+v and the error %v, want one row with 2 records", runs, err)
	}
}

// endedStaging covers a staging after its unit has ended, by Discard and by Complete:
// it takes nothing more, and a discarded unit stored nothing.
func endedStaging(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	record := p.thing("thing/a", `{"Size":1}`)
	end := store.End{Outcome: store.Complete, Ended: p.clock.next()}

	discarded := p.begin(scanId, &run{})
	if err := discarded.Stage(t.Context(), record); err != nil {
		t.Fatalf("Stage gave the error %v", err)
	}
	if err := discarded.Discard(t.Context()); err != nil {
		t.Fatalf("Discard gave the error %v", err)
	}
	completed := p.begin(scanId, &run{})
	if err := completed.Complete(t.Context(), end, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
	p.wantPeriods(scanId)

	for name, staging := range map[string]store.Staging{"discarded": discarded, "completed": completed} {
		if err := staging.Stage(t.Context(), record); !errors.Is(err, store.ErrEnded) {
			t.Errorf("Stage on a %s staging gave %v, want store.ErrEnded", name, err)
		}
		if err := staging.Complete(t.Context(), end, change.Apply); !errors.Is(err, store.ErrEnded) {
			t.Errorf("Complete on a %s staging gave %v, want store.ErrEnded", name, err)
		}
		if err := staging.Discard(t.Context()); !errors.Is(err, store.ErrEnded) {
			t.Errorf("Discard on a %s staging gave %v, want store.ErrEnded", name, err)
		}
	}
}

// otherSubAccount covers "Scan locks" in the design's section "Data model": a record
// whose Sub Account is not its unit's is refused when staged, and the unit stores
// nothing of it.
func otherSubAccount(t *testing.T, p *played) {
	t.Helper()

	staging := p.begin(p.scan(), &run{})
	for name, subAccount := range map[string]string{"another Sub Account": "444455556666", "no Sub Account": ""} {
		record := p.thing("thing/elsewhere", `{"Size":1}`, func(record *store.Record) { record.SubAccountId = subAccount })
		if err := staging.Stage(t.Context(), record); !errors.Is(err, store.ErrOtherSubAccount) {
			t.Errorf("Stage of a record of %s gave %v, want store.ErrOtherSubAccount", name, err)
		}
	}
	end := store.End{Outcome: store.Complete, Ended: p.clock.next().In(elsewhere())}
	if err := staging.Complete(t.Context(), end, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
	if got, found := p.current(provider, "thing/elsewhere"); found {
		t.Errorf("the unit stored the record that Stage refused: %+v", got)
	}
}

// noResourceId covers a record with an empty ResourceId: it is refused when staged.
func noResourceId(t *testing.T, p *played) {
	t.Helper()

	staging := p.begin(p.scan(), &run{})
	if err := staging.Stage(t.Context(), p.thing("", `{"Size":1}`)); !errors.Is(err, store.ErrNoResourceId) {
		t.Errorf("Stage gave %v, want store.ErrNoResourceId", err)
	}
	if err := staging.Discard(t.Context()); err != nil {
		t.Errorf("Discard gave the error %v", err)
	}
}

// providersAreApart covers one ResourceId under two service providers: each provider's
// units see and change only its own resources.
func providersAreApart(t *testing.T, p *played) {
	t.Helper()

	child := func(record *store.Record) { record.ParentResourceId = "thing/p" }
	mine := []store.Record{p.thing("thing/a", `{"Size":1}`), p.thing("thing/c", `{"Size":1}`, child), p.thing("thing/p", `{"Size":1}`, withUniqueId("u-7"))}
	one := p.scan()
	first := run{records: mine}
	p.complete(one, &first)
	otherFirst := run{provider: "Other", records: []store.Record{p.thing("thing/a", `{"Size":5}`, withUniqueId("u-1")), p.thing("thing/p", `{"Size":5}`, withUniqueId("u-2"))}}
	p.complete(one, &otherFirst)

	// With the other provider, the resource thing/a goes and thing/p is replaced. Here
	// the resource thing/a stays, the child of thing/p is not replaced, and a new
	// resource with the unique ID of the one that went there was not it.
	two := p.scan()
	other := run{provider: "Other", records: []store.Record{p.thing("thing/p", `{"Size":5}`, withUniqueId("u-3"))}}
	p.complete(two, &other)
	second := run{records: append(slices.Clone(mine), p.thing("thing/z", `{"Size":5}`, withUniqueId("u-1")))}
	p.complete(two, &second)

	p.wantPeriods(two,
		period{change.Replaced, "thing/p", "", otherFirst.started, other.ended},
		period{change.Deleted, "thing/a", "", otherFirst.started, other.ended},
		period{change.Created, "thing/z", "", first.started, second.ended})
	if got, found := p.current(provider, "thing/a"); !found || string(got.Properties) != `{"Size":1}` {
		t.Errorf("this provider's resource is %s (found: %t), want it as it was", got.Properties, found)
	}
	if _, found := p.current("Other", "thing/a"); found {
		t.Error("the other provider's resource is still there, want it gone")
	}
}

// absentParts covers a record with no tags, no edges, no unread calls and no
// properties: the store gives back an empty object for the properties, and nothing for
// the others.
func absentParts(t *testing.T, p *played) {
	t.Helper()

	bare := p.thing("thing/a", ``, func(record *store.Record) {
		record.Tags, record.Relationships, record.Unread = map[string]string{}, []change.Edge{}, jsontext.Value(`[]`)
	})
	p.complete(p.scan(), &run{records: []store.Record{bare}})

	want := bare
	want.Tags, want.Relationships, want.Unread, want.Properties = nil, nil, nil, jsontext.Value(`{}`)
	got, found := p.current(provider, "thing/a")
	if !found || !reflect.DeepEqual(got, want) {
		t.Errorf("the store gave back\n%+v\nwant\n%+v", got, want)
	}
}

// largeUnit covers a unit with more records than a backend may hand the rules from
// one read: each record arrives once, and each resource that is gone is missed once.
func largeUnit(t *testing.T, p *played) {
	t.Helper()

	const things = 1201
	records := make([]store.Record, 0, things)
	for number := range things {
		records = append(records, p.thing(fmt.Sprintf("thing/%04d", number), `{"Size":1}`))
	}
	for _, scan := range []struct {
		records []store.Record
		changes int
		logged  change.Type
	}{
		{records, things, change.Discovered},
		{records, 0, ""},
		{nil, things, change.Deleted},
	} {
		scanId := p.scan()
		p.complete(scanId, &run{records: scan.records})
		logged := p.periods(scanId)
		different := slices.IndexFunc(logged, func(entry period) bool { return entry.changeType != scan.logged })
		if len(logged) != scan.changes || different >= 0 {
			t.Errorf("scan %d logged %d changes, the first of another type at %d, want %d changes of the type %q",
				scanId, len(logged), different, scan.changes, scan.logged)
		}
	}
}
