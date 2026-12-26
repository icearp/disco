package app_test

import (
	"bytes"
	"database/sql"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
)

// remembered returns a database with one scan that began a while ago, never ended and
// has not been heard of since. Its one unit was tried twice.
func remembered(t *testing.T, began time.Time) *app.Database {
	t.Helper()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	scanId, err := database.BeginScan(t.Context(), store.NewScan{
		ServiceProviderName: "Fake", PrincipalId: "role/audit", PluginVersion: "1.2.3", PluginSHA256: "a1", RulesSHA256: "b2", Options: `{"Only":{}}`, Started: began,
	})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	if err = database.Lock(t.Context(), scanId, []store.SubAccount{{ServiceProviderName: "Fake", SubAccountId: "111122223333"}}, began); err != nil {
		t.Fatalf("Lock gave the error %v", err)
	}
	for attempt := range 2 {
		tried(t, database, scanId, began.Add(time.Duration(attempt)*time.Minute))
	}
	if err = database.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	opened, err := app.OpenToRead(t.Context(), path)
	if err != nil {
		t.Fatalf("OpenToRead gave the error %v", err)
	}
	t.Cleanup(func() {
		if err := opened.Close(); err != nil {
			t.Errorf("Close gave the error %v", err)
		}
	})
	return opened
}

