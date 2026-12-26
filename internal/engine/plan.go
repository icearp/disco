package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/icearp/disco/plugin"
)

// ErrBadCatalog is the error of a plugin's catalog that the engine cannot plan a scan
// from: a catalog with no entry, or an entry with no CollectorId, with the CollectorId
// of another, with a Level that the contract does not have, with a RunsAfter that names
// no entry, names an entry of another Level, or closes a cycle, or with a parent that is
// not in its RunsAfter.
var ErrBadCatalog = errors.New("the plugin's catalog cannot be planned")

// ErrNotInScope is the error of a narrowing with a value that selects nothing: a Sub
// Account that the provider did not return, a Region that no Sub Account of the scan
// has, a service or a resource type that no collector has, or one that no collector
// has together with a value of the other list.
var ErrNotInScope = errors.New("the scan has none of what was named")

// ErrBadScope is the error of a scope that the provider returned and the engine cannot
// scan: a Sub Account or a Region with no ID, a Sub Account that it returned twice,
// in one partition or in two, or a Region that it returned twice for one Sub Account.
var ErrBadScope = errors.New("the provider's scope cannot be scanned")

// Place is one Sub Account of a scan's scope, with the Regions to scan in it.
type Place struct {
	// PartitionId is the partition of the Sub Account.
	PartitionId string

	// SubAccountId is the Sub Account.
	SubAccountId string

	// Regions are the IDs of the Regions of the Sub Account that the scan covers.
	Regions []string
}

// Only narrows a scan. An empty list narrows nothing, and the values of one list are
// alternatives. SubAccounts and Regions narrow the places of a scan. Services and
// ResourceTypes narrow its collectors: a collector is scanned when it meets both, and
// also when a collector that is scanned runs after it.
type Only struct {
	// SubAccounts are the IDs of the Sub Accounts to scan.
	SubAccounts []string

	// Regions are the IDs of the Regions to scan. They narrow no collector that runs
	// once in a Sub Account.
	Regions []string

	// Services are the services to scan. Each is a collector's ServiceName or its
	// ApiService, letter for letter as the catalog has them.
	Services []string

	// ResourceTypes are the resource types to scan.
	ResourceTypes []string
}

// Discover asks a session for its partitions, their Sub Accounts and the Regions of
// each, and returns the places that only leaves, in the provider's order. A call of
// the session that fails ends it. Discover fails with [ErrNotInScope] when only names
// a Sub Account that the provider did not return or a Region that no Sub Account of
// the scan has, and with [ErrBadScope] for a scope it cannot scan.
func Discover(ctx context.Context, session plugin.Session, only Only) ([]Place, error) {
	partitions, err := session.Partitions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the partitions: %w", err)
	}
	var places []Place
	returned := make(map[string]bool)
	for _, partition := range partitions {
		subAccounts, err := session.SubAccounts(ctx, partition)
		if err != nil {
			return nil, fmt.Errorf("list the Sub Accounts of the partition %s: %w", partition.PartitionId, err)
		}
		in, err := placesOf(ctx, session, subAccounts, only, returned)
		if err != nil {
			return nil, err
		}
		places = append(places, in...)
	}
	if err := missingPlaces(places, only); err != nil {
		return nil, err
	}
	return places, nil
}

// placesOf returns the places of the Sub Accounts that only leaves. It notes each Sub
// Account in returned.
func placesOf(
	ctx context.Context, session plugin.Session, subAccounts []plugin.SubAccount, only Only, returned map[string]bool,
) ([]Place, error) {
	var places []Place
	for _, subAccount := range subAccounts {
		if err := once(returned, "Sub Account", subAccount.SubAccountId); err != nil {
			return nil, err
		}
		if !wanted(only.SubAccounts, subAccount.SubAccountId) {
			continue
		}
		place, err := placeOf(ctx, session, subAccount, only)
		if err != nil {
			return nil, err
		}
		places = append(places, place)
	}
	return places, nil
}

// placeOf asks for the Regions of a Sub Account and returns its place.
func placeOf(ctx context.Context, session plugin.Session, subAccount plugin.SubAccount, only Only) (Place, error) {
	regions, err := session.Regions(ctx, subAccount)
	if err != nil {
		return Place{}, fmt.Errorf("list the Regions of the Sub Account %s: %w", subAccount.SubAccountId, err)
	}
	place := Place{PartitionId: subAccount.PartitionId, SubAccountId: subAccount.SubAccountId}
	returned := make(map[string]bool, len(regions))
	for _, region := range regions {
		if err := once(returned, "Region", region.RegionId); err != nil {
			return Place{}, fmt.Errorf("the Sub Account %s: %w", subAccount.SubAccountId, err)
		}
		if wanted(only.Regions, region.RegionId) {
			place.Regions = append(place.Regions, region.RegionId)
		}
	}
	return place, nil
}

