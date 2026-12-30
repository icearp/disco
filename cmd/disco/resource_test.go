package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/json/jsontext"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"github.com/icearp/disco/internal/app"
)

// related returns a disco that has scanned the resources of ofRelated once at each stage.
func related(t *testing.T, stages ...string) *installed {
	t.Helper()

	i := install(t)
	for _, stage := range stages {
		i.at(stage)
		i.want(0, "scan", "start", "fake")
	}
	return i
}

// at sets the stage of the resources that the next scan finds.
func (i *installed) at(stage string) { i.env = append(i.env, relatedVariable+"="+stage) }

// object runs disco and returns the JSON object that it prints.
func (i *installed) object(args ...string) map[string]any {
	i.t.Helper()

	var read map[string]any
	if err := json.Unmarshal([]byte(i.want(0, append(args, "--output", "json")...).stdout), &read); err != nil {
		i.t.Fatal(err)
	}
	return read
}

// docs/architecture.md, "CLI surface", at One resource: the facts that there are, the tags,
// the references with the type of their target, and the properties last.
func TestShowAResource(t *testing.T) {
	t.Parallel()

	i := related(t, "1")
	for _, id := range []string{machineId, "m-1"} {
		run := i.want(0, "resource", "show", id)
		wantMatch(t, "stdout", run.stdout, `^ResourceId           fake:123456789012:machine/1
ResourceType         Fake::Machine
ResourceName         web
ServiceProviderName  Fake
SubAccountId         123456789012
RegionId             fake-region-1
ServiceName          Fake Nets
UniqueId             m-1
FirstSeenScanId      1
FirstSeenTime        \S+Z
LastSeenScanId       1
LastSeenTime         \S+Z
VersionNumber        1

Tags
  env   dev
  none  -

Relationships
  Net  Fake::Net  fake:123456789012:net/1

Properties
{
  "Net": "net-1",
  "Size": 1
}
$`)
		if run.stderr != "" {
			t.Errorf("stderr has %q", run.stderr)
		}
	}
	i.at("2")
	i.want(0, "scan", "start", "fake")
	run := i.want(0, "resource", "show", machineId)
	wantMatch(t, "stdout", run.stdout, `VersionNumber +2\n\nTags\n  env   \[31mprod\n  none  -\n\nUnread\n  GetNet  AccessDenied\n\nProperties\n\{\n  "Size": 2,\n`)

	listed := i.want(0, "resource", "list", "--resource-type", "Fake::Machine", "--output", "json")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(listed.stdout), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("the list is %q, with the error %v", listed.stdout, err)
	}
	rows[0]["Relationships"] = []any{}
	if got := i.object("resource", "show", machineId); !reflect.DeepEqual(got, rows[0]) {
		t.Errorf("the resource as JSON is\n%v, want what the list has, and Relationships\n%v", got, rows[0])
	}
}

// Text from an account is untrusted: a control character is left out of a table, and is an
// escape in the properties, which are JSON.
func TestShowAResourceWithControlCharacters(t *testing.T) {
	t.Parallel()

	i := related(t, "1")
	run := i.want(0, "resource", "show", netId)
	wantMatch(t, "stdout", run.stdout, `ResourceName +net\[31m\n(?s:.*)\n  "Text": "\\u001b\[31m\\u009b"\n`)
	if strings.ContainsAny(run.stdout, "\x1b\u009b") {
		t.Errorf("a control character is printed:\n%q", run.stdout)
	}
}

// The same section: --as-of shows the state once a scan had ended.
func TestShowAResourceAsOfAScan(t *testing.T) {
	t.Parallel()

	i := related(t, "1", "2", "3")
	first := i.object("resource", "show", machineId, "--as-of", "1")
	edge := map[string]any{"PropertyPath": "Net", "RelationshipType": "References", "TargetResourceId": netId, "TargetResourceType": "Fake::Net"}
	if first["VersionNumber"] != 1.0 || first["LastSeenScanId"] != nil || !reflect.DeepEqual(first["Relationships"], []any{edge}) {
		t.Errorf("as of scan 1 the machine is %v", first)
	}
	if second := i.object("resource", "show", "m-1", "--as-of", "2"); second["VersionNumber"] != 2.0 || second["LastSeenScanId"] != 2.0 {
		t.Errorf("as of scan 2 the machine is %v", second)
	}

	at := i.want(0, "resource", "show", netId, "--as-of", "2999-01-01")
	wantMatch(t, "stdout", at.stdout, `LastSeenScanId +3\n`)
	wantMatch(t, "stderr", at.stderr, `^note: .* scan 3.*\n$`)

	for _, args := range [][]string{
		{"resource", "show", machineId, "--as-of", "3"},
		{"resource", "show", machineId, "--as-of", "4"},
		{"resource", "show", machineId, "--as-of", "2020-01-01"},
		{"resource", "show", machineId, "--as-of", "yesterday"},
		{"resource", "show", machineId, "--as-of", ""},
		{"resource", "show", netId, "--as-of", "1", "--history"},
	} {
		if run := i.want(exitError, args...); run.stdout != "" {
			t.Errorf("disco %q printed %q", args, run.stdout)
		}
	}
}

