package engine_test

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/engine"
	"github.com/icearp/disco/internal/redact"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// part is what a unit gives in one attempt: so many records, and then its error or,
// with none, the complete claim unless the part withholds it.
type part struct {
	records int
	end     error
	noClaim bool

	// marked has the records say that they are kept only while referenced.
	marked bool

	// whenCancelled says what a unit that is held gives when its context ends: the
	// context's error, unless the part has its end given all the same, or has the
	// stream break the contract with a record that is nil.
	whenCancelled reply

	// then, when it is set, runs when the context of a held unit has ended, before
	// the unit gives anything.
	then func()

	// atStart, when it is set, runs when the unit begins.
	atStart func()

	// breaks has the stream break the contract at once, with a record that is nil.
	breaks bool

	// silence is how long the unit waits before it gives anything, unless its context
	// ends first. It is for a test in a synctest bubble, where the clock is fake.
	silence time.Duration
}

// reply is what a held unit gives when its context ends.
type reply int

const (
	theContextsError reply = iota
	itsEnd
	aNilRecord
)

// course is a provider's session for the tests of a scan. A unit plays the parts that
// are filed under its collector and Region, as in "a.one r-1", or else under its
// collector: one part for each attempt, and the last one again after that. A unit with
// no parts gives one record and the claim.
type course struct {
	plugin.Session

	parts map[string][]part

	// gate, when it is set, holds each unit after it began: until the test sends on
	// gate, or the unit's context ends. The units of the collectors in free are not
	// held.
	gate chan struct{}
	free []string

	// failsIn names a Sub Account whose units with no parts of their own are denied
	// and give nothing.
	failsIn string

	mu sync.Mutex

	// began lists the units in the order they began, each as its collector and Region.
	began []string

	// flying counts the units between their beginning and their end, and most is the
	// highest count there was.
	flying, most int
}

// begin notes a unit's beginning and returns the part it plays.
func (c *course) begin(unit plugin.Unit) part {
	c.mu.Lock()
	defer c.mu.Unlock()

	name := unit.CollectorId + " " + unit.RegionId
	attempt := 0
	for _, before := range c.began {
		if before == name {
			attempt++
		}
	}
	c.began = append(c.began, name)
	c.flying++
	c.most = max(c.most, c.flying)
	parts, own := c.parts[name]
	if !own {
		parts = c.parts[unit.CollectorId]
	}
	if len(parts) == 0 && unit.SubAccountId == c.failsIn {
		return part{end: plugin.ErrAccessDenied}
	}
	if len(parts) == 0 {
		return part{records: 1}
	}
	return parts[min(attempt, len(parts)-1)]
}

func (c *course) end() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flying--
}

// inFlight returns the count of units between their beginning and their end.
func (c *course) inFlight() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.flying
}

// order returns the units in the order they began.
func (c *course) order() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.began)
}

func (c *course) Collect(ctx context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	return func(yield func(plugin.Record, error) bool) {
		played := c.begin(unit)
		defer c.end()

		if played.atStart != nil {
			played.atStart()
		}
		if played.breaks {
			yield(nil, nil)
			return
		}
		if played.silence > 0 {
			select {
			case <-time.After(played.silence):
			case <-ctx.Done():
				yield(nil, ctx.Err())
				return
			}
		}
		if c.gate != nil && !slices.Contains(c.free, unit.CollectorId) {
			select {
			case <-c.gate:
			case <-ctx.Done():
				if played.then != nil {
					played.then()
				}
				switch played.whenCancelled {
				case itsEnd:
					yield(nil, played.end)
				case aNilRecord:
					yield(nil, nil)
				case theContextsError:
					yield(nil, ctx.Err())
				}
				return
			}
		}
		for number := range played.records {
			resource := plugin.Resource{
				ResourceId:   fmt.Sprintf("%s/%s/%s/%d", unit.CollectorId, unit.SubAccountId, unit.RegionId, number),
				ResourceType: "T::" + unit.CollectorId, SubAccountId: unit.SubAccountId, RegionId: unit.RegionId,
				Properties: []byte(`{}`), KeepIfReferenced: played.marked,
			}
			if !yield(resource, nil) {
				return
			}
		}
		switch {
		case played.end != nil:
			yield(nil, played.end)
		case !played.noClaim:
			yield(plugin.Complete{}, nil)
		}
	}
}

// staged is the scene of a scan: a store, a scan that holds no lock, a course, and the units that Plan makes of a catalog in one Region,
// or in the Regions that a test names.
type staged struct {
	*played

	course *course
	units  []engine.Unit

	// into is the store that the scan writes: the scene's own, unless a test wraps it.
	into store.Store
}

func stage(t *testing.T, regions []string, catalog ...plugin.Collector) *staged {
	t.Helper()

	p := play(t)
	p.begin()
	if regions == nil {
		regions = []string{"r-1"}
	}
	places := []engine.Place{{SubAccountId: account, Regions: regions}}
	units, err := engine.Plan(p.scanId, plugin.Descriptor{ServiceProviderName: provider, Collectors: catalog}, places, engine.Only{})
	if err != nil {
		t.Fatalf("Plan gave the error %v", err)
	}
	return &staged{played: p, course: &course{parts: map[string][]part{}}, units: units, into: p.store}
}

// nextScan begins another scan of the same units, with a new course.
func (s *staged) nextScan() {
	s.t.Helper()

	s.begin()
	for at := range s.units {
		s.units[at].ScanId = s.scanId
	}
	s.course = &course{parts: map[string][]part{}}
}

