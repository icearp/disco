package engine_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/engine"
	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/plugin"
)

// entry returns a catalog entry of a level that runs after the named entries, which are
// all its parents. Its API
// namespace is the part of its name before the dot, its service is that after "The
// service ", and its one resource type is its name after "T::".
func entry(id string, level plugin.Level, runsAfter ...string) plugin.Collector {
	namespace, _, _ := strings.Cut(id, ".")
	return plugin.Collector{
		CollectorId: id, ApiService: namespace, ServiceName: "The service " + namespace,
		ResourceTypes: []string{"T::" + id}, Level: level, RunsAfter: runsAfter, Parents: runsAfter,
	}
}

// named returns each unit as "collector SubAccount Region".
func named(units []engine.Unit) []string {
	names := make([]string, 0, len(units))
	for _, unit := range units {
		names = append(names, unit.Collector.CollectorId+" "+unit.SubAccountId+" "+unit.RegionId)
	}
	return names
}

// TestAPlanHasAUnitForEachCollectorAndPlace covers "Scan units" under "Scan and change
// semantics" in the design: a unit is one collector in one scope, a collector that
// runs once in a Sub Account has one unit there, and one that runs in each Region has
// one for each Region of the place.
func TestAPlanHasAUnitForEachCollectorAndPlace(t *testing.T) {
	t.Parallel()

	provider := plugin.Descriptor{Key: "test", ServiceProviderName: "Test", Collectors: []plugin.Collector{
		entry("iam.role", plugin.PerSubAccount), entry("ec2.instance", plugin.PerRegion),
	}}
	places := []engine.Place{
		{PartitionId: "p", SubAccountId: "111122223333", Regions: []string{"r-1", "r-2"}},
		{PartitionId: "q", SubAccountId: "444455556666"},
	}

	units, err := engine.Plan(7, provider, places, engine.Only{})
	if err != nil {
		t.Fatalf("Plan gave the error %v", err)
	}
	want := []string{
		"iam.role 111122223333 ", "ec2.instance 111122223333 r-1", "ec2.instance 111122223333 r-2",
		"iam.role 444455556666 ",
	}
	if got := named(units); !slices.Equal(got, want) {
		t.Fatalf("the plan has the units\n%q\nwant\n%q", got, want)
	}
	first := units[1]
	if first.ScanId != 7 || first.ServiceProviderName != "Test" || first.PartitionId != "p" || first.Collector.ApiService != "ec2" {
		t.Errorf("the unit is %+v, want it to carry the scan, the provider's name, the partition and the catalog entry", first)
	}
}

// TestAUnitComesAfterTheUnitsItWaitsFor covers part 6 of "Provider plugin code
// structure" in the design, "Order and cycles": the core orders the units, whatever
// the catalog's order, and a child of a child comes last.
func TestAUnitComesAfterTheUnitsItWaitsFor(t *testing.T) {
	t.Parallel()

	provider := plugin.Descriptor{Collectors: []plugin.Collector{
		entry("s3.object", plugin.PerRegion, "s3.bucket"), entry("s3.version", plugin.PerRegion, "s3.object"),
		entry("s3.bucket", plugin.PerRegion), entry("sqs.queue", plugin.PerRegion),
	}}
	places := []engine.Place{{SubAccountId: "111122223333", Regions: []string{"r-1", "r-2"}}}

	units, err := engine.Plan(1, provider, places, engine.Only{})
	if err != nil {
		t.Fatalf("Plan gave the error %v", err)
	}
	got := named(units)
	for _, region := range []string{"r-1", "r-2"} {
		bucket := slices.Index(got, "s3.bucket 111122223333 "+region)
		object := slices.Index(got, "s3.object 111122223333 "+region)
		version := slices.Index(got, "s3.version 111122223333 "+region)
		if bucket < 0 || bucket >= object || object >= version {
			t.Errorf("in %s the units come in the order %q, want the bucket, then the object, then the version", region, got)
		}
	}
	if len(got) != 8 {
		t.Errorf("the plan has %d units, want 8: four collectors in two Regions", len(got))
	}
}