// commandsIn returns the commands that a message prints, each on a line of its own.
func commandsIn(stderr string) []string {
	var commands []string
	for line := range strings.Lines(stderr) {
		if strings.HasPrefix(line, "  disco ") {
			commands = append(commands, strings.TrimSpace(line))
		}
	}
	return commands
}

// inShell runs a command as a user who pastes it into a shell, and returns its stdout.
func (i *installed) inShell(command string) string {
	i.t.Helper()

	run := i.begin("sh", "-c", command).end()
	if run.code != 0 {
		i.t.Fatalf("%s exited with %d and %q on stderr", command, run.code, run.stderr)
	}
	return run.stdout
}

// The same section: a resource that is gone is an error, and the message has the commands
// that show its last state and its changes. Each of them runs as it stands.
func TestShowAResourceThatIsGone(t *testing.T) {
	t.Parallel()

	i := install(t)
	database, config := filepath.Join(t.TempDir(), "it's here.db"), filepath.Join(t.TempDir(), "it's one.toml")
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"1", "2", "3"} {
		i.at(stage)
		i.want(0, "scan", "start", "fake", "--db", database)
	}
	for id, version := range map[string]string{machineId: "2", partId: "1"} {
		for _, args := range [][]string{{"resource", "show", id}, {"relationship", "list", "--resource", id}} {
			run := i.want(exitError, append(args, "--db", database, "--config", config)...)
			commands := commandsIn(run.stderr)
			if run.stdout != "" || len(commands) != 2 {
				t.Fatalf("disco %q printed %q, and on stderr %q", args, run.stdout, run.stderr)
			}
			for _, command := range commands {
				if !strings.Contains(command, ` --config '`) {
					t.Errorf("the command %q lacks the config file", command)
				}
			}
			wantMatch(t, "stdout", i.inShell(commands[0]), `VersionNumber +`+version+`\n`)
			wantMatch(t, "stdout", i.inShell(commands[1]), `^Scan \d  \S+Z  Deleted\n`)
		}
	}
}

// The same section: a resource that was renamed has its changes from before that, and the
// message about its earlier ResourceId has the command that shows it.
func TestShowAResourceThatWasRenamed(t *testing.T) {
	t.Parallel()

	i := related(t, "1", "renamed")
	run := i.want(exitError, "resource", "show", machineId)
	commands := commandsIn(run.stderr)
	if run.stdout != "" || len(commands) != 1 {
		t.Fatalf("the earlier ResourceId printed %q, and on stderr %q", run.stdout, run.stderr)
	}
	wantMatch(t, "stdout", i.inShell(commands[0]), `^ResourceId +fake:123456789012:machine/renamed\n`)
	before := commandsIn(i.want(exitError, "resource", "show", renamedId, "--as-of", "1").stderr)
	if len(before) != 1 {
		t.Fatalf("the later ResourceId as of scan 1 has the commands %q, want one", before)
	}
	wantMatch(t, "stdout", i.inShell(before[0]), `^ResourceId +fake:123456789012:machine/1\n`)
	since := commandsIn(i.want(exitError, "resource", "show", machineId, "--as-of", "2").stderr)
	if len(since) != 1 {
		t.Fatalf("the earlier ResourceId as of scan 2 has the commands %q, want one", since)
	}
	wantMatch(t, "stdout", i.inShell(since[0]), `^ResourceId +fake:123456789012:machine/renamed\n`)
	for _, id := range []string{machineId, renamedId, "m-1"} {
		wantMatch(t, "stdout", i.want(0, "resource", "show", id, "--history").stdout, `^Scan 2  \S+Z  Renamed
  ResourceId  fake:123456789012:machine/1 -> fake:123456789012:machine/renamed

Scan 1  \S+Z  Discovered
$`)
	}
}

// The same section: a resource that one scan renamed and then found gone has its last state
// under the ResourceId from before, and its history under the last one.
func TestTheCommandsForALastStateUnderAnotherId(t *testing.T) {
	t.Parallel()

	var flags pflag.FlagSet
	flags.String("db", "", "")
	flags.String("config", "", "")
	err := withCommands(&app.GoneError{Id: "u-1", ResourceId: "b", DeletedScanId: 2, LastScanId: 1, LastResourceId: "a"}, &flags)
	want := []string{"disco resource show a --as-of 1", "disco resource show b --history"}
	if got := commandsIn(err.Error()); !slices.Equal(got, want) {
		t.Errorf("the commands are %q, want %q", got, want)
	}
}

