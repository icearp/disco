package change

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// Apply runs the change rules for one finished unit: it reads what the unit sent and
// what the inventory holds, and hands the inventory one step for each record and, when
// the unit is Complete, one for each resource that the unit did not send.
func Apply(ctx context.Context, inventory Inventory, unit Unit) error {
	r := rules{inventory: inventory, unit: unit}
	for arrival, err := range inventory.Arrivals(ctx) {
		if err != nil {
			return fmt.Errorf("read what the unit sent: %w", err)
		}
		if err := r.arrived(ctx, arrival); err != nil {
			return err
		}
	}
	if !unit.Complete {
		// Change rule 3: in any other outcome nothing is inferred about a resource the
		// unit did not send.
		return nil
	}
	for gone, err := range inventory.Missing(ctx) {
		if err != nil {
			return fmt.Errorf("read what the unit did not send: %w", err)
		}
		if err := r.missing(ctx, gone); err != nil {
			return err
		}
	}
	return nil
}

// ErrUnknownReplacement is the error of a unit whose collector states, as what shows a
// replacement of a resource type, something the rules do not know.
var ErrUnknownReplacement = errors.New("the collector states an unknown sign of a replacement")

// rules runs the change rules for one unit.
type rules struct {
	inventory Inventory
	unit      Unit
}

// arrived decides the step for one record the unit sent.
func (r rules) arrived(ctx context.Context, arrival Arrival) error {
	record := arrival.Record
	if arrival.Live == nil {
		return r.added(ctx, record)
	}
	replaced, err := r.replaced(ctx, *arrival.Live, record)
	if err != nil {
		return err
	}
	if replaced {
		return r.apply(ctx, Step{Action: Replace, Record: record})
	}
	changeType, diff, err := compare(*arrival.Live, record, r.unit.Schema)
	if err != nil {
		return err
	}
	if changeType == "" {
		return r.apply(ctx, Step{Action: Keep, Record: record})
	}
	return r.apply(ctx, Step{Action: Revise, Record: record, ChangeType: changeType, Diff: diff})
}

// added handles a record whose ResourceId no live resource has. Change rule 1 decides
// between Created and Discovered. Change rule 9 then looks for a resource that this
// scan has logged as Deleted and that the record is.
func (r rules) added(ctx context.Context, record Version) error {
	changeType := Discovered
	if r.unit.CompletedBefore {
		changeType = Created
	}
	if err := r.apply(ctx, Step{Action: Add, Record: record, ChangeType: changeType}); err != nil {
		return err
	}
	from, followType, found, err := r.counterpart(ctx, record, false)
	if err != nil || !found {
		return err
	}
	return r.follow(ctx, from, record, followType)
}

// missing handles a live resource that the Complete unit did not send. Change rule 9
// looks for a resource that this scan has logged as new and that the missing one
// became. Without one, change rule 3 says it is Deleted.
func (r rules) missing(ctx context.Context, gone Stored) error {
	to, followType, found, err := r.counterpart(ctx, gone.Version, true)
	if err != nil {
		return err
	}
	if !found {
		return r.apply(ctx, Step{Action: Remove, From: gone.ResourceId})
	}
	return r.follow(ctx, gone, to.Version, followType)
}

// follow hands the inventory the step for a resource whose ResourceId changed. The
// content of the two is compared as for any other record, so a resource that was also
// edited gets its diff. The new half is of this scan and of one of the unit's resource
// types. The rules take it that one collector vouches for a type, and that a scan runs
// one build of a plugin, so the new half was made under the unit's schema.
func (r rules) follow(ctx context.Context, from Stored, to Version, followType Type) error {
	_, diff, err := compare(from, to, r.unit.Schema)
	if err != nil {
		return err
	}
	return r.apply(ctx, Step{Action: Follow, From: from.ResourceId, To: to.ResourceId, ChangeType: followType, Diff: diff})
}

// replaced reports whether a record is of a resource that was created again under the
// ResourceId of a live one: change rule 4. The collector states per type what shows
// it. A child follows its parent.
func (r rules) replaced(ctx context.Context, live Stored, record Version) (bool, error) {
	differs := func(before, after string) bool { return before != "" && after != "" && before != after }
	switch shows := r.unit.Replacement[record.ResourceType]; shows {
	case "UniqueId":
		if differs(live.UniqueId, record.UniqueId) {
			return true, nil
		}
	case "CreatedTime":
		if differs(live.CreatedTime, record.CreatedTime) {
			return true, nil
		}
	case "None", "":
	default:
		return false, fmt.Errorf("%w: %q for %s; it can be UniqueId, CreatedTime or None", ErrUnknownReplacement, shows, record.ResourceType)
	}
	if record.ParentResourceId == "" {
		return false, nil
	}
	_, parentReplaced, err := r.logged(ctx, record.ParentResourceId, func(c Change) bool { return c.ChangeType == Replaced })
	if err != nil || !parentReplaced {
		return false, err
	}
	// A unit that is tried again meets the row it wrote on its first try. That row is
	// already the child of the new parent.
	_, ofThisScan, err := r.logged(ctx, record.ResourceId, func(c Change) bool {
		return slices.Contains([]Type{Created, Discovered, Replaced, Renamed, Moved}, c.ChangeType)
	})
	return !ofThisScan, err
}

