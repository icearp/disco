package fakeprovider_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/plugin"
)

// listed is what a session lists and yields: its Sub Accounts, the Regions of each,
// and what each unit yields, in order.
type listed struct {
	subAccounts []string
	regions     map[string][]string
	records     map[string][]plugin.Record
}

func list(t *testing.T, options map[string]string) listed {
	t.Helper()
	session, err := fakeprovider.New().Open(t.Context(), options)
	if err != nil {
		t.Fatalf("Open(%v): %v", options, err)
	}
	t.Cleanup(func() {
		if closed := session.Close(); closed != nil {
			t.Error(closed)
		}
	})
	partitions, err := session.Partitions(t.Context())
	if err != nil || len(partitions) != 1 {
		t.Fatalf("Partitions: %v, %v", partitions, err)
	}
	subAccounts, err := session.SubAccounts(t.Context(), partitions[0])
	if err != nil {
		t.Fatal(err)
	}
	got := listed{regions: map[string][]string{}, records: map[string][]plugin.Record{}}
	for _, subAccount := range subAccounts {
		got.subAccounts = append(got.subAccounts, subAccount.SubAccountId)
		regions, err := session.Regions(t.Context(), subAccount)
		if err != nil {
			t.Fatal(err)
		}
		for _, region := range regions {
			got.regions[subAccount.SubAccountId] = append(got.regions[subAccount.SubAccountId], region.RegionId)
			unit := plugin.Unit{CollectorId: fakeprovider.Things, SubAccountId: subAccount.SubAccountId, RegionId: region.RegionId}
			for record, err := range session.Collect(t.Context(), unit) {
				if err != nil {
					t.Fatalf("Collect(%v): %v", unit, err)
				}
				got.records[subAccount.SubAccountId+" "+region.RegionId] = append(got.records[subAccount.SubAccountId+" "+region.RegionId], record)
			}
		}
	}
	return got
}

// yields is what a unit of Things in a place yields: count things and the claim.
func yields(subAccountId, regionId string, count int) []plugin.Record {
	unit := plugin.Unit{CollectorId: fakeprovider.Things, SubAccountId: subAccountId, RegionId: regionId}
	var records []plugin.Record
	for number := range count {
		records = append(records, fakeprovider.Thing(unit, number))
	}
	return append(records, plugin.Complete{})
}

// With no option, the provider is the one the core's tests have always scanned.
func TestTheProviderWithNoOption(t *testing.T) {
	t.Parallel()

	got := list(t, nil)
	want := listed{
		subAccounts: []string{fakeprovider.SubAccountId},
		regions:     map[string][]string{fakeprovider.SubAccountId: {fakeprovider.RegionId}},
		records: map[string][]plugin.Record{
			fakeprovider.SubAccountId + " " + fakeprovider.RegionId: yields(fakeprovider.SubAccountId, fakeprovider.RegionId, fakeprovider.ThingCount),
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// The options make the provider larger, in each of its three sizes.
func TestALargerProvider(t *testing.T) {
	t.Parallel()

	got := list(t, map[string]string{
		fakeprovider.SubAccountsOption: "3",
		fakeprovider.RegionsOption:     "2",
		fakeprovider.ThingsOption:      "5",
	})
	ids := fakeprovider.SubAccountsInOrder()
	want := listed{subAccounts: ids, regions: map[string][]string{}, records: map[string][]plugin.Record{}}
	for _, id := range ids {
		want.regions[id] = []string{"fake-region-1", "fake-region-2"}
		for _, region := range want.regions[id] {
			want.records[id+" "+region] = yields(id, region, 5)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// The descriptor names each option that Open takes.
func TestTheDescriptorNamesTheOptions(t *testing.T) {
	t.Parallel()

	var names []string
	for _, option := range fakeprovider.New().Descriptor().Options {
		names = append(names, option.Name)
	}
	want := []string{fakeprovider.SubAccountsOption, fakeprovider.RegionsOption, fakeprovider.ThingsOption, fakeprovider.QuotasOption}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("got %v, want %v", names, want)
	}
}

func TestABadOption(t *testing.T) {
	t.Parallel()

	for name, options := range map[string]map[string]string{
		"no number":                      {fakeprovider.ThingsOption: "many"},
		"zero":                           {fakeprovider.RegionsOption: "0"},
		"less than zero":                 {fakeprovider.ThingsOption: "-1"},
		"more Sub Accounts than it has":  {fakeprovider.SubAccountsOption: "4"},
		"a good option beside a bad one": {fakeprovider.ThingsOption: "2", fakeprovider.RegionsOption: "x"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			session, err := fakeprovider.New().Open(t.Context(), options)
			if !errors.Is(err, fakeprovider.ErrBadOption) || session != nil {
				t.Errorf("Open(%v) = %v, %v; want ErrBadOption and no session", options, session, err)
			}
		})
	}
}
