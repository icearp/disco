package sqlite

import (
	"context"
	"errors"
	"fmt"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/icearp/disco/internal/store"
)

// Check looks for damage in the file with SQLite's integrity_check and with its
// foreign_key_check. It runs both: the first does not find a reference to a row that
// is not there. The error holds the lines of the first as SQLite words them, and for
// the second how many references from which table to which other name no row.
func (s *Store) Check(ctx context.Context) error {
	if err := s.open(); err != nil {
		return err
	}
	const integrity = `SELECT integrity_check FROM pragma_integrity_check WHERE integrity_check <> 'ok'`
	found, err := s.findings(ctx, integrity)
	if err != nil {
		return fmt.Errorf("run the integrity check: %w", err)
	}
	const references = `
SELECT format('%d references from %s to %s name no row', count(*), "table", "parent")
FROM pragma_foreign_key_check GROUP BY "table", "parent" ORDER BY "table", "parent"`
	broken, err := s.findings(ctx, references)
	if err != nil {
		return fmt.Errorf("run the foreign key check: %w", err)
	}
	if found = append(found, broken...); len(found) > 0 {
		return &store.DamagedError{Findings: found}
	}
	return nil
}

// findings returns the lines of text that a query of the read pool gives. A query that
// SQLite stops because the file is malformed, or is no database any more, has found
// damage too: its lines so far count, and so does the text of that error.
func (s *Store) findings(ctx context.Context, query string) ([]string, error) {
	var lines []string
	rows, err := s.read.QueryContext(ctx, query)
	if err == nil {
		defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read
		for rows.Next() {
			var line string
			if err = rows.Scan(&line); err != nil {
				return nil, err //nolint:wrapcheck // Check says which of its two queries failed
			}
			lines = append(lines, line)
		}
		err = rows.Err()
	}
	var refused *sqlite.Error
	if errors.As(err, &refused) && (refused.Code()&0xff == sqlite3.SQLITE_CORRUPT || refused.Code()&0xff == sqlite3.SQLITE_NOTADB) {
		return append(lines, err.Error()), nil
	}
	return lines, err //nolint:wrapcheck // as above
}
