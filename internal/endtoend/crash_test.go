// The crash test runs under the race detector in the full suite only: the Makefile, at
// its test targets, says why.

//go:build !race || full

package endtoend_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
	"github.com/icearp/disco/plugin"
)

// The scans that the crash test kills: two Sub Accounts of three Regions each, so six
// units, each of crashThings resources.
const (
	crashSubAccounts = 2
	crashRegions     = 3
	crashThings      = 100

	// crashRecords is how many records the plugin yields in a whole scan: each unit's
	// resources and its complete claim.
	crashRecords = crashSubAccounts * crashRegions * (crashThings + 1)

	// chains is how many chains of runs the test makes at once, each on a file of its
	// own. Together they make 200 kills.
	chains = 4

	// kills is how many kills must land in a chain: runs that a kill ended before the
	// run did.
	kills = 50

	// maxRuns is how many runs a chain makes, at most, for its kills to land. A kill
	// lands in most runs: its time or its count falls in the first four fifths of what
	// a whole scan takes.
	maxRuns = 4 * kills

	// runLimit is how long one run of the core may take before the test takes it for
	// hung.
	runLimit = 2 * time.Minute

	// seedVariable holds the seed of the test's random choices, to run the same
	// choices again.
	seedVariable = "DISCO_TEST_SEED"
)

// TestAScanKilledAtRandomPoints is the crash test of build step 1, in "Build order",
// and measure 7 of "Crash safety" under "Operations": a test kills the plugin and the
// core at random points, hundreds of times; each time the file passes the integrity
// check and shows no half-written unit, and a scan that nothing kills then ends
// complete in the same file, with the resources that the fake provider holds.
//
// The test makes chains of runs at once. The runs of a chain share one database file.
// Each run starts a new scan, with the core's clock moved on past store.StaleAfter, so
// that the scan locks which a killed core left behind are stale. A random half of the
// runs has the core killed after a random time, which falls over the length of one
// whole scan, and the other half has the plugin kill itself after a random number of
// records, which falls over the records of one whole scan. A chain makes runs until
// kills of them have been killed.
//
// A run that nothing killed must succeed, and leave its scan ended with a complete
// unit in every place, and a chain ends with such a run. A core whose plugin died must
// end by itself and leave no scan running. No run may report a data race.
func TestAScanKilledAtRandomPoints(t *testing.T) {
	t.Parallel()

	seed, core := seedOf(t), program(t)
	for chain := range uint64(chains) {
		t.Run(fmt.Sprintf("chain %d", chain+1), func(t *testing.T) {
			t.Parallel()

			random := rand.New(rand.NewPCG(seed, chain)) //nolint:gosec // chance picks the kills, it guards nothing
			c := crashing{t: t, core: core, file: filepath.Join(t.TempDir(), "disco.db")}
			c.chain(random)
		})
	}
}

// chain makes the runs of one chain.
func (c *crashing) chain(random *rand.Rand) {
	// One whole scan, which nothing kills, measures how long a run takes from its
	// readyLine on.
	whole := c.mustRun()
	c.check()
	c.allComplete()
	c.t.Logf("a whole scan took %s", whole)

	killed := map[string]int{}
	landed, run := 0, 0
	for ; landed < kills; run++ {
		if run == maxRuns {
			c.t.Fatalf("%d of %d runs were killed, want %d; killed: %v", landed, run, kills, killed)
		}
		kill := killing{victim: "the core", after: time.Duration(random.Int64N(int64(whole) * 5 / 4))}
		if random.IntN(2) == 0 {
			kill = killing{victim: "the plugin", records: random.IntN(crashRecords * 5 / 4)}
		}
		ran := c.run(kill)
		if !ran.killed && ran.err != nil {
			c.t.Fatalf("run %d: a scan which nothing killed failed: %v\n%s", run, ran.err, ran.stderr)
		}
		if ran.killed {
			killed[kill.victim]++
			landed++
		}
		c.check()
		switch {
		case !ran.killed:
			// Nothing stopped the run, so the scan it started has ended with every
			// unit complete.
			c.allComplete()
		case kill.victim == "the plugin":
			c.coreEndedItself(ran)
		}
		if c.t.Failed() {
			c.t.Fatalf("run %d: after a scan with %s:\n%s", run, kill, ran.stderr)
		}
	}
	c.t.Logf("killed: %v, in %d runs", killed, run)
	if killed["the core"] == 0 || killed["the plugin"] == 0 {
		c.t.Errorf("killed %v; want each of the core and the plugin killed at least once", killed)
	}

	// The file that the kills left still takes a scan: one that nothing kills ends
	// with every unit complete.
	c.mustRun()
	c.check()
	c.allComplete()
}