// TestACatalogThatCannotBePlanned covers part 6 of "Provider plugin code structure" in
// the design, "the core refuses a catalog that has one", for a cycle, and what "What
// the engine leaves open" adds: the other entries that the core cannot order.
func TestACatalogThatCannotBePlanned(t *testing.T) {
	t.Parallel()

	orphan := entry("a.b", plugin.PerRegion)
	orphan.Parents = []string{"a.a"}
	quotas, others := entry("a.a", plugin.PerRegion), entry("a.b", plugin.PerRegion)
	quotas.ResourceTypes, others.ResourceTypes = nil, nil
	catalogs := map[string][]plugin.Collector{
		"TwoOfQuotasOfOneLevel":       {quotas, others},
		"AParentThatIsNotInRunsAfter": {entry("a.a", plugin.PerRegion), orphan},
		"NoEntry":                     {},
		"ACycle":                      {entry("a.a", plugin.PerRegion, "a.c"), entry("a.b", plugin.PerRegion, "a.a"), entry("a.c", plugin.PerRegion, "a.b")},
		"AnEntryThatRunsAfterItself":  {entry("a.a", plugin.PerRegion, "a.a")},
		"NoCollectorId":               {entry("", plugin.PerRegion)},
		"OneCollectorIdTwice":         {entry("a.a", plugin.PerRegion), entry("a.a", plugin.PerRegion)},
		"AnUnknownLevel":              {entry("a.a", "PerPlanet")},
		"NoLevel":                     {entry("a.a", "")},
		"RunsAfterNoEntry":            {entry("a.a", plugin.PerRegion, "a.b")},
		"RunsAfterAnotherLevel":       {entry("a.a", plugin.PerRegion, "a.b"), entry("a.b", plugin.PerSubAccount)},
	}
	ofAccount := quotas
	ofAccount.CollectorId, ofAccount.Level = "a.c", plugin.PerSubAccount
	places := []engine.Place{{SubAccountId: "111122223333", Regions: []string{"r-1"}}}
	if units, err := engine.Plan(1, plugin.Descriptor{Key: "test", Collectors: []plugin.Collector{quotas, ofAccount}}, places, engine.Only{}); err != nil || len(units) != 2 {
		t.Errorf("Plan gave %d units and the error %v for quotas of both Levels, want two units", len(units), err)
	}
	for name, catalog := range catalogs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			units, err := engine.Plan(1, plugin.Descriptor{Key: "test", Collectors: catalog}, places, engine.Only{})
			if !errors.Is(err, engine.ErrBadCatalog) || units != nil {
				t.Errorf("Plan gave %d units and the error %v, want none and engine.ErrBadCatalog", len(units), err)
			}
		})
	}
}

// TestANarrowedScan covers "CLI surface" in the design, the flags `--service` and
// `--resource-type` of `scan start` and "Services answer to two names", and part 6 of
// "Provider plugin code structure": "When a user scans only a child type, the core adds
// its parents."
func TestANarrowedScan(t *testing.T) {
	t.Parallel()

	provider := plugin.Descriptor{Collectors: []plugin.Collector{
		entry("s3.bucket", plugin.PerRegion), entry("s3.object", plugin.PerRegion, "s3.bucket"),
		entry("s3.version", plugin.PerRegion, "s3.object"), entry("sqs.queue", plugin.PerRegion),
		entry("iam.role", plugin.PerSubAccount), entry("kms.key", plugin.PerRegion),
		entry("sns.topic", plugin.PerRegion, "kms.key"),
	}}
	places := []engine.Place{{SubAccountId: "111122223333", Regions: []string{"r-1"}}}
	cases := []struct {
		name string
		only engine.Only
		want []string
	}{
		{"OneService", engine.Only{Services: []string{"sqs"}}, []string{"sqs.queue"}},
		{"AServiceByItsName", engine.Only{Services: []string{"The service sqs"}}, []string{"sqs.queue"}},
		{"AServiceThatRunsAfterAnother", engine.Only{Services: []string{"sns"}}, []string{"kms.key", "sns.topic"}},
		{"TwoServices", engine.Only{Services: []string{"sqs", "iam"}}, []string{"sqs.queue", "iam.role"}},
		{"AChildType", engine.Only{ResourceTypes: []string{"T::s3.object"}}, []string{"s3.bucket", "s3.object"}},
		{"AChildOfAChild", engine.Only{ResourceTypes: []string{"T::s3.version"}}, []string{"s3.bucket", "s3.object", "s3.version"}},
		{"TwoServicesAndTwoTypes", engine.Only{Services: []string{"s3", "sqs"}, ResourceTypes: []string{"T::s3.bucket", "T::sqs.queue"}}, []string{"s3.bucket", "sqs.queue"}},
		{"AServiceWithNoneOfTheTypes", engine.Only{Services: []string{"s3", "sqs"}, ResourceTypes: []string{"T::s3.bucket"}}, nil},
		{"ATypeOfNoneOfTheServices", engine.Only{Services: []string{"s3"}, ResourceTypes: []string{"T::s3.bucket", "T::iam.role"}}, nil},
		{"AnUnknownService", engine.Only{Services: []string{"sqs", "nope"}}, nil},
		{"AnUnknownType", engine.Only{ResourceTypes: []string{"T::nope"}}, nil},
		{"AKnownTypeAndAnUnknownOne", engine.Only{ResourceTypes: []string{"T::sqs.queue", "T::nope"}}, nil},
		{"AServiceAndATypeThatNoCollectorHasBoth", engine.Only{Services: []string{"sqs"}, ResourceTypes: []string{"T::iam.role"}}, nil},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			units, err := engine.Plan(1, provider, places, one.only)
			if one.want == nil {
				if !errors.Is(err, engine.ErrNotInScope) || units != nil {
					t.Errorf("Plan gave %d units and the error %v, want none and engine.ErrNotInScope", len(units), err)
				}
				return
			}
			var got []string
			for _, unit := range units {
				got = append(got, unit.Collector.CollectorId)
			}
			if err != nil || !slices.Equal(got, one.want) {
				t.Errorf("Plan gave the collectors %q and the error %v, want %q", got, err, one.want)
			}
		})
	}
}

