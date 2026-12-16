package engine_test

import (
	"errors"
	"testing"

	"github.com/icearp/disco/internal/engine"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// ended returns the outcome row of a unit of the tests' provider.
func ended(collectorId, subAccountId, regionId string, outcome store.Outcome) store.UnitRun {
	return store.UnitRun{
		ServiceProviderName: provider, CollectorId: collectorId, SubAccountId: subAccountId, RegionId: regionId, Outcome: outcome,
	}
}

// planned returns the units of a catalog in the tests' Sub Account and the Regions
// named.
func planned(t *testing.T, regions []string, catalog ...plugin.Collector) []engine.Unit {
	t.Helper()

	places := []engine.Place{{SubAccountId: account, Regions: regions}}
	units, err := engine.Plan(1, plugin.Descriptor{ServiceProviderName: provider, Collectors: catalog}, places, engine.Only{})
	if err != nil {
		t.Fatalf("Plan gave the error %v", err)
	}
	return units
}

// TestAResumeRunsTheUnitsThatDidNotEnd covers "Scan resume" under "Operations" in the
// design, "`scan resume` runs the units of an interrupted scan that have no outcome or
// were cut short", and "What the engine leaves open" under "Unit outcomes": a resume
// runs a unit with no outcome row, and one that is Failed, Partial or NotRun.
func TestAResumeRunsTheUnitsThatDidNotEnd(t *testing.T) {
	t.Parallel()

	units := planned(t, []string{"r-1"},
		entry("a.complete", plugin.PerRegion), entry("a.failed", plugin.PerRegion), entry("a.denied", plugin.PerRegion),
		entry("a.partial", plugin.PerRegion), entry("a.off", plugin.PerRegion), entry("a.notrun", plugin.PerRegion),
		entry("a.unsupported", plugin.PerRegion), entry("a.norow", plugin.PerRegion))
	runs := []store.UnitRun{
		ended("a.complete", account, "r-1", store.Complete), ended("a.failed", account, "r-1", store.Failed),
		ended("a.denied", account, "r-1", store.Denied), ended("a.partial", account, "r-1", store.Partial),
		ended("a.off", account, "r-1", store.NotEnabled), ended("a.notrun", account, "r-1", store.NotRun),
		ended("a.unsupported", account, "r-1", store.Unsupported),
		// The rows of another Sub Account, of another Region and of another provider
		// are not this unit's. They need no run, and are passed over.
		ended("a.norow", "444455556666", "r-1", store.Complete), ended("a.norow", account, "r-2", store.Denied),
		{ServiceProviderName: "Other", CollectorId: "a.norow", SubAccountId: account, RegionId: "r-1", Outcome: store.Complete},
	}

	rest, err := engine.Rest(units, runs)
	if err != nil {
		t.Fatalf("Rest gave the error %v", err)
	}
	same(t, "the units to run", named(rest), []string{
		"a.failed " + account + " r-1", "a.partial " + account + " r-1",
		"a.notrun " + account + " r-1", "a.norow " + account + " r-1",
	})
}

// TestAResumeRunsTheParentsAgain covers "What the engine leaves open" under "Unit
// outcomes" in the design: a resume runs again each unit that a unit to run waits for,
// and the units that those wait for, in their own scope only.
func TestAResumeRunsTheParentsAgain(t *testing.T) {
	t.Parallel()

	units := planned(t, []string{"r-1", "r-2"},
		entry("a.one", plugin.PerRegion), entry("a.child", plugin.PerRegion, "a.one"),
		entry("a.grand", plugin.PerRegion, "a.child"), entry("a.other", plugin.PerRegion, "a.one"))
	var runs []store.UnitRun
	for _, unit := range units {
		outcome := store.Complete
		if unit.Collector.CollectorId == "a.grand" && unit.RegionId == "r-2" {
			outcome = store.Failed
		}
		runs = append(runs, ended(unit.Collector.CollectorId, account, unit.RegionId, outcome))
	}

	rest, err := engine.Rest(units, runs)
	if err != nil {
		t.Fatalf("Rest gave the error %v", err)
	}
	same(t, "the units to run", named(rest), []string{
		"a.one " + account + " r-2", "a.child " + account + " r-2", "a.grand " + account + " r-2",
	})

	// A parent is run again whatever its outcome was: one that was Denied has left
	// its child NotRun.
	units = planned(t, []string{"r-1"}, entry("a.one", plugin.PerRegion), entry("a.child", plugin.PerRegion, "a.one"))
	rest, err = engine.Rest(units, []store.UnitRun{
		ended("a.one", account, "r-1", store.Denied), ended("a.child", account, "r-1", store.NotRun),
	})
	if err != nil {
		t.Fatalf("Rest gave the error %v", err)
	}
	same(t, "the units to run after a parent was denied", named(rest), []string{"a.one " + account + " r-1", "a.child " + account + " r-1"})
}

// TestAResumeOfUnitsThatAreNoScan covers "What the engine leaves open" under "Unit
// outcomes" in the design: units that cannot be run as one scan have no rest.
func TestAResumeOfUnitsThatAreNoScan(t *testing.T) {
	t.Parallel()

	units := []engine.Unit{
		{ServiceProviderName: provider, Collector: entry("a.child", plugin.PerRegion, "a.one"), SubAccountId: account, RegionId: "r-1"},
	}

	if rest, err := engine.Rest(units, nil); !errors.Is(err, engine.ErrBadPlan) || rest != nil {
		t.Errorf("Rest gave %d units and the error %v, want none and engine.ErrBadPlan", len(rest), err)
	}
}

// TestAResumeOfRowsThatAreNotThePlans covers "What the engine leaves open" under "Unit
// outcomes" in the design: a row with an outcome that the engine does not know, and a
// row that asks for a run of a unit that the plan does not hold, give ErrBadRuns and
// no unit.
func TestAResumeOfRowsThatAreNotThePlans(t *testing.T) {
	t.Parallel()

	units := planned(t, []string{"r-1"}, entry("a.one", plugin.PerRegion))
	for name, row := range map[string]store.UnitRun{
		"AnOutcomeWithNoName":       ended("a.one", account, "r-1", ""),
		"AnOutcomeOfThePlugin":      ended("a.one", account, "r-1", "Canceled"),
		"AnOutcomeInAnotherCase":    ended("a.one", account, "r-1", "complete"),
		"AFailedUnitOfNoRegion":     ended("a.one", account, "r-2", store.Failed),
		"APartialUnitOfNoCollector": ended("a.gone", account, "r-1", store.Partial),
		"AUnitNotRunOfNoSubAccount": ended("a.one", "444455556666", "r-1", store.NotRun),
		"AFailedUnitOfNoProvider": {
			ServiceProviderName: "Other", CollectorId: "a.one", SubAccountId: account, RegionId: "r-1", Outcome: store.Failed,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if rest, err := engine.Rest(units, []store.UnitRun{row}); !errors.Is(err, engine.ErrBadRuns) || rest != nil {
				t.Errorf("Rest gave %d units and the error %v, want none and engine.ErrBadRuns", len(rest), err)
			}
		})
	}
}

