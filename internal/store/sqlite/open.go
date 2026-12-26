package sqlite

import (
	"context"
	"database/sql"
	_ "embed" // The schema is an embedded file.
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"modernc.org/sqlite" // The driver registers itself as "sqlite".
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/icearp/disco/internal/store"
)

const (
	// applicationId marks a file as a disco database, in SQLite's application_id. It
	// is the text "disc" as a number.
	applicationId = 0x64697363

	// schemaVersion is the version of the schema this build reads and writes, in
	// SQLite's user_version.
	schemaVersion = 1

	// busyWait is how long the store waits for another process that has the database
	// locked, before it fails with store.ErrBusy: to begin a write, and for each of the
	// steps of Open. A connection of the read pool has it as its wait inside SQLite.
	busyWait = 30 * time.Second

	// busyTry is how long one try waits inside SQLite, of those that the store counts
	// itself. The store tries until busyWait has passed, and sees between two tries
	// whether the caller has given up.
	busyTry = 100 * time.Millisecond

	// readers is the limit of the read pool.
	readers = 4
)

//go:embed schema.sql
var schema string

// staged is the table that holds the records of the units in flight. It is a temporary
// table of the one write connection, so it takes no write lock on the file, spills
// from SQLite's page cache to a file of its own, and is gone with the process.
const staged = `
CREATE TEMP TABLE Staged (
  UnitKey          INTEGER NOT NULL,
  ResourceId       TEXT NOT NULL,
  ResourceType     TEXT NOT NULL,
  SubAccountId     TEXT NOT NULL,
  RegionId         TEXT NOT NULL,
  ParentResourceId TEXT NOT NULL,
  UniqueId         TEXT NOT NULL,
  CreatedTime      TEXT NOT NULL,
  ManagedBy        TEXT NOT NULL,
  OwnerAccountId   TEXT NOT NULL,
  OwnerAccountName TEXT NOT NULL,
  KeepIfReferenced INTEGER NOT NULL,
  ResourceName     TEXT NOT NULL,
  AvailabilityZone TEXT NOT NULL,
  Tags             TEXT,
  Properties       TEXT NOT NULL,
  Relationships    TEXT NOT NULL,
  Unread           TEXT,
  ContentHash      BLOB NOT NULL,
  PRIMARY KEY (UnitKey, ResourceId)
) STRICT, WITHOUT ROWID`

// Store is a store in one SQLite file.
type Store struct {
	// write is the write pool, of one connection, and writer is that connection. Every
	// transaction on it takes SQLite's write lock when it begins. Only the writer
	// goroutine uses the connection.
	write  *sql.DB
	writer *sql.Conn

	// jobs hands the writer goroutine what to run on the write connection. It runs one
	// job at a time, so no statement of one unit runs inside the transaction of
	// another.
	jobs chan func()

	// stop is closed to end the writer goroutine, and running waits until it has
	// ended.
	stop    chan struct{}
	running sync.WaitGroup

	// closing runs Close once, and closed holds what it returned.
	closing sync.Once
	closed  error

	// stage is the statement that stages one record, on writer.
	stage *sql.Stmt

	// read is the read pool. Its connections cannot write.
	read *sql.DB

	// busyWait is how long the store waits for another process that has the database
	// locked, before it fails with store.ErrBusy.
	busyWait time.Duration

	// units counts the stagings opened. Each staging takes the next number as its key
	// in the table of staged records.
	units atomic.Int64
}

// Open opens the database in a file, and makes the file when there is none. A new file
// has mode 0600, because it describes a whole estate. Open refuses a file that is not
// a disco database, and one whose schema this build does not read: it gives
// store.ErrNotDisco, store.ErrOlderFile or store.ErrNewerFile. It gives store.ErrBusy
// when another process kept a file locked that has no schema yet.
func Open(ctx context.Context, path string) (*Store, error) {
	return openWith(ctx, path, busyWait)
}

// OpenExisting is Open for a database that is there already. Where there is no file, or
// one that is empty as Open has it, it gives store.ErrNothingThere, and it makes and
// changes no file.
func OpenExisting(ctx context.Context, path string) (*Store, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("find the database file %s: %w", path, err)
	}
	if _, err := os.Stat(absolute); errors.Is(err, fs.ErrNotExist) {
		return nil, store.ErrNothingThere
	}
	return start(ctx, absolute, busyWait, false)
}