// seedOf gives the seed of seedVariable, or a new one, and logs it.
func seedOf(t *testing.T) uint64 {
	t.Helper()
	seed := uint64(time.Now().UnixNano())
	if text := os.Getenv(seedVariable); text != "" {
		var err error
		if seed, err = strconv.ParseUint(text, 10, 64); err != nil {
			t.Fatalf("%s: %v", seedVariable, err)
		}
	}
	t.Logf("seed %d; %s=%d makes the same choices", seed, seedVariable, seed)
	return seed
}

// crashing is the state of the crash test: the core, the database file, and how far
// the core's clock has been moved on.
type crashing struct {
	t     *testing.T
	core  string
	file  string
	ahead time.Duration
}

// ran is what became of one run of the core.
type ran struct {
	killed bool
	err    error
	stderr string

	// took is the time from the core's readyLine to its end.
	took time.Duration
}

// scan gives the arguments with which each run starts a scan.
func scan() []string {
	return []string{
		"start",
		fakeprovider.SubAccountsOption + "=" + strconv.Itoa(crashSubAccounts),
		fakeprovider.RegionsOption + "=" + strconv.Itoa(crashRegions),
		fakeprovider.ThingsOption + "=" + strconv.Itoa(crashThings),
	}
}

// mustRun runs a scan with nothing killed, and fails the test where the scan fails. It
// returns the time that the run took from its readyLine on.
func (c *crashing) mustRun() time.Duration {
	c.t.Helper()
	got := c.run(killing{})
	if got.err != nil {
		c.t.Fatalf("a scan which nothing killed failed: %v\n%s", got.err, got.stderr)
	}
	return got.took
}

// killing is what one run kills: the core at a time after its readyLine, the plugin as
// it is about to yield one record more than records, or nothing, for the victim "".
type killing struct {
	victim  string
	after   time.Duration
	records int
}

func (k killing) String() string {
	switch k.victim {
	case "the core":
		return fmt.Sprintf("the core killed after %s", k.after)
	case "the plugin":
		return fmt.Sprintf("the plugin killed after %d records", k.records)
	}
	return "nothing killed"
}

// run has the core start one scan, with its clock moved on past store.StaleAfter, and
// kills what kill says. A run counts as killed only when its victim died of the kill.
func (c *crashing) run(kill killing) ran {
	c.t.Helper()
	c.ahead += store.StaleAfter + time.Minute
	ctx, cancel := context.WithTimeout(c.t.Context(), runLimit)
	defer cancel()
	core := exec.CommandContext(ctx, c.core, append([]string{c.file}, scan()...)...) //nolint:gosec // running the command is the test
	core.Env = append(os.Environ(), clockVariable+"="+c.ahead.String(), noExitWait())
	if kill.victim == "the plugin" {
		core.Env = append(core.Env, deathVariable+"="+strconv.Itoa(kill.records))
	}
	var stderr bytes.Buffer
	core.Stderr = &stderr
	stdout, err := core.StdoutPipe()
	if err != nil {
		c.t.Fatal(err)
	}
	if err = core.Start(); err != nil {
		c.t.Fatal(err)
	}
	// A core that fails before it is ready closes its stdout, and its error is read below.
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		c.t.Fatal(err)
	}
	if err == nil && line != readyLine+"\n" {
		c.t.Fatalf("the core wrote %q, want %q", line, readyLine)
	}
	ready := time.Now()
	if kill.victim == "the core" {
		done := make(chan struct{})
		timer := time.AfterFunc(kill.after, func() {
			defer close(done)
			if failed := core.Process.Kill(); failed != nil && !errors.Is(failed, os.ErrProcessDone) {
				c.t.Errorf("kill the core: %v", failed)
			}
		})
		defer func() {
			// A timer that Stop does not stop has begun its kill: wait for it to end.
			if !timer.Stop() {
				<-done
			}
		}()
	}
	err = core.Wait()
	took := time.Since(ready)
	if ctx.Err() != nil {
		c.t.Fatalf("the scan did not end within %s:\n%s", runLimit, stderr.String())
	}
	got := ran{err: err, stderr: stderr.String(), took: took}
	if strings.Contains(got.stderr, raceReport) {
		c.t.Fatalf("the scan reported a data race:\n%s", got.stderr)
	}
	switch kill.victim {
	case "the core":
		status, ok := core.ProcessState.Sys().(syscall.WaitStatus)
		got.killed = ok && status.Signaled() && status.Signal() == syscall.SIGKILL
	case "the plugin":
		got.killed = strings.Contains(got.stderr, dyingLine)
	}
	return got
}