// run runs the scan with a limit on units at once.
func (s *staged) run(ctx context.Context, concurrency int) ([]engine.Result, error) {
	s.t.Helper()

	var settled []engine.Result
	runner := engine.Runner{
		Redactor: redact.None{}, From: s.course, Into: s.into, Now: s.now, Concurrency: concurrency,
		Settled: func(result engine.Result) { settled = append(settled, result) },
	}
	results, err := runner.Run(ctx, s.units)
	// In every scan of these tests, each unit that ended is settled once, with its last
	// end.
	var ended []engine.Result
	for _, result := range results {
		if result.Attempts > 0 {
			ended = append(ended, result)
		}
	}
	got, want := ends(settled), ends(ended)
	slices.Sort(got)
	slices.Sort(want)
	same(s.t, "the settled units", got, want)
	return results, err
}

// ends returns each result as its collector, its Region, its outcome and its count of
// attempts. A unit that the scan did not come to has no outcome.
func ends(results []engine.Result) []string {
	lines := make([]string, 0, len(results))
	for _, result := range results {
		lines = append(lines, fmt.Sprintf("%s %s %s %d",
			result.Unit.Collector.CollectorId, result.Unit.RegionId, result.Ended.Outcome, result.Attempts))
	}
	return lines
}

// stored returns the outcome rows of the scan, each as its collector, its Region, its
// outcome and its count of attempts, in the order of collectors and Regions.
func (s *staged) stored() []string {
	s.t.Helper()

	runs, err := s.store.UnitRuns(s.t.Context(), s.scanId)
	if err != nil {
		s.t.Fatalf("UnitRuns gave the error %v", err)
	}
	lines := make([]string, 0, len(runs))
	for _, run := range runs {
		lines = append(lines, fmt.Sprintf("%s %s %s %d", run.CollectorId, run.RegionId, run.Outcome, run.Attempts))
	}
	slices.Sort(lines)
	return lines
}

// same fails the test unless two lists of lines are equal.
func same(t *testing.T, what string, got, want []string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Errorf("%s:\n%q\nwant\n%q", what, got, want)
	}
}

// TestAScanRunsEachUnitAfterTheUnitsItWaitsFor covers part 6 of "Provider plugin code
// structure" in the design, "Order and cycles": the core starts a unit when the units
// it waits for have ended, which are those of its RunsAfter collectors in its own
// scope.
func TestAScanRunsEachUnitAfterTheUnitsItWaitsFor(t *testing.T) {
	t.Parallel()

	s := stage(t, []string{"r-1", "r-2"},
		entry("s3.version", plugin.PerRegion, "s3.object"), entry("s3.object", plugin.PerRegion, "s3.bucket"),
		entry("s3.bucket", plugin.PerRegion), entry("iam.role", plugin.PerSubAccount))

	results, err := s.run(t.Context(), 3)
	if err != nil {
		t.Fatalf("Run gave the error %v", err)
	}
	order := s.course.order()
	for _, region := range []string{"r-1", "r-2"} {
		bucket, object := slices.Index(order, "s3.bucket "+region), slices.Index(order, "s3.object "+region)
		version := slices.Index(order, "s3.version "+region)
		if bucket < 0 || bucket >= object || object >= version {
			t.Errorf("the units began in the order %q, want in %s the bucket, then the object, then the version", order, region)
		}
	}
	want := []string{
		"iam.role  Complete 1",
		"s3.bucket r-1 Complete 1", "s3.bucket r-2 Complete 1", "s3.object r-1 Complete 1", "s3.object r-2 Complete 1",
		"s3.version r-1 Complete 1", "s3.version r-2 Complete 1",
	}
	got := ends(results)
	slices.Sort(got)
	same(t, "the results", got, want)
	same(t, "the outcome rows", s.stored(), want)
}

// TestAScanKeepsToItsLimit covers "Scan units" under "Scan and change semantics" in
// the design, "runs them with bounded concurrency": so many units run at once as the
// limit says, and no more, and less than one is one.
func TestAScanKeepsToItsLimit(t *testing.T) {
	t.Parallel()

	for _, limit := range []int{0, 1, 3} {
		t.Run(fmt.Sprintf("Of%d", limit), func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				s := stage(t, nil,
					entry("a.a", plugin.PerRegion), entry("a.b", plugin.PerRegion), entry("a.c", plugin.PerRegion),
					entry("a.d", plugin.PerRegion), entry("a.e", plugin.PerRegion))
				s.course.gate = make(chan struct{})
				var scan sync.WaitGroup
				scan.Go(func() {
					if _, err := s.run(t.Context(), limit); err != nil {
						t.Errorf("Run gave the error %v", err)
					}
				})

				want := max(1, limit)
				for left := 5; left > 0; left-- {
					synctest.Wait()
					if flying := s.course.inFlight(); flying != min(want, left) {
						t.Errorf("with %d units left, %d run at once, want %d", left, flying, min(want, left))
					}
					s.course.gate <- struct{}{}
				}
				scan.Wait()
			})
		})
	}
}