// openWith is Open with a wait of the caller's choice for another process that has
// the database locked.
func openWith(ctx context.Context, path string, wait time.Duration) (*Store, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("find the database file %s: %w", path, err)
	}
	if err := create(absolute); err != nil {
		return nil, err
	}
	return start(ctx, absolute, wait, true)
}

// start opens the file at a path. fill says whether an empty one gets the schema.
func start(ctx context.Context, path string, wait time.Duration, fill bool) (*Store, error) {
	opened := &Store{jobs: make(chan func()), stop: make(chan struct{}), busyWait: wait}
	opened.running.Go(opened.runJobs)
	if err := opened.connect(ctx, path, fill); err != nil {
		return nil, errors.Join(err, opened.Close())
	}
	return opened, nil
}

// create makes the file with mode 0600 when there is none. SQLite gives its
// write-ahead log the mode of the file.
func create(path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600) //nolint:gosec // the path is the user's choice of database file
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("make the database file %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("make the database file %s: %w", path, err)
	}
	return nil
}

// dataSource returns the driver's name for a file, with the settings every connection
// has and those of one pool: among them how long a connection of the pool waits inside
// SQLite for a busy database. Each setting but SQLite's own mode is a key of the
// driver, which checks its value.
func dataSource(path string, wait time.Duration, ofPool url.Values) string {
	ofPool.Set("_busy_timeout", strconv.FormatInt(wait.Milliseconds(), 10))
	ofPool.Set("_foreign_keys", "1")
	return (&url.URL{Scheme: "file", OmitHost: true, Path: path, RawQuery: ofPool.Encode()}).String()
}

func (s *Store) connect(ctx context.Context, path string, fill bool) error {
	// The write connection puts the file into the write-ahead mode as it opens, so a
	// file that will be refused is refused first, on a connection that cannot write.
	empty, err := s.inspect(ctx, path)
	if err != nil {
		return fmt.Errorf("open the database %s: %w", path, err)
	}
	if empty && !fill {
		return store.ErrNothingThere
	}
	// The write-ahead log lets readers read while a scan writes. With it, the sync
	// level NORMAL cannot corrupt the file in a power cut, as SQLite documents it.
	ofWriter := url.Values{"_journal_mode": {"WAL"}, "_synchronous": {"NORMAL"}, "_txlock": {"immediate"}}
	s.write, err = sql.Open("sqlite", dataSource(path, busyTry, ofWriter))
	if err != nil {
		return fmt.Errorf("open the database %s: %w", path, err)
	}
	s.write.SetMaxOpenConns(1)
	// A connection cannot put a file into the write-ahead mode while another process
	// has it locked, and SQLite answers sooner than the connection's busy wait:
	// TestOpenBesideAWriter has the case.
	err = s.whileBusy(ctx, "open the write connection", func() (err error) {
		s.writer, err = s.write.Conn(ctx)
		return err //nolint:wrapcheck // whileBusy wraps it, with what was tried
	})
	if err != nil {
		return fmt.Errorf("open the database %s: %w", path, err)
	}
	s.read, err = sql.Open("sqlite", dataSource(path, busyWait, url.Values{"_query_only": {"1"}}))
	if err != nil {
		return fmt.Errorf("open the database %s to read: %w", path, err)
	}
	s.read.SetMaxOpenConns(readers)
	// Only an empty file is written to here. A database that has its schema is opened
	// without the write lock, so it opens while a scan of another process writes.
	if empty {
		if err = s.inWrite(ctx, prepare); err != nil {
			return fmt.Errorf("open the database %s: %w", path, err)
		}
	}
	return s.onWriter(ctx, func() error { return s.prepareStaging(ctx) })
}

