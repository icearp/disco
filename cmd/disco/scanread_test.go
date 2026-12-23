package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/app"
)

// scanned installs disco and runs a scan that is denied one of its two units, and then
// one that is denied nothing.
func scanned(t *testing.T) *installed {
	t.Helper()

	i := install(t)
	i.want(0, "scan", "start", "fake", "--regions", "2", "--profile", profileDenied)
	i.want(0, "scan", "start", "fake", "--regions", "2", "--profile", "good")
	return i
}

// docs/architecture.md, "CLI surface", at The commands that read scans.
func TestTheListOfScans(t *testing.T) {
	t.Parallel()

	i := scanned(t)
	run := i.want(0, "scan", "list")
	const at = `\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ`
	wantMatch(t, "stdout", run.stdout, `^ScanId +ServiceProviderName +PrincipalId +State +ScanStart +ScanEnd\n`+
		`2 +Fake +fake:principal/good +Ended +`+at+` +`+at+`\n1 +Fake +fake:principal/denied +Ended +`+at+` +`+at+`\n$`)

	var scans []map[string]any
	if err := json.Unmarshal([]byte(i.want(0, "scan", "list", "--output", "json").stdout), &scans); err != nil {
		t.Fatal(err)
	}
	if len(scans) != 2 || scans[0]["ScanId"] != 2.0 || scans[0]["PluginVersion"] != nil || len(scans[0]) != 11 {
		t.Errorf("the scans as JSON are %v", scans)
	}
	if lines := strings.Split(i.want(0, "scan", "list", "--output", "jsonl").stdout, "\n"); len(lines) != 3 || !strings.HasPrefix(lines[1], `{"ScanId":1,`) {
		t.Errorf("the scans as JSON lines are %q", lines)
	}
	rows, err := csv.NewReader(strings.NewReader(i.want(0, "scan", "list", "--output", "csv").stdout)).ReadAll()
	if err != nil || len(rows) != 3 || len(rows[0]) != 11 || rows[1][0] != "2" {
		t.Errorf("the scans as CSV are %q, with the error %v", rows, err)
	}
}

// The same section: a scan with its counts, and with the SHA-256 of the plugin that ran.
func TestAScanThatIsShown(t *testing.T) {
	t.Parallel()

	i := scanned(t)
	run := i.want(0, "scan", "show", "1")
	wantMatch(t, "stdout", run.stdout, `(?m)^PluginVersion +-$`)
	wantMatch(t, "stdout", run.stdout, `(?m)^Units +1 complete, 1 denied\nChanges +3 discovered$`)

	plugin, err := os.ReadFile(filepath.Join(i.data, "disco", "plugins", "disco-fake", "disco-fake"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(plugin)
	var scan map[string]any
	if err := json.Unmarshal([]byte(i.want(0, "scan", "show", "1", "--output", "json").stdout), &scan); err != nil {
		t.Fatal(err)
	}
	if want := hex.EncodeToString(sum[:]); scan["PluginSHA256"] != want {
		t.Errorf("the plugin's SHA-256 is %v, want %s", scan["PluginSHA256"], want)
	}
	units, changes := map[string]any{"Complete": 1.0, "Denied": 1.0}, map[string]any{"Discovered": 3.0}
	if !reflect.DeepEqual(scan["Units"], units) || !reflect.DeepEqual(scan["Changes"], changes) {
		t.Errorf("the counts are %v and %v, want %v and %v", scan["Units"], scan["Changes"], units, changes)
	}
}

// The same section: every unit of a scan, or those with the outcomes that are named.
func TestTheUnitsOfAScan(t *testing.T) {
	t.Parallel()

	i := scanned(t)
	run := i.want(0, "scan", "units", "1")
	wantMatch(t, "stdout", run.stdout, `^Outcome +SubAccountId +RegionId +CollectorId +RecordCount +UnreadCount +Attempts +Error\n(?:(?:Complete|Denied) .*\n){2}$`)
	run = i.want(0, "scan", "units", "1", "--outcome", "partial,denied")
	wantMatch(t, "stdout", run.stdout, `^Outcome .*\nDenied +123456789012 +fake-region-2 +fake.thing +0 +0 +1 .*\n$`)
	if none := i.want(0, "scan", "units", "2", "--outcome", "denied", "--output", "json"); none.stdout != "[]\n" || none.stderr != "" {
		t.Errorf("no unit is printed as %q, want an empty list, with nothing on stderr: %q", none.stdout, none.stderr)
	}
	run = i.want(0, "scan", "units", "1", "--outcome", "complete", "--output", "csv")
	wantMatch(t, "stdout", run.stdout, `^ScanId,.*\n1,Fake,Complete,.*\n$`)

	// The database holds only the units that have ended, and the commands say so.
	i.want(exitExpired, "scan", "start", "fake", "--regions", "3", "--profile", profileExpired)
	for _, command := range []string{"units", "show"} {
		wantMatch(t, "stderr", i.want(0, "scan", command, "3").stderr, `^note: scan 3 has not run to its end`)
	}
}

// A command that cannot read what it is asked for exits with 1 and prints nothing on
// stdout. It does not make a database, which would read as one that has no scans.
func TestAReadThatFails(t *testing.T) {
	t.Parallel()

	i := install(t)
	missing := filepath.Join(t.TempDir(), "missing.db")
	i.want(exitError, "scan", "list", "--db", missing)
	i.want(exitError, "scan", "list")
	for _, path := range []string{missing, filepath.Join(i.data, "disco", "disco.db")} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("reading made the database %s", path)
		}
	}
	i.want(0, "scan", "start", "fake")
	for _, args := range [][]string{
		{"list", "1"},
		{"list", "--output", "xml"},
		{"show"},
		{"show", "2"},
		{"show", "first"},
		{"show", "1", "--output", "csv"},
		{"units", "2"},
		{"units", "1", "2"},
		{"units", "1", "--outcome", "good"},
		{"units", "1", "--outcome", ""},
		{"list", "--db", i.data},
		{"list", "--log-level", "loud"},
	} {
		if run := i.want(exitError, append([]string{"scan"}, args...)...); run.stdout != "" {
			t.Errorf("disco scan %q printed %q", args, run.stdout)
		}
	}
	i.env = append(i.env, "DISCO_QUIET=perhaps")
	i.want(exitError, "scan", "list")
}

