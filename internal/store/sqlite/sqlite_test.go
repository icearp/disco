package sqlite_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
	"github.com/icearp/disco/internal/store/storetest"
)

// lockFor takes the scan lock of the tests' Sub Account under a service provider, as a
// scan does before it writes a unit.
func lockFor(t *testing.T, database store.Store, scanId int64, provider string, now time.Time) {
	t.Helper()

	subAccount := store.SubAccount{ServiceProviderName: provider, SubAccountId: "111122223333"}
	if err := database.Lock(t.Context(), scanId, []store.SubAccount{subAccount}, now); err != nil {
		t.Fatalf("Lock gave the error %v", err)
	}
}

// opened returns a store in a new file, and closes it when the test ends.
func opened(t *testing.T) store.Store {
	t.Helper()

	database, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "disco.db"))
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close gave the error %v", err)
		}
	})
	return database
}

func TestConformance(t *testing.T) {
	t.Parallel()

	storetest.Run(t, opened)
}

// foreign makes a SQLite file that disco did not make, with the statements given.
func foreign(t *testing.T, statements ...string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "other.db")
	database, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open a file with the driver: %v", err)
	}
	for _, statement := range statements {
		if _, err := database.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close the file: %v", err)
	}
	return path
}

// copied copies a file into a folder.
func copied(t *testing.T, from, folder string) {
	t.Helper()

	content, err := os.ReadFile(from) //nolint:gosec // the test made the file
	if err != nil {
		t.Fatalf("read the file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(folder, filepath.Base(from)), content, 0o600); err != nil { //nolint:gosec // the test made the folder
		t.Fatalf("write the copy: %v", err)
	}
}

// leftBehind makes another program's database as a crash leaves it: in write-ahead
// log mode, with a log that holds what the file does not yet hold.
func leftBehind(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "other.db")
	database, err := sql.Open("sqlite", "file:"+path+"?_journal_mode=WAL")
	if err != nil {
		t.Fatalf("open a file with the driver: %v", err)
	}
	if _, err := database.ExecContext(t.Context(), "CREATE TABLE Notes (Body TEXT); INSERT INTO Notes VALUES ('a')"); err != nil {
		t.Fatalf("write the notes: %v", err)
	}
	// The copy is taken while the connection is open, so the log is not yet folded
	// into the file.
	folder := t.TempDir()
	copied(t, path, folder)
	copied(t, path+"-wal", folder)
	if err := database.Close(); err != nil {
		t.Fatalf("close the file: %v", err)
	}
	return filepath.Join(folder, "other.db")
}

// TestOpenRefuses covers the files Open will not use: one that is not a disco
// database, and a disco database with another schema version than this build reads.
// A file that is refused is left byte for byte as it was, and so is a log that was
// beside it. The test does not look at a log that was not there before: SQLite may
// make an empty one beside a database in write-ahead log mode.
func TestOpenRefuses(t *testing.T) {
	t.Parallel()

	text := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(text, []byte("This is a text file, and it is longer than the header of a database.\n"), 0o600); err != nil {
		t.Fatalf("write the text file: %v", err)
	}
	for name, refused := range map[string]struct {
		path string
		want error
	}{
		"a text file":                {text, store.ErrNotDisco},
		"another program's database": {foreign(t, "CREATE TABLE Notes (Body TEXT)"), store.ErrNotDisco},
		"a database with a log":      {leftBehind(t), store.ErrNotDisco},
		"a database closed in write-ahead log mode": {
			foreign(t, "PRAGMA journal_mode = WAL", "CREATE TABLE Notes (Body TEXT)"), store.ErrNotDisco,
		},
		"another program's id": {foreign(t, "PRAGMA application_id = 7"), store.ErrNotDisco},
		"a version with no id": {foreign(t, "PRAGMA user_version = 1"), store.ErrNotDisco},
		"an older schema":      {foreign(t, "PRAGMA application_id = 0x64697363", "CREATE TABLE Scan (ScanId INTEGER)"), store.ErrOlderFile},
		"a newer schema":       {foreign(t, "PRAGMA application_id = 0x64697363", "PRAGMA user_version = 2"), store.ErrNewerFile},
	} {
		content := func(suffix string) (read []byte, exists bool) {
			read, err := os.ReadFile(refused.path + suffix) //nolint:gosec // the test made the file
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("read the file: %v", err)
			}
			return read, err == nil
		}
		file, _ := content("")
		log, hadLog := content("-wal")
		if _, err := sqlite.Open(t.Context(), refused.path); !errors.Is(err, refused.want) {
			t.Errorf("Open of %s gave %v, want %v", name, err, refused.want)
		}
		if after, exists := content(""); !exists || !bytes.Equal(file, after) {
			t.Errorf("Open of %s changed the file, want it left as it was", name)
		}
		if after, exists := content("-wal"); hadLog && (!exists || !bytes.Equal(log, after)) {
			t.Errorf("Open of %s changed the log beside the file, want it left as it was", name)
		}
	}
}

