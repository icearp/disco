package engine

import (
	"errors"
	"fmt"

	"github.com/icearp/disco/internal/store"
)

// ErrBadRuns is the error of outcome rows that cannot be read against a plan: a row
// has an outcome that the engine does not know, or a row asks for a run of a unit that
// the plan does not hold.
var ErrBadRuns = errors.New("the outcome rows are not those of the plan")

// Rest returns the units that a resume of a scan runs, in the order of units. units
// is the plan of the whole scan, as [Plan] gives it, and runs holds the scan's outcome
// rows. Rest gives [ErrBadPlan] for units that cannot be run as one scan, and
// [ErrBadRuns] for rows that cannot be read against them.
//
// A resume runs each unit that has no outcome row, and each whose outcome is
// [store.Failed], [store.Partial] or [store.NotRun]. It also runs again each unit that
// one of those runs after, whatever its outcome was, and the units that such a unit
// runs after: a provider's session lists a child under the parents that the session
// itself has listed.
//
// A row of a unit that needs no run and that the plan does not hold is passed over.
func Rest(units []Unit, runs []store.UnitRun) ([]Unit, error) {
	s := &scan{results: make([]Result, len(units))}
	for index, unit := range units {
		s.results[index].Unit = unit
	}
	if err := s.link(); err != nil {
		return nil, err
	}

	type place struct{ serviceProviderName, collectorId, subAccountId, regionId string }
	at := make(map[place]int, len(units))
	wanted := make([]bool, len(units))
	for index, unit := range units {
		at[place{unit.ServiceProviderName, unit.Collector.CollectorId, unit.SubAccountId, unit.RegionId}] = index
		wanted[index] = true
	}
	for _, run := range runs {
		again, err := runsAgain(run.Outcome)
		if err != nil {
			return nil, fmt.Errorf("the row of %s in Sub Account %s and Region %q: %w",
				run.CollectorId, run.SubAccountId, run.RegionId, err)
		}
		index, planned := at[place{run.ServiceProviderName, run.CollectorId, run.SubAccountId, run.RegionId}]
		if again && !planned {
			return nil, fmt.Errorf("%w: %s in Sub Account %s and Region %q ended %s and is no unit of the plan now; start a new scan",
				ErrBadRuns, run.CollectorId, run.SubAccountId, run.RegionId, run.Outcome)
		}
		if planned {
			wanted[index] = again
		}
	}
	s.wantParents(wanted)

	var rest []Unit
	for index, unit := range units {
		if wanted[index] {
			rest = append(rest, unit)
		}
	}
	return rest, nil
}

// runsAgain reports whether a resume runs a unit with this outcome again, and gives
// ErrBadRuns for an outcome that is none of the store's.
func runsAgain(outcome store.Outcome) (bool, error) {
	switch outcome {
	case store.Failed, store.Partial, store.NotRun:
		return true, nil
	case store.Complete, store.Denied, store.NotEnabled, store.Unsupported:
		return false, nil
	default:
		return false, fmt.Errorf("%w: this version does not know the outcome %q", ErrBadRuns, outcome)
	}
}

// wantParents marks as wanted each unit that a wanted unit waits for, and the units
// that those wait for.
func (s *scan) wantParents(wanted []bool) {
	var children []int
	for index, is := range wanted {
		if is {
			children = append(children, index)
		}
	}
	for len(children) > 0 {
		last := len(children) - 1
		child := children[last]
		children = children[:last]
		for _, parent := range s.waits[child] {
			if !wanted[parent] {
				wanted[parent] = true
				children = append(children, parent)
			}
		}
	}
}