// elsewhere is a session of the fake provider with more scope, and with calls that
// fail.
type elsewhere struct {
	plugin.Session

	// fails names the call that fails: Partitions, SubAccounts or Regions.
	fails string
}

func (e elsewhere) Partitions(ctx context.Context) ([]plugin.Partition, error) {
	if e.fails == "Partitions" {
		return nil, plugin.ErrAccessDenied
	}
	return e.Session.Partitions(ctx)
}

func (e elsewhere) SubAccounts(ctx context.Context, partition plugin.Partition) ([]plugin.SubAccount, error) {
	if e.fails == "SubAccounts" {
		return nil, plugin.ErrAccessDenied
	}
	subAccounts, err := e.Session.SubAccounts(ctx, partition)
	return append(subAccounts, plugin.SubAccount{SubAccountId: "444455556666", PartitionId: partition.PartitionId}), err
}

func (e elsewhere) Regions(ctx context.Context, subAccount plugin.SubAccount) ([]plugin.Region, error) {
	if e.fails == "Regions" {
		return nil, plugin.ErrAccessDenied
	}
	if subAccount.SubAccountId == "444455556666" {
		return []plugin.Region{{RegionId: "other-region-1"}, {RegionId: "other-region-2"}}, nil
	}
	return e.Session.Regions(ctx, subAccount)
}

// opened returns a session of the fake provider, in-process.
func opened(t *testing.T) plugin.Session {
	t.Helper()

	provider, served := plugin.InProcess(fakeprovider.New())
	t.Cleanup(func() {
		if err := served.Close(); err != nil {
			t.Errorf("the in-process transport closed with the error %v", err)
		}
	})
	session, err := provider.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	return session
}