// TestOpenAFileWithNoTables covers a SQLite file that holds nothing: no table, no
// application_id and no user_version. Open gives it the schema, as it does for a file
// of no bytes.
func TestOpenAFileWithNoTables(t *testing.T) {
	t.Parallel()

	path := foreign(t, "PRAGMA journal_mode = WAL")
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		t.Fatalf("the file has no bytes (error %v), want a SQLite file with no tables", err)
	}
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	}()
	if _, err = database.BeginScan(t.Context(), store.NewScan{Started: time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC)}); err != nil {
		t.Errorf("BeginScan gave the error %v", err)
	}
}

// TestOpenKeepsTheFilePrivate covers the mode of a new database: the file and what
// SQLite writes beside it are readable by their owner alone, in a folder whose name
// needs escaping.
func TestOpenKeepsTheFilePrivate(t *testing.T) {
	t.Parallel()

	folder := filepath.Join(t.TempDir(), "a b?c#d%e")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatalf("make the folder: %v", err)
	}
	database, err := sqlite.Open(t.Context(), filepath.Join(folder, "disco.db"))
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	if _, err = database.BeginScan(t.Context(), store.NewScan{Started: time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}

	files, err := os.ReadDir(folder)
	if err != nil {
		t.Fatalf("read the folder: %v", err)
	}
	var names []string
	for _, file := range files {
		info, err := file.Info()
		if err != nil {
			t.Fatalf("read the mode of %s: %v", file.Name(), err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has the mode %v, want 0600", file.Name(), info.Mode().Perm())
		}
		names = append(names, file.Name())
	}
	if want := []string{"disco.db", "disco.db-shm", "disco.db-wal"}; !slices.Equal(names, want) {
		t.Errorf("the folder holds %q, want %q", names, want)
	}
	if err := database.Close(); err != nil {
		t.Errorf("Close gave the error %v", err)
	}
}

// TestOpenAgain covers a database that is closed and opened again: it holds what was
// stored, and takes the next scan.
func TestOpenAgain(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	var scans []int64
	for range 2 {
		database, err := sqlite.Open(t.Context(), path)
		if err != nil {
			t.Fatalf("Open gave the error %v", err)
		}
		scanId, err := database.BeginScan(t.Context(), store.NewScan{Started: time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC)})
		if err != nil {
			t.Fatalf("BeginScan gave the error %v", err)
		}
		scans = append(scans, scanId)
		if err := database.Close(); err != nil {
			t.Fatalf("Close gave the error %v", err)
		}
	}
	if want := []int64{1, 2}; !slices.Equal(scans, want) {
		t.Errorf("the two scans have the ScanIds %v, want %v", scans, want)
	}
}

// TestOpenWhereNoFileCanBe covers a path in a folder that does not exist.
func TestOpenWhereNoFileCanBe(t *testing.T) {
	t.Parallel()

	_, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "missing", "disco.db"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Open gave %v, want an error that is fs.ErrNotExist", err)
	}
}

var errRules = errors.New("the change rules fail here")