// TestAUnitWithNoParentIsNotRun covers the row of the table under "Unit outcomes" in
// the design for a unit that the core did not start, and "A parent unit that listed
// nothing because it failed" in part 6 of "Provider plugin code structure": the child
// is not run when no parent unit gave a record and one of them was not complete, the
// provider is not asked for it, and its outcome row names the parent unit.
func TestAUnitWithNoParentIsNotRun(t *testing.T) {
	t.Parallel()

	denied := []part{{end: plugin.ErrAccessDenied}}
	cases := []struct {
		name  string
		parts map[string][]part
		want  []string
	}{
		{"TheParentIsCompleteAndEmpty", map[string][]part{"a.one": {{}}}, []string{
			"a.one r-1 Complete 1", "a.two r-1 Complete 1", "a.child r-1 Complete 1", "a.grandchild r-1 Complete 1",
		}},
		{"OneParentIsEmptyAndTheOtherFailed", map[string][]part{"a.one": denied, "a.two": {{}}}, []string{
			"a.one r-1 Denied 1", "a.two r-1 Complete 1", "a.child r-1 NotRun 1", "a.grandchild r-1 NotRun 1",
		}},
		{"BothParentsFailed", map[string][]part{"a.one": denied, "a.two": denied}, []string{
			"a.one r-1 Denied 1", "a.two r-1 Denied 1", "a.child r-1 NotRun 1", "a.grandchild r-1 NotRun 1",
		}},
		{"BothParentsAreEmpty", map[string][]part{"a.one": {{}}, "a.two": {{}}}, []string{
			"a.one r-1 Complete 1", "a.two r-1 Complete 1", "a.child r-1 Complete 1", "a.grandchild r-1 Complete 1",
		}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			s := stage(t, nil, entry("a.one", plugin.PerRegion), entry("a.two", plugin.PerRegion),
				entry("a.child", plugin.PerRegion, "a.one", "a.two"), entry("a.grandchild", plugin.PerRegion, "a.child"))
			s.course.parts = one.parts

			results, err := s.run(t.Context(), 2)
			if err != nil {
				t.Fatalf("Run gave the error %v", err)
			}
			same(t, "the results", ends(results), one.want)
			stored := slices.Clone(one.want)
			slices.Sort(stored)
			same(t, "the outcome rows", s.stored(), stored)
			child := results[2]
			if child.Ended.Outcome != store.NotRun {
				return
			}
			if slices.Contains(s.course.order(), "a.child r-1") {
				t.Errorf("the provider was asked for the child, which was not to run: %q", s.course.order())
			}
			if !errors.Is(child.Ended.Cause, engine.ErrNoParent) || child.Ended.Again || !child.Ended.Stored {
				t.Errorf("the child ended as %+v, want the cause engine.ErrNoParent, not again, stored", child.Ended)
			}
			if text := s.rowError("a.child"); !strings.Contains(text, "a.one") || strings.Contains(text, "a.two") {
				t.Errorf("the child's outcome row has the error %q, want it to name the unit of a.one", text)
			}
		})
	}
}

// TestAUnitThatOnlyReadsWhatOthersNameIsRun covers "What `RunsAfter` holds" in part 6 of
// "Provider plugin code structure" in the design: the rule for a unit that is not run
// asks the parents only, and a unit is complete only if every unit it runs after was,
// parent or not.
func TestAUnitThatOnlyReadsWhatOthersNameIsRun(t *testing.T) {
	t.Parallel()

	denied := []part{{end: plugin.ErrAccessDenied}}
	cases := []struct {
		name    string
		parents []string
		parts   map[string][]part
		want    []string

		// named is the collector that the outcome row names as the reason.
		named string
	}{
		{"NoneIsAParentAndNoneGaveARecord", nil, map[string][]part{"a.names": denied, "a.parent": {{}}}, []string{
			"a.parent r-1 Complete 1", "a.names r-1 Denied 1", "a.reads r-1 Failed 2",
		}, "a.names"},
		{"TheOneThatNamesFailedBesideAParent", []string{"a.parent"}, map[string][]part{"a.names": denied}, []string{
			"a.parent r-1 Complete 1", "a.names r-1 Denied 1", "a.reads r-1 Failed 2",
		}, "a.names"},
		{"TheOneThatNamesFailedAndTheParentIsEmpty", []string{"a.parent"}, map[string][]part{"a.names": denied, "a.parent": {{}}}, []string{
			"a.parent r-1 Complete 1", "a.names r-1 Denied 1", "a.reads r-1 Failed 2",
		}, "a.names"},
		{"TheOneThatNamesFailedAndNoClaimWasMade", []string{"a.parent"}, map[string][]part{"a.names": denied, "a.reads": {{noClaim: true}}}, []string{
			"a.parent r-1 Complete 1", "a.names r-1 Denied 1", "a.reads r-1 Failed 2",
		}, "a.names"},
		{"BothFailed", []string{"a.parent"}, map[string][]part{"a.names": denied, "a.parent": denied}, []string{
			"a.parent r-1 Denied 1", "a.names r-1 Denied 1", "a.reads r-1 NotRun 1",
		}, "a.parent"},
		{"TheParentFailed", []string{"a.parent"}, map[string][]part{"a.parent": denied}, []string{
			"a.parent r-1 Denied 1", "a.names r-1 Complete 1", "a.reads r-1 NotRun 1",
		}, "a.parent"},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			reads := entry("a.reads", plugin.PerRegion, "a.names", "a.parent")
			reads.Parents = one.parents
			s := stage(t, nil, entry("a.parent", plugin.PerRegion), entry("a.names", plugin.PerRegion), reads)
			s.course.parts = one.parts

			results, err := s.run(t.Context(), 2)
			if err != nil {
				t.Fatalf("Run gave the error %v", err)
			}
			same(t, "the results", ends(results), one.want)
			if text := s.rowError("a.reads"); !strings.Contains(text, one.named) {
				t.Errorf("the outcome row has the error %q, want it to name the unit of %s", text, one.named)
			}
		})
	}
}

// TestAUnitWaitsForTheUnitsOfItsOwnScope covers "Which unit waits for which" in part 6
// of "Provider plugin code structure" in the design: a unit waits for the units of its
// RunsAfter collectors in the same scope, so a parent that failed in one Region leaves
// the child of another Region alone.
func TestAUnitWaitsForTheUnitsOfItsOwnScope(t *testing.T) {
	t.Parallel()

	s := stage(t, []string{"r-1", "r-2"}, entry("a.one", plugin.PerRegion), entry("a.child", plugin.PerRegion, "a.one"))
	s.course.parts = map[string][]part{"a.one r-2": {{end: plugin.ErrAccessDenied}}}

	results, err := s.run(t.Context(), 2)
	if err != nil {
		t.Fatalf("Run gave the error %v", err)
	}
	same(t, "the results", ends(results), []string{
		"a.one r-1 Complete 1", "a.one r-2 Denied 1", "a.child r-1 Complete 1", "a.child r-2 NotRun 1",
	})
}

