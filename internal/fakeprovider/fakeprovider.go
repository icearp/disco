// Package fakeprovider is the provider that the core's tests scan. It needs no
// credentials and calls nothing. A test runs it in-process, and a test that must kill
// or restart a plugin runs it as a plugin executable. Options make it larger, for the
// crash test and the million-resource test. The design is docs/architecture.md,
// sections "Testing" and "Build order".
package fakeprovider

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strconv"

	"github.com/icearp/disco/plugin"
)

// The IDs that the fake provider answers with.
const (
	// Things is the one collector. Its units yield the resources that ThingsOption
	// asks for, ThingCount by default, and the complete claim.
	Things = "fake.thing"

	// ThingType is the resource type of the resources that Things yields.
	ThingType = "Fake::Thing"

	// ThingCount is how many resources a unit of Things yields by default.
	ThingCount = 3

	// SubAccountId is the first Sub Account, and the only one by default: an account
	// number that AWS keeps for documentation.
	SubAccountId = "123456789012"

	// RegionId is the first Region, and the only one by default.
	RegionId = "fake-region-1"

	partitionId = "fake"
)

// The session options with which a test asks for a larger provider. Each value is a
// whole number of at least one.
const (
	// SubAccountsOption is how many Sub Accounts the session lists, at most as many as
	// SubAccountsInOrder gives.
	SubAccountsOption = "sub-accounts"

	// RegionsOption is how many Regions each Sub Account has: fake-region-1,
	// fake-region-2 and on.
	RegionsOption = "regions"

	// ThingsOption is how many resources each unit of Things yields.
	ThingsOption = "things"

	// QuotasOption is how many quotas each unit of Things yields after its resources. It
	// yields none without the option.
	QuotasOption = "quotas"
)

// ErrBadOption is the error of Open for a value that one of its options cannot take.
var ErrBadOption = errors.New("the fake provider cannot take the option")

// SubAccountsInOrder gives the IDs of the Sub Accounts that the provider can list, in
// the order it lists them: the account numbers that AWS keeps for documentation.
func SubAccountsInOrder() []string { return []string{SubAccountId, "111122223333", "444455556666"} }

// New returns the fake provider.
func New() plugin.Provider { return provider{} }

type provider struct{}

func (provider) Descriptor() plugin.Descriptor {
	return plugin.Descriptor{
		Key:                 "fake",
		ServiceProviderName: "Fake",
		ContractVersion:     "0.1",
		Collectors: []plugin.Collector{{
			CollectorId:   Things,
			ApiService:    "fake",
			ServiceName:   "Fake Things",
			ResourceTypes: []string{ThingType},
			Replacement:   map[string]string{ThingType: "None"},
			Level:         plugin.PerRegion,
			Fields:        []string{"Size"},
		}},
		Options: []plugin.Option{
			{Name: SubAccountsOption, Help: "how many Sub Accounts to list"},
			{Name: RegionsOption, Help: "how many Regions each Sub Account has"},
			{Name: ThingsOption, Help: "how many resources each unit yields"},
			{Name: QuotasOption, Help: "how many quotas each unit yields"},
		},
		Transports: []string{"jsonl"},
	}
}

// Open gives a session of the size that the options ask for, and with no option one
// Sub Account, one Region and ThingCount resources a unit. It gives an error that wraps
// ErrBadOption for a value that is no whole number of at least one, and for more Sub
// Accounts than SubAccountsInOrder gives. It reads no option but its own four.
func (provider) Open(_ context.Context, options map[string]string) (plugin.Session, error) {
	sized := session{subAccounts: 1, regions: 1, things: ThingCount}
	counts := map[string]*int{
		SubAccountsOption: &sized.subAccounts,
		RegionsOption:     &sized.regions,
		ThingsOption:      &sized.things,
		QuotasOption:      &sized.quotas,
	}
	// In the order of the names, so that the same options give the same error.
	for _, name := range slices.Sorted(maps.Keys(counts)) {
		text, given := options[name]
		if !given {
			continue
		}
		value, err := strconv.Atoi(text)
		if err != nil || value < 1 {
			return nil, fmt.Errorf("%w: %s must be a whole number of at least one, not %q", ErrBadOption, name, text)
		}
		*counts[name] = value
	}
	if most := len(SubAccountsInOrder()); sized.subAccounts > most {
		return nil, fmt.Errorf("%w: it has %d Sub Accounts, not %d", ErrBadOption, most, sized.subAccounts)
	}
	return sized, nil
}

// session lists subAccounts Sub Accounts, each with regions Regions, and each of its
// units yields things resources and quotas quotas.
type session struct {
	subAccounts, regions, things, quotas int
}

func (session) Identity() plugin.Identity {
	return plugin.Identity{PrincipalId: "fake:principal/tester", SubAccountId: SubAccountId}
}

func (session) Partitions(context.Context) ([]plugin.Partition, error) {
	return []plugin.Partition{{PartitionId: partitionId, PartitionName: "Fake"}}, nil
}

func (s session) SubAccounts(context.Context, plugin.Partition) ([]plugin.SubAccount, error) {
	listed := make([]plugin.SubAccount, s.subAccounts)
	for index, id := range SubAccountsInOrder()[:s.subAccounts] {
		listed[index] = plugin.SubAccount{SubAccountId: id, SubAccountName: fmt.Sprintf("Fake account %d", index+1), PartitionId: partitionId}
	}
	return listed, nil
}

func (s session) Regions(context.Context, plugin.SubAccount) ([]plugin.Region, error) {
	listed := make([]plugin.Region, s.regions)
	for index := range listed {
		listed[index] = plugin.Region{RegionId: fmt.Sprintf("fake-region-%d", index+1), RegionName: fmt.Sprintf("Fake Region %d", index+1)}
	}
	return listed, nil
}

// Collect yields the resources and the quotas of a unit of Things, and the complete claim. Another
// collector is not supported.
func (s session) Collect(_ context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	return func(yield func(plugin.Record, error) bool) {
		if unit.CollectorId != Things {
			yield(nil, fmt.Errorf("%w: the fake provider has no collector %q", plugin.ErrUnsupported, unit.CollectorId))
			return
		}
		for number := range s.things {
			if !yield(Thing(unit, number), nil) {
				return
			}
		}
		for number := range s.quotas {
			if !yield(Quota(unit, number), nil) {
				return
			}
		}
		yield(plugin.Complete{}, nil)
	}
}

// Quota returns the quota with a number that a unit of Things yields. Of the first the
// provider reports no usage. The others are used up to their number, of a limit of ten.
func Quota(unit plugin.Unit, number int) plugin.Quota {
	quota := plugin.Quota{
		QuotaId: fmt.Sprintf("q-%d", number), QuotaName: fmt.Sprintf("Things of kind %d", number), ApiService: "fake",
		SubAccountId: unit.SubAccountId, RegionId: unit.RegionId, QuotaLimit: 10, QuotaUnit: "Count", Adjustable: number > 0,
	}
	if usage := float64(number); number > 0 {
		quota.QuotaUsage = &usage
	}
	return quota
}

func (session) Close() error { return nil }

// Thing returns the resource with a number that a unit of Things yields.
func Thing(unit plugin.Unit, number int) plugin.Resource {
	return plugin.Resource{
		ResourceId:   fmt.Sprintf("fake:%s:%s:thing/%d", unit.RegionId, unit.SubAccountId, number),
		ResourceName: fmt.Sprintf("thing %d", number),
		ResourceType: ThingType,
		SubAccountId: unit.SubAccountId,
		RegionId:     unit.RegionId,
		Properties:   fmt.Appendf(nil, `{"Size":%d}`, number),
	}
}