// TestStagedRecordsGoWithTheirUnit covers the table of staged records: however a unit
// ends, none of its records stays there, and those of a unit in flight do.
func TestStagedRecordsGoWithTheirUnit(t *testing.T) {
	t.Parallel()

	database, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "disco.db"))
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	}()
	now := time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC)
	scanId, err := database.BeginScan(t.Context(), store.NewScan{Started: now})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	lockFor(t, database, scanId, "Test", now)
	begin := func(collector string) store.Staging {
		staging, err := database.BeginUnit(t.Context(), store.Unit{
			ScanId: scanId, ServiceProviderName: "Test", CollectorId: collector, ServiceName: "Test Service",
			SubAccountId: "111122223333", ResourceTypes: []string{"T::Thing"}, Started: now,
		})
		if err != nil {
			t.Fatalf("BeginUnit gave the error %v", err)
		}
		record := store.Record{}
		record.ResourceId, record.ResourceType, record.SubAccountId = "thing/"+collector, "T::Thing", "111122223333"
		if err := staging.Stage(t.Context(), record); err != nil {
			t.Fatalf("Stage gave the error %v", err)
		}
		return staging
	}
	wantStaged := func(want int, when string) {
		t.Helper()

		if got, err := database.StagedRows(t.Context()); err != nil || got != want {
			t.Errorf("%s, the store holds %d staged records (error %v), want %d", when, got, err, want)
		}
	}
	end := store.End{Outcome: store.Complete, Ended: now}

	inFlight, completed, failed, discarded := begin("in-flight"), begin("completed"), begin("failed"), begin("discarded")
	abandoned := begin("abandoned")
	ctx, giveUp := context.WithCancel(t.Context())
	giveUp()
	if err := abandoned.Complete(ctx, end, change.Apply); !errors.Is(err, context.Canceled) {
		t.Fatalf("Complete gave %v, want an error that is context.Canceled", err)
	}
	wantStaged(4, "with four units in flight, after a unit whose caller had given up")
	if err := completed.Complete(t.Context(), end, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
	wantStaged(3, "after a unit ended")
	failing := func(context.Context, change.Inventory, change.Unit) error { return errRules }
	if err := failed.Complete(t.Context(), end, failing); !errors.Is(err, errRules) {
		t.Fatalf("Complete gave %v, want the error of the rules", err)
	}
	wantStaged(2, "after a unit's end failed")
	if err := discarded.Discard(t.Context()); err != nil {
		t.Fatalf("Discard gave the error %v", err)
	}
	wantStaged(1, "after a unit was discarded")
	if err := inFlight.Discard(t.Context()); err != nil {
		t.Fatalf("Discard gave the error %v", err)
	}
}

// TestSettings covers the settings of the connections, read back on each: the write
// connection waits for another process, writes a write-ahead log and holds foreign
// keys, and the connections of the read pool hold them too and cannot write.
func TestSettings(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	}()
	examiner, err := sqlite.Examiner(path)
	if err != nil {
		t.Fatalf("Examiner gave the error %v", err)
	}
	defer examiner.Close() //nolint:errcheck // the test only reads
	for name, want := range map[string]string{"foreign_keys": "1", "busy_timeout": "100"} {
		var got string
		if failed := examiner.QueryRowContext(t.Context(), "SELECT * FROM pragma_"+name).Scan(&got); failed != nil || got != want {
			t.Errorf("the connection that examines a file has the setting %s at %q (error %v), want %q", name, got, failed, want)
		}
	}
	_, err = examiner.ExecContext(t.Context(), "INSERT INTO Scan (ScanStart) VALUES ('2026-12-01T06:00:00Z')")
	if code := codeOf(err); code != sqlite3.SQLITE_READONLY {
		t.Errorf("a write on the connection that examines a file gave %v, want an error with the code SQLITE_READONLY", err)
	}
	for name, want := range map[string]string{"journal_mode": "wal", "synchronous": "1", "foreign_keys": "1", "busy_timeout": "100"} {
		if got, err := database.WriterSetting(t.Context(), name); err != nil || got != want {
			t.Errorf("the write connection has the setting %s at %q (error %v), want %q", name, got, err, want)
		}
	}
	for name, want := range map[string]string{"query_only": "1", "foreign_keys": "1", "busy_timeout": "30000"} {
		if got, err := database.ReaderSettings(t.Context(), name); err != nil || got != [2]string{want, want} {
			t.Errorf("two connections of the read pool have the setting %s at %q (error %v), want %q on both", name, got, err, want)
		}
	}
	if write, read := database.PoolLimits(); write != 1 || read != 4 {
		t.Errorf("the pools open at most %d and %d connections, want 1 to write and 4 to read", write, read)
	}
	if code := codeOf(database.WriteThroughTheReadPool(t.Context())); code != sqlite3.SQLITE_READONLY {
		t.Errorf("a write through the read pool gave the SQLite code %d, want SQLITE_READONLY", code)
	}
}

// codeOf returns SQLite's code of an error, and 0 for an error that has none.
func codeOf(err error) int {
	var refused *driver.Error
	if !errors.As(err, &refused) {
		return 0
	}
	return refused.Code()
}