// TestAUnitWaitsOnlyInItsOwnSubAccount covers "Which unit waits for which" in part 6 of
// "Provider plugin code structure" in the design, "in the same Sub Account": a parent
// that failed in one Sub Account leaves the child of another alone.
func TestAUnitWaitsOnlyInItsOwnSubAccount(t *testing.T) {
	t.Parallel()

	const other = "444455556666"
	s := stage(t, nil, entry("a.free", plugin.PerRegion))
	catalog := []plugin.Collector{entry("a.one", plugin.PerSubAccount), entry("a.child", plugin.PerSubAccount, "a.one")}
	places := []engine.Place{{SubAccountId: account}, {SubAccountId: other}}
	units, err := engine.Plan(s.scanId, plugin.Descriptor{ServiceProviderName: provider, Collectors: catalog}, places, engine.Only{})
	if err != nil {
		t.Fatalf("Plan gave the error %v", err)
	}
	s.units = units
	s.course.failsIn = other

	results, err := s.run(t.Context(), 2)
	if err != nil {
		t.Fatalf("Run gave the error %v", err)
	}
	var got []string
	for _, result := range results {
		got = append(got, fmt.Sprintf("%s %s %s", result.Unit.Collector.CollectorId, result.Unit.SubAccountId, result.Ended.Outcome))
	}
	same(t, "the results", got, []string{
		"a.one " + account + " Complete", "a.child " + account + " Complete",
		"a.one " + other + " Denied", "a.child " + other + " NotRun",
	})
}

// TestAParentWhoseWriteCouldNotStart covers "Children" in "Provider plugin code
// structure" in the design, "When a unit ends, the session keeps the fields of its
// items": a parent unit gave the child a parent when its records arrived, also where
// the store did not take them, so the child runs.
func TestAParentWhoseWriteCouldNotStart(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		parent []part
		order  []string
	}{
		"AfterARecord": {nil, []string{"a.one r-1", "a.child r-1", "a.one r-1", "a.child r-1"}},
		"AfterNothing": {[]part{{end: plugin.ErrAccessDenied}}, []string{"a.one r-1", "a.one r-1"}},
	}
	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := stage(t, nil, entry("a.one", plugin.PerRegion), entry("a.child", plugin.PerRegion, "a.one"))
			s.course.parts = map[string][]part{"a.one": one.parent}
			s.into = busy{s.store}

			results, err := s.run(t.Context(), 1)
			if err != nil {
				t.Fatalf("Run gave the error %v", err)
			}
			same(t, "the results", ends(results), []string{"a.one r-1 Failed 2", "a.child r-1 Failed 2"})
			same(t, "the order in which the units began", s.course.order(), one.order)
			same(t, "the outcome rows", s.stored(), []string{})
		})
	}
}

// TestAChildIsCompleteOnlyIfEachParentWas covers "Scan units" under "Scan and change
// semantics" in the design: a child "can be `Complete` only if each of those was". A
// child that lists under a parent unit that was not complete, and makes the complete
// claim all the same, is not complete, its children are not either, and nothing of it
// is read as deleted.
func TestAChildIsCompleteOnlyIfEachParentWas(t *testing.T) {
	t.Parallel()

	parents := map[string][]part{
		"AParentThatFailedBesideOneThatGaveARecord": {{end: plugin.ErrAccessDenied}},
		"AParentThatFailedAfterARecord":             {{records: 1, end: plugin.ErrAccessDenied}},
	}
	for name, parent := range parents {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			catalog := []plugin.Collector{
				entry("a.one", plugin.PerRegion), entry("a.two", plugin.PerRegion),
				entry("a.child", plugin.PerRegion, "a.one", "a.two"), entry("a.grandchild", plugin.PerRegion, "a.child"),
			}
			s := stage(t, nil, catalog...)
			s.course.parts = map[string][]part{"a.child": {{records: 2}}}
			if _, err := s.run(t.Context(), 2); err != nil {
				t.Fatalf("the scan that sets the scene gave the error %v", err)
			}

			// In the next scan a parent unit fails, and the child lists one resource less.
			s.nextScan()
			s.course.parts = map[string][]part{"a.one": parent, "a.child": {{records: 1}}}

			results, err := s.run(t.Context(), 2)
			if err != nil {
				t.Fatalf("Run gave the error %v", err)
			}
			if got := ends(results); got[2] != "a.child r-1 Failed 2" || got[3] != "a.grandchild r-1 Failed 2" {
				t.Errorf("the results are %q, want the child and its child Failed, each after two attempts", got)
			}
			if child := results[2].Ended; !errors.Is(child.Cause, engine.ErrEarlierNotComplete) {
				t.Errorf("the child ended as %+v, want the cause engine.ErrEarlierNotComplete", child)
			}
			if text := s.rowError("a.child"); !strings.Contains(text, "a.one") || strings.Contains(text, "a.two") {
				t.Errorf("the child's outcome row has the error %q, want it to name the unit of a.one", text)
			}
			changes, err := s.store.Changes(t.Context(), s.scanId)
			if err != nil {
				t.Fatalf("Changes gave the error %v", err)
			}
			for _, logged := range changes {
				if logged.ChangeType == change.Deleted {
					t.Errorf("the scan logged %s as deleted, and its unit was not complete", logged.ResourceId)
				}
			}
		})
	}
}

// rowError returns the error of a collector's outcome row.
func (s *staged) rowError(collectorId string) string {
	s.t.Helper()

	runs, err := s.store.UnitRuns(s.t.Context(), s.scanId)
	if err != nil {
		s.t.Fatalf("UnitRuns gave the error %v", err)
	}
	for _, run := range runs {
		if run.CollectorId == collectorId {
			return run.Error
		}
	}
	s.t.Fatalf("the scan has no outcome row of %s", collectorId)
	return ""
}