// prepareStaging makes the table of staged records on the write connection, and the
// statement that stages one.
func (s *Store) prepareStaging(ctx context.Context) error {
	if _, err := s.writer.ExecContext(ctx, staged); err != nil {
		return fmt.Errorf("make the table of staged records: %w", err)
	}
	stage, err := s.writer.PrepareContext(ctx, stageRecord)
	if err != nil {
		return fmt.Errorf("prepare the staging of records: %w", err)
	}
	s.stage = stage
	return nil
}

// examiner opens a file on a connection that SQLite opens read-only.
func examiner(path string) (*sql.DB, error) {
	readOnly, err := sql.Open("sqlite", dataSource(path, busyTry, url.Values{"mode": {"ro"}}))
	if err != nil {
		return nil, fmt.Errorf("open the file to examine it: %w", err)
	}
	return readOnly, nil
}

// inspect examines a file before anything is written to it, on a connection that
// SQLite opens read-only. Such a connection leaves the file itself as it is. It waits
// for another process that has the file locked against readers, as whileBusy has it.
func (s *Store) inspect(ctx context.Context, path string) (empty bool, err error) {
	readOnly, err := examiner(path)
	if err != nil {
		return false, err
	}
	err = s.whileBusy(ctx, "examine the file", func() (err error) {
		empty, err = examineAtOnce(ctx, readOnly)
		return err
	})
	if failed := readOnly.Close(); failed != nil {
		err = errors.Join(err, fmt.Errorf("close the file after examining it: %w", failed))
	}
	return empty, err
}

// examineAtOnce examines a file inside one read transaction, so that its answers are
// of one state of the file, also while another process writes the schema.
func examineAtOnce(ctx context.Context, readOnly *sql.DB) (empty bool, err error) {
	tx, err := readOnly.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin to examine the file: %w", err)
	}
	empty, err = examine(ctx, tx)
	if failed := tx.Rollback(); failed != nil {
		err = errors.Join(err, fmt.Errorf("end examining the file: %w", failed))
	}
	return empty, err
}

// examine reports whether a file is empty, and gives an error for a file that is
// neither empty nor a disco database with the schema this build reads. Empty is a file
// of no bytes, and also a SQLite file with no table, no application_id and no
// user_version: an Open that was killed before it wrote the schema leaves such a file.
func examine(ctx context.Context, file interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
},
) (empty bool, err error) {
	var application, version, objects int64
	for query, value := range map[string]*int64{
		"PRAGMA application_id":              &application,
		"PRAGMA user_version":                &version,
		"SELECT count(*) FROM sqlite_schema": &objects,
	} {
		err := file.QueryRowContext(ctx, query).Scan(value)
		var refused *sqlite.Error
		if errors.As(err, &refused) && refused.Code() == sqlite3.SQLITE_NOTADB {
			return false, fmt.Errorf("%w: it is no SQLite database", store.ErrNotDisco)
		}
		if err != nil {
			return false, fmt.Errorf("read what kind of file it is: %w", err)
		}
	}
	switch {
	case application == 0 && version == 0 && objects == 0:
		return true, nil
	case application != applicationId:
		return false, fmt.Errorf("%w: it holds something else", store.ErrNotDisco)
	case version < schemaVersion:
		return false, fmt.Errorf("%w: the file has version %d and this build reads %d", store.ErrOlderFile, version, schemaVersion)
	case version > schemaVersion:
		return false, fmt.Errorf("%w: the file has version %d and this build reads %d", store.ErrNewerFile, version, schemaVersion)
	}
	return false, nil
}

// prepare gives an empty file the schema. It examines the file again, under the write
// lock, because another process may have written to it since it was inspected.
func prepare(ctx context.Context, tx *sql.Tx) error {
	empty, err := examine(ctx, tx)
	if err != nil || !empty {
		return err
	}
	return initialize(ctx, tx)
}

func initialize(ctx context.Context, tx *sql.Tx) error {
	// A PRAGMA takes no parameter, so the two numbers are written into the text.
	marks := fmt.Sprintf("PRAGMA application_id = %d; PRAGMA user_version = %d", applicationId, schemaVersion)
	for _, statements := range []string{schema, marks} {
		if _, err := tx.ExecContext(ctx, statements); err != nil {
			return fmt.Errorf("write the schema into the new file: %w", err)
		}
	}
	return nil
}

