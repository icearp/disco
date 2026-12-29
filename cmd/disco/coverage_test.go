package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// docs/architecture.md, "Collection strategy and coverage", at Coverage is a command. The
// test's plugin has a list of seven types: one is collected, one is found in that one, and
// two services have nothing else.
func TestCoverage(t *testing.T) {
	t.Parallel()

	i := install(t)
	const table = "Service  Types  Collected  InAnother  NotCollected\nFake     4      1          1          2\n"
	for _, args := range [][]string{{"coverage"}, {"coverage", "fake"}} {
		run := i.want(0, args...)
		if run.stdout != table {
			t.Errorf("%q printed\n%s\nwant\n%s", args, run.stdout, table)
		}
		// 2 of 7 is 28.57%, and rounded up it would claim too much.
		wantMatch(t, "stderr", run.stderr, `(?m)^Fake: 2 of 7 resource types \(28\.5%\), by the list of a test\. Services with nothing collected: 1\. Hand-written exceptions: 1,234\. Calls left out: 2\.$`)
		wantMatch(t, "stderr", run.stderr, `(?m)^No scan of Fake `)
	}
	if _, err := os.Stat(filepath.Join(i.data, "disco", "disco.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the command left a database: %v", err)
	}
}

func TestCoverageAsCSV(t *testing.T) {
	t.Parallel()

	const want = `ServiceProviderName,ResourceType,Collected,FoundIn,Reason
Fake,Fake::Gap,no,,nothing lists it
Fake,Fake::Part,no,Fake::Thing,
Fake,Fake::Thing,yes,,
Fake,Fake::Unsaid,no,,
Fake,Other::One,no,,
Fake,Other::Three,no,,
Fake,Other::Two,no,,
`
	if run := install(t).want(0, "coverage", "fake", "--output", asCSV); run.stdout != want {
		t.Errorf("printed\n%s\nwant\n%s", run.stdout, want)
	}
}

// The outcomes are those of the latest scan, also where that did not run to its end.
func TestCoverageShowsTheLastScan(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.want(0, "scan", "start", "fake", "--regions", "3")
	i.want(0, "scan", "start", "fake", "--regions", "2", "--profile", profileDenied)
	wantMatch(t, "stderr", i.want(0, "coverage").stderr, `(?m)^Units of the last scan of Fake, 2: 1 complete, 1 denied\.$`)
	i.want(exitExpired, "scan", "start", "fake", "--regions", "2", "--profile", profileExpired)
	run := i.want(0, "coverage")
	wantMatch(t, "stderr", run.stderr, `(?m)^Units of the last scan of Fake, 3: `)
	wantMatch(t, "stderr", run.stderr, `(?m)^note: scan 3 `)
}

func TestCoverageThatCannotBeShown(t *testing.T) {
	t.Parallel()

	i := install(t)
	for _, args := range [][]string{{"coverage", "missing"}, {"coverage", "fake", "other"}, {"coverage", "fake", "--allow-unverified-plugins=false"}} {
		if run := i.want(exitError, args...); strings.Contains(run.stdout, "Fake") {
			t.Errorf("%q printed %q", args, run.stdout)
		}
	}
	broken := filepath.Join(t.TempDir(), "broken.db")
	if err := os.WriteFile(broken, []byte(strings.Repeat("no database ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	if run := i.want(exitError, "coverage", "--db", broken); !strings.Contains(run.stdout, "Fake") || strings.Contains(run.stderr, "No scan") {
		t.Errorf("where the database cannot be read, disco printed %q and\n%s", run.stdout, run.stderr)
	}
	i.env = append(i.env, noCoverageVariable+"=yes")
	i.want(exitError, "coverage", "fake")
}

// A plugin that does not run does not keep the others from being shown.
func TestCoverageBesideAPluginThatDoesNotRun(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.addEmptyPlugin("empty")
	if run := i.want(exitError, "coverage"); !strings.Contains(run.stdout, "Fake") {
		t.Errorf("printed %q, want the types of the plugin that runs", run.stdout)
	}
}

func TestCoverageWithNoPlugin(t *testing.T) {
	t.Parallel()

	i := install(t)
	if err := os.RemoveAll(filepath.Join(i.data, "disco", "plugins")); err != nil {
		t.Fatal(err)
	}
	if run := i.want(0, "coverage", "--output", asJSON); run.stdout != "[]\n" || !strings.Contains(run.stderr, "No plugin") {
		t.Errorf("printed %q, and on stderr %q", run.stdout, run.stderr)
	}
}