// TestTheRetryAtTheEndOfAScan covers "Retries" under "Operations" in the design: a
// unit that failed for a reason that may pass runs once more after every other unit
// has finished, no unit runs a third time, and the unit keeps the second outcome and
// a count of attempts. It also covers the table's row for a unit that was not run:
// "The child is started if a parent unit's retry gives it a parent".
func TestTheRetryAtTheEndOfAScan(t *testing.T) {
	t.Parallel()

	throttled := part{end: plugin.ErrThrottled}
	cases := []struct {
		name  string
		parts map[string][]part
		want  []string

		// order is the order in which the units begin.
		order []string
	}{
		{
			"AUnitThatPassesTheSecondTime",
			map[string][]part{"a.one": {throttled, {records: 1}}},
			[]string{"a.one r-1 Complete 2", "a.two r-1 Complete 1", "a.child r-1 Complete 2"},
			[]string{"a.one r-1", "a.two r-1", "a.one r-1", "a.child r-1"},
		},
		{
			"AUnitThatFailsTwice",
			map[string][]part{"a.one": {throttled}},
			[]string{"a.one r-1 Failed 2", "a.two r-1 Complete 1", "a.child r-1 NotRun 1"},
			[]string{"a.one r-1", "a.two r-1", "a.one r-1"},
		},
		{
			"AUnitThatIsNotTriedAgain",
			map[string][]part{"a.two": {{end: plugin.ErrAccessDenied}}},
			[]string{"a.one r-1 Complete 1", "a.two r-1 Denied 1", "a.child r-1 Complete 1"},
			[]string{"a.one r-1", "a.two r-1", "a.child r-1"},
		},
		{
			"AChildThatMadeNoClaim",
			map[string][]part{
				"a.one": {{records: 1, end: plugin.ErrThrottled}, {records: 1}}, "a.child": {{records: 1, noClaim: true}, {records: 1}},
			},
			[]string{"a.one r-1 Complete 2", "a.two r-1 Complete 1", "a.child r-1 Complete 2"},
			[]string{"a.one r-1", "a.two r-1", "a.child r-1", "a.one r-1", "a.child r-1"},
		},
		{
			"AChildThatClaimsUnderAParentThatIsNotComplete",
			map[string][]part{"a.one": {{records: 1, end: plugin.ErrThrottled}, {records: 1}}},
			[]string{"a.one r-1 Complete 2", "a.two r-1 Complete 1", "a.child r-1 Complete 2"},
			[]string{"a.one r-1", "a.two r-1", "a.child r-1", "a.one r-1", "a.child r-1"},
		},
		{
			"AChildThatLosesItsParent",
			map[string][]part{
				"a.one": {{records: 1, end: plugin.ErrThrottled}, throttled}, "a.child": {{records: 1, noClaim: true}},
			},
			[]string{"a.one r-1 Failed 2", "a.two r-1 Complete 1", "a.child r-1 NotRun 2"},
			[]string{"a.one r-1", "a.two r-1", "a.child r-1", "a.one r-1"},
		},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			s := stage(t, nil, entry("a.one", plugin.PerRegion), entry("a.two", plugin.PerRegion), entry("a.child", plugin.PerRegion, "a.one"))
			s.course.parts = one.parts

			results, err := s.run(t.Context(), 1)
			if err != nil {
				t.Fatalf("Run gave the error %v", err)
			}
			same(t, "the results", ends(results), one.want)
			same(t, "the order in which the units began", s.course.order(), one.order)
			stored := slices.Clone(one.want)
			slices.Sort(stored)
			same(t, "the outcome rows", s.stored(), stored)
		})
	}
}

// TestExpiredCredentialsStopAScan covers "Expired credentials" under "Operations" in
// the design: no new unit starts, the units in flight are cancelled and recorded as
// for a cancellation, finished units keep their results, and nothing is tried again.
func TestExpiredCredentialsStopAScan(t *testing.T) {
	t.Parallel()

	s := stage(t, nil, entry("a.fails", plugin.PerRegion), entry("a.expires", plugin.PerRegion, "a.fails"),
		entry("a.flies", plugin.PerRegion, "a.fails"), entry("a.never", plugin.PerRegion, "a.expires"))
	s.course.parts = map[string][]part{
		"a.fails": {{records: 1, end: plugin.ErrThrottled}}, "a.expires": {{end: plugin.ErrCredentialsExpired}},
	}
	// a.flies is held when it has begun, so it is in flight when a.expires ends.
	s.course.gate = make(chan struct{})
	s.course.free = []string{"a.fails", "a.expires"}

	results, err := s.run(t.Context(), 2)

	if !errors.Is(err, plugin.ErrCredentialsExpired) {
		t.Errorf("Run gave the error %v, want one that wraps plugin.ErrCredentialsExpired", err)
	}
	same(t, "the results", ends(results), []string{
		"a.fails r-1 Partial 1", "a.expires r-1 Failed 1", "a.flies r-1 Failed 1", "a.never r-1  0",
	})
	if flew := results[2].Ended; !errors.Is(flew.Cause, context.Canceled) {
		t.Errorf("the unit in flight ended as %+v, want the cause context.Canceled", flew)
	}
	if slices.Contains(s.course.order(), "a.never r-1") {
		t.Errorf("a unit began after the credentials expired: %q", s.course.order())
	}
	same(t, "the outcome rows", s.stored(), []string{"a.expires r-1 Failed 1", "a.fails r-1 Partial 1", "a.flies r-1 Failed 1"})
}