// counterpart looks for the other half of a resource whose ResourceId changed in this
// scan. For a missing resource it is one that this scan logged as new, and for a new
// record it is one that this scan logged as Deleted. The two halves have the same type
// and the same unique ID. Without a unique ID nothing is inferred.
func (r rules) counterpart(ctx context.Context, half Version, isMissing bool) (other Stored, followType Type, found bool, err error) {
	if half.UniqueId == "" {
		return Stored{}, "", false, nil
	}
	other, found, err = r.sameUniqueId(ctx, half, isMissing)
	if err != nil || !found {
		return Stored{}, "", false, err
	}
	gone, arrived := other.Version, half
	if isMissing {
		gone, arrived = half, other.Version
	}
	parentRenamed, err := r.parentRenamed(ctx, gone, arrived)
	if err != nil {
		return Stored{}, "", false, err
	}
	// A resource is Renamed where it stays in its place, and Moved where its Sub
	// Account, its Region or its parent differs. The children of a renamed or moved
	// parent follow it with a change of the same type. A child of a renamed parent is
	// so Renamed, although its parent differs, and a child of a moved parent is Moved
	// because its parent differs.
	inPlace := gone.SubAccountId == arrived.SubAccountId && gone.RegionId == arrived.RegionId && gone.ParentResourceId == arrived.ParentResourceId
	if parentRenamed || inPlace {
		return other, Renamed, true, nil
	}
	return other, Moved, true, nil
}

// sameUniqueId looks for the other half among the resources of the same type and
// unique ID.
func (r rules) sameUniqueId(ctx context.Context, half Version, isMissing bool) (Stored, bool, error) {
	candidates, err := r.inventory.WithUniqueId(ctx, half.ResourceType, half.UniqueId)
	if err != nil {
		return Stored{}, false, fmt.Errorf("read the resources with the unique ID of %s: %w", half.ResourceId, err)
	}
	for _, candidate := range candidates {
		if candidate.ResourceId == half.ResourceId {
			continue
		}
		is, err := r.isOtherHalf(ctx, candidate, isMissing)
		if err != nil || is {
			return candidate, is, err
		}
	}
	return Stored{}, false, nil
}

// isOtherHalf reports whether a candidate is new or gone in this scan, as the other
// half must be: live and logged as Created or Discovered for a missing resource, and
// closed and logged as Deleted for a new record.
func (r rules) isOtherHalf(ctx context.Context, candidate Stored, isMissing bool) (bool, error) {
	if candidate.Live != isMissing {
		return false, nil
	}
	wanted := []Type{Deleted}
	if isMissing {
		wanted = []Type{Created, Discovered}
	}
	_, logged, err := r.logged(ctx, candidate.ResourceId, func(c Change) bool { return slices.Contains(wanted, c.ChangeType) })
	return logged, err
}

// parentRenamed reports whether this scan logged a Renamed change from the parent of a
// resource that is gone to the parent of the one it became.
func (r rules) parentRenamed(ctx context.Context, gone, arrived Version) (bool, error) {
	if arrived.ParentResourceId == "" {
		return false, nil
	}
	_, renamed, err := r.logged(ctx, arrived.ParentResourceId, func(c Change) bool {
		return c.ChangeType == Renamed && c.PreviousResourceId == gone.ParentResourceId
	})
	return renamed, err
}

// logged returns the first change that this scan logged for a ResourceId and that is
// the one asked for.
func (r rules) logged(ctx context.Context, resourceId string, wanted func(Change) bool) (Change, bool, error) {
	changes, err := r.inventory.Logged(ctx, resourceId)
	if err != nil {
		return Change{}, false, fmt.Errorf("read what this scan logged for %s: %w", resourceId, err)
	}
	at := slices.IndexFunc(changes, wanted)
	if at < 0 {
		return Change{}, false, nil
	}
	return changes[at], true, nil
}

func (r rules) apply(ctx context.Context, step Step) error {
	if err := r.inventory.Apply(ctx, step); err != nil {
		resourceId := step.Record.ResourceId
		if step.Action == Remove || step.Action == Follow {
			resourceId = step.From
		}
		return fmt.Errorf("the step %s for %s: %w", step.Action, resourceId, err)
	}
	return nil
}