// raceReport begins the report that the race detector writes on stderr when it finds a
// data race.
const raceReport = "WARNING: DATA RACE"

// noExitWait gives the GORACE setting that has a program built with the race detector
// exit at once. By default it waits a second as it exits, for the report of a race that
// another goroutine may still be writing; a race it found before is reported then
// already. Each run starts two such programs, the core and the plugin, which inherits
// the setting, so the wait would add minutes to the test. The setting is added to any
// that GORACE holds, and does nothing in a program built without the race detector.
func noExitWait() string {
	return "GORACE=" + strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0")
}

// coreEndedItself checks a run whose plugin died: the core ended by itself, with 0 or
// with 1 as an error has it end, and not as a panic or a signal ends it, and it left
// its scan no longer running.
func (c *crashing) coreEndedItself(of ran) {
	c.t.Helper()
	var exit *exec.ExitError
	if of.err != nil && (!errors.As(of.err, &exit) || exit.ExitCode() != 1) {
		c.t.Errorf("the core whose plugin died did not end by itself: %v", of.err)
	}
	db := c.read()
	defer db.Close() //nolint:errcheck // read only
	var scanId int64
	var state string
	if err := db.QueryRowContext(c.t.Context(), `SELECT ScanId, State FROM Scan ORDER BY ScanId DESC LIMIT 1`).Scan(&scanId, &state); err != nil {
		c.t.Fatal(err)
	}
	if state == string(store.ScanRunning) {
		c.t.Errorf("the core whose plugin died left scan %d %s", scanId, state)
	}
}

// written lists what each scan wrote of each resource: a resource's first and last
// sighting and its deletion, its versions, and its changes. A unit writes all of them
// in the transaction that writes its outcome row.
const written = `
WITH Written (What, ResourceKey, ScanId) AS (
  SELECT 'first sighting', ResourceKey, FirstSeenScanId FROM Resource
  UNION ALL SELECT 'last sighting', ResourceKey, LastSeenScanId FROM Resource
  UNION ALL SELECT 'deletion', ResourceKey, DeletedScanId FROM Resource WHERE DeletedScanId IS NOT NULL
  UNION ALL SELECT 'version', ResourceKey, ValidFromScanId FROM ResourceVersion
  UNION ALL SELECT 'end of a version', ResourceKey, ValidToScanId FROM ResourceVersion WHERE ValidToScanId IS NOT NULL
  UNION ALL SELECT 'change ' || ChangeType, ResourceKey, ScanId FROM Change
)`

// check is the test's check of the file after each run: SQLite's integrity check, as
// `db check` runs it, and no half-written unit.
func (c *crashing) check() {
	c.t.Helper()
	ctx := c.t.Context()
	inventory, err := sqlite.Open(ctx, c.file)
	if err != nil {
		c.t.Fatalf("the store does not open the file: %v", err)
	}
	if err := inventory.Check(ctx); err != nil {
		c.t.Errorf("the check of the file: %v", err)
	}
	if err := inventory.Close(); err != nil {
		c.t.Fatal(err)
	}

	db := c.read()
	defer db.Close() //nolint:errcheck // read only
	c.noWriteWithoutItsUnit(db)
	c.unitsWhole(db)
}

