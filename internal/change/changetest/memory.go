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

// logged is a change with the scan that logged it and the row it is about.
type logged struct {
	scan   int
	row    int64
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

// NewOrGone returns the resources of a type and a unique ID that this scan made new or
// gone.
func (m *Memory) NewOrGone(_ context.Context, resourceType, uniqueId string) ([]change.Stored, error) {
	var found []change.Stored
	for _, row := range m.rows {
		held := row.stored
		if held.ResourceType != resourceType || held.UniqueId != uniqueId {
			continue
		}
		wanted := []change.Type{change.Deleted}
		if held.Live {
			wanted = []change.Type{change.Created, change.Discovered}
		}
		ofThisScan := slices.ContainsFunc(m.changes, func(entry logged) bool {
			return entry.scan == m.scan && entry.row == held.Row && slices.Contains(wanted, entry.change.ChangeType)
		})
		if ofThisScan {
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
		added := v.add(step.Record)
		v.log(added, change.Change{ChangeType: step.ChangeType, ResourceId: step.Record.ResourceId})
	case change.Keep, change.Revise:
		live := v.live(step.Record.ResourceId)
		if live == nil {
			return fmt.Errorf("%s of %s, which is not live", step.Action, step.Record.ResourceId)
		}
		live.stored.Version = step.Record
		if step.Action == change.Revise {
			live.stored.Schema = v.unit.Schema
			v.log(live, change.Change{ChangeType: step.ChangeType, ResourceId: step.Record.ResourceId, Diff: step.Diff})
		}
	case change.Replace:
		if _, err := v.close(step.Record.ResourceId); err != nil {
			return err
		}
		added := v.add(step.Record)
		v.log(added, change.Change{ChangeType: change.Replaced, ResourceId: step.Record.ResourceId})
	case change.Remove:
		closed, err := v.close(step.From)
		if err != nil {
			return err
		}
		v.log(closed, change.Change{ChangeType: change.Deleted, ResourceId: step.From})
	case change.Follow:
		return v.follow(step)
	default:
		return fmt.Errorf("a step with the unknown action %q", step.Action)
	}
	return nil
}

// follow carries out a Follow step.
func (v *unitView) follow(step change.Step) error {
	to := v.live(step.To)
	if to == nil {
		return fmt.Errorf("follow %s to %s, which is not live", step.From, step.To)
	}
	at := slices.IndexFunc(v.rows, func(held *row) bool { return held.stored.Row == step.FromRow })
	if at < 0 || v.rows[at].stored.ResourceId != step.From {
		return fmt.Errorf("follow %s, which the row %d does not hold", step.From, step.FromRow)
	}
	if from := v.rows[at]; from.closedIn == 0 {
		from.closedIn = v.scan
		from.stored.Live = false
	}
	v.changes = slices.DeleteFunc(v.changes, func(entry logged) bool {
		gone := entry.row == step.FromRow && entry.change.ChangeType == change.Deleted
		isNew := entry.row == to.stored.Row &&
			(entry.change.ChangeType == change.Created || entry.change.ChangeType == change.Discovered)
		return entry.scan == v.scan && (gone || isNew)
	})
	v.log(to, change.Change{ChangeType: step.ChangeType, ResourceId: step.To, PreviousResourceId: step.From})
	if step.Diff != nil {
		v.log(to, change.Change{ChangeType: change.Modified, ResourceId: step.To, Diff: step.Diff})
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

func (v *unitView) add(record change.Version) *row {
	added := &row{stored: change.Stored{Version: record, Schema: v.unit.Schema, Live: true, Row: int64(len(v.rows) + 1)}}
	v.rows = append(v.rows, added)
	return added
}

func (m *Memory) close(resourceId string) (*row, error) {
	live := m.live(resourceId)
	if live == nil {
		return nil, fmt.Errorf("close %s, which is not live", resourceId)
	}
	live.closedIn = m.scan
	live.stored.Live = false
	return live, nil
}

func (m *Memory) log(of *row, logging change.Change) {
	m.changes = append(m.changes, logged{scan: m.scan, row: of.stored.Row, change: logging})
}