// The same section: a scan that did not run to its end did not see all that was there.
func TestShowAResourceAsOfAScanCutShort(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.want(0, "scan", "start", "fake", "--regions", "3")
	i.want(exitExpired, "scan", "start", "fake", "--regions", "3", "--profile", profileExpired)
	const id = "fake:fake-region-1:123456789012:thing/0"
	if run := i.want(0, "resource", "show", id, "--as-of", "1"); strings.Count(run.stderr, "\n") != 1 {
		t.Errorf("scan 1 ran to its end, and stderr has %q", run.stderr)
	}
	run := i.want(0, "resource", "show", id, "--as-of", "2")
	wantMatch(t, "stderr", run.stderr, `\nnote: scan 2 has not run to its end`)
	if strings.Count(run.stderr, "\n") != 2 {
		t.Errorf("scan 2 was cut short, and stderr has more than the two notes: %q", run.stderr)
	}
}

// The same section: a scan that was refused some reads can have left an older state.
func TestShowAResourceAsOfAScanWithGaps(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.want(0, "scan", "start", "fake", "--regions", "2")
	const id = "fake:fake-region-2:123456789012:thing/0"
	if run := i.want(0, "resource", "show", id); run.stderr != "" {
		t.Errorf("the last scan read all, and stderr has %q", run.stderr)
	}
	i.want(0, "scan", "start", "fake", "--regions", "2", "--profile", profileDenied)
	wantMatch(t, "stderr", i.want(0, "resource", "show", id).stderr, `^note: scan 2 did not read all .* disco scan show 2 `)
	if run := i.want(0, "resource", "show", id, "--as-of", "1"); strings.Count(run.stderr, "\n") != 1 {
		t.Errorf("scan 1 read all, and stderr has %q", run.stderr)
	}
	wantMatch(t, "stderr", i.want(0, "resource", "show", id, "--as-of", "2").stderr, `\nnote: scan 2 did not read all .* disco scan show 2 `)
}

// The same section: a value whose type changed is shown so that the two can be told apart.
func TestTheValuesOfAChange(t *testing.T) {
	t.Parallel()

	for diff, want := range map[string]string{
		`{"Path":"P","Before":"5","After":5}`:       `"5" -> 5`,
		`{"Path":"P","Before":null,"After":"null"}`: `null -> "null"`,
		`{"Path":"P","Before":"","After":"a"}`:      `"" -> a`,
		`{"Path":"P","Before":true,"After":false}`:  `true -> false`,
		`{"Path":"P","After":null}`:                 `added    null`,
	} {
		change := app.Row{Columns: []string{"ScanId", "Diff"}, Values: []jsontext.Value{jsontext.Value(`7`), jsontext.Value("[" + diff + "]")}}
		var stdout bytes.Buffer
		if err := printChange(&stdout, change); err != nil || !strings.HasSuffix(stdout.String(), "\n  P  "+want+"\n") {
			t.Errorf("%s is printed as %q with the error %v, want %s", diff, stdout.String(), err, want)
		}
	}
}

// The same section: the unique ID stands for the ResourceId where one resource has it.
func TestAnIdThatIsOfNoOneResource(t *testing.T) {
	t.Parallel()

	i := related(t, "1")
	for _, args := range [][]string{
		{"resource", "show", "twin"},
		{"resource", "show", "twin", "--history"},
		{"relationship", "list", "--resource", "twin"},
	} {
		run := i.want(exitError, args...)
		wantMatch(t, "stderr", run.stderr, `\n  fake:1:twin\n  fake:2:twin\n$`)
	}
	i.env = append(i.env, relatedVariable+"=")
	i.want(0, "scan", "start", "fake", "--db", i.data+"/twins.db")
	i.at("1")
	i.want(0, "scan", "start", "fake", "--db", i.data+"/twins.db")
	commands := commandsIn(i.want(exitError, "resource", "show", "twin", "--as-of", "1", "--db", i.data+"/twins.db").stderr)
	if len(commands) != 2 {
		t.Fatalf("the twins as of scan 1 have the commands %q, want two", commands)
	}
	for _, command := range commands {
		wantMatch(t, "stdout", i.inShell(command), `^Scan 2 `)
	}
	for _, args := range [][]string{
		{"resource", "show"},
		{"resource", "show", ""},
		{"resource", "show", machineId, netId},
		{"resource", "show", "nobody"},
		{"resource", "show", "nobody", "--history"},
		{"resource", "show", machineId, "--output", "csv"},
		{"relationship", "list"},
		{"relationship", "list", "extra", "--resource", netId},
		{"relationship", "list", "--resource", ""},
		{"relationship", "list", "--resource", "nobody"},
		{"relationship", "list", "--resource", netId, "--direction", "up"},
	} {
		if run := i.want(exitError, args...); run.stdout != "" || run.stderr == "" {
			t.Errorf("disco %q printed %q, and on stderr %q", args, run.stdout, run.stderr)
		}
	}
}

