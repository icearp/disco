package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/json/jsontext"
	"reflect"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/app"
)

// docs/architecture.md, "CLI surface", at The inventory and the change log.
func TestTheListOfResources(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.want(0, "scan", "start", "fake", "--regions", "2", "--things", "2")
	run := i.want(0, "resource", "list", "--region", "fake-region-2")
	wantMatch(t, "stdout", run.stdout, `^SubAccountId +RegionId +ResourceType +ResourceId +ResourceName\n`+
		`123456789012 +fake-region-2 +Fake::Thing +fake:fake-region-2:123456789012:thing/0 +thing 0\n.* +thing 1\n$`)

	var resources []map[string]any
	if err := json.Unmarshal([]byte(i.want(0, "resource", "list", "--output", "json").stdout), &resources); err != nil {
		t.Fatal(err)
	}
	if len(resources) != 4 || len(resources[0]) != 31 || !reflect.DeepEqual(resources[1]["Properties"], map[string]any{"Size": 1.0}) || resources[0]["Tags"] != nil {
		t.Errorf("the resources as JSON are %v", resources)
	}
	rows, err := csv.NewReader(strings.NewReader(i.want(0, "resource", "list", "--resource-type", "fake::thing", "--sub-account", "123456789012", "--output", "csv").stdout)).ReadAll()
	if err != nil || len(rows) != 5 || len(rows[0]) != 31 || rows[0][0] != "ServiceProviderName" || rows[1][0] != "Fake" {
		t.Errorf("the resources as CSV are %q, with the error %v", rows, err)
	}
	none := i.want(0, "resource", "list", "--tag", "env=dev", "--output", "json")
	if none.stdout != "[]\n" || !strings.HasPrefix(none.stderr, "note: no resource in ") {
		t.Errorf("no resource is printed as %q, with %q on stderr", none.stdout, none.stderr)
	}
}

// The same section: what changed after a scan, and the exit code that says that
// something did.
func TestTheListOfChanges(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.want(0, "scan", "start", "fake", "--things", "2")
	i.want(0, "change", "list", "--since", "1", "--exit-code")
	i.want(0, "scan", "start", "fake", "--things", "1")
	run := i.want(exitChanges, "change", "list", "--since", "1", "--exit-code")
	wantMatch(t, "stdout", run.stdout, `^ScanId +ChangePeriodEnd +ChangeType +RegionId +ResourceType +ResourceId +QuotaId +ResourceName +Diff\n`+
		`2 +\S+Z +Deleted +fake-region-1 +Fake::Thing +fake:fake-region-1:123456789012:thing/1 +- +thing 1 +-\n$`)
	if run.stderr != "" {
		t.Errorf("a list with changes says %q on stderr", run.stderr)
	}
	i.want(0, "change", "list", "--since", "1")
	i.want(0, "change", "list", "--since", "2999-01-01", "--exit-code")

	var changes []map[string]any
	if err := json.Unmarshal([]byte(i.want(0, "change", "list", "--change-type", "Discovered,deleted", "--output", "json").stdout), &changes); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 3 || len(changes[0]) != 16 || changes[0]["ChangeType"] != "Deleted" || changes[2]["ChangeType"] != "Discovered" || changes[0]["Diff"] != nil {
		t.Errorf("the changes as JSON are %v", changes)
	}
	if none := i.want(0, "change", "list", "--change-type", "renamed", "--output", "json"); none.stdout != "[]\n" || none.stderr != "" {
		t.Errorf("no change is printed as %q, with %q on stderr", none.stdout, none.stderr)
	}
}

// A scan that did not read everything can have missed a resource or a change. A list that
// covers such a scan says so, also when it has nothing in it.
func TestAListAfterAScanThatMissedSomething(t *testing.T) {
	t.Parallel()

	for profile, code := range map[string]int{profileExpired: exitExpired, profileDenied: 0} {
		t.Run(profile, func(t *testing.T) {
			t.Parallel()

			i := install(t)
			i.want(0, "scan", "start", "fake", "--regions", "3")
			i.want(code, "scan", "start", "fake", "--regions", "3", "--profile", profile)
			const note = `^note: .* were to read: 2; .*\n$`
			wantMatch(t, "stderr", i.want(0, "change", "list", "--since", "1", "--exit-code").stderr, note)
			wantMatch(t, "stderr", i.want(0, "change", "list").stderr, note)
			wantMatch(t, "stderr", i.want(0, "resource", "list").stderr, note)
			for _, since := range []string{"2", "2999-01-01"} {
				if run := i.want(0, "change", "list", "--since", since); run.stderr != "" {
					t.Errorf("the changes since %s do not cover the scan, and stderr has %q", since, run.stderr)
				}
			}
			i.want(code, "scan", "start", "fake", "--regions", "3", "--profile", profile)
			wantMatch(t, "stderr", i.want(0, "change", "list").stderr, `^note: .* were to read: 3, 2; disco scan show 3 `)
			wantMatch(t, "stderr", i.want(0, "resource", "list").stderr, `^note: .* were to read: 3; disco scan show 3 `)
			i.want(0, "scan", "start", "fake", "--regions", "3")
			if run := i.want(0, "resource", "list"); run.stderr != "" {
				t.Errorf("a later scan has read everything, and stderr has %q", run.stderr)
			}
		})
	}
}

