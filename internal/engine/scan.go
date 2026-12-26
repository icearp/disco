package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// ErrNoParent is the cause of a unit that the engine did not start, whose outcome is
// [store.NotRun]: none of the units of its parents gave a record, and at least one of
// them was not complete.
var ErrNoParent = errors.New("no unit of a parent collector gave the unit a parent")

// ErrEarlierNotComplete is the cause of a unit that made the complete claim while a
// unit it runs after was not complete. The claim is not taken: the unit is
// [store.Failed], as a unit with no claim is, and nothing of it is read as deleted.
var ErrEarlierNotComplete = errors.New("a unit that the unit runs after was not complete")

// ErrBadPlan is the error of units that cannot be run as one scan: they are of more
// than one scan, two of them are one collector in one scope, one of them runs after a
// collector that has no unit in its scope, or some of them wait for each other.
var ErrBadPlan = errors.New("the units cannot be run as one scan")

// Result is what became of one unit of a scan.
type Result struct {
	// Unit is the unit.
	Unit Unit

	// Attempts counts the times the unit ended in the scan. It is zero for a unit that
	// the scan did not come to. A run that ended in a fault is no end and does not
	// count: the fault is in the error of [Runner.Run]. An attempt whose write could
	// not start counts here and has no outcome row, so Attempts can be more than the
	// attempts that the store counts.
	Attempts int

	// Ended is how the unit ended the last time it ended. A unit whose second run
	// ended in a fault keeps the end of its first.
	Ended Ended
}

// Run runs the units of one scan, as [Plan] gives them, and returns what became of
// each, in the order of units. Run gives [ErrBadPlan], and runs nothing, for units
// that cannot be run as one scan.
//
// Run first takes the scan lock of each unit's Sub Account, all of them or none. Where
// it gets none it runs nothing, and its error wraps that of [store.Store.Lock], such
// as a [*store.LockedError] or [store.ErrSuperseded]. While the units run, Run sets the
// heartbeat of the locks once a minute, until it has given the locks up, which it
// does when it ends, however it ends. For no unit it takes no lock.
//
// A unit starts when the units it waits for have ended, and at most Concurrency units
// run at once. A unit is not started, and ends [store.NotRun], when none of the units
// of its collector's Parents gave a record and one of them was not complete. A unit
// that runs while one of the units it waited for, parent or not, was not complete
// cannot be complete: see [ErrEarlierNotComplete]. When
// every unit has ended, each unit that the design's table of unit outcomes has tried
// again runs once more, in the same order, and so does a unit that was not run and now
// has a parent.
//
// Then Run has the store drop the resources marked [plugin.Resource.KeepIfReferenced]
// that nothing refers to. A scan that was stopped leaves them to the next one.
//
// The results are good also where Run gives an error. It gives one when the scan did
// not run to its end, for what stopped it first:
//   - an error that wraps [plugin.ErrCredentialsExpired], when a unit ended with it;
//   - an error of [Runner.RunUnit], which is a fault;
//   - an error of [store.Store.Heartbeat], but for a busy database, whose heartbeat
//     is left out. It is [store.ErrNoLock] when another scan took the locks over;
//   - ctx's error, when ctx has ended and none of the above had stopped the scan.
//
// First is by when Run takes a unit's end, not by when the provider sent it. The scan
// then starts no further unit, and cancels the units that run, which end as
// cancelled units do. What such a unit answers does not change the reason: expired
// credentials that come after the stop are not in Run's error. A fault that comes
// after the stop is, behind the reason, so that no fault is lost.
//
// Run gives an error also for a scan whose units all ended, when the store cannot drop
// what nothing refers to, when it cannot give the locks up, or when a heartbeat failed after the last unit.
func (r Runner) Run(ctx context.Context, units []Unit) ([]Result, error) {
	r.clocks = newClocks()
	s := &scan{runner: r, results: make([]Result, len(units)), settled: make([]bool, len(units))}
	for index, unit := range units {
		s.results[index].Unit = unit
	}
	if err := s.link(); err != nil {
		return s.results, err
	}
	if len(units) == 0 {
		return s.results, nil
	}
	flight, locks, err := r.hold(ctx, units)
	if err != nil {
		return s.results, err
	}
	later, stopped := s.passes(flight)
	// A scan that was cut short drops nothing, because it can lack most references. One with
	// a unit that failed does: an item that only this unit names is then left out, until a
	// scan in which it does not fail.
	if stopped == nil && flight.Err() == nil {
		later = append(later, r.Into.DropUnreferenced(flight, units[0].ScanId, r.Now()))
	}
	// What a unit was tried again for, or left out for, is over now.
	for index, result := range s.results {
		if result.Attempts > 0 {
			s.settle(index)
		}
	}
	released := locks.release(ctx)
	if stopped == nil && !locks.first && ctx.Err() != nil {
		stopped = fmt.Errorf("the scan was cut short: %w", ctx.Err())
	}
	return s.results, errors.Join(append([]error{stopped, released}, later...)...)
}