// TestAWriteWhoseCallerGivesUpInsideIt covers "A caller that gives up" under "What
// the store leaves open" in the design's section "Data model": a write's transaction
// is begun without the caller's context, so it is the store's to end. Here the caller
// gives up inside the transaction, when no statement is left to run, and the store
// commits what the transaction wrote. A transaction that had the caller's context
// could not be committed then.
func TestAWriteWhoseCallerGivesUpInsideIt(t *testing.T) {
	t.Parallel()

	database, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "disco.db"))
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	}()

	const scan = `
INSERT INTO Scan (ServiceProviderName, PrincipalId, PluginVersion, PluginSHA256, RulesSHA256, Options, State, ScanStart, Heartbeat)
VALUES ('Test', '', '', '', '', '', 'Running', '2026-12-01T06:00:00Z', '2026-12-01T06:00:00Z')`
	caller, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	err = database.StatementInWrite(caller, scan, func() error {
		giveUp()
		return nil
	})
	if err != nil {
		t.Errorf("a write whose caller gave up inside it gave the error %v, want none", err)
	}
	if _, found, failed := database.ReadScan(t.Context(), 1); failed != nil || !found {
		t.Errorf("the scan that the write stored was found: %t, with the error %v, want it stored", found, failed)
	}
}

// TestWriteLockAtBegin covers a transaction of the write connection before its first
// statement: it holds the file's write lock already, so another connection that wants
// it is told at once that the database is busy. Then the database opens all the same,
// and can be read, as a reader beside a running scan needs it.
func TestWriteLockAtBegin(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	}()
	scanId, err := database.BeginScan(t.Context(), store.NewScan{Started: time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}

	err = database.InWrite(t.Context(), func() error {
		impatient, failed := sql.Open("sqlite", "file:"+path+"?_busy_timeout=0")
		if failed != nil {
			return failed
		}
		defer impatient.Close() //nolint:errcheck // the test looks at the error of the statement

		if _, failed = impatient.ExecContext(t.Context(), "BEGIN IMMEDIATE"); codeOf(failed) != sqlite3.SQLITE_BUSY {
			t.Errorf("a second writer got %v, want an error with the code SQLITE_BUSY", failed)
		}

		reader, failed := sqlite.Open(t.Context(), path)
		if failed != nil {
			return failed
		}
		if _, failed = reader.Changes(t.Context(), scanId); failed != nil {
			t.Errorf("Changes beside a write gave the error %v", failed)
		}
		return reader.Close()
	})
	if err != nil {
		t.Fatalf("the write gave the error %v", err)
	}
}

// TestForeignKeysAreEnforced covers a scan that was never begun: SQLite refuses its
// scan lock, so its unit has none, and nothing of the unit is stored.
func TestForeignKeysAreEnforced(t *testing.T) {
	t.Parallel()

	database := opened(t)
	const never = 41
	subAccount := store.SubAccount{ServiceProviderName: "Test", SubAccountId: "111122223333"}
	err := database.Lock(t.Context(), never, []store.SubAccount{subAccount}, time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC))
	if code := codeOf(err); code != sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY {
		t.Errorf("Lock gave %v, want an error with the code SQLITE_CONSTRAINT_FOREIGNKEY", err)
	}
	staging, err := database.BeginUnit(t.Context(), store.Unit{
		ScanId: never, ServiceProviderName: "Test", CollectorId: "t.thing", ServiceName: "Test Service", SubAccountId: "111122223333",
	})
	if err != nil {
		t.Fatalf("BeginUnit gave the error %v", err)
	}
	record := store.Record{}
	record.ResourceId, record.ResourceType, record.SubAccountId = "thing/a", "T::Thing", "111122223333"
	if err = staging.Stage(t.Context(), record); err != nil {
		t.Fatalf("Stage gave the error %v", err)
	}
	err = staging.Complete(t.Context(), store.End{Outcome: store.Complete}, change.Apply)
	if !errors.Is(err, store.ErrNoLock) {
		t.Errorf("Complete gave %v, want store.ErrNoLock", err)
	}
	if _, found, err := database.Current(t.Context(), "Test", "thing/a"); err != nil || found {
		t.Errorf("Current found the resource: %t (error %v), want it absent", found, err)
	}
}