// The same section: the changes of a resource with the values before and after them, of
// which a table cuts the long ones and the other forms have all.
func TestTheHistoryOfAResource(t *testing.T) {
	t.Parallel()

	i := related(t, "1", "2", "3")
	run := i.want(0, "resource", "show", "m-1", "--history")
	wantMatch(t, "stdout", run.stdout, `^Scan 3  \S+Z  Deleted

Scan 2  \S+Z  Modified
  Properties.Net    removed  net-1
  Properties.Size   1 -> 2
  Properties.Text   added    é{80}…
  Relationships\[\*\]  removed  Net -> fake:123456789012:net/1
  Tags.env          dev -> \[31mprod
  Unread\[\*\]         added    \{"Code":"AccessDenied","Operation":"GetNet"\}

Scan 1  \S+Z  Discovered
$`)
	var changes []struct {
		ChangeType string `json:"ChangeType"`
		Diff       []struct {
			After any `json:"After"`
		} `json:"Diff"`
	}
	if err := json.Unmarshal([]byte(i.want(0, "resource", "show", machineId, "--history", "--output", "json").stdout), &changes); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 3 || changes[1].ChangeType != "Modified" || len(changes[1].Diff) != 6 || changes[1].Diff[2].After != strings.Repeat("é", 100) {
		t.Errorf("the history as JSON is %v", changes)
	}
	rows, err := csv.NewReader(strings.NewReader(i.want(0, "resource", "show", machineId, "--history", "--output", "csv").stdout)).ReadAll()
	if err != nil || len(rows) != 4 || len(rows[0]) != 16 {
		t.Errorf("the history as CSV is %q, with the error %v", rows, err)
	}
}

// The same section: a table shows the resource at the other end of each relationship, and
// the other forms have both ends, with the child's as the ResourceId of a parent or child.
func TestTheListOfRelationships(t *testing.T) {
	t.Parallel()

	i := related(t, "1")
	in := `in +Fake::Machine +fake:123456789012:machine/1 +Net\nchild +Fake::Part +disco:Fake::Part;Name=it's@fake:123456789012:net/1 +-\n`
	const header = `^Direction +RelatedResourceType +RelatedResourceId +PropertyPath\n`
	wantMatch(t, "stdout", i.want(0, "relationship", "list", "--resource", "net-1").stdout, header+in+`$`)
	wantMatch(t, "stdout", i.want(0, "relationship", "list", "--resource", netId, "--direction", "in").stdout, header+in+`$`)
	wantMatch(t, "stdout", i.want(0, "relationship", "list", "--resource", machineId, "--direction", "OUT").stdout, header+`out +Fake::Net +fake:123456789012:net/1 +Net\n$`)
	wantMatch(t, "stdout", i.want(0, "relationship", "list", "--resource", partId).stdout, header+`parent +Fake::Net +fake:123456789012:net/1 +-\n$`)

	none := i.want(0, "relationship", "list", "--resource", netId, "--direction", "out", "--output", "json")
	if none.stdout != "[]\n" || !strings.HasPrefix(none.stderr, "note: ") {
		t.Errorf("no relationship is printed as %q, with %q on stderr", none.stdout, none.stderr)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(i.want(0, "relationship", "list", "--resource", netId, "--output", "json").stdout), &rows); err != nil {
		t.Fatal(err)
	}
	place := map[string]any{"ServiceProviderName": "Fake", "SubAccountId": "123456789012", "RegionId": "fake-region-1", "TargetResourceId": netId, "TargetResourceType": "Fake::Net"}
	want := []map[string]any{
		{"Direction": "in", "ResourceId": machineId, "ResourceType": "Fake::Machine", "RelationshipType": "References", "PropertyPath": "Net"},
		{"Direction": "child", "ResourceId": partId, "ResourceType": "Fake::Part", "RelationshipType": nil, "PropertyPath": nil},
	}
	for _, row := range want {
		maps.Copy(row, place)
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("the relationships as JSON are\n%v, want\n%v", rows, want)
	}
}

// A scan that did not read everything can have missed what refers to a resource.
func TestRelationshipsAfterAScanThatMissedSomething(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.want(0, "scan", "start", "fake", "--regions", "2", "--profile", profileDenied)
	run := i.want(0, "relationship", "list", "--resource", "fake:fake-region-1:123456789012:thing/0")
	wantMatch(t, "stderr", run.stderr, `(?m)^note: .* were to read: 1; `)
}