// passes runs the scan's units, and then once more those that are tried again, unless
// the scan was stopped. It returns the faults that came after a stop, and as its error
// what a unit stopped the scan with, which is nil for a scan that no unit stopped.
func (s *scan) passes(ctx context.Context) (later []error, stopped error) {
	all := make([]int, len(s.results))
	for index := range s.results {
		all[index] = index
	}
	later, stopped = s.pass(ctx, all)
	if stopped != nil || ctx.Err() != nil {
		return later, stopped
	}
	return s.pass(ctx, s.again())
}

// scan is one run of a scan's units. Its units are known by their place in results.
type scan struct {
	runner  Runner
	results []Result

	// waits holds, for each unit, the units it waits for, and dependents the units
	// that wait for it.
	waits      [][]int
	dependents [][]int

	// settled says which units the runner's Settled was given.
	settled []bool
}

// settle gives a unit to the runner's Settled, unless it was given before.
func (s *scan) settle(index int) {
	if s.settled[index] || s.runner.Settled == nil {
		return
	}
	s.settled[index] = true
	s.runner.Settled(s.results[index])
}

// link finds which unit waits for which: a unit waits for the units of its collector's
// RunsAfter in its own Sub Account and Region. It gives ErrBadPlan for units that
// cannot be run in an order.
func (s *scan) link() error {
	type scope struct{ collectorId, subAccountId, regionId string }
	at := make(map[scope]int, len(s.results))
	for index, result := range s.results {
		unit := result.Unit
		if first := s.results[0].Unit.ScanId; unit.ScanId != first {
			return fmt.Errorf("%w: they are of the scans %d and %d", ErrBadPlan, first, unit.ScanId)
		}
		key := scope{unit.Collector.CollectorId, unit.SubAccountId, unit.RegionId}
		if _, twice := at[key]; twice {
			return fmt.Errorf("%w: two units are %s in one scope", ErrBadPlan, key.collectorId)
		}
		at[key] = index
	}
	s.waits = make([][]int, len(s.results))
	s.dependents = make([][]int, len(s.results))
	for index, result := range s.results {
		unit := result.Unit
		for _, first := range unit.Collector.RunsAfter {
			before, planned := at[scope{first, unit.SubAccountId, unit.RegionId}]
			if !planned {
				return fmt.Errorf("%w: %s runs after %s, which has no unit in its scope",
					ErrBadPlan, unit.Collector.CollectorId, first)
			}
			s.waits[index] = append(s.waits[index], before)
			s.dependents[before] = append(s.dependents[before], index)
		}
	}
	return s.ordered()
}

// ordered gives ErrBadPlan for units that wait for each other: it frees each unit when
// the units it waits for are free, and names the collectors of those that never are.
func (s *scan) ordered() error {
	blocked := make([]int, len(s.results))
	var free []int
	for index, waits := range s.waits {
		blocked[index] = len(waits)
		if len(waits) == 0 {
			free = append(free, index)
		}
	}
	for next := 0; next < len(free); next++ {
		for _, dependent := range s.dependents[free[next]] {
			blocked[dependent]--
			if blocked[dependent] == 0 {
				free = append(free, dependent)
			}
		}
	}
	if len(free) == len(s.results) {
		return nil
	}
	var stuck []string
	for index, left := range blocked {
		if left > 0 {
			stuck = append(stuck, s.results[index].Unit.Collector.CollectorId)
		}
	}
	return fmt.Errorf("%w: these units wait for each other, or for one that does: %s", ErrBadPlan, strings.Join(stuck, ", "))
}

// again returns the units to run once more when every unit has ended: those that the
// table has tried again, and those that were not run, which may have a parent now.
func (s *scan) again() []int {
	var units []int
	for index, result := range s.results {
		if result.Ended.Again || result.Ended.Outcome == store.NotRun {
			units = append(units, index)
		}
	}
	return units
}

// waited says what the ends of the units that a unit waited for mean for it.
type waited struct {
	// incomplete is the first of them that was not complete, so that the unit cannot be
	// either, and nil where all were.
	incomplete *Unit

	// noParent is the first of the unit's parents that was not complete, where none of
	// its parents gave a record, and nil otherwise. The unit is not run then.
	noParent *Unit
}

// waitedFor looks at the units that a unit waits for, parents and others.
func (s *scan) waitedFor(index int) waited {
	var found waited
	gave := false
	for _, before := range s.waits[index] {
		first := &s.results[before]
		incomplete := first.Ended.Outcome != store.Complete
		if incomplete && found.incomplete == nil {
			found.incomplete = &first.Unit
		}
		if !slices.Contains(s.results[index].Unit.Collector.Parents, first.Unit.Collector.CollectorId) {
			continue
		}
		gave = gave || first.Ended.Records > 0
		if incomplete && found.noParent == nil {
			found.noParent = &first.Unit
		}
	}
	if gave {
		found.noParent = nil
	}
	return found
}