// TestWhatStoppedAScanFirstDecides covers "Exit code when several apply" in the
// design's table of decisions, "What stopped the scan first decides", and "What the
// engine leaves open": Run's error has the first reason of the stop and not what a
// unit answered afterwards, but for a fault, which is never lost.
func TestWhatStoppedAScanFirstDecides(t *testing.T) {
	t.Parallel()

	expired := plugin.ErrCredentialsExpired
	cases := []struct {
		name string

		// first is the part of the unit that ends at once, and flies that of the unit
		// that is held until the scan cancels it. interrupts names the one of the two
		// whose hook is the caller's interrupt: first interrupts when it begins, and
		// flies when the scan has cancelled it.
		first, flies part
		interrupts   string

		want, wantNot []error
	}{
		{
			"ExpiredCredentialsThenAnInterrupt",
			part{end: expired},
			part{},
			"flies",
			[]error{expired},
			[]error{context.Canceled},
		},
		{
			"ExpiredCredentialsThenAFault",
			part{end: expired},
			part{whenCancelled: aNilRecord},
			"",
			[]error{expired, engine.ErrBrokenStream},
			[]error{context.Canceled},
		},
		{
			"AFaultThenExpiredCredentials",
			part{breaks: true},
			part{end: expired, whenCancelled: itsEnd},
			"",
			[]error{engine.ErrBrokenStream},
			[]error{expired, context.Canceled},
		},
		{
			"AFaultThenAnInterrupt",
			part{breaks: true},
			part{},
			"flies",
			[]error{engine.ErrBrokenStream},
			[]error{context.Canceled},
		},
		{
			"AnInterruptThenExpiredCredentials",
			part{},
			part{end: expired, whenCancelled: itsEnd},
			"first",
			[]error{context.Canceled},
			[]error{expired},
		},
		{
			"AnInterruptThenAFault",
			part{},
			part{whenCancelled: aNilRecord},
			"first",
			[]error{context.Canceled, engine.ErrBrokenStream},
			[]error{expired},
		},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			switch one.interrupts {
			case "first":
				one.first.atStart = interrupt
			case "flies":
				one.flies.then = interrupt
			}
			s := stage(t, nil, entry("a.first", plugin.PerRegion), entry("a.flies", plugin.PerRegion))
			s.course.parts = map[string][]part{"a.first": {one.first}, "a.flies": {one.flies}}
			s.course.gate = make(chan struct{})
			s.course.free = []string{"a.first"}

			_, err := s.run(ctx, 2)

			for _, want := range one.want {
				if !errors.Is(err, want) {
					t.Errorf("Run gave the error %v, want it to wrap %v", err, want)
				}
			}
			for _, wantNot := range one.wantNot {
				if errors.Is(err, wantNot) {
					t.Errorf("Run gave the error %v, want it not to wrap %v", err, wantNot)
				}
			}
		})
	}
}

// TestACancelledScan covers "Cancellation" under "Operations" in the design: the first
// interrupt stops new units and cancels those in flight, which are recorded.
func TestACancelledScan(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := stage(t, nil, entry("a.flies", plugin.PerRegion), entry("a.never", plugin.PerRegion, "a.flies"))
		s.course.gate = make(chan struct{})
		ctx, cancel := context.WithCancel(t.Context())
		var results []engine.Result
		var err error
		var scan sync.WaitGroup
		scan.Go(func() { results, err = s.run(ctx, 2) })

		synctest.Wait()
		cancel()
		scan.Wait()

		if !errors.Is(err, context.Canceled) {
			t.Errorf("Run gave the error %v, want one that wraps context.Canceled", err)
		}
		same(t, "the results", ends(results), []string{"a.flies r-1 Failed 1", "a.never r-1  0"})
		if flew := results[0].Ended; !errors.Is(flew.Cause, context.Canceled) || flew.Again {
			t.Errorf("the unit in flight ended as %+v, want the cause context.Canceled and not again", flew)
		}
		same(t, "the outcome rows", s.stored(), []string{"a.flies r-1 Failed 1"})
	})
}

// TestAScanDropsWhatNothingRefersTo covers "The core applies the in-use rule" under
// "Provider plugin code structure" in the design: a marked record goes at the end of a
// scan, when every unit has ended, also one that ran in the second pass. A scan that was
// stopped drops nothing, because not all of its references have come.
func TestAScanDropsWhatNothingRefersTo(t *testing.T) {
	t.Parallel()

	refused := fmt.Errorf("the session: %w", plugin.ErrCredentialsExpired)
	for name, test := range map[string]struct {
		last  []part
		error error
		kept  bool
	}{
		"AScanThatEnds":        {last: []part{{}}},
		"AUnitThatFails":       {last: []part{{end: plugin.ErrAccessDenied}}},
		"AMarkOfTheSecondPass": {last: []part{{end: plugin.ErrUnavailable}, {records: 1, marked: true}}},
		"AScanThatIsStopped":   {last: []part{{end: refused}}, error: plugin.ErrCredentialsExpired, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := stage(t, nil, entry("a.marked", plugin.PerRegion), entry("b.last", plugin.PerRegion, "a.marked"))
			s.course.parts["a.marked"] = []part{{records: 1, marked: true}}
			s.course.parts["b.last"] = test.last
			if _, err := s.run(t.Context(), 1); !errors.Is(err, test.error) {
				t.Fatalf("Run gave the error %v, want %v", err, test.error)
			}
			for collector, want := range map[string]bool{"a.marked": test.kept, "b.last": false} {
				_, kept, err := s.store.Current(t.Context(), provider, collector+"/"+account+"/r-1/0")
				if err != nil || kept != want {
					t.Errorf("the store has the record of %s: %t, with the error %v, want %t", collector, kept, err, want)
				}
			}
		})
	}
}

