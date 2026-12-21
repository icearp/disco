package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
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

	return hold(t, "file:"+path+"?_journal_mode=WAL&_txlock=immediate", "")
}

// hold keeps a transaction open on a connection that the driver opens under a name,
// and with it the lock that the transaction takes. Where a statement is given, the
// transaction runs it first: a transaction that takes no lock as it begins takes one
// with its first statement.
func hold(t *testing.T, dataSource, statement string) (release func()) {
	t.Helper()

	other, err := sql.Open("sqlite", dataSource)
	if err != nil {
		t.Fatalf("open the file with the driver: %v", err)
	}
	// The lock must outlive the test's context, which ends before the cleanup runs.
	holding, err := other.BeginTx(context.WithoutCancel(t.Context()), nil)
	if err != nil {
		t.Fatalf("take the lock: %v", err)
	}
	if statement != "" {
		if _, err := holding.ExecContext(context.WithoutCancel(t.Context()), statement); err != nil {
			t.Fatalf("take the lock with %s: %v", statement, err)
		}
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			if err := errors.Join(holding.Rollback(), other.Close()); err != nil {
				t.Errorf("give the lock up: %v", err)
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
	lockFor(t, database, scanId, "Test", firstHour())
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
	scanId, err := database.BeginScan(t.Context(), store.NewScan{Started: firstHour()})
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
	if _, err = database.BeginScan(t.Context(), store.NewScan{Started: firstHour()}); !errors.Is(err, store.ErrBusy) {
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

// TestScanLocksBesideAWriter covers "A busy database" under "What the store leaves
// open" in the design's section "Data model": the three calls of the scan locks are
// writes, and each fails with store.ErrBusy when another process kept the database
// locked.
func TestScanLocksBesideAWriter(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.OpenWithBusyWait(t.Context(), path, 150*time.Millisecond)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	}()
	scanId, err := database.BeginScan(t.Context(), store.NewScan{Started: firstHour()})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	lockFor(t, database, scanId, "Test", firstHour())
	held := []store.SubAccount{{ServiceProviderName: "Test", SubAccountId: "444455556666"}}

	defer writeLock(t, path)()
	if err = database.Lock(t.Context(), scanId, held, firstHour()); !errors.Is(err, store.ErrBusy) {
		t.Errorf("Lock beside another writer gave the error %v, want store.ErrBusy", err)
	}
	if err = database.Heartbeat(t.Context(), scanId, firstHour()); !errors.Is(err, store.ErrBusy) {
		t.Errorf("Heartbeat beside another writer gave the error %v, want store.ErrBusy", err)
	}
	if err = database.Unlock(t.Context(), scanId); !errors.Is(err, store.ErrBusy) {
		t.Errorf("Unlock beside another writer gave the error %v, want store.ErrBusy", err)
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
	_, err = database.BeginScan(impatient, store.NewScan{Started: firstHour()})
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, store.ErrBusy) {
		t.Errorf("BeginScan gave the error %v, want the context's and not store.ErrBusy", err)
	}
	if waited := time.Since(began); waited > 10*time.Second {
		t.Errorf("BeginScan returned %v after its caller gave up", waited)
	}
}

// refusedOnce is a context that runs a step the first time it is asked for its error.
// A BeginScan that succeeds asks that only after a try that SQLite refused because
// the database was busy, so the step runs once the store has begun to wait.
type refusedOnce struct {
	context.Context

	asks atomic.Int64
	step func()
}

func (r *refusedOnce) Err() error {
	if r.asks.Add(1) == 1 {
		r.step()
	}
	return r.Context.Err()
}

// TestAWriteWaitsForABusyDatabase covers "A busy database" in the design's table of
// decisions, "waits for the other writer": a write that finds the lock taken begins
// once the other writer is done. The other writer is done when the store has been
// refused once, and not before.
//
// Its limit: it rests on how the store sees whether its caller has given up, which is
// by asking the context for its error between two tries. A store that saw it another
// way, such as by the context's channel, would fail this test though it waits, and the
// test would then have to learn of the refused try another way.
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
	// What the test rests on: a write that finds the lock free does not ask.
	free := &refusedOnce{Context: t.Context(), step: func() {}}
	if _, err = database.BeginScan(free, store.NewScan{Started: firstHour()}); err != nil {
		t.Fatalf("BeginScan with no other writer gave the error %v", err)
	}
	if asks := free.asks.Load(); asks != 0 {
		t.Fatalf("BeginScan with no other writer asked its context for an error %d times, want none", asks)
	}

	waiting := &refusedOnce{Context: t.Context(), step: writeLock(t, path)}
	if _, err = database.BeginScan(waiting, store.NewScan{Started: firstHour()}); err != nil {
		t.Errorf("BeginScan beside a writer that finished gave the error %v", err)
	}
	if asks := waiting.asks.Load(); asks != 1 {
		t.Errorf("BeginScan beside a writer asked its context for an error %d times, want once, after the try that was refused", asks)
	}
}

// staleSnapshot returns a statement that SQLite refuses with SQLITE_BUSY_SNAPSHOT, and
// what ends that. The statement writes in a transaction that has read the file as it
// was before another connection wrote to it.
func staleSnapshot(t *testing.T) (write func() error, renew func()) {
	t.Helper()

	source := "file:" + filepath.Join(t.TempDir(), "other.db") + "?_journal_mode=WAL"
	reader, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatalf("open a file with the driver: %v", err)
	}
	reader.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if failed := reader.Close(); failed != nil {
			t.Errorf("close the file: %v", failed)
		}
	})
	ctx := t.Context()
	if _, err = reader.ExecContext(ctx, "CREATE TABLE Thing (Name)"); err != nil {
		t.Fatalf("make a table: %v", err)
	}
	reading, err := reader.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin to read: %v", err)
	}
	var things int
	if err = reading.QueryRowContext(ctx, "SELECT count(*) FROM Thing").Scan(&things); err != nil {
		t.Fatalf("read the file: %v", err)
	}
	writer, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatalf("open the file once more: %v", err)
	}
	_, err = writer.ExecContext(ctx, "INSERT INTO Thing VALUES ('a')")
	if err = errors.Join(err, writer.Close()); err != nil {
		t.Fatalf("write to the file from the other connection: %v", err)
	}
	var renewed bool
	write = func() error {
		if renewed {
			_, refused := reader.ExecContext(ctx, "INSERT INTO Thing VALUES ('b')")
			return refused
		}
		_, refused := reading.ExecContext(ctx, "INSERT INTO Thing VALUES ('b')")
		return refused
	}
	renew = func() {
		if failed := reading.Rollback(); failed != nil {
			t.Errorf("end the transaction that read: %v", failed)
		}
		renewed = true
	}
	return write, renew
}

