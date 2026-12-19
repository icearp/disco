// The million-resource test is in the full suite only, and never under the race
// detector: the Makefile, at its test targets, says why.

//go:build full && !race

package endtoend_test

import (
	"bytes"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/icearp/disco/internal/fakeprovider"
)

// The sizes of the million-resource test: one Sub Account of ten Regions, so ten
// units, each of millionThings resources. smallThings is the size it is compared with.
const (
	millionRegions = 10
	millionThings  = 100_000
	smallThings    = 10_000

	// flatMargin is how much more resident memory the scans of a million resources may
	// take, at their peak, than the scans of a tenth of that.
	flatMargin = 1.25
)

// TestAMillionResourcesInFlatMemory is the scale test of build step 1, in "Build
// order": a million fake resources scan twice in flat memory. "Where a unit's records
// wait", under Data model, says why the memory stays flat: a unit's records wait in a
// temporary table, not in memory, however many a unit sends.
//
// Flat is measured as the core's peak resident memory, as the kernel counts it, which
// holds SQLite's memory as well as Go's. Each scan runs in a core of its own, which
// starts the fake provider as a plugin. The peak of each scan of a million resources
// must stay within flatMargin of the peak of the same scan of a hundred thousand, in
// as many units. The race detector is left out. With it, inferred and not measured,
// the test would take more than an hour: it made the crash test's scans about 18 times
// slower. Its own memory would also be counted in the peak.
func TestAMillionResourcesInFlatMemory(t *testing.T) {
	t.Parallel()

	core := program(t)
	small := scanTwice(t, core, smallThings)
	large := scanTwice(t, core, millionThings)
	for scan := range large {
		if float64(large[scan]) > flatMargin*float64(small[scan]) {
			t.Errorf("scan %d of a million resources peaked at %d bytes, more than %.2f times the %d of a hundred thousand",
				scan+1, large[scan], flatMargin, small[scan])
		}
	}
}

// scanTwice runs two scans of millionRegions units of things resources each into a new
// file, and gives the peak resident memory of the core in each.
func scanTwice(t *testing.T, core string, things int) [2]int64 {
	t.Helper()
	file := filepath.Join(t.TempDir(), "disco.db")
	var peaks [2]int64
	for scan := range peaks {
		peak := filepath.Join(t.TempDir(), "peak")
		run := exec.CommandContext(t.Context(), core, file, "start", //nolint:gosec // running the command is the test
			fakeprovider.RegionsOption+"="+strconv.Itoa(millionRegions),
			fakeprovider.ThingsOption+"="+strconv.Itoa(things))
		run.Env = append(os.Environ(), memoryVariable+"="+peak)
		var stderr bytes.Buffer
		run.Stderr = &stderr
		began := time.Now()
		if err := run.Run(); err != nil {
			t.Fatalf("scan %d of %d resources: %v\n%s", scan+1, millionRegions*things, err, stderr.String())
		}
		text, err := os.ReadFile(peak) //nolint:gosec // the file that the test named
		if err != nil {
			t.Fatal(err)
		}
		if peaks[scan], err = strconv.ParseInt(string(text), 10, 64); err != nil {
			t.Fatal(err)
		}
		t.Logf("scan %d of %d resources: %s, peak resident memory %d bytes", scan+1, millionRegions*things, time.Since(began).Round(time.Second), peaks[scan])
		stored(t, file, int64(scan+1), things)
	}
	return peaks
}

// stored checks that a scan stored what it was asked to: as many complete units as
// Regions, each of things records, and that many resources each, last seen by the scan.
func stored(t *testing.T, file string, scanId int64, things int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+file+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck // read only
	var units, records, resources int
	if err := db.QueryRowContext(t.Context(),
		`SELECT COUNT(*), COALESCE(SUM(RecordCount), 0) FROM ScanUnit WHERE ScanId = ? AND Outcome = 'Complete'`, scanId).Scan(&units, &records); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM Resource WHERE DeletedScanId IS NULL AND LastSeenScanId = ?`, scanId).Scan(&resources); err != nil {
		t.Fatal(err)
	}
	if want := millionRegions * things; units != millionRegions || records != want || resources != want {
		t.Errorf("scan %d stored %d complete units, %d records and %d resources; want %d units, %d records and %d resources",
			scanId, units, records, resources, millionRegions, want, want)
	}
}