// TestDiscover covers "Scan units" under "Scan and change semantics" in the design,
// "the discovered scope", and the flags `--sub-account` and `--region` of `scan start`
// under "CLI surface": the places of a scan are what the provider returns, narrowed,
// and a name that the provider did not return is an error and no empty scan.
func TestDiscover(t *testing.T) {
	t.Parallel()

	fake := engine.Place{PartitionId: "fake", SubAccountId: fakeprovider.SubAccountId, Regions: []string{fakeprovider.RegionId}}
	other := engine.Place{PartitionId: "fake", SubAccountId: "444455556666", Regions: []string{"other-region-1", "other-region-2"}}
	cases := []struct {
		name string
		only engine.Only
		want []engine.Place
	}{
		{"Everything", engine.Only{}, []engine.Place{fake, other}},
		{"OneSubAccount", engine.Only{SubAccounts: []string{"444455556666"}}, []engine.Place{other}},
		{"TwoSubAccounts", engine.Only{SubAccounts: []string{"444455556666", fakeprovider.SubAccountId}}, []engine.Place{fake, other}},
		{"TwoRegions", engine.Only{Regions: []string{"other-region-2", fakeprovider.RegionId}}, []engine.Place{
			fake, {PartitionId: "fake", SubAccountId: "444455556666", Regions: []string{"other-region-2"}},
		}},
		{"OneRegion", engine.Only{Regions: []string{"other-region-2"}}, []engine.Place{
			{PartitionId: "fake", SubAccountId: fakeprovider.SubAccountId},
			{PartitionId: "fake", SubAccountId: "444455556666", Regions: []string{"other-region-2"}},
		}},
		{"AnUnknownSubAccount", engine.Only{SubAccounts: []string{"000000000000"}}, nil},
		{"AnUnknownRegion", engine.Only{Regions: []string{"other-region-2", "nowhere"}}, nil},
		{"ARegionOfASubAccountThatIsLeftOut", engine.Only{SubAccounts: []string{fakeprovider.SubAccountId}, Regions: []string{"other-region-1"}}, nil},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			places, err := engine.Discover(t.Context(), elsewhere{Session: opened(t)}, one.only)
			if one.want == nil {
				if !errors.Is(err, engine.ErrNotInScope) || places != nil {
					t.Errorf("Discover gave %+v and the error %v, want no place and engine.ErrNotInScope", places, err)
				}
				return
			}
			if err != nil || !slices.EqualFunc(places, one.want, func(a, b engine.Place) bool {
				return a.PartitionId == b.PartitionId && a.SubAccountId == b.SubAccountId && slices.Equal(a.Regions, b.Regions)
			}) {
				t.Errorf("Discover gave %+v and the error %v, want %+v", places, err, one.want)
			}
		})
	}
	for _, call := range []string{"Partitions", "SubAccounts", "Regions"} {
		t.Run("AFailing"+call, func(t *testing.T) {
			t.Parallel()

			places, err := engine.Discover(t.Context(), elsewhere{Session: opened(t), fails: call}, engine.Only{})
			if !errors.Is(err, plugin.ErrAccessDenied) || places != nil {
				t.Errorf("Discover gave %+v and the error %v, want no place and the provider's error", places, err)
			}
		})
	}
}

// odd is a session of the fake provider that returns a scope of its own.
type odd struct {
	plugin.Session

	// partitions are the partitions it returns, or nil for the fake provider's.
	partitions  []plugin.Partition
	subAccounts []plugin.SubAccount
	regions     []plugin.Region
}

func (o odd) Partitions(ctx context.Context) ([]plugin.Partition, error) {
	if o.partitions == nil {
		return o.Session.Partitions(ctx)
	}
	return o.partitions, nil
}

func (o odd) SubAccounts(context.Context, plugin.Partition) ([]plugin.SubAccount, error) {
	return o.subAccounts, nil
}

func (o odd) Regions(context.Context, plugin.SubAccount) ([]plugin.Region, error) {
	return o.regions, nil
}

// TestAScopeThatCannotBeScanned covers "What the engine leaves open" under "Unit
// outcomes" in the design: the core refuses a scope with a Sub Account or a Region
// that has no ID or that the provider returned twice, and plans no unit from it.
func TestAScopeThatCannotBeScanned(t *testing.T) {
	t.Parallel()

	one := plugin.SubAccount{SubAccountId: "111122223333", PartitionId: "fake"}
	here := plugin.Region{RegionId: "r-1"}
	scopes := map[string]odd{
		"ASubAccountWithNoId": {subAccounts: []plugin.SubAccount{one, {PartitionId: "fake"}}, regions: []plugin.Region{here}},
		"ASubAccountTwice":    {subAccounts: []plugin.SubAccount{one, one}, regions: []plugin.Region{here}},
		"ASubAccountInTwoPartitions": {
			partitions:  []plugin.Partition{{PartitionId: "fake"}, {PartitionId: "fake-2"}},
			subAccounts: []plugin.SubAccount{one}, regions: []plugin.Region{here},
		},
		"ARegionWithNoId": {subAccounts: []plugin.SubAccount{one}, regions: []plugin.Region{here, {}}},
		"ARegionTwice":    {subAccounts: []plugin.SubAccount{one}, regions: []plugin.Region{here, here}},
	}
	for name, scope := range scopes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			scope.Session = opened(t)
			// The narrowing leaves out what is wrong, and the scope is refused all the same.
			places, err := engine.Discover(t.Context(), scope, engine.Only{SubAccounts: []string{"111122223333"}, Regions: []string{"r-1"}})
			if !errors.Is(err, engine.ErrBadScope) || places != nil {
				t.Errorf("Discover gave %+v and the error %v, want no place and engine.ErrBadScope", places, err)
			}
		})
	}
}