// read opens the file for reading only, apart from the store.
func (c *crashing) read() *sql.DB {
	c.t.Helper()
	db, err := sql.Open("sqlite", "file:"+c.file+"?mode=ro")
	if err != nil {
		c.t.Fatal(err)
	}
	return db
}

// writeWithoutItsUnit lists what a scan wrote of a resource while the scan has no
// outcome row for the resource's Sub Account and Region.
const writeWithoutItsUnit = written + `
SELECT w.What, r.ResourceId, w.ScanId
FROM Written w JOIN Resource r ON r.ResourceKey = w.ResourceKey
WHERE NOT EXISTS (
  SELECT 1 FROM ScanUnit u
  WHERE u.ScanId = w.ScanId AND u.SubAccountId = r.SubAccountId
    AND COALESCE(u.RegionId, '') = COALESCE(r.RegionId, ''))
ORDER BY r.ResourceId, w.ScanId, w.What`

func (c *crashing) noWriteWithoutItsUnit(db *sql.DB) {
	c.t.Helper()
	rows, err := db.QueryContext(c.t.Context(), writeWithoutItsUnit)
	if err != nil {
		c.t.Fatal(err)
	}
	defer rows.Close() //nolint:errcheck // read only
	for rows.Next() {
		var what, resourceId string
		var scanId int64
		if err := rows.Scan(&what, &resourceId, &scanId); err != nil {
			c.t.Fatal(err)
		}
		c.t.Errorf("half-written: the %s of %s in scan %d, which has no outcome row for its place", what, resourceId, scanId)
	}
	if err := rows.Err(); err != nil {
		c.t.Fatal(err)
	}
}

// latestUnits gives, for each place, the outcome row of the latest scan that has one.
const latestUnits = `
SELECT u.SubAccountId, COALESCE(u.RegionId, ''), u.ScanId, u.Outcome, u.Attempts, u.RecordCount
FROM ScanUnit u
WHERE u.ScanId = (
  SELECT MAX(v.ScanId) FROM ScanUnit v
  WHERE v.SubAccountId = u.SubAccountId AND COALESCE(v.RegionId, '') = COALESCE(u.RegionId, ''))
ORDER BY u.SubAccountId, u.RegionId`

// resourcesOfAPlace gives the resources of a place that exist, with their last
// sighting and their current properties.
const resourcesOfAPlace = `
SELECT r.ResourceId, r.LastSeenScanId, v.Properties
FROM Resource r JOIN ResourceVersion v ON v.ResourceKey = r.ResourceKey AND v.ValidToScanId IS NULL
WHERE r.DeletedScanId IS NULL AND r.SubAccountId = ? AND COALESCE(r.RegionId, '') = ?
ORDER BY r.ResourceId`

// sighting is a resource as the file holds it.
type sighting struct {
	ResourceId string
	LastSeen   int64
	Properties string
}