// TestABusyCodeWithAnExtension covers "A busy database" under "What the store leaves
// open" in the design's section "Data model": the store reads SQLite's code
// SQLITE_BUSY with any extension. A try that SQLite refuses with SQLITE_BUSY_SNAPSHOT
// is tried again like one that it refuses with the plain code.
func TestABusyCodeWithAnExtension(t *testing.T) {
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
	write, renew := staleSnapshot(t)
	if err = write(); codeOf(err) != sqlite3.SQLITE_BUSY_SNAPSHOT {
		t.Fatalf("the write on a stale snapshot gave the error %v, want SQLite's SQLITE_BUSY_SNAPSHOT", err)
	}

	var tries int
	err = database.WhileBusy(t.Context(), func() error {
		if tries++; tries == 2 {
			renew()
		}
		return write()
	})
	if err != nil || tries != 2 {
		t.Errorf("the store gave the error %v after %d tries, want none after 2", err, tries)
	}
}

// TestCloseWaitsForAWriteThatWaits covers "A close beside a write" under "What the
// store leaves open" in the design's section "Data model": Close returns when the
// write that is running has ended, and that write ends as it would have without the
// Close. Here the write waits for another writer when Close is called. The other
// writer is done only when Close can go no further, and the write then begins.
//
// The test runs in a synctest bubble, where it can see that Close has not returned:
// synctest.Wait returns when no goroutine of the bubble can go on.
func TestCloseWaitsForAWriteThatWaits(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	synctest.Test(t, func(t *testing.T) {
		database, err := sqlite.Open(t.Context(), path)
		if err != nil {
			t.Fatalf("Open gave the error %v", err)
		}
		release := writeLock(t, path)
		var (
			closing       sync.WaitGroup
			closed, early atomic.Bool
			failed        error
		)
		// The step runs between two tries of the write, on the store's writer goroutine.
		waiting := &refusedOnce{Context: t.Context(), step: func() {
			closing.Go(func() {
				failed = database.Close()
				closed.Store(true)
			})
			synctest.Wait()
			early.Store(closed.Load())
			release()
		}}

		scanId, err := database.BeginScan(waiting, store.NewScan{Started: firstHour()})
		if err != nil {
			t.Errorf("BeginScan beside a Close gave the error %v, want none: the write had begun to wait", err)
		}
		if closing.Wait(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
		if early.Load() {
			t.Error("Close returned while a write waited for another writer")
		}

		again, err := sqlite.Open(t.Context(), path)
		if err != nil {
			t.Fatalf("Open after the Close gave the error %v", err)
		}
		if _, found, unread := again.ReadScan(t.Context(), scanId); unread != nil || !found {
			t.Errorf("the scan that the write began was found: %t, with the error %v, want it stored", found, unread)
		}
		if err = again.Close(); err != nil {
			t.Errorf("Close of the store that read gave the error %v", err)
		}
	})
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
	_, err = database.BeginScan(t.Context(), store.NewScan{Started: firstHour()})
	if codeOf(err) != sqlite3.SQLITE_ERROR || errors.Is(err, store.ErrBusy) {
		t.Errorf("BeginScan gave the error %v, want SQLite's SQLITE_ERROR and not store.ErrBusy", err)
	}
	if waited := time.Since(began); waited > 10*time.Second {
		t.Errorf("BeginScan failed after %v, want at once: the store's wait is for a busy database only", waited)
	}

	if err = database.OnWriter(t.Context(), "ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK on the write connection gave the error %v", err)
	}
	if _, err = database.BeginScan(t.Context(), store.NewScan{Started: firstHour()}); err != nil {
		t.Errorf("BeginScan after it gave the error %v", err)
	}
}

