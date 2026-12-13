---
paths:
  - "internal/store/**"
---

# SQLite

`docs/architecture.md`, under Data model and Operations, decides how the store behaves.
This file holds facts about SQLite and its Go driver, `modernc.org/sqlite`, that the
code under `internal/store/sqlite/` must respect, and the tests those facts demand.

- The SQLite pages and the driver's page, for v1.64.0, were read on December 12, 2026.
- "Measured" means measured on December 13, 2026 on driver v1.56.0, which bundles
  SQLite 3.53.3. That is not the version this project will pin. A measured line that
  the code relies on gets a test among the store's tests, which measures the pinned
  version.
- "The design decides" marks a choice that a fact left open and that
  `docs/architecture.md` settles. Where a fact leaves a choice open that the design
  does not settle, ask the project owner.

## Connections

- A setting that SQLite keeps per connection goes in the connection string, never in a
  statement run after opening. `database/sql` opens new connections when it likes, and a
  statement run once reaches one of them.
- Use the driver's own keys where one exists: `_foreign_keys`, `_journal_mode`,
  `_synchronous`, `_busy_timeout`, `_query_only`. The driver checks their values, and
  "an unrecognized value fails the connection". A `_pragma=` value "is executed verbatim
  ... and is not validated" ([driver](https://pkg.go.dev/modernc.org/sqlite)).
- A misspelled key is not an error: "every key the driver does not interpret is
  silently ignored" (driver).
- Foreign keys are off unless asked for, and "must be enabled separately for each
  database connection" ([SQLite](https://www.sqlite.org/foreignkeys.html)). The design
  decides: the store's read and write connections enforce them, and `db migrate` alone
  does not.
- A test opens the database through the store's own open function, holds two
  connections of every pool that may have two, and reads back on each one every
  setting that the connection string sets.
- In write-ahead log mode, a transaction that reads first and writes later fails with
  `SQLITE_BUSY_SNAPSHOT` when another connection wrote in between
  ([SQLite](https://www.sqlite.org/rescode.html#busy_snapshot)). Measured. The driver's
  `_txlock=immediate` makes every transaction not marked read-only begin as a write
  transaction, which avoids that error. Read in `tx.go` of driver v1.56.0. The design
  decides: on the write pool, every transaction takes the write lock when it begins.
- The read pool's connection string leaves `_txlock` out. Measured: with
  `_txlock=immediate` and `_query_only` together, a transaction not marked read-only
  failed to begin, with code 8.
- A transaction that begins as a write "might fail with SQLITE_BUSY if another write
  transaction is already active" ([SQLite](https://www.sqlite.org/lang_transaction.html)),
  and the design lets several scans write one file. The design decides: the writer
  waits up to a fixed time, which is a candidate value, and the unit then ends `Failed`
  and is tried again once.
- "database/sql opens connections without limit by default" (driver). The design
  decides: a write pool of one connection, and a read pool that is opened with
  `query_only` and has a fixed limit, which is a candidate value.
- `sql.TxOptions{ReadOnly: true}` does not stop a write. Measured: a write inside such
  a transaction succeeded. Never rely on it to keep a read path from writing. SQLite's
  `query_only` setting, the driver's `_query_only` key, "prevents data changes"
  ([SQLite](https://www.sqlite.org/pragma.html#pragma_query_only)).

## Transactions

- While a read transaction is open, a checkpoint "cannot reset the WAL file"
  ([SQLite](https://www.sqlite.org/wal.html)), and the file grows while scans write.
  That holds for a transaction, or an open `*sql.Rows`, that is kept while a user looks
  at a screen.
- A scan unit is written in one transaction, as the design says. The write-ahead log
  "cannot be reset in the middle of a write transaction" and "should be proportional in
  size to the transaction itself". Measure the log's size for the largest unit you
  test, and report it.
- Never change `foreign_keys` inside a transaction. SQLite ignores it there:
  "Attempting to do so does not return an error"
  ([SQLite](https://www.sqlite.org/foreignkeys.html)). Measured.
- `PRAGMA defer_foreign_keys` delays enforcement "until the outermost transaction is
  committed" ([SQLite](https://www.sqlite.org/pragma.html)). That alone does not let a
  migration rebuild a table that rows of another table point to. With foreign keys on,
  `DROP TABLE` "performs an implicit DELETE", which "may invoke foreign key actions or
  constraint violations" ([SQLite](https://www.sqlite.org/foreignkeys.html)).
- Measured: a parent table with one child row was rebuilt under that pragma by create,
  copy, drop and rename. `PRAGMA foreign_key_check` then reported no row, and the
  commit failed with code 787, `SQLITE_CONSTRAINT_FOREIGNKEY`. Without the pragma the
  `DROP TABLE` itself failed with that code (Python's SQLite 3.46.1). Two routes committed:
  `PRAGMA defer_foreign_keys=OFF` just before the commit, and a connection that never
  turned foreign keys on.
- SQLite warns about the first route: it "resets the internal foreign-key tracking
  state of the database connection, so that it becomes possible to commit the current
  transaction even if there are foreign key violations". The design decides: `db
  migrate` uses a connection of its own with enforcement off, and runs
  `PRAGMA foreign_key_check` before the commit.
- `VACUUM` fails while its own connection has a transaction open
  ([SQLite](https://www.sqlite.org/lang_vacuum.html)), and so does `VACUUM INTO`. A
  second connection can run `VACUUM INTO` while the first holds a write transaction,
  and the copy lacks the rows not yet committed. Both measured, on the driver and with
  Python's SQLite 3.46.1. The design decides the order, under Migrations: the write
  lock first, then a check for a running scan, then the copy from a second connection,
  then the pending migrations, all in one transaction.
- Under umask 002, `VACUUM INTO` gave the copy of a mode-0600 file the mode 0644, and
  it kept mode 0600 on an empty file that was made first (measured with Python's SQLite
  3.46.1). The design wants mode 0600 on the copy from the moment it exists. A test
  sets a umask of 002 and shows that the copy has mode 0600.

## Checks and copies

- `PRAGMA integrity_check` "does not find FOREIGN KEY errors"
  ([SQLite](https://www.sqlite.org/pragma.html)). `PRAGMA foreign_key_check` does. The
  design decides: `db check` runs both.
- A copy of the database is made with `VACUUM INTO` or the backup API, never by copying
  the file. A file copied during a transaction "might contain some old and some new
  content, and thus be corrupt" ([SQLite](https://www.sqlite.org/howtocorrupt.html)).

## What a test can prove

- Killing the process tests a crash of the process. It does not test a power cut:
  "Transactions are durable across application crashes regardless of the synchronous
  setting", while with `synchronous=NORMAL` a commit "might roll back following a power
  loss or system crash" ([SQLite](https://www.sqlite.org/pragma.html#pragma_synchronous)).
  Never claim safety in a power cut on the strength of a kill test, in a test name, a
  comment or a message.
- The design, under Operations, puts off the test that the file stays sound on macOS
  with a full sync at checkpoints only, until disco is built for macOS. A kill test
  cannot show that. When the test is due, tell the project owner before you write it.
- Code under `internal/store/sqlite/` tells one SQLite error from another by its code,
  through the driver's `*sqlite.Error`, never by its text. `Code()` returns SQLite's
  extended code. Measured: 517 for the snapshot conflict and 787 for a refused foreign
  key, where the primary codes are 5 and 19.
- A test of the `Store` interface asserts the store's own error values. The design
  keeps SQL inside `store/sqlite`, and any backend must pass the same tests.