// brokenPipe is a stdout that cannot be written to.
type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// A list that could not be printed is no success.
func TestAListThatCannotBePrinted(t *testing.T) {
	t.Parallel()

	items := []string{"a", "b"}
	columns := []column[string]{{"Name", func(item string) string { return item }, true}}
	for _, form := range []string{asTable, asJSON, asJSONLines, asCSV} {
		p := &program{stdout: brokenPipe{}, globals: globals{output: oneOf{value: form}}}
		if err := printList(p, items, columns); !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("%s: printList gave the error %v, want that of stdout", form, err)
		}
		if err := p.showScan(app.ScanRow{Options: jsontext.Value(`{}`)}, app.ScanCounts{}); !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("%s: showScan gave the error %v, want that of stdout", form, err)
		}
	}
}

// docs/architecture.md, at Untrusted strings: a table has no control character, a CSV
// cell that a spreadsheet would run gets a quote, and JSON is exact.
func TestTextThatIsNotTrusted(t *testing.T) {
	t.Parallel()

	items := []map[string]string{{"Name": "=1+1\x1b[31m"}, {"Name": "+1"}, {"Name": "-1"}, {"Name": "@1"}, {"Name": "1=1"}}
	columns := []column[map[string]string]{{"Name", func(item map[string]string) string { return item["Name"] }, true}}
	for form, want := range map[string]string{
		asTable: "Name\n=1+1[31m\n+1\n-1\n@1\n1=1\n", asCSV: "Name\n'=1+1\x1b[31m\n'+1\n'-1\n'@1\n1=1\n",
		asJSONLines: `{"Name":"=1+1\u001b[31m"}` + "\n" + `{"Name":"+1"}` + "\n" + `{"Name":"-1"}` + "\n" + `{"Name":"@1"}` + "\n" + `{"Name":"1=1"}` + "\n",
	} {
		var stdout bytes.Buffer
		p := &program{stdout: &stdout, globals: globals{output: oneOf{value: form}}}
		if err := printList(p, items, columns); err != nil || stdout.String() != want {
			t.Errorf("%s is %q with the error %v, want %q", form, stdout.String(), err, want)
		}
	}
	var stdout bytes.Buffer
	p := &program{stdout: &stdout}
	if err := p.root().PersistentFlags().Parse([]string{"--csv-raw", "--output", "csv"}); err != nil {
		t.Fatal(err)
	}
	if err := printList(p, items[:1], columns); err != nil || stdout.String() != "Name\n=1+1\x1b[31m\n" {
		t.Errorf("raw CSV is %q with the error %v", stdout.String(), err)
	}
}
