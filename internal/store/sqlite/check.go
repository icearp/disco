package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/icearp/disco/internal/store"
)

// Check looks for damage in the file with SQLite's integrity_check and with its
// foreign_key_check. It runs both: the first does not find a reference to a row that
// is not there. The error holds the lines of the first as SQLite words them, and for
// the second how many references from which table to which table name no row.
func (s *Store) Check(ctx context.Context) error {
	if err := s.open(); err != nil {
		return err
	}
	var found store.DamagedError
	const integrity = `SELECT integrity_check FROM pragma_integrity_check WHERE integrity_check <> 'ok'`
	err := s.damage(ctx, &found, integrity, func(rows *sql.Rows) error {
		var line string
		if unread := rows.Scan(&line); unread != nil {
			return unread //nolint:wrapcheck // Check says which of its two queries failed
		}
		found.Findings = append(found.Findings, line)
		return nil
	})
	if err != nil {
		return fmt.Errorf("run the integrity check: %w", err)
	}
	const references = `
SELECT "table", "parent", count(*) FROM pragma_foreign_key_check GROUP BY "table", "parent" ORDER BY "table", "parent"`
	err = s.damage(ctx, &found, references, func(rows *sql.Rows) error {
		var broken store.BrokenReferences
		if unread := rows.Scan(&broken.From, &broken.To, &broken.Count); unread != nil {
			return unread //nolint:wrapcheck // as above
		}
		found.References = append(found.References, broken)
		return nil
	})
	if err != nil {
		return fmt.Errorf("run the foreign key check: %w", err)
	}
	if len(found.Findings)+len(found.References) > 0 {
		return &found
	}
	return nil
}

// damage has read take each row that a query of the read pool gives. A query that
// SQLite stops because the file is malformed, or is no database any more, has found
// damage too: its rows so far count, and the text of that error becomes a finding.
func (s *Store) damage(ctx context.Context, found *store.DamagedError, query string, read func(*sql.Rows) error) error {
	rows, err := s.read.QueryContext(ctx, query)
	if err == nil {
		defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read
		for rows.Next() {
			if err = read(rows); err != nil {
				return err
			}
		}
		err = rows.Err()
	}
	var refused *sqlite.Error
	if errors.As(err, &refused) && (refused.Code()&0xff == sqlite3.SQLITE_CORRUPT || refused.Code()&0xff == sqlite3.SQLITE_NOTADB) {
		found.Findings = append(found.Findings, err.Error())
		return nil
	}
	return err //nolint:wrapcheck // Check says which of its two queries failed
}