// ending is the end of a unit that a pass started.
type ending struct {
	index int
	ended Ended
	err   error
}

// pass is one go over some of a scan's units: the first over all of them, the second
// over those to run once more.
type pass struct {
	scan *scan

	// blocked counts, for each unit of the pass that has not started, the units of the
	// pass that it waits for and that have not ended in it.
	blocked map[int]int

	// ready holds the units that wait for nothing more, in the order they came free.
	ready []int

	// flying counts the units that run. Each runs in a goroutine of units and sends
	// its end on endings.
	flying  int
	units   sync.WaitGroup
	endings chan ending

	// stop cancels the units in flight, and with them the starting of units.
	stop context.CancelFunc

	// stopped is what stopped the pass, where a unit of it did: an end with expired
	// credentials, or a fault. later holds the faults that came after the pass had
	// stopped, for that or because the caller's context ended.
	stopped error
	later   []error
}

// pass runs some of the scan's units to their ends, each after the units of the pass
// that it waits for. It returns what passes returns.
func (s *scan) pass(ctx context.Context, units []int) (later []error, stopped error) {
	flight, stop := context.WithCancel(ctx)
	defer stop()
	p := &pass{scan: s, blocked: make(map[int]int, len(units)), endings: make(chan ending), stop: stop}
	for _, index := range units {
		p.blocked[index] = 0
	}
	for _, index := range units {
		for _, before := range s.waits[index] {
			if _, inPass := p.blocked[before]; inPass {
				p.blocked[index]++
			}
		}
		if p.blocked[index] == 0 {
			p.ready = append(p.ready, index)
		}
	}

	for {
		p.start(flight)
		if p.flying == 0 {
			break
		}
		end := <-p.endings
		p.flying--
		p.take(flight, end)
	}
	p.units.Wait()
	return p.later, p.stopped
}

// start starts the units that are ready, as far as the limit on units at once allows,
// and none once the pass has stopped. A unit with no parent is ended at once, as not
// run.
func (p *pass) start(flight context.Context) {
	for len(p.ready) > 0 && p.flying < max(1, p.scan.runner.Concurrency) && flight.Err() == nil {
		index := p.ready[0]
		p.ready = p.ready[1:]
		unit := p.scan.results[index].Unit
		first := p.scan.waitedFor(index)
		if first.noParent != nil {
			p.leaveOut(flight, index, *first.noParent)
			continue
		}
		p.flying++
		p.units.Go(func() {
			ended, err := p.scan.runner.runUnit(flight, unit, first.incomplete)
			p.endings <- ending{index, ended, err}
		})
	}
}

// leaveOut ends a unit that has no parent as not run. A unit that the scan has left
// out before keeps that end.
func (p *pass) leaveOut(flight context.Context, index int, because Unit) {
	if p.scan.results[index].Ended.Outcome == store.NotRun {
		p.ended(index)
		return
	}
	ended, err := p.scan.runner.leaveOut(flight, p.scan.results[index].Unit, because)
	p.take(flight, ending{index, ended, err})
}

// take takes the end of a unit. A fault stops the pass, and so do expired credentials.
// What stopped the pass first decides: once flight has ended, for an earlier stop or
// because the caller's context ended, expired credentials change nothing, and a fault
// is kept as a later one.
func (p *pass) take(flight context.Context, end ending) {
	running := flight.Err() == nil
	if end.err != nil {
		if running {
			p.stopped = end.err
			p.stop()
		} else {
			p.later = append(p.later, end.err)
		}
		return
	}
	result := &p.scan.results[end.index]
	result.Ended = end.ended
	result.Attempts++
	if result.Attempts > 1 || !end.ended.Again && end.ended.Outcome != store.NotRun {
		p.scan.settle(end.index)
	}
	if running && errors.Is(end.ended.Cause, plugin.ErrCredentialsExpired) {
		p.stopped = fmt.Errorf("the unit of %s: %w", result.Unit.Collector.CollectorId, end.ended.Cause)
		p.stop()
	}
	p.ended(end.index)
}

// ended frees the units that waited for a unit which has ended in the pass.
func (p *pass) ended(index int) {
	delete(p.blocked, index)
	for _, dependent := range p.scan.dependents[index] {
		left, inPass := p.blocked[dependent]
		if !inPass {
			continue
		}
		p.blocked[dependent] = left - 1
		if left == 1 {
			p.ready = append(p.ready, dependent)
		}
	}
}

// leaveOut ends a unit in the store as not run, with the unit that gave it no parent
// as the reason.
func (r Runner) leaveOut(ctx context.Context, unit, because Unit) (Ended, error) {
	staging, _, err := r.begin(ctx, unit)
	if err != nil {
		return Ended{}, err
	}
	parent := because.Collector.CollectorId
	ended := Ended{Outcome: store.NotRun, Cause: fmt.Errorf("%w: the unit of %s was not complete", ErrNoParent, parent)}
	return r.end(ctx, staging, unit, ended, "the unit of "+parent+" gave it no parent")
}
