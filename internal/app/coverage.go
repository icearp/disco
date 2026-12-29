package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/icearp/disco/plugin"
)

// ErrNoCoverage is the error for a plugin that has no list of its provider's resource types.
var ErrNoCoverage = errors.New("the plugin has no list of its provider's resource types")

// Coverage is how much of a provider's published list of resource types a plugin collects.
type Coverage struct {
	ServiceProviderName string

	// List names the list, with its date or version.
	List string

	// Types are the types of the list, in the order of their names.
	Types []TypeRow

	// Unlisted counts the types that the plugin collects and the list does not have.
	Unlisted int

	// Hints counts the hand-written exceptions that the collectors were generated with, and
	// LeftOut the read operations that the plugin never calls.
	Hints, LeftOut int
}

// TypeRow is a resource type of a provider's published list, as disco shows it.
type TypeRow struct {
	ServiceProviderName string
	ResourceType        string
	Collected           bool

	// FoundIn is the type that has it, where it is stored as a part of that or under that name.
	FoundIn *string

	// Reason says why it is not collected, where that is known.
	Reason *string
}

// ServiceCoverage counts the types of a service. Each type counts once: as collected, as
// found in another type, or as not collected.
type ServiceCoverage struct {
	Service                                   string
	Types, Collected, InAnother, NotCollected int
}

// Coverage compares what the plugin collects with its provider's published list.
func (p *Plugin) Coverage() (Coverage, error) {
	descriptor := p.Provider.Descriptor()
	said := descriptor.Coverage
	if said == nil || len(said.Types) == 0 {
		return Coverage{}, fmt.Errorf("%w: %s; another version of the plugin can have one", ErrNoCoverage, Printable(descriptor.Key))
	}
	collected := collectedTypes(descriptor)
	unlisted := maps.Clone(collected)
	covered := Coverage{
		ServiceProviderName: descriptor.ServiceProviderName, List: said.List, Hints: int(said.Hints), LeftOut: len(said.LeftOut),
	}
	for _, resourceType := range slices.Compact(slices.Sorted(slices.Values(said.Types))) {
		row := TypeRow{ServiceProviderName: descriptor.ServiceProviderName, ResourceType: resourceType, Collected: collected[resourceType]}
		other := said.FoundIn[resourceType]
		switch {
		case row.Collected:
		case other != "" && !collected[other]:
			row.Reason = new("the plugin says that it is found in " + other + ", which it does not collect")
		default:
			row.FoundIn, row.Reason = orNil(other), orNil(said.Gaps[resourceType])
		}
		delete(unlisted, resourceType)
		covered.Types = append(covered.Types, row)
	}
	covered.Unlisted = len(unlisted)
	return covered, nil
}

func collectedTypes(descriptor plugin.Descriptor) map[string]bool {
	types := map[string]bool{}
	for _, collector := range descriptor.Collectors {
		for _, resourceType := range collector.ResourceTypes {
			types[resourceType] = true
		}
	}
	return types
}

// Services counts the types by service, in the order of the services' names. The service is
// the type's name without its last part, as AWS::EC2 is that of AWS::EC2::VPC.
func (c Coverage) Services() []ServiceCoverage {
	counts := map[string]ServiceCoverage{}
	for _, row := range c.Types {
		service, _, _ := strings.CutLast(row.ResourceType, "::")
		count := counts[service]
		count.Service = service
		count.Types++
		switch {
		case row.Collected:
			count.Collected++
		case row.FoundIn != nil:
			count.InAnother++
		default:
			count.NotCollected++
		}
		counts[service] = count
	}
	var services []ServiceCoverage
	for _, service := range slices.Sorted(maps.Keys(counts)) {
		services = append(services, counts[service])
	}
	return services
}

// LastScan returns the latest scan of a service provider, with its units counted by outcome.
// The error is ErrNoScan where there is none.
func (d *Database) LastScan(ctx context.Context, serviceProviderName string) (ScanRow, []Count, error) {
	scans, err := d.Scans(ctx)
	if err != nil {
		return ScanRow{}, nil, err
	}
	for _, scan := range scans {
		if scan.ServiceProviderName == serviceProviderName {
			last, counts, err := d.Scan(ctx, scan.ScanId)
			return last, counts.Units, err
		}
	}
	return ScanRow{}, nil, fmt.Errorf("%w: %s holds none of %s", ErrNoScan, d.path, Printable(serviceProviderName))
}
