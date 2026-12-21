package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sqlite3 "modernc.org/sqlite/lib"

	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
)

// asked is a context that runs a step when it is asked for the n-th time whether it
// has ended. The code under test asks between its statements, so the step happens at
// a chosen place in the middle of that code, without a hook in it. At some places the
// question comes from a goroutine of database/sql or of the driver, and the step then
// runs beside that code, and may end after it. Such a goroutine can also ask after
// the code under test has returned, and retire is for that: the driver starts one for
// each statement that asks Done, and nobody waits for it (interruptOnDone in
// modernc.org/sqlite v1.64.0).
type asked struct {
	context.Context

	left atomic.Int64
	step func()

	// asks counts the questions.
	asks atomic.Int64

	// stepping is held while the step runs, and guards retired.
	stepping sync.Mutex
	retired  bool
}

func (a *asked) Err() error {
	a.count()
	return a.Context.Err()
}

func (a *asked) Done() <-chan struct{} {
	a.count()
	return a.Context.Done()
}

func (a *asked) count() {
	a.asks.Add(1)
	if a.left.Add(-1) != 0 {
		return
	}
	a.stepping.Lock()
	defer a.stepping.Unlock()
	if !a.retired {
		a.step()
	}
}

// retire waits for a step that is running, and keeps a later question from running
// the step. A test calls it when the code under test has returned, so that no step
// runs after the test has gone on or has ended.
func (a *asked) retire() {
	a.stepping.Lock()
	defer a.stepping.Unlock()
	a.retired = true
}

// writeAheadFile makes a database file with nothing in it that is in the write-ahead
// mode already, as a store leaves it that has opened its write connection.
func writeAheadFile(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "disco.db")
	file, err := sql.Open("sqlite", "file:"+path+"?_journal_mode=WAL")
	if err != nil {
		t.Fatalf("open the file with the driver: %v", err)
	}
	if err := errors.Join(file.PingContext(t.Context()), file.Close()); err != nil {
		t.Fatalf("make the file: %v", err)
	}
	return path
}

// noFile returns the path of a database file that does not exist yet.
func noFile(t *testing.T) string {
	t.Helper()

	return filepath.Join(t.TempDir(), "disco.db")
}

// writeLocked reports whether a connection holds SQLite's write lock on a file. It
// fails the test with Errorf and not with Fatalf: it can run off the test's goroutine,
// on a store's writer goroutine for one, which must not end here. Where it cannot
// tell, it says that the file is locked, so that its caller leaves the file alone.
func writeLocked(t *testing.T, path string) bool {
	t.Helper()

	impatient, err := sql.Open("sqlite", "file:"+path+"?mode=rw&_busy_timeout=0")
	if err != nil {
		t.Errorf("open the file with the driver: %v", err)
		return true
	}
	defer impatient.Close() //nolint:errcheck // the test looks at the error of the statement

	_, err = impatient.ExecContext(t.Context(), "BEGIN IMMEDIATE; ROLLBACK")
	if err != nil && codeOf(err)&0xff != sqlite3.SQLITE_BUSY {
		t.Errorf("try for the write lock: %v", err)
	}
	return err != nil
}

// TestAStoreOpensWhileAnotherWritesTheSchema covers "Concurrency" in the design's
// section "Data model", "scans of different Sub Accounts share the file": a store that
// opens a new file while a second store opens it too. The second store opens, and
// writes the schema where it can, at each place in turn where the first one asks
// whether its caller has given up. The first store must open every time: it reads a
// whole schema or none.
//
// Where the step runs on the caller's goroutine or on the first store's writer
// goroutine, the first store does not wait: the second has closed before the first
// goes on. Where a goroutine of database/sql or of the driver asks, the step runs
// beside the first store's code and may end after it. The second store is the one
// that finds the file locked, and it gives store.ErrBusy after one try of 100
// milliseconds, with its wait of a millisecond. TestOpenBesideAWriter covers the wait.
func TestAStoreOpensWhileAnotherWritesTheSchema(t *testing.T) {
	t.Parallel()

	for name, newFile := range map[string]func(*testing.T) string{"NoFile": noFile, "WriteAheadFile": writeAheadFile} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			const most = 2000
			var opened atomic.Int64
			for place := int64(1); ; place++ {
				if place > most {
					t.Fatalf("Open asked its context more than %d times", most)
				}
				path := newFile(t)
				caller := &asked{Context: t.Context(), step: func() {
					if openSecond(t, path, place) {
						opened.Add(1)
					}
				}}
				caller.left.Store(place)

				first, err := sqlite.Open(caller, path)
				if err != nil {
					t.Errorf("at place %d the first store gave the error %v", place, err)
				} else if err := first.Close(); err != nil {
					t.Errorf("at place %d the first store's Close gave the error %v", place, err)
				}
				caller.retire()
				if caller.left.Load() > 0 {
					break
				}
			}
			if opened.Load() == 0 {
				t.Errorf("the second store opened at no place")
			}
		})
	}
}

// openSecond opens a second store on a file and closes it, and reports whether it
// opened. It does not open where the first store keeps it from writing: while the
// first holds the write lock, and while the first reads a file that the second must
// put into the write-ahead mode.
func openSecond(t *testing.T, path string, place int64) bool {
	t.Helper()

	if writeLocked(t, path) {
		return false
	}
	second, err := sqlite.OpenWithBusyWait(t.Context(), path, time.Millisecond)
	if errors.Is(err, store.ErrBusy) {
		return false
	}
	if err != nil {
		t.Errorf("at place %d the second store gave the error %v", place, err)
		return false
	}
	if err := second.Close(); err != nil {
		t.Errorf("at place %d the second store's Close gave the error %v", place, err)
	}
	return true
}
