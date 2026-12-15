package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	sqlite3 "modernc.org/sqlite/lib"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
)

// writeLock takes SQLite's write lock on a database file from a connection of its
// own, as a scan of another process does while it writes a unit. Like a store's write
// connection, it puts the file into the write-ahead mode first. It returns the function
// that gives the lock up.
func writeLock(t *testing.T, path string) (release func()) {
	t.Helper()

	other, err := sql.Open("sqlite", "file:"+path+"?_journal_mode=WAL&_txlock=immediate")
	if err != nil {
		t.Fatalf("open the file with the driver: %v", err)
	}
	// The lock must outlive the test's context, which ends before the cleanup runs.
	holding, err := other.BeginTx(context.WithoutCancel(t.Context()), nil)
	if err != nil {
		t.Fatalf("take the write lock: %v", err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			if err := errors.Join(holding.Rollback(), other.Close()); err != nil {
				t.Errorf("give the write lock up: %v", err)
			}
		})
	}
	t.Cleanup(release)
	return release
}

// oneThing opens the staging of a unit in a scan and stages one record.
func oneThing(t *testing.T, database store.Store, scanId int64) store.Staging {
	t.Helper()

	schema := change.Schema{Hash: "v1"}
	staging, err := database.BeginUnit(t.Context(), store.Unit{
		ScanId: scanId, ServiceProviderName: "Test", CollectorId: "t.thing", ServiceName: "Test Service",
		SubAccountId: "111122223333", ResourceTypes: []string{"T::Thing"}, Schema: schema, Started: firstHour(),
	})
	if err != nil {
		t.Fatalf("BeginUnit gave the error %v", err)
	}
	record := store.Record{}
	record.ResourceId, record.ResourceType, record.SubAccountId = "thing/a", "T::Thing", "111122223333"
	if record.ContentHash, err = schema.ContentHash(record.Version); err != nil {
		t.Fatalf("ContentHash gave the error %v", err)
	}
	if err := staging.Stage(t.Context(), record); err != nil {
		t.Fatalf("Stage gave the error %v", err)
	}
	return staging
}

func firstHour() time.Time { return time.Date(2026, time.December, 1, 6, 0, 0, 0, time.UTC) }

// TestABusyDatabase covers "A busy database" in the design's table of decisions, and
// "Concurrency" in its section "Data model": a unit whose write cannot begin waits for
// the other writer, up to a fixed time, and then fails with the reason that the
// database was busy. Nothing of the unit is stored, and the store writes again once
// the other writer is done.
func TestABusyDatabase(t *testing.T) {
	t.Parallel()

	const wait = 300 * time.Millisecond
	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.OpenWithBusyWait(t.Context(), path, wait)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	}()
	scanId, err := database.BeginScan(t.Context(), firstHour())
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	staging := oneThing(t, database, scanId)
	end := store.End{Outcome: store.Complete, Ended: firstHour()}

	release := writeLock(t, path)
	began := time.Now()
	if err = staging.Complete(t.Context(), end, change.Apply); !errors.Is(err, store.ErrBusy) {
		t.Errorf("Complete beside another writer gave the error %v, want store.ErrBusy", err)
	}
	if waited := time.Since(began); waited < wait || waited > 10*time.Second {
		t.Errorf("Complete gave up after %v, want soon after its wait of %v", waited, wait)
	}
	if _, err = database.BeginScan(t.Context(), firstHour()); !errors.Is(err, store.ErrBusy) {
		t.Errorf("BeginScan beside another writer gave the error %v, want store.ErrBusy", err)
	}
	release()

	if rows, failed := database.StagedRows(t.Context()); failed != nil || rows != 0 {
		t.Errorf("the store holds %d staged records of the unit that failed, and the error %v", rows, failed)
	}
	if runs, failed := database.UnitRuns(t.Context(), scanId); failed != nil || len(runs) != 0 {
		t.Errorf("the unit that failed left the outcome rows %v, and the error %v", runs, failed)
	}
	if err = oneThing(t, database, scanId).Complete(t.Context(), end, change.Apply); err != nil {
		t.Fatalf("Complete after the other writer was done gave the error %v", err)
	}
	if runs, failed := database.UnitRuns(t.Context(), scanId); failed != nil || len(runs) != 1 {
		t.Errorf("the unit after it left the outcome rows %v, and the error %v, want one row", runs, failed)
	}
}