// TestOneLiveRowForAResourceId covers the index that lets a service provider have one
// live resource under a ResourceId, and any number of closed ones.
func TestOneLiveRowForAResourceId(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	}()
	if _, err = database.BeginScan(t.Context(), store.NewScan{Started: time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}

	direct, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open the file with the driver: %v", err)
	}
	defer direct.Close() //nolint:errcheck // the test looks at the errors of the statements
	const insert = `
INSERT INTO Resource (ServiceProviderName, SubAccountId, ServiceName, ResourceType, ResourceId, KeepIfReferenced, FirstSeenScanId, LastSeenScanId, DeletedScanId)
VALUES ('Test', '111122223333', 'Test Service', 'T::Thing', 'thing/a', 0, 1, 1, ?)`
	for _, row := range []struct {
		deleted any
		want    int
	}{{1, 0}, {1, 0}, {nil, 0}, {nil, sqlite3.SQLITE_CONSTRAINT_UNIQUE}} {
		if _, err := direct.ExecContext(t.Context(), insert, row.deleted); codeOf(err) != row.want {
			t.Errorf("a row with DeletedScanId %v gave %v, want the SQLite code %d", row.deleted, err, row.want)
		}
	}
}

// tableRows reads a query's rows from a database file, each as its columns joined by a
// bar, with a null as the sign ∅.
func tableRows(t *testing.T, path, query string) []string {
	t.Helper()

	file, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open the file with the driver: %v", err)
	}
	defer file.Close() //nolint:errcheck // the test only reads
	rows, err := file.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read
	names, err := rows.Columns()
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	var read []string
	for rows.Next() {
		columns := make([]sql.NullString, len(names))
		into := make([]any, len(names))
		for i := range columns {
			into[i] = &columns[i]
		}
		if err := rows.Scan(into...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		texts := make([]string, len(names))
		for i, column := range columns {
			texts[i] = "∅"
			if column.Valid {
				texts[i] = column.String
			}
		}
		read = append(read, strings.Join(texts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return read
}

// TestStoredRows covers the rows that three scans leave in the tables of the design's
// data model: a resource that is modified and then seen again, one that is renamed and
// then replaced, and one that goes.
func TestStoredRows(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	}()
	seen, err := canon.ParsePath("Seen")
	if err != nil {
		t.Fatalf("ParsePath gave the error %v", err)
	}
	pin, err := canon.ParsePath("Pin")
	if err != nil {
		t.Fatalf("ParsePath gave the error %v", err)
	}
	schema := change.Schema{Hash: "v1", Volatile: []canon.Path{seen}, Secret: []canon.Path{pin}}
	thing := func(resourceId, properties, uniqueId, target string) store.Record {
		record := store.Record{}
		record.ResourceId, record.ResourceType, record.SubAccountId = resourceId, "T::Thing", "111122223333"
		record.Properties, record.UniqueId = jsontext.Value(properties), uniqueId
		if target != "" {
			record.ResourceName, record.Tags = "a", map[string]string{"env": "dev"}
			record.Relationships = []change.Edge{{PropertyPath: "Target", RelationshipType: "References", TargetResourceId: target}}
		}
		record.ContentHash, err = schema.ContentHash(record.Version)
		if err != nil {
			t.Fatalf("ContentHash gave the error %v", err)
		}
		return record
	}
	now := time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC)
	for number, records := range [][]store.Record{
		{thing("thing/a", `{"Seen":1,"Size":1}`, "", "thing/b"), thing("thing/b", `{"Size":1}`, "u-1", ""), thing("thing/c", `{"Size":1}`, "", "")},
		{thing("thing/a", `{"Seen":2,"Size":2}`, "", "thing/d"), thing("thing/d", `{"Size":1}`, "u-1", "")},
		{thing("thing/a", `{"Seen":3,"Size":2}`, "", "thing/d"), thing("thing/d", `{"Size":1}`, "u-2", "")},
	} {
		scanId, err := database.BeginScan(t.Context(), store.NewScan{Started: now})
		if err != nil {
			t.Fatalf("BeginScan gave the error %v", err)
		}
		lockFor(t, database, scanId, "Test", now)
		staging, err := database.BeginUnit(t.Context(), store.Unit{
			ScanId: scanId, ServiceProviderName: "Test", CollectorId: "t.thing", ServiceName: fmt.Sprintf("Service %d", number+1),
			SubAccountId: "111122223333", ResourceTypes: []string{"T::Thing"}, Schema: schema,
			Replacement: map[string]string{"T::Thing": "UniqueId"}, Started: now,
		})
		if err != nil {
			t.Fatalf("BeginUnit gave the error %v", err)
		}
		for _, record := range records {
			if err := staging.Stage(t.Context(), record); err != nil {
				t.Fatalf("Stage gave the error %v", err)
			}
		}
		if err := staging.Complete(t.Context(), store.End{Outcome: store.Complete, Ended: now}, change.Apply); err != nil {
			t.Fatalf("Complete gave the error %v", err)
		}
		if err := database.Unlock(t.Context(), scanId); err != nil {
			t.Fatalf("Unlock gave the error %v", err)
		}
	}

	for _, table := range []struct {
		query string
		want  []string
	}{
		{
			`SELECT ResourceKey, ResourceId, ServiceName, RegionId, ParentResourceId, UniqueId, ManagedBy, OwnerAccountId,
			   OwnerAccountName, CreatedTime, PreviousResourceKey, FirstSeenScanId, LastSeenScanId, DeletedScanId
			 FROM Resource ORDER BY ResourceKey`,
			[]string{
				"1|thing/a|Service 1|∅|∅|∅|∅|∅|∅|∅|∅|1|3|∅",
				"2|thing/b|Service 1|∅|∅|u-1|∅|∅|∅|∅|∅|1|1|2",
				"3|thing/c|Service 1|∅|∅|∅|∅|∅|∅|∅|∅|1|1|2",
				"4|thing/d|Service 2|∅|∅|u-1|∅|∅|∅|∅|2|2|2|3",
				"5|thing/d|Service 3|∅|∅|u-2|∅|∅|∅|∅|∅|3|3|∅",
			},
		},
		{
			`SELECT ResourceKey, VersionNumber, ResourceName, AvailabilityZone, Tags, Properties, Unread, CollectorSchemaKey,
			   ValidFromScanId, ValidToScanId
			 FROM ResourceVersion ORDER BY ResourceKey, VersionNumber`,
			[]string{
				`1|1|a|∅|{"env":"dev"}|{"Seen":1,"Size":1}|∅|1|1|2`,
				`1|2|a|∅|{"env":"dev"}|{"Seen":3,"Size":2}|∅|1|2|∅`,
				`2|1|∅|∅|∅|{"Size":1}|∅|1|1|2`,
				`3|1|∅|∅|∅|{"Size":1}|∅|1|1|2`,
				`4|1|∅|∅|∅|{"Size":1}|∅|1|2|3`,
				`5|1|∅|∅|∅|{"Size":1}|∅|1|3|∅`,
			},
		},
		{
			`SELECT ResourceKey, VersionNumber, RelationshipType, PropertyPath, TargetResourceId
			 FROM Relationship ORDER BY ResourceKey, VersionNumber`,
			[]string{"1|1|References|Target|thing/b", "1|2|References|Target|thing/d"},
		},
		{
			`SELECT ScanId, ChangeType, EntityType, ResourceKey, ResourceId, PreviousResourceId, Diff IS NOT NULL
			 FROM Change ORDER BY ChangeId`,
			[]string{
				"1|Discovered|Resource|1|thing/a|∅|0", "1|Discovered|Resource|2|thing/b|∅|0", "1|Discovered|Resource|3|thing/c|∅|0",
				"2|Modified|Resource|1|thing/a|∅|1", "2|Renamed|Resource|4|thing/d|thing/b|0", "2|Deleted|Resource|3|thing/c|∅|0",
				"3|Replaced|Resource|5|thing/d|∅|0",
			},
		},
		{
			`SELECT ServiceProviderName, CollectorId, SchemaHash, Fields, Volatile, SecretPaths, Ordered, ReferencePaths FROM CollectorSchema`,
			[]string{`Test|t.thing|v1|[]|["Seen"]|["Pin"]|[]|[]`},
		},
		{
			`SELECT ScanId, CollectorId, RegionId, Outcome, Attempts, RecordCount, UnreadCount, Error
			 FROM ScanUnit ORDER BY ScanId`,
			[]string{"1|t.thing|∅|Complete|1|3|0|∅", "2|t.thing|∅|Complete|1|2|0|∅", "3|t.thing|∅|Complete|1|2|0|∅"},
		},
	} {
		if got := tableRows(t, path, table.query); !slices.Equal(got, table.want) {
			t.Errorf("%s gave\n%s\nwant\n%s", table.query, strings.Join(got, "\n"), strings.Join(table.want, "\n"))
		}
	}
}