// TestAParentThatFailsWhenItIsRunAgain covers "What the engine leaves open" under
// "Unit outcomes" in the design through the store: a parent that was complete, and
// fails when a resume runs it again for its child, keeps its complete row.
func TestAParentThatFailsWhenItIsRunAgain(t *testing.T) {
	t.Parallel()

	s := stage(t, nil, entry("a.one", plugin.PerRegion), entry("a.child", plugin.PerRegion, "a.one"))
	s.course.parts = map[string][]part{"a.child": {{end: plugin.ErrThrottled}}}
	if _, err := s.run(t.Context(), 1); err != nil {
		t.Fatalf("Run gave the error %v", err)
	}
	same(t, "the outcome rows", s.stored(), []string{"a.child r-1 Failed 2", "a.one r-1 Complete 1"})

	runs, err := s.store.UnitRuns(t.Context(), s.scanId)
	if err != nil {
		t.Fatalf("UnitRuns gave the error %v", err)
	}
	rest, err := engine.Rest(s.units, runs)
	if err != nil {
		t.Fatalf("Rest gave the error %v", err)
	}
	s.units, s.course = rest, &course{parts: map[string][]part{"a.one": {{end: plugin.ErrThrottled}}}}
	results, err := s.run(t.Context(), 1)
	if err != nil {
		t.Fatalf("Run of the rest gave the error %v", err)
	}

	same(t, "the results", ends(results), []string{"a.one r-1 Failed 2", "a.child r-1 NotRun 1"})
	same(t, "the outcome rows", s.stored(), []string{"a.child r-1 NotRun 3", "a.one r-1 Complete 3"})
}

// TestAResumedScan covers "Scan resume" under "Operations" in the design through the
// store: the rest of a scan runs under the scan's own ScanId, a parent that was
// complete is run again for its child, and a unit that ended for good is left alone.
func TestAResumedScan(t *testing.T) {
	t.Parallel()

	s := stage(t, nil, entry("a.one", plugin.PerRegion), entry("a.child", plugin.PerRegion, "a.one"), entry("a.other", plugin.PerRegion))
	s.course.parts = map[string][]part{"a.child": {{end: plugin.ErrThrottled}}}
	if _, err := s.run(t.Context(), 1); err != nil {
		t.Fatalf("Run gave the error %v", err)
	}
	same(t, "the outcome rows", s.stored(), []string{"a.child r-1 Failed 2", "a.one r-1 Complete 1", "a.other r-1 Complete 1"})

	runs, err := s.store.UnitRuns(t.Context(), s.scanId)
	if err != nil {
		t.Fatalf("UnitRuns gave the error %v", err)
	}
	rest, err := engine.Rest(s.units, runs)
	if err != nil {
		t.Fatalf("Rest gave the error %v", err)
	}
	s.units, s.course = rest, &course{parts: map[string][]part{}}
	results, err := s.run(t.Context(), 1)
	if err != nil {
		t.Fatalf("Run of the rest gave the error %v", err)
	}

	same(t, "the results", ends(results), []string{"a.one r-1 Complete 1", "a.child r-1 Complete 1"})
	same(t, "the outcome rows", s.stored(), []string{"a.child r-1 Complete 3", "a.one r-1 Complete 2", "a.other r-1 Complete 1"})
}