// TestADropThatFails covers the end of [engine.Runner.Run]: a scan whose store cannot drop
// what nothing refers to gives the error, and gives its locks up.
func TestADropThatFails(t *testing.T) {
	t.Parallel()

	s := stage(t, nil, entry("a.one", plugin.PerRegion))
	s.into = undroppable{s.store}
	if _, err := s.run(t.Context(), 1); !errors.Is(err, errDisk) {
		t.Errorf("Run gave the error %v, want %v", err, errDisk)
	}
	if err := s.store.Heartbeat(t.Context(), s.scanId, s.now()); !errors.Is(err, store.ErrNoLock) {
		t.Errorf("a heartbeat after the scan gave %v, want ErrNoLock", err)
	}
}

// undroppable is a store that cannot drop what nothing refers to.
type undroppable struct{ store.Store }

func (undroppable) DropUnreferenced(context.Context, int64, time.Time) error { return errDisk }

// TestAFaultStopsAScan covers "What the engine leaves open" under "Unit outcomes" in
// the design: an error of RunUnit is where the scan cannot go on, so the scan starts
// no further unit and gives the error.
func TestAFaultStopsAScan(t *testing.T) {
	t.Parallel()

	s := stage(t, nil, entry("a.one", plugin.PerRegion), entry("a.two", plugin.PerRegion))
	s.course.parts = map[string][]part{"a.one": {{atStart: func() {
		if err := s.store.Unlock(t.Context(), s.scanId); err != nil {
			t.Errorf("Unlock gave the error %v", err)
		}
	}}}}

	results, err := s.run(t.Context(), 1)
	if !errors.Is(err, store.ErrNoLock) {
		t.Errorf("Run gave the error %v, want store.ErrNoLock", err)
	}
	same(t, "the results", ends(results), []string{"a.one r-1  0", "a.two r-1  0"})
	same(t, "the order in which the units began", s.course.order(), []string{"a.one r-1"})
}

// TestAUnitFreedByAUnitThatStaysNotRun covers the table's row for a unit that was not
// run, "The child is started if a parent unit's retry gives it a parent", for a unit
// that waits for two: one stays not run, and the retry of the other gives a record.
// The unit then runs, and is not complete under the one that was not run.
func TestAUnitFreedByAUnitThatStaysNotRun(t *testing.T) {
	t.Parallel()

	s := stage(t, nil, entry("a.dead", plugin.PerRegion), entry("a.child", plugin.PerRegion, "a.dead"),
		entry("a.late", plugin.PerRegion), entry("a.grand", plugin.PerRegion, "a.child", "a.late"))
	s.course.parts = map[string][]part{
		"a.dead": {{end: plugin.ErrAccessDenied}}, "a.late": {{end: plugin.ErrThrottled}, {records: 1}},
	}

	results, err := s.run(t.Context(), 1)
	if err != nil {
		t.Fatalf("Run gave the error %v", err)
	}
	same(t, "the results", ends(results), []string{
		"a.dead r-1 Denied 1", "a.child r-1 NotRun 1", "a.late r-1 Complete 2", "a.grand r-1 Failed 2",
	})
}

// TestAFaultInTheSecondPass covers "What the engine leaves open" under "Unit outcomes"
// in the design: a run that ended in a fault is no end, so a unit whose second run
// ended in one keeps the end of its first, and the fault is Run's error.
func TestAFaultInTheSecondPass(t *testing.T) {
	t.Parallel()

	s := stage(t, nil, entry("a.one", plugin.PerRegion))
	s.course.parts = map[string][]part{"a.one": {{end: plugin.ErrThrottled}, {breaks: true}}}

	results, err := s.run(t.Context(), 1)
	if !errors.Is(err, engine.ErrBrokenStream) {
		t.Errorf("Run gave the error %v, want engine.ErrBrokenStream", err)
	}
	same(t, "the results", ends(results), []string{"a.one r-1 Failed 1"})
	if kept := results[0].Ended; !errors.Is(kept.Cause, plugin.ErrThrottled) {
		t.Errorf("the unit's end is %+v, want that of its first attempt, which was throttled", kept)
	}
}

