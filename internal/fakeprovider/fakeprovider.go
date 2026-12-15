// Package fakeprovider is the provider that the core's tests scan. It needs no
// credentials and calls nothing. A test runs it in-process, and a test that must kill
// or restart a plugin runs it as a plugin executable. The design is
// docs/architecture.md, sections "Testing" and "Build order".
package fakeprovider

import (
	"context"
	"fmt"
	"iter"

	"github.com/icearp/disco/plugin"
)

// The IDs that the fake provider answers with.
const (
	// Things is the one collector. Its units yield ThingCount resources and the
	// complete claim.
	Things = "fake.thing"

	// ThingType is the resource type of the resources that Things yields.
	ThingType = "Fake::Thing"

	// ThingCount is how many resources a unit of Things yields.
	ThingCount = 3

	// SubAccountId is the one Sub Account, an account number that AWS keeps for
	// documentation.
	SubAccountId = "123456789012"

	// RegionId is the one Region.
	RegionId = "fake-region-1"

	partitionId = "fake"
)

// New returns the fake provider.
func New() plugin.Provider { return provider{} }

type provider struct{}

func (provider) Descriptor() plugin.Descriptor {
	return plugin.Descriptor{
		Key:                 "fake",
		ServiceProviderName: "Fake",
		Collectors: []plugin.Collector{{
			CollectorId:   Things,
			ApiService:    "fake",
			ServiceName:   "Fake Things",
			ResourceTypes: []string{ThingType},
			Replacement:   map[string]string{ThingType: "None"},
			Level:         plugin.PerRegion,
			Fields:        []string{"Size"},
		}},
		Transports: []string{"jsonl"},
	}
}

func (provider) Open(context.Context, map[string]string) (plugin.Session, error) {
	return session{}, nil
}

type session struct{}

func (session) Identity() plugin.Identity {
	return plugin.Identity{PrincipalId: "fake:principal/tester", SubAccountId: SubAccountId}
}

func (session) Partitions(context.Context) ([]plugin.Partition, error) {
	return []plugin.Partition{{PartitionId: partitionId, PartitionName: "Fake"}}, nil
}

func (session) SubAccounts(context.Context, plugin.Partition) ([]plugin.SubAccount, error) {
	return []plugin.SubAccount{{SubAccountId: SubAccountId, SubAccountName: "Fake account", PartitionId: partitionId}}, nil
}

func (session) Regions(context.Context, plugin.SubAccount) ([]plugin.Region, error) {
	return []plugin.Region{{RegionId: RegionId, RegionName: "Fake Region 1"}}, nil
}

// Collect yields the resources of a unit of Things and the complete claim. Another
// collector is not supported.
func (session) Collect(_ context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	return func(yield func(plugin.Record, error) bool) {
		if unit.CollectorId != Things {
			yield(nil, fmt.Errorf("%w: the fake provider has no collector %q", plugin.ErrUnsupported, unit.CollectorId))
			return
		}
		for number := range ThingCount {
			if !yield(Thing(unit, number), nil) {
				return
			}
		}
		yield(plugin.Complete{}, nil)
	}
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