// TestOpenBesideAWriter covers "A busy database" under "What the store leaves open"
// in the design's section "Data model": Open of a file with no schema that another
// process keeps locked. Open gives store.ErrBusy once its wait has passed, whichever
// of its steps the lock stops. In the write-ahead mode, as a store has the file while
// it writes the schema, the write cannot begin. In SQLite's first journal mode the
// store's write connection cannot open, also where the other process only reads. And
// a file that is locked against readers cannot even be examined.
func TestOpenBesideAWriter(t *testing.T) {
	t.Parallel()

	for name, other := range map[string]struct{ settings, statement string }{
		"WriteAheadMode":   {settings: "?_journal_mode=WAL&_txlock=immediate"},
		"FirstJournalMode": {settings: "?_txlock=immediate"},
		"Reader":           {statement: "SELECT count(*) FROM sqlite_schema"},
		"LockedForReaders": {settings: "?_txlock=exclusive"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			const wait = 300 * time.Millisecond
			path := filepath.Join(t.TempDir(), "disco.db")
			hold(t, "file:"+path+other.settings, other.statement)

			began := time.Now()
			database, err := sqlite.OpenWithBusyWait(t.Context(), path, wait)
			if !errors.Is(err, store.ErrBusy) {
				t.Errorf("Open beside another writer gave the error %v, want store.ErrBusy", err)
			}
			if waited := time.Since(began); waited < wait || waited > 10*time.Second {
				t.Errorf("Open gave up after %v, want soon after its wait of %v", waited, wait)
			}
			if database != nil {
				t.Errorf("Open gave a store with its error; closing it gave %v", database.Close())
			}
		})
	}
}

// TestALockedFileIsTriedAtIntervals covers "Stores that open one new file together"
// under "What the store leaves open" in the design's section "Data model": while a
// file stays locked, the store tries at intervals and does not spin. SQLite refuses
// the opening of the write connection at once here, so only the store's own pause
// spaces the tries. The test counts how often the store asks whether its caller has
// given up, which it does at each try.
//
// Measured on December 15, 2026 for a wait of one second, under the race detector:
// 69 questions with the pause, and 1,859 without it.
func TestALockedFileIsTriedAtIntervals(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	hold(t, "file:"+path+"?_txlock=immediate", "")
	caller := &asked{Context: t.Context()}

	if _, err := sqlite.OpenWithBusyWait(caller, path, time.Second); !errors.Is(err, store.ErrBusy) {
		t.Fatalf("Open of a locked file gave the error %v, want store.ErrBusy", err)
	}
	if asks := caller.asks.Load(); asks > mostAsks {
		t.Errorf("the store asked its caller %d times in a second, want at most %d", asks, mostAsks)
	} else {
		t.Logf("the store asked its caller %d times in a second", asks)
	}
}

// mostAsks is the most a store may ask its caller in a second of tries on a locked
// file.
const mostAsks = 200
