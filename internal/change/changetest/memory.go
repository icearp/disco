package changetest

import (
	"context"
	"fmt"
	"iter"
	"slices"

	"github.com/icearp/disco/internal/change"
)

// Memory is an inventory in memory. It keeps what the change rules ask an inventory to
// keep, and nothing else of a store.
type Memory struct {
	scan    int
	rows    []*row
	changes []logged

	// complete holds the units that were Complete in a scan, by the number of the
	// first such scan.
	complete map[string]int
}

// row is one resource row with its current version.
type row struct {
	stored change.Stored

	// closedIn is the scan that closed the row, and 0 while it is live.
	closedIn int
}

// logged is a change with the scan that logged it.
type logged struct {
	scan   int
	change change.Change
}

// NewMemory returns an empty inventory.
func NewMemory() *Memory {
	return &Memory{complete: map[string]int{}}
}

// BeginScan starts the next scan.
func (m *Memory) BeginScan(context.Context) error {
	m.scan++
	return nil
}

// Unit hashes what the unit sent and runs the change rules for it.
func (m *Memory) Unit(ctx context.Context, unit Unit, records []change.Version) error {
	for i := range records {
		hash, err := unit.Schema.ContentHash(records[i])
		if err != nil {
			return fmt.Errorf("hash the record %s: %w", records[i].ResourceId, err)
		}
		records[i].ContentHash = hash
	}
	key := unit.CollectorId + "\n" + unit.SubAccountId + "\n" + unit.RegionId
	first, completed := m.complete[key]
	rules := change.Unit{
		Complete:        unit.Outcome == "Complete",
		CompletedBefore: completed && first < m.scan,
		Schema:          unit.Schema,
		Replacement:     unit.Replacement,
	}
	if err := change.Apply(ctx, &unitView{Memory: m, unit: unit, records: records}, rules); err != nil {
		return fmt.Errorf("run the change rules: %w", err)
	}
	if rules.Complete && !completed {
		m.complete[key] = m.scan
	}
	return nil
}

// Changes returns what the scan has logged so far.
func (m *Memory) Changes(context.Context) ([]change.Change, error) {
	var changes []change.Change
	for _, entry := range m.changes {
		if entry.scan == m.scan {
			changes = append(changes, entry.change)
		}
	}
	return changes, nil
}

// unitView is the inventory as the rules see it while they work on one unit.
type unitView struct {
	*Memory

	unit    Unit
	records []change.Version
}

// Arrivals yields each record the unit sent.
func (v *unitView) Arrivals(context.Context) iter.Seq2[change.Arrival, error] {
	return func(yield func(change.Arrival, error) bool) {
		for _, record := range v.records {
			arrival := change.Arrival{Record: record}
			if live := v.live(record.ResourceId); live != nil {
				arrival.Live = &live.stored
			}
			if !yield(arrival, nil) {
				return
			}
		}
	}
}

// Missing yields each live resource of the unit's types and scope that the unit did
// not send.
func (v *unitView) Missing(context.Context) iter.Seq2[change.Stored, error] {
	sent := map[string]bool{}
	for _, record := range v.records {
		sent[record.ResourceId] = true
	}
	return func(yield func(change.Stored, error) bool) {
		// The rules close rows while they read, so they read a copy of the list.
		for _, row := range slices.Clone(v.rows) {
			held := row.stored
			inScope := slices.Contains(v.unit.ResourceTypes, held.ResourceType) &&
				held.SubAccountId == v.unit.SubAccountId && held.RegionId == v.unit.RegionId
			if row.closedIn == 0 && inScope && !sent[held.ResourceId] && !yield(held, nil) {
				return
			}
		}
	}
}

// WithUniqueId returns the resources of a type that have a unique ID and are live or
// were closed by this scan.
func (m *Memory) WithUniqueId(_ context.Context, resourceType, uniqueId string) ([]change.Stored, error) {
	var found []change.Stored
	for _, row := range m.rows {
		held := row.stored
		if held.ResourceType == resourceType && held.UniqueId == uniqueId && (row.closedIn == 0 || row.closedIn == m.scan) {
			found = append(found, held)
		}
	}
	return found, nil
}

// Logged returns the changes this scan has logged for a ResourceId.
func (m *Memory) Logged(_ context.Context, resourceId string) ([]change.Change, error) {
	var found []change.Change
	for _, entry := range m.changes {
		if entry.scan == m.scan && entry.change.ResourceId == resourceId {
			found = append(found, entry.change)
		}
	}
	return found, nil
}

// Apply carries out one step.
func (v *unitView) Apply(_ context.Context, step change.Step) error {
	switch step.Action {
	case change.Add:
		v.add(step.Record)
		v.log(change.Change{ChangeType: step.ChangeType, ResourceId: step.Record.ResourceId})
	case change.Keep, change.Revise:
		live := v.live(step.Record.ResourceId)
		if live == nil {
			return fmt.Errorf("%s of %s, which is not live", step.Action, step.Record.ResourceId)
		}
		live.stored.Version = step.Record
		if step.Action == change.Revise {
			live.stored.Schema = v.unit.Schema
			v.log(change.Change{ChangeType: step.ChangeType, ResourceId: step.Record.ResourceId, Diff: step.Diff})
		}
	case change.Replace:
		if err := v.close(step.Record.ResourceId); err != nil {
			return err
		}
		v.add(step.Record)
		v.log(change.Change{ChangeType: change.Replaced, ResourceId: step.Record.ResourceId})
	case change.Remove:
		if err := v.close(step.From); err != nil {
			return err
		}
		v.log(change.Change{ChangeType: change.Deleted, ResourceId: step.From})
	case change.Follow:
		return v.follow(step)
	default:
		return fmt.Errorf("a step with the unknown action %q", step.Action)
	}
	return nil
}

// follow carries out a Follow step.
func (v *unitView) follow(step change.Step) error {
	if v.live(step.To) == nil {
		return fmt.Errorf("follow %s to %s, which is not live", step.From, step.To)
	}
	if v.live(step.From) != nil {
		if err := v.close(step.From); err != nil {
			return err
		}
	}
	v.changes = slices.DeleteFunc(v.changes, func(entry logged) bool {
		gone := entry.change.ChangeType == change.Deleted && entry.change.ResourceId == step.From
		isNew := entry.change.ResourceId == step.To &&
			(entry.change.ChangeType == change.Created || entry.change.ChangeType == change.Discovered)
		return entry.scan == v.scan && (gone || isNew)
	})
	v.log(change.Change{ChangeType: step.ChangeType, ResourceId: step.To, PreviousResourceId: step.From})
	if step.Diff != nil {
		v.log(change.Change{ChangeType: change.Modified, ResourceId: step.To, Diff: step.Diff})
	}
	return nil
}

func (m *Memory) live(resourceId string) *row {
	for _, row := range m.rows {
		if row.closedIn == 0 && row.stored.ResourceId == resourceId {
			return row
		}
	}
	return nil
}

func (v *unitView) add(record change.Version) {
	v.rows = append(v.rows, &row{stored: change.Stored{Version: record, Schema: v.unit.Schema, Live: true}})
}

func (m *Memory) close(resourceId string) error {
	live := m.live(resourceId)
	if live == nil {
		return fmt.Errorf("close %s, which is not live", resourceId)
	}
	live.closedIn = m.scan
	live.stored.Live = false
	return nil
}

func (m *Memory) log(logging change.Change) {
	m.changes = append(m.changes, logged{scan: m.scan, change: logging})
}
