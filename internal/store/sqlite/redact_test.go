package sqlite_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
)

// planted is what each resource of planting holds, and shorter what replaces it.
const (
	planted = "PLANTED"
	shorter = "[r]"
)

// planting returns the path of a database with many resources that hold the planted
// text, of many sizes, so that a replacement moves what is stored between pages.
func planting(t *testing.T, database store.Store) {
	t.Helper()

	scanId, err := database.BeginScan(t.Context(), store.NewScan{RulesSHA256: "old", Started: firstHour()})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	lockFor(t, database, scanId, "Test", firstHour())
	staging, err := database.BeginUnit(t.Context(), store.Unit{
		ScanId: scanId, ServiceProviderName: "Test", CollectorId: "t.thing", ServiceName: "Test Service", SubAccountId: "111122223333",
		ResourceTypes: []string{"T::Thing"}, Schema: change.Schema{Hash: "v1"}, Started: firstHour(),
	})
	if err != nil {
		t.Fatalf("BeginUnit gave the error %v", err)
	}
	for number := range 1500 {
		record := store.Record{}
		record.ResourceId, record.ResourceType, record.SubAccountId = fmt.Sprintf("thing/%d", number), "T::Thing", "111122223333"
		record.Properties = fmt.Appendf(nil, `{"Key":"%s%d%s"}`, planted, number, strings.Repeat("x", 100+number*37%6000))
		if err := staging.Stage(t.Context(), record); err != nil {
			t.Fatalf("Stage gave the error %v", err)
		}
	}
	if err := staging.Complete(t.Context(), store.End{Outcome: store.Complete, Ended: firstHour()}, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
	if err := errors.Join(database.Unlock(t.Context(), scanId), database.EndScan(t.Context(), scanId, store.ScanEnded, firstHour())); err != nil {
		t.Fatalf("the scan did not end: %v", err)
	}
}

// replacing replaces the planted text.
func replacing() store.Redacting {
	return store.Redacting{
		RulesSHA256: "new",
		Version: func(version change.Version, _ change.Schema) (change.Version, error) {
			version.Properties = jsontext.Value(strings.ReplaceAll(string(version.Properties), planted, shorter))
			return version, nil
		},
		Diff: func(entries []canon.Entry, _ change.Schema) ([]canon.Entry, error) { return entries, nil },
	}
}

func countPlanted(t *testing.T, path string) int {
	t.Helper()

	count := 0
	for _, file := range []string{path, path + "-wal"} {
		content, err := os.ReadFile(file) //nolint:gosec // the test's own file
		if err != nil {
			t.Fatal(err)
		}
		count += bytes.Count(content, []byte(planted))
	}
	return count
}

// TestARedactionLeavesNoCopy covers "Rule upgrades" under "Secret redaction" in the
// design: SQLite leaves the old text in the unused parts of the file and in its
// write-ahead log, and a redaction rids both of it.
func TestARedactionLeavesNoCopy(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer database.Close() //nolint:errcheck // the test is about the file
	planting(t, database)
	if countPlanted(t, path) == 0 {
		t.Fatal("the file holds no planted text before the redaction")
	}

	if _, err := database.Redact(t.Context(), firstHour(), replacing()); err != nil {
		t.Fatalf("Redact gave the error %v", err)
	}

	if left := countPlanted(t, path); left != 0 {
		t.Errorf("%d copies of the planted text are left", left)
	}
}

// TestARedactionBesideAReader covers the same: a program that reads the database keeps
// the write-ahead log from being emptied. The redaction then says that copies can be
// left, and does not count as done. The next one gets to its end.
func TestARedactionBesideAReader(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.OpenWithBusyWait(t.Context(), path, 300*time.Millisecond)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer database.Close() //nolint:errcheck // the test is about the file
	planting(t, database)
	release := hold(t, "file:"+path+"?_journal_mode=WAL&_txlock=deferred", "CREATE TEMP TABLE Held AS SELECT count(*) FROM Resource")

	redacted, err := database.Redact(t.Context(), firstHour(), replacing())
	if !errors.Is(err, store.ErrUnfinished) || !errors.Is(err, store.ErrBusy) || redacted.VersionsChanged != 1500 {
		t.Errorf("Redact beside a reader gave %+v and the error %v", redacted, err)
	}
	if needed, err := database.NeedsRedaction(t.Context(), "new"); err != nil || !needed {
		t.Errorf("NeedsRedaction gave %t and the error %v, want true", needed, err)
	}

	release()
	if _, err := database.Redact(t.Context(), firstHour(), replacing()); err != nil {
		t.Errorf("Redact once the reader had gone gave the error %v", err)
	}
	if needed, err := database.NeedsRedaction(t.Context(), "new"); err != nil || needed {
		t.Errorf("NeedsRedaction gave %t and the error %v, want false", needed, err)
	}
	if left := countPlanted(t, path); left != 0 {
		t.Errorf("%d copies of the planted text are left", left)
	}
}

// TestARedactionThatIsInterrupted covers the same: a caller that gives up gets its own
// reason, and what is stored is as it was, or is redacted whole.
func TestARedactionThatIsInterrupted(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer database.Close() //nolint:errcheck // the test is about the file
	planting(t, database)
	interrupted, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	rule := replacing()
	whole := rule.Version
	rule.Version = func(version change.Version, schema change.Schema) (change.Version, error) {
		if version.ResourceId == "thing/900" {
			interrupt()
		}
		return whole(version, schema)
	}

	if _, err := database.Redact(interrupted, firstHour(), rule); !errors.Is(err, context.Canceled) || errors.Is(err, store.ErrUnfinished) {
		t.Errorf("Redact gave the error %v, want context.Canceled", err)
	}

	for _, resourceId := range []string{"thing/0", "thing/900", "thing/1499"} {
		if record, _, err := database.Current(t.Context(), "Test", resourceId); err != nil || !strings.Contains(string(record.Properties), planted) {
			t.Errorf("the properties of %s were changed, or could not be read: %v", resourceId, err)
		}
	}
}