// Close closes the database, after the write that is running. A second call returns
// what the first did.
func (s *Store) Close() error {
	s.closing.Do(func() {
		close(s.stop)
		s.running.Wait()
		var failed []error
		if s.stage != nil {
			failed = append(failed, s.stage.Close())
		}
		if s.writer != nil {
			failed = append(failed, s.writer.Close())
		}
		for _, pool := range []*sql.DB{s.write, s.read} {
			if pool != nil {
				failed = append(failed, pool.Close())
			}
		}
		if err := errors.Join(failed...); err != nil {
			s.closed = fmt.Errorf("close the database: %w", err)
		}
	})
	return s.closed
}

// runJobs is the writer goroutine: it runs the jobs, one at a time, until Close.
func (s *Store) runJobs() {
	for {
		select {
		case job := <-s.jobs:
			job()
		case <-s.stop:
			return
		}
	}
}

// open gives store.ErrClosed after Close, for the calls that do not go to the writer
// goroutine.
func (s *Store) open() error {
	select {
	case <-s.stop:
		return store.ErrClosed
	default:
		return nil
	}
}

// onWriter runs do on the writer goroutine and waits for it to return. A job that has
// begun runs to its end, also when the caller's context ends meanwhile.
func (s *Store) onWriter(ctx context.Context, do func() error) error {
	done := make(chan error, 1)
	select {
	case s.jobs <- func() { done <- do() }:
		return <-done
	case <-ctx.Done():
		return fmt.Errorf("wait for the writer: %w", context.Cause(ctx))
	case <-s.stop:
		return store.ErrClosed
	}
}

// begin begins a transaction on the write connection, which takes SQLite's write
// lock. It waits for another process that holds the lock, as whileBusy has it.
func (s *Store) begin(ctx context.Context) (*sql.Tx, error) {
	var tx *sql.Tx
	err := s.whileBusy(ctx, "begin a write", func() (err error) {
		// The transaction does not get the caller's context. With it, database/sql
		// would roll the transaction back from another goroutine when the context
		// ends, at a moment of its own choosing, and the statement after this job could
		// run before that. The statements inside the transaction do get the context, so
		// a caller that gives up still stops the work. The wait inside SQLite then
		// cannot be ended by the context either, which is why each try is short.
		tx, err = s.writer.BeginTx(context.WithoutCancel(ctx), nil)
		return err //nolint:wrapcheck // whileBusy wraps it, with what was tried
	})
	return tx, err
}

// whileBusy tries what needs a lock that another process may hold, again and again
// while SQLite answers that the database is busy. It gives store.ErrBusy when the
// store's wait has passed, and the caller's reason when the caller has given up.
func (s *Store) whileBusy(ctx context.Context, what string, try func() error) error {
	giveUp := time.Now().Add(s.busyWait)
	for {
		began := time.Now()
		err := try()
		if err == nil {
			return nil
		}
		var refused *sqlite.Error
		if !errors.As(err, &refused) || refused.Code()&0xff != sqlite3.SQLITE_BUSY {
			return fmt.Errorf("%s: %w", what, err)
		}
		if ctx.Err() != nil {
			return fmt.Errorf("%s: %w", what, context.Cause(ctx))
		}
		if !time.Now().Before(giveUp) {
			return fmt.Errorf("%s after %v of tries: %w: %w", what, s.busyWait, store.ErrBusy, err)
		}
		// SQLite refuses some tries at once, without its own wait. The next try then
		// comes when the time of one try has passed.
		<-time.After(time.Until(began.Add(busyTry)))
	}
}

// inWrite runs do in one transaction on the write connection. The transaction is
// committed when do returns no error, and rolled back when it returns one.
func (s *Store) inWrite(ctx context.Context, do func(ctx context.Context, tx *sql.Tx) error) error {
	return s.onWriter(ctx, func() error {
		tx, err := s.begin(ctx)
		if err != nil {
			return err
		}
		if err := do(ctx, tx); err != nil {
			if failed := tx.Rollback(); failed != nil {
				return errors.Join(err, fmt.Errorf("roll the write back: %w", failed))
			}
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit a write: %w", err)
		}
		return nil
	})
}