// once notes an ID that the provider returned. It gives ErrBadScope for no ID and for
// an ID that was noted before. kind says what the ID is of.
func once(returned map[string]bool, kind, id string) error {
	if id == "" {
		return fmt.Errorf("%w: the provider returned a %s with no ID", ErrBadScope, kind)
	}
	if returned[id] {
		return fmt.Errorf("%w: the provider returned the %s %s twice", ErrBadScope, kind, id)
	}
	returned[id] = true
	return nil
}

// wanted reports whether a narrowing list leaves an ID: the list is empty or has it.
func wanted(list []string, id string) bool {
	return len(list) == 0 || slices.Contains(list, id)
}

// missingPlaces returns ErrNotInScope for a Sub Account or a Region that only names
// and no place has.
func missingPlaces(places []Place, only Only) error {
	for _, id := range only.SubAccounts {
		if !slices.ContainsFunc(places, func(place Place) bool { return place.SubAccountId == id }) {
			return fmt.Errorf("%w: the provider returned no Sub Account %q", ErrNotInScope, id)
		}
	}
	for _, id := range only.Regions {
		if !slices.ContainsFunc(places, func(place Place) bool { return slices.Contains(place.Regions, id) }) {
			return fmt.Errorf("%w: no Sub Account of the scan has a Region %q", ErrNotInScope, id)
		}
	}
	return nil
}

// Plan returns the units of a scan: one for each collector that only leaves, and for
// each collector that those run after, in each place the collector runs in. A unit
// comes after every unit it waits for, which are the units of its collector's RunsAfter
// in the same Sub Account and Region.
//
// Plan fails with [ErrBadCatalog] for a catalog it cannot order, and with
// [ErrNotInScope] when only names a service or a resource type that no collector has.
func Plan(scanId int64, provider plugin.Descriptor, places []Place, only Only) ([]Unit, error) {
	ordered, err := inOrder(provider.Collectors)
	if err != nil {
		return nil, fmt.Errorf("the catalog of %s: %w", provider.Key, err)
	}
	selected, err := selectedBy(ordered, only)
	if err != nil {
		return nil, err
	}
	var units []Unit
	for _, place := range places {
		for _, collector := range selected {
			unit := Unit{
				ScanId: scanId, ServiceProviderName: provider.ServiceProviderName, Collector: collector,
				PartitionId: place.PartitionId, SubAccountId: place.SubAccountId,
			}
			if collector.Level == plugin.PerSubAccount {
				units = append(units, unit)
				continue
			}
			for _, regionId := range place.Regions {
				unit.RegionId = regionId
				units = append(units, unit)
			}
		}
	}
	return units, nil
}

// inOrder checks a catalog and returns its entries with each after the entries it runs
// after. It goes over the catalog as often as it must, and takes in each pass the
// entries whose RunsAfter are all taken. So a catalog that lists every entry after the
// entries it runs after keeps its order.
func inOrder(catalog []plugin.Collector) ([]plugin.Collector, error) {
	if err := checked(catalog); err != nil {
		return nil, err
	}
	ordered := make([]plugin.Collector, 0, len(catalog))
	placed := make(map[string]bool, len(catalog))
	for len(ordered) < len(catalog) {
		before := len(ordered)
		for _, collector := range catalog {
			ready := !slices.ContainsFunc(collector.RunsAfter, func(first string) bool { return !placed[first] })
			if ready && !placed[collector.CollectorId] {
				ordered = append(ordered, collector)
				placed[collector.CollectorId] = true
			}
		}
		if len(ordered) == before {
			return nil, fmt.Errorf("%w: these entries run after each other in a cycle, or after an entry that does: %s",
				ErrBadCatalog, strings.Join(leftOut(catalog, placed), ", "))
		}
	}
	return ordered, nil
}

// leftOut returns the CollectorIds of a catalog that are not placed.
func leftOut(catalog []plugin.Collector, placed map[string]bool) []string {
	var ids []string
	for _, collector := range catalog {
		if !placed[collector.CollectorId] {
			ids = append(ids, collector.CollectorId)
		}
	}
	return ids
}

// checked returns ErrBadCatalog for a catalog with an entry that cannot be planned,
// but for a cycle.
func checked(catalog []plugin.Collector) error {
	if len(catalog) == 0 {
		return fmt.Errorf("%w: it has no entry", ErrBadCatalog)
	}
	byId := make(map[string]plugin.Collector, len(catalog))
	for _, collector := range catalog {
		if collector.CollectorId == "" {
			return fmt.Errorf("%w: an entry has no CollectorId", ErrBadCatalog)
		}
		if _, twice := byId[collector.CollectorId]; twice {
			return fmt.Errorf("%w: two entries have the CollectorId %s", ErrBadCatalog, collector.CollectorId)
		}
		if collector.Level != plugin.PerSubAccount && collector.Level != plugin.PerRegion {
			return fmt.Errorf("%w: %s has the Level %q, which the contract does not have", ErrBadCatalog, collector.CollectorId, collector.Level)
		}
		byId[collector.CollectorId] = collector
	}
	for _, collector := range catalog {
		if err := checkedRunsAfter(collector, byId); err != nil {
			return err
		}
	}
	return checkedQuotas(catalog)
}