// unitsWhole checks the latest unit of each place. Where the unit was tried once, as
// many of the place's resources are last seen by its scan as it counts records: an
// attempt stores its records and its count together. Where the unit is complete, the
// place holds all of its resources, as the fake provider yields them, each last seen
// by that unit's scan. An earlier unit is not checked, as a later unit may have changed
// what it left.
func (c *crashing) unitsWhole(db *sql.DB) {
	c.t.Helper()
	for _, unit := range c.latest(db) {
		got := c.sightings(db, unit.subAccountId, unit.regionId)
		seen := 0
		for _, resource := range got {
			if resource.LastSeen == unit.scanId {
				seen++
			}
		}
		if unit.attempts == 1 && seen != unit.records {
			c.t.Errorf("half-written: the unit of %s %s in scan %d was tried once and counts %d records, and %d resources are last seen by that scan",
				unit.subAccountId, unit.regionId, unit.scanId, unit.records, seen)
		}
		if unit.outcome != string(store.Complete) {
			continue
		}
		if unit.records != crashThings {
			c.t.Errorf("the complete unit of %s %s in scan %d counts %d records, want %d", unit.subAccountId, unit.regionId, unit.scanId, unit.records, crashThings)
		}
		want := make([]sighting, crashThings)
		place := plugin.Unit{CollectorId: fakeprovider.Things, SubAccountId: unit.subAccountId, RegionId: unit.regionId}
		for number := range crashThings {
			thing := fakeprovider.Thing(place, number)
			want[number] = sighting{ResourceId: thing.ResourceId, LastSeen: unit.scanId, Properties: string(thing.Properties)}
		}
		slices.SortFunc(want, func(a, b sighting) int { return strings.Compare(a.ResourceId, b.ResourceId) })
		if !reflect.DeepEqual(got, want) {
			c.t.Errorf("the complete unit of %s %s in scan %d left %d resources, want the %d it yields; first got %v, first want %v",
				unit.subAccountId, unit.regionId, unit.scanId, len(got), len(want), first(got), first(want))
		}
	}
}

// ended is an outcome row.
type ended struct {
	subAccountId, regionId string
	scanId                 int64
	outcome                string
	attempts               int
	records                int
}

func (c *crashing) latest(db *sql.DB) []ended {
	c.t.Helper()
	rows, err := db.QueryContext(c.t.Context(), latestUnits)
	if err != nil {
		c.t.Fatal(err)
	}
	defer rows.Close() //nolint:errcheck // read only
	var units []ended
	for rows.Next() {
		var unit ended
		if err := rows.Scan(&unit.subAccountId, &unit.regionId, &unit.scanId, &unit.outcome, &unit.attempts, &unit.records); err != nil {
			c.t.Fatal(err)
		}
		units = append(units, unit)
	}
	if err := rows.Err(); err != nil {
		c.t.Fatal(err)
	}
	return units
}

func (c *crashing) sightings(db *sql.DB, subAccountId, regionId string) []sighting {
	c.t.Helper()
	rows, err := db.QueryContext(c.t.Context(), resourcesOfAPlace, subAccountId, regionId)
	if err != nil {
		c.t.Fatal(err)
	}
	defer rows.Close() //nolint:errcheck // read only
	var got []sighting
	for rows.Next() {
		var seen sighting
		if err := rows.Scan(&seen.ResourceId, &seen.LastSeen, &seen.Properties); err != nil {
			c.t.Fatal(err)
		}
		got = append(got, seen)
	}
	if err := rows.Err(); err != nil {
		c.t.Fatal(err)
	}
	return got
}

// allComplete checks that the last scan has ended, with a complete unit in every place.
func (c *crashing) allComplete() {
	c.t.Helper()
	db := c.read()
	defer db.Close() //nolint:errcheck // read only
	var scanId int64
	var state string
	if err := db.QueryRowContext(c.t.Context(), `SELECT ScanId, State FROM Scan ORDER BY ScanId DESC LIMIT 1`).Scan(&scanId, &state); err != nil {
		c.t.Fatal(err)
	}
	if state != string(store.ScanEnded) {
		c.t.Errorf("the last scan, %d, is %s, want %s", scanId, state, store.ScanEnded)
	}
	var places []string
	for _, unit := range c.latest(db) {
		if unit.scanId == scanId && unit.outcome == string(store.Complete) {
			places = append(places, unit.subAccountId+" "+unit.regionId)
		}
	}
	var want []string
	for _, subAccountId := range fakeprovider.SubAccountsInOrder()[:crashSubAccounts] {
		for region := range crashRegions {
			want = append(want, fmt.Sprintf("%s fake-region-%d", subAccountId, region+1))
		}
	}
	slices.Sort(want)
	if !reflect.DeepEqual(places, want) {
		c.t.Errorf("the last scan, %d, has complete units in %v, want %v", scanId, places, want)
	}
}

func first(of []sighting) any {
	if len(of) == 0 {
		return "nothing"
	}
	return of[0]
}
