package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// OpenWithBusyWait is Open with another wait than the store's own for another process
// that has the database locked, so that a test of that wait need not take as long.
func OpenWithBusyWait(ctx context.Context, path string, wait time.Duration) (*Store, error) {
	return openWith(ctx, path, wait)
}

// WhileBusy runs try as the store runs what needs a lock that another process may
// hold.
func (s *Store) WhileBusy(ctx context.Context, try func() error) error {
	return s.whileBusy(ctx, "try", try)
}

// Examiner opens a file as Open does to examine it.
func Examiner(path string) (*sql.DB, error) {
	return examiner(path)
}

// OnWriter runs one statement on the write connection, outside any transaction of
// the store.
func (s *Store) OnWriter(ctx context.Context, statement string) error {
	return s.onWriter(ctx, func() error {
		_, err := s.writer.ExecContext(ctx, statement)
		return err
	})
}

// StatementInWrite runs one statement inside a write transaction of the store, and
// then calls then. The transaction commits when then returns nil, and rolls back and
// returns the error of then otherwise.
func (s *Store) StatementInWrite(ctx context.Context, statement string, then func() error) error {
	return s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
		return then()
	})
}

// WriterSetting reads one of SQLite's settings on the write connection.
func (s *Store) WriterSetting(ctx context.Context, name string) (string, error) {
	var value string
	err := s.onWriter(ctx, func() error {
		return s.writer.QueryRowContext(ctx, "SELECT * FROM pragma_"+name).Scan(&value)
	})
	if err != nil {
		return "", fmt.Errorf("read the setting %s: %w", name, err)
	}
	return value, nil
}

// ReaderSettings reads one of SQLite's settings on two connections of the read pool,
// which it holds at the same time.
func (s *Store) ReaderSettings(ctx context.Context, name string) (values [2]string, err error) {
	for i := range values {
		reader, err := s.read.Conn(ctx)
		if err != nil {
			return values, fmt.Errorf("take a connection of the read pool: %w", err)
		}
		defer reader.Close() //nolint:errcheck // the test only reads

		if err := reader.QueryRowContext(ctx, "SELECT * FROM pragma_"+name).Scan(&values[i]); err != nil {
			return values, fmt.Errorf("read the setting %s: %w", name, err)
		}
	}
	return values, nil
}

// PoolLimits returns the most connections each pool opens.
func (s *Store) PoolLimits() (write, read int) {
	return s.write.Stats().MaxOpenConnections, s.read.Stats().MaxOpenConnections
}

// WriteThroughTheReadPool tries a write on a connection of the read pool.
func (s *Store) WriteThroughTheReadPool(ctx context.Context) error {
	_, err := s.read.ExecContext(ctx, "INSERT INTO Scan (ScanStart) VALUES ('2026-12-01T06:00:00Z')")
	return err
}

// InWrite runs do inside a transaction of the write connection that has run no
// statement yet.
func (s *Store) InWrite(ctx context.Context, do func() error) error {
	return s.inWrite(ctx, func(context.Context, *sql.Tx) error { return do() })
}

// StagedRows counts the staged records the store holds, of every unit. Only a test can
// see the table: it belongs to the write connection.
func (s *Store) StagedRows(ctx context.Context) (int, error) {
	var rows int
	err := s.onWriter(ctx, func() error {
		return s.writer.QueryRowContext(ctx, "SELECT count(*) FROM temp.Staged").Scan(&rows)
	})
	if err != nil {
		return 0, fmt.Errorf("count the staged records: %w", err)
	}
	return rows, nil
}

// StagedColumns returns the names of the columns of the table of staged records.
func (s *Store) StagedColumns(ctx context.Context) ([]string, error) {
	var columns []string
	err := s.onWriter(ctx, func() error {
		rows, err := s.writer.QueryContext(ctx, "SELECT name FROM pragma_table_xinfo('Staged', 'temp')")
		if err != nil {
			return err
		}
		defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			columns = append(columns, name)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("read the columns of the staged records: %w", err)
	}
	return columns, nil
}