// TestACallerEndsTheWaitForABusyDatabase covers "A busy database" under "What the
// store leaves open" in the design's section "Data model": a caller that gives up
// while a write waits for another writer ends the wait. The write ends with the
// caller's reason, long before the store's own wait of 30 seconds has passed.
func TestACallerEndsTheWaitForABusyDatabase(t *testing.T) {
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
	writeLock(t, path)

	impatient, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, err = database.BeginScan(impatient, firstHour())
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, store.ErrBusy) {
		t.Errorf("BeginScan gave the error %v, want the context's and not store.ErrBusy", err)
	}
	if waited := time.Since(began); waited > 10*time.Second {
		t.Errorf("BeginScan returned %v after its caller gave up", waited)
	}
}

// TestAWriteWaitsForABusyDatabase covers "A busy database" in the design's table of
// decisions, "waits for the other writer": a write that finds the lock taken begins
// once the other writer is done.
//
// Its limit: the other writer is done after a fixed time. Were the test held up for
// longer than that before its write, the write would find the lock free and the test
// would pass without a wait.
func TestAWriteWaitsForABusyDatabase(t *testing.T) {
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
	// The other writer is done after more than one of the store's tries.
	done := time.AfterFunc(250*time.Millisecond, writeLock(t, path))
	defer done.Stop()

	if _, err = database.BeginScan(t.Context(), firstHour()); err != nil {
		t.Errorf("BeginScan beside a writer that finished gave the error %v", err)
	}
}

// TestOnlyABusyDatabaseIsWaitedFor covers "A busy database" under "What the store
// leaves open" in the design's section "Data model": a write that cannot begin for
// another reason than a busy database fails with that reason, and not with
// store.ErrBusy, and is not tried again. Here the write connection is inside a
// transaction already, so SQLite refuses to begin one.
func TestOnlyABusyDatabaseIsWaitedFor(t *testing.T) {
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
	if err = database.OnWriter(t.Context(), "BEGIN"); err != nil {
		t.Fatalf("BEGIN on the write connection gave the error %v", err)
	}

	began := time.Now()
	_, err = database.BeginScan(t.Context(), firstHour())
	if codeOf(err) != sqlite3.SQLITE_ERROR || errors.Is(err, store.ErrBusy) {
		t.Errorf("BeginScan gave the error %v, want SQLite's SQLITE_ERROR and not store.ErrBusy", err)
	}
	if waited := time.Since(began); waited > 10*time.Second {
		t.Errorf("BeginScan failed after %v, want at once: the store's wait is for a busy database only", waited)
	}

	if err = database.OnWriter(t.Context(), "ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK on the write connection gave the error %v", err)
	}
	if _, err = database.BeginScan(t.Context(), firstHour()); err != nil {
		t.Errorf("BeginScan after it gave the error %v", err)
	}
}

// TestOpenBesideAWriter covers "A busy database" under "What the store leaves open"
// in the design's section "Data model": Open of a file with no schema, while another
// process holds the write lock, as a store does that is writing the schema. The schema
// cannot be written, and Open gives store.ErrBusy once its wait has passed.
func TestOpenBesideAWriter(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	writeLock(t, path)

	database, err := sqlite.OpenWithBusyWait(t.Context(), path, 300*time.Millisecond)
	if !errors.Is(err, store.ErrBusy) {
		t.Errorf("Open beside another writer gave the error %v, want store.ErrBusy", err)
	}
	if database != nil {
		t.Errorf("Open gave a store with its error; closing it gave %v", database.Close())
	}
}