// checkedQuotas returns ErrBadCatalog for two entries of one Level that send quotas. The
// claim of each would be for all quotas of the scope, so each would take away those of the
// other.
func checkedQuotas(catalog []plugin.Collector) error {
	ofQuotas := map[plugin.Level]string{}
	for _, collector := range catalog {
		if len(collector.ResourceTypes) > 0 {
			continue
		}
		if other, twice := ofQuotas[collector.Level]; twice {
			return fmt.Errorf("%w: %s and %s both have no resource type, which says that they send all quotas, and both are %s",
				ErrBadCatalog, other, collector.CollectorId, collector.Level)
		}
		ofQuotas[collector.Level] = collector.CollectorId
	}
	return nil
}

// checkedRunsAfter returns ErrBadCatalog for an entry that runs after no entry, or
// after an entry of another Level: the design has no rule yet for which unit of the
// one waits for which unit of the other. It returns it too for a parent that the entry
// does not run after: the child's unit could start before the parent's.
func checkedRunsAfter(collector plugin.Collector, byId map[string]plugin.Collector) error {
	for _, first := range collector.RunsAfter {
		before, known := byId[first]
		if !known {
			return fmt.Errorf("%w: %s runs after %s, which is no entry", ErrBadCatalog, collector.CollectorId, first)
		}
		if before.Level != collector.Level {
			return fmt.Errorf("%w: %s is %s and runs after %s, which is %s", ErrBadCatalog, collector.CollectorId, collector.Level, first, before.Level)
		}
	}
	for _, parent := range collector.Parents {
		if !slices.Contains(collector.RunsAfter, parent) {
			return fmt.Errorf("%w: %s has the parent %s, which is not in its RunsAfter", ErrBadCatalog, collector.CollectorId, parent)
		}
	}
	return nil
}

// selectedBy returns the entries of an ordered catalog that only leaves, and the
// entries that those run after, in the order they were given in.
func selectedBy(ordered []plugin.Collector, only Only) ([]plugin.Collector, error) {
	if err := selectsSomething(ordered, only); err != nil {
		return nil, err
	}
	chosen := make(map[string]bool, len(ordered))
	// From the last entry to the first, so that an entry is chosen before the entries
	// it runs after are looked at.
	for _, collector := range slices.Backward(ordered) {
		if !named(collector, only) && !chosen[collector.CollectorId] {
			continue
		}
		chosen[collector.CollectorId] = true
		for _, first := range collector.RunsAfter {
			chosen[first] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(ordered), func(c plugin.Collector) bool { return !chosen[c.CollectorId] }), nil
}

// selectsSomething returns ErrNotInScope for a service or a resource type that only
// names and that selects no collector: no collector has it, or none that has it meets
// the other list too.
func selectsSomething(catalog []plugin.Collector, only Only) error {
	for _, name := range only.Services {
		has := func(c plugin.Collector) bool { return ofService(c, name) }
		if !slices.ContainsFunc(catalog, has) {
			return fmt.Errorf("%w: no collector has the service %q", ErrNotInScope, name)
		}
		if !slices.ContainsFunc(catalog, func(c plugin.Collector) bool { return has(c) && named(c, only) }) {
			return fmt.Errorf("%w: no collector of the service %q has a resource type that was named", ErrNotInScope, name)
		}
	}
	for _, name := range only.ResourceTypes {
		has := func(c plugin.Collector) bool { return slices.Contains(c.ResourceTypes, name) }
		if !slices.ContainsFunc(catalog, has) {
			return fmt.Errorf("%w: no collector has the resource type %q", ErrNotInScope, name)
		}
		if !slices.ContainsFunc(catalog, func(c plugin.Collector) bool { return has(c) && named(c, only) }) {
			return fmt.Errorf("%w: no collector with the resource type %q is of a service that was named", ErrNotInScope, name)
		}
	}
	return nil
}

// named reports whether a collector meets both the services and the resource types
// that only names.
func named(collector plugin.Collector, only Only) bool {
	inService := len(only.Services) == 0 ||
		slices.ContainsFunc(only.Services, func(name string) bool { return ofService(collector, name) })
	ofType := len(only.ResourceTypes) == 0 ||
		slices.ContainsFunc(collector.ResourceTypes, func(t string) bool { return slices.Contains(only.ResourceTypes, t) })
	return inService && ofType
}

// ofService reports whether a name is a collector's ServiceName or its ApiService.
func ofService(collector plugin.Collector, name string) bool {
	return collector.ServiceName == name || collector.ApiService == name
}