// TestTheClocksOfAScanStandWhileAUnitIsStaged covers "Time-outs" under "Operations" in
// the design, "The clock runs only while the core is ready to read", and "Time-outs
// measure the plugin" under "Transports": while the core stages a record of one unit,
// the lines of the others may wait in a shared pipe, so no unit's clock runs then. The
// clock of each case is fake.
//
// Four units run, three at once. a.busy and a.second give records that the store is
// slow to stage. a.first is silent for a second and gives nothing, and a.quiet runs
// after it, so that it begins while a.busy is staged. a.quiet is silent for a while and
// gives one record.
func TestTheClocksOfAScanStandWhileAUnitIsStaged(t *testing.T) {
	t.Parallel()

	const timeout = time.Minute
	cases := []struct {
		name string

		// busy is the part of a.busy and second that of a.second, and staging is how
		// long the store takes to stage a record. silence is that of a.quiet.
		busy, second part
		staging      time.Duration
		silence      time.Duration

		// quiet is how a.quiet ends, and took is how long the scan takes.
		quiet string
		took  time.Duration
	}{
		{
			// The silence is longer than the time-out, and the core stages all the while.
			"TheCoreStagesAllTheWhile",
			part{records: 4},
			part{},
			timeout, 3 * timeout,
			"a.quiet r-1 Complete 1", 4*timeout + time.Second,
		},
		{
			// a.quiet begins while a record is staged, and its clock does not run yet.
			"AUnitBeginsWhileARecordIsStaged",
			part{records: 2},
			part{},
			2 * timeout, 3 * timeout,
			"a.quiet r-1 Complete 1", 5*timeout + time.Second,
		},
		{
			// The core stages for one time-out. The clock of a.quiet runs after that, for
			// a whole time-out, and once more when the unit is tried again.
			"TheCoreStagesForAWhile",
			part{records: 1},
			part{},
			timeout, 5 * timeout,
			"a.quiet r-1 Failed 2", 3 * timeout,
		},
		{
			// The clock of a.quiet runs for 39 seconds, stands for a minute, and has 21
			// seconds left. The second attempt has a whole time-out.
			"TheClockKeepsWhatItCounted",
			part{records: 1, silence: 40 * time.Second},
			part{},
			timeout, 5 * timeout,
			"a.quiet r-1 Failed 2", 3*timeout + time.Second,
		},
		{
			// a.busy is staged for two minutes, and a.second from 1:30 to 3:30. The clock
			// of a.quiet runs when both have ended, and not when the first has.
			"TwoRecordsAreStagedAtOnce",
			part{records: 1},
			part{records: 1, silence: 90 * time.Second},
			2 * timeout, 10 * timeout,
			"a.quiet r-1 Failed 2", 5*timeout + 30*time.Second,
		},
		{
			"TheCoreStagesNothing",
			part{},
			part{},
			0, 5 * timeout,
			"a.quiet r-1 Failed 2", 2*timeout + time.Second,
		},
		{
			"TheSilenceIsShort",
			part{},
			part{},
			0, timeout - 2*time.Second,
			"a.quiet r-1 Complete 1", timeout - time.Second,
		},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				s := stage(t, nil, entry("a.busy", plugin.PerRegion), entry("a.first", plugin.PerRegion),
					entry("a.quiet", plugin.PerRegion, "a.first"), entry("a.second", plugin.PerRegion))
				s.course.parts = map[string][]part{
					"a.busy": {one.busy}, "a.second": {one.second}, "a.first": {{silence: time.Second}}, "a.quiet": {{records: 1, silence: one.silence}},
				}
				runner := engine.Runner{
					Redactor: redact.None{}, From: s.course, Into: slow{s.store, one.staging}, Now: s.now, Concurrency: 3, UnitTimeout: timeout,
				}

				began := time.Now()
				results, err := runner.Run(t.Context(), s.units)
				if err != nil {
					t.Fatalf("Run gave the error %v", err)
				}
				same(t, "the results", ends(results), []string{
					"a.busy r-1 Complete 1", "a.first r-1 Complete 1", one.quiet, "a.second r-1 Complete 1",
				})
				if took := time.Since(began); took != one.took {
					t.Errorf("the scan took %s, want %s", took, one.took)
				}
			})
		})
	}
}

// TestUnitsThatCannotBeRunInAnOrder covers "Order and cycles" in part 6 of "Provider
// plugin code structure" in the design for units that Plan did not make: units that
// wait for each other, two units of one scope, and a unit that runs after a collector
// with no unit in its scope are refused before any unit runs.
func TestUnitsThatCannotBeRunInAnOrder(t *testing.T) {
	t.Parallel()

	unit := func(id string, runsAfter ...string) engine.Unit {
		return engine.Unit{ServiceProviderName: provider, Collector: entry(id, plugin.PerRegion, runsAfter...), SubAccountId: account, RegionId: "r-1"}
	}
	ofAnotherScan := unit("a.one")
	ofAnotherScan.ScanId = 1
	plans := map[string][]engine.Unit{
		"UnitsOfTwoScans":           {unit("a.free"), ofAnotherScan},
		"UnitsThatWaitForEachOther": {unit("a.free"), unit("a.one", "a.two"), unit("a.two", "a.one")},
		"TwoUnitsOfOneScope":        {unit("a.free"), unit("a.one"), unit("a.one")},
		"AUnitWhoseParentHasNoUnit": {unit("a.free"), unit("a.child", "a.one")},
	}
	for name, units := range plans {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := stage(t, nil, entry("a.free", plugin.PerRegion))
			for at := range units {
				units[at].ScanId += s.scanId
			}
			s.units = units

			_, err := s.run(t.Context(), 1)
			if !errors.Is(err, engine.ErrBadPlan) {
				t.Errorf("Run gave the error %v, want engine.ErrBadPlan", err)
			}
			if began := s.course.order(); len(began) != 0 {
				t.Errorf("the units %q began, want none", began)
			}
		})
	}
}

// A front end shows the units as they end, so a unit is settled as soon as its end is
// its last: before the next unit begins for one that is not tried again, and after its
// second end for one that is, whatever that end is. A unit that was left out is not
// covered here: it is settled at the end.
func TestAUnitIsSettledWhenItWillNotRunAgain(t *testing.T) {
	t.Parallel()

	throttled := part{end: plugin.ErrThrottled}
	for name, one := range map[string]struct {
		parts map[string][]part
		want  []string
	}{
		"PassesTheSecondTime": {
			map[string][]part{"a.one": {throttled, {records: 1}}},
			[]string{"a.two after 2", "a.three after 3", "a.one after 4"},
		},
		"FailsTwice": {
			map[string][]part{"a.one": {throttled}, "a.two": {throttled}},
			[]string{"a.three after 3", "a.one after 4", "a.two after 5"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := stage(t, nil, entry("a.one", plugin.PerRegion), entry("a.two", plugin.PerRegion), entry("a.three", plugin.PerRegion))
			s.course.parts = one.parts
			var begunBefore []string
			runner := engine.Runner{Redactor: redact.None{}, From: s.course, Into: s.into, Now: s.now, Settled: func(result engine.Result) {
				begunBefore = append(begunBefore, fmt.Sprintf("%s after %d", result.Unit.Collector.CollectorId, len(s.course.order())))
			}}
			if _, err := runner.Run(t.Context(), s.units); err != nil {
				t.Fatalf("Run gave the error %v", err)
			}
			same(t, "the settled units, with how many had begun", begunBefore, one.want)
		})
	}
}