// tried plays a try of the unit, which begins a minute after a time and lasts four.
func tried(t *testing.T, database store.Store, scanId int64, at time.Time) {
	t.Helper()

	staging, err := database.BeginUnit(t.Context(), store.Unit{
		ScanId: scanId, ServiceProviderName: "Fake", CollectorId: "fake.thing", SubAccountId: "111122223333", RegionId: "r-1",
		ResourceTypes: []string{"T"}, Started: at.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("BeginUnit gave the error %v", err)
	}
	for _, resourceId := range []string{"a", "b", "c"} {
		record := store.Record{}
		record.ResourceId, record.ResourceType, record.SubAccountId, record.RegionId = resourceId, "T", "111122223333", "r-1"
		record.Properties = jsontext.Value(`{}`)
		if resourceId == "a" {
			record.Unread = jsontext.Value(`[{"Operation":"GetThing"}]`)
		}
		if err := staging.Stage(t.Context(), record); err != nil {
			t.Fatalf("Stage gave the error %v", err)
		}
	}
	end := store.End{Outcome: store.Partial, Ended: at.Add(5 * time.Minute), Error: "throttled"}
	if err := staging.Complete(t.Context(), end, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
}

func asText(t *testing.T, value any) string {
	t.Helper()

	text, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		t.Fatalf("Marshal gave the error %v", err)
	}
	return string(text)
}

// TestWhatIsShownOfAScan covers "The commands that read scans" under "CLI surface" in
// the design: every column of a scan and of its units. A scan that runs has no end. One
// whose process died is shown as the next scan will mark it: interrupted, and ended when
// it was last heard of.
func TestWhatIsShownOfAScan(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	for name, c := range map[string]struct {
		began time.Time
		state string
	}{
		"Running": {now, `"State":"Running","ScanStart":"%","Heartbeat":"%","ScanEnd":null`},
		"Dead":    {now.Add(-time.Hour), `"State":"Interrupted","ScanStart":"%","Heartbeat":"%","ScanEnd":"%"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			at := func(minutes int) string {
				return c.began.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339)
			}
			database := remembered(t, c.began)
			wantScan := `{"ScanId":1,"ServiceProviderName":"Fake","PrincipalId":"role/audit","PluginVersion":"1.2.3","PluginSHA256":"a1","RulesSHA256":"b2",` +
				`"Options":{"Only":{}},` + strings.ReplaceAll(c.state, "%", at(0)) + `}`

			scans, err := database.Scans(t.Context())
			if got := asText(t, scans); err != nil || got != "["+wantScan+"]" {
				t.Errorf("Scans gave the error %v and\n%s\nwant\n%s", err, got, wantScan)
			}
			scan, counts, err := database.Scan(t.Context(), 1)
			if got := asText(t, scan); err != nil || got != wantScan {
				t.Errorf("Scan gave the error %v and\n%s\nwant\n%s", err, got, wantScan)
			}
			if got, want := asText(t, counts), `{"Units":[{"Name":"Partial","Count":1}],"Changes":[{"Name":"Discovered","Count":3}]}`; got != want {
				t.Errorf("the counts are %s, want %s", got, want)
			}
			of, units, err := database.Units(t.Context(), 1, nil)
			wantUnits := `[{"ScanId":1,"ServiceProviderName":"Fake","CollectorId":"fake.thing","SubAccountId":"111122223333","RegionId":"r-1","Outcome":"Partial",` +
				`"Attempts":2,"RecordCount":3,"UnreadCount":1,"Error":"throttled","UnitStart":"` + at(1) + `","UnitEnd":"` + at(6) + `"}]`
			if got := asText(t, units); err != nil || got != wantUnits || asText(t, of) != wantScan {
				t.Errorf("Units gave the error %v, the scan %s and\n%s\nwant\n%s", err, asText(t, of), got, wantUnits)
			}
		})
	}
}

// TestAnEmptyFileIsNoDatabase covers the same section: a file with nothing in it is
// refused and stays as it is. So does one of SQLite with no table, which a scan leaves
// that is killed as it makes the database.
func TestAnEmptyFileIsNoDatabase(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	noBytes, noTables := filepath.Join(folder, "no-bytes.db"), filepath.Join(folder, "no-tables.db")
	if err := os.WriteFile(noBytes, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	database, err := sql.Open("sqlite", noTables)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = database.ExecContext(t.Context(), "PRAGMA journal_mode = WAL"); err != nil {
		t.Fatal(err)
	}
	if err = database.Close(); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(folder, "missing.db")
	if _, err := app.OpenToRead(t.Context(), missing); !errors.Is(err, app.ErrNoDatabase) {
		t.Errorf("OpenToRead of no file gave the error %v, want app.ErrNoDatabase", err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("reading made the file: %v", err)
	}
	for _, path := range []string{noBytes, noTables} {
		before, err := os.ReadFile(path) //nolint:gosec // the test made the file
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.OpenToRead(t.Context(), path); !errors.Is(err, app.ErrNoDatabase) {
			t.Errorf("OpenToRead of %s gave the error %v, want app.ErrNoDatabase", path, err)
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) { //nolint:gosec // the test made the file
			t.Errorf("%s had %d bytes and has %d, with the error %v", path, len(before), len(after), err)
		}
	}
}

// TestTheNamesOfOutcomes covers "--fail-on names unit outcomes" in the same section.
func TestTheNamesOfOutcomes(t *testing.T) {
	t.Parallel()

	every := []string{"complete", "partial", "denied", "not-enabled", "unsupported", "failed", "not-run"}
	if parsed, err := app.ParseOutcomes(every); err != nil || len(parsed) != len(every) || !parsed[store.NotRun] || !parsed[store.Complete] {
		t.Errorf("ParseOutcomes gave %v and the error %v", parsed, err)
	}
	if parsed, err := app.ParseFailOn(every[1:]); err != nil || len(parsed) != len(every)-1 {
		t.Errorf("ParseFailOn gave %v and the error %v", parsed, err)
	}
	if _, err := app.ParseFailOn(every[:1]); !errors.Is(err, app.ErrOutcome) {
		t.Errorf("ParseFailOn of complete gave the error %v, want app.ErrOutcome", err)
	}
}

// TestRebaselinedIsHidden covers "Rebaselined is hidden" under "CLI surface" in the
// design: a change that only the collector made is listed when it is named, and not
// otherwise.
func TestRebaselinedIsHidden(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	written, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	began := time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC)
	for number, properties := range []string{`{"Size":1}`, `{"Size":1,"Color":"red"}`} {
		collected(t, written, began.Add(time.Duration(number)*time.Hour), properties)
	}
	if err = written.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	database, err := app.OpenToRead(t.Context(), path)
	if err != nil {
		t.Fatalf("OpenToRead gave the error %v", err)
	}
	defer database.Close() //nolint:errcheck // it was only read
	for want, types := range map[string][]change.Type{`"Discovered"`: nil, `"Rebaselined"`: {change.Rebaselined}} {
		changes, err := database.Changes(t.Context(), "", types)
		if err != nil || len(changes.Rows) != 1 || string(changes.Rows[0].Value("ChangeType")) != want {
			t.Errorf("the types %v list %s with the error %v, want one change, %s", types, asText(t, changes), err, want)
		}
	}
}

// collected plays a scan of one resource, whose collector's fields are its properties.
func collected(t *testing.T, database store.Store, at time.Time, properties string) {
	t.Helper()

	var members map[string]jsontext.Value
	if err := json.Unmarshal([]byte(properties), &members); err != nil {
		t.Fatal(err)
	}
	schema := change.Schema{Hash: properties}
	for name := range members {
		field, err := canon.ParsePath(name)
		if err != nil {
			t.Fatal(err)
		}
		schema.Fields = append(schema.Fields, field)
	}
	scanId, err := database.BeginScan(t.Context(), store.NewScan{ServiceProviderName: "Fake", Started: at})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	if err = database.Lock(t.Context(), scanId, []store.SubAccount{{ServiceProviderName: "Fake", SubAccountId: "111122223333"}}, at); err != nil {
		t.Fatalf("Lock gave the error %v", err)
	}
	staging, err := database.BeginUnit(t.Context(), store.Unit{
		ScanId: scanId, ServiceProviderName: "Fake", CollectorId: "fake.thing", SubAccountId: "111122223333", ResourceTypes: []string{"T"}, Schema: schema, Started: at,
	})
	if err != nil {
		t.Fatalf("BeginUnit gave the error %v", err)
	}
	record := store.Record{}
	record.ResourceId, record.ResourceType, record.SubAccountId, record.Properties = "a", "T", "111122223333", jsontext.Value(properties)
	if record.ContentHash, err = schema.ContentHash(record.Version); err != nil {
		t.Fatalf("ContentHash gave the error %v", err)
	}
	if err = staging.Stage(t.Context(), record); err != nil {
		t.Fatalf("Stage gave the error %v", err)
	}
	if err = staging.Complete(t.Context(), store.End{Outcome: store.Complete, Ended: at.Add(time.Minute)}, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
	if err = database.Unlock(t.Context(), scanId); err != nil {
		t.Fatalf("Unlock gave the error %v", err)
	}
}

// TestWhatSinceMeans covers "The inventory and the change log" under "CLI surface" in the
// design: a day is its start in UTC, and a time counts with its zone.
func TestWhatSinceMeans(t *testing.T) {
	t.Parallel()

	// The unit ends a minute after midnight.
	path := filepath.Join(t.TempDir(), "disco.db")
	written, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	collected(t, written, time.Date(2026, time.December, 2, 0, 0, 0, 0, time.UTC), `{"Size":1}`)
	if err = written.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	database, err := app.OpenToRead(t.Context(), path)
	if err != nil {
		t.Fatalf("OpenToRead gave the error %v", err)
	}
	defer database.Close() //nolint:errcheck // it was only read
	for since, want := range map[string]int{
		"": 1, "2026-12-02": 1, "2026-12-03": 0, "2026-12-02T00:01:00Z": 1, "2026-12-02T00:01:01Z": 0,
		"2026-12-02T02:01:00+02:00": 1, "2026-12-02T00:01:00-01:00": 0, "1": 0,
	} {
		if changes, failed := database.Changes(t.Context(), since, nil); failed != nil || len(changes.Rows) != want {
			t.Errorf("since %q lists %d changes with the error %v, want %d", since, len(changes.Rows), failed, want)
		}
	}
	tags, err := app.ParseTags([]string{"a=b=c", "d="})
	if want := `[{"Key":"a","Value":"b=c"},{"Key":"d","Value":""}]`; err != nil || asText(t, tags) != want {
		t.Errorf("the tags are %s with the error %v, want %s", asText(t, tags), err, want)
	}
}

// TestAScanThatRecordedNothingHasGaps covers "The inventory and the change log" in the
// design: a scan that was stopped before its first unit ended has no unit that says so,
// and it missed everything.
func TestAScanThatRecordedNothingHasGaps(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	written, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	began := time.Date(2026, time.December, 2, 0, 0, 0, 0, time.UTC)
	collected(t, written, began, `{"Size":1}`)
	stopped, err := written.BeginScan(t.Context(), store.NewScan{ServiceProviderName: "Fake", Started: began.Add(time.Hour)})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	if err = written.EndScan(t.Context(), stopped, store.ScanInterrupted, began.Add(2*time.Hour)); err != nil {
		t.Fatalf("EndScan gave the error %v", err)
	}
	if err = written.EndScan(t.Context(), stopped-1, store.ScanEnded, began.Add(time.Minute)); err != nil {
		t.Fatalf("EndScan gave the error %v", err)
	}
	if err = written.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	database, err := app.OpenToRead(t.Context(), path)
	if err != nil {
		t.Fatalf("OpenToRead gave the error %v", err)
	}
	defer database.Close() //nolint:errcheck // it was only read
	if gaps, err := database.WithGaps(t.Context(), ""); err != nil || !slices.Equal(gaps, []int64{stopped}) {
		t.Errorf("the scans with gaps are %v with the error %v, want %d alone", gaps, err, stopped)
	}
}