// A list that cannot be made as asked exits with 1 and prints nothing on stdout.
func TestAnInventoryListThatFails(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.want(exitError, "resource", "list")
	i.want(exitError, "change", "list", "--exit-code")
	i.want(0, "scan", "start", "fake")
	for _, args := range [][]string{
		{"resource", "list", "1"},
		{"resource", "list", "--tag", "env"},
		{"resource", "list", "--tag", "=dev"},
		{"resource", "list", "--tag", ""},
		{"resource", "list", "--region", ""},
		{"resource", "list", "--region", "a", "--region", "b"},
		{"resource", "list", "--tag", "env=dev", "--tag", "env"},
		{"resource", "list", "--sub-account", ""},
		{"resource", "list", "--resource-type", ""},
		{"change", "list", "1"},
		{"change", "list", "--since", ""},
		{"change", "list", "--since", "0"},
		{"change", "list", "--since", "2"},
		{"change", "list", "--since", "yesterday"},
		{"change", "list", "--change-type", ""},
		{"change", "list", "--change-type", "gone"},
	} {
		if run := i.want(exitError, args...); run.stdout != "" {
			t.Errorf("disco %q printed %q", args, run.stdout)
		}
	}
}

// A table shows of a Diff the properties that changed, and never a value. The other
// forms have it whole.
func TestTheDiffOfAChange(t *testing.T) {
	t.Parallel()

	diff := `[{"Path":"Tags.env","Before":"\u001b[31m","After":"b"},{"Path":"Properties.L[*]","After":1},{"Path":"Properties.L[*]","After":2}]`
	list := app.List{Columns: []string{"ScanId", "ResourceName", "Diff"}}
	list.Rows = []app.Row{{Columns: list.Columns, Values: []jsontext.Value{jsontext.Value(`7`), jsontext.Value(`"a\"b"`), jsontext.Value(diff)}}}
	for form, want := range map[string]string{
		asTable:     "ScanId  ResourceName  Diff\n7       a\"b           Tags.env, Properties.L[*]\n",
		asJSONLines: `{"ScanId":7,"ResourceName":"a\"b","Diff":` + strings.ReplaceAll(diff, " ", "") + "}\n",
		asCSV:       "ScanId,ResourceName,Diff\n7,\"a\"\"b\",\"" + strings.ReplaceAll(diff, `"`, `""`) + "\"\n",
	} {
		var stdout bytes.Buffer
		p := &program{stdout: &stdout, globals: globals{output: oneOf{value: form}}}
		if err := printRows(p, list); err != nil || stdout.String() != want {
			t.Errorf("%s is\n%s\nwith the error %v, want\n%s", form, stdout.String(), err, want)
		}
	}
}

// The same section: the limits, the most used first, with the filter on the utilization.
func TestTheListOfQuotas(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.env = append(i.env, quotasVariable+"=1")
	i.want(0, "scan", "start", "fake")
	wantMatch(t, "stdout", i.want(0, "quota", "list").stdout, `^SubAccountId +RegionId +ApiService +QuotaId +QuotaName +QuotaLimit +QuotaUsage\n`+
		`123456789012 +fake-region-1 +fake +q-2 +Things of kind 2 +10 +2\n.* q-1 .* 1\n.* q-0 +Things of kind 0 +10 +-\n$`)
	if run := i.want(0, "quota", "list", "--min-utilization", "20", "--output", "csv"); strings.Count(run.stdout, "\n") != 2 || !strings.Contains(run.stdout, ",q-2,") {
		t.Errorf("the quotas that are used to 20 percent are %q", run.stdout)
	}
	none := i.want(0, "quota", "list", "--min-utilization", "20.1", "--output", "json")
	if none.stdout != "[]\n" || !strings.HasPrefix(none.stderr, "note: no quota in ") {
		t.Errorf("no quota is printed as %q, with %q on stderr", none.stdout, none.stderr)
	}
	for _, args := range [][]string{{"quota", "list", "1"}, {"quota", "list", "--min-utilization", "-1"}, {"quota", "list", "--min-utilization", "NaN"}, {"quota", "list", "--min-utilization", ""}} {
		if run := i.want(exitError, args...); run.stdout != "" {
			t.Errorf("disco %q printed %q", args, run.stdout)
		}
	}
	if run := i.want(0, "resource", "list"); strings.Contains(run.stdout, "q-1") {
		t.Errorf("the resources hold a quota:\n%s", run.stdout)
	}
}
