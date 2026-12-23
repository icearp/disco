package sqlite

import (
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Plain returns the text of an error for a person. SQLite's own text in it, which can
// hold SQL and the names of tables, is replaced by what a person can act on.
func Plain(err error) string {
	text := err.Error()
	for _, refused := range refusals(err) {
		text = strings.ReplaceAll(text, refused.Error(), plainly(refused.Code()))
	}
	return text
}

// refusals returns the errors of SQLite that an error holds.
func refusals(err error) []*sqlite.Error {
	if refused, is := err.(*sqlite.Error); is { //nolint:errorlint // the walk below comes to a wrapped one
		return []*sqlite.Error{refused}
	}
	var found []*sqlite.Error
	switch wraps := err.(type) { //nolint:errorlint // the same
	case interface{ Unwrap() []error }:
		for _, wrapped := range wraps.Unwrap() {
			found = append(found, refusals(wrapped)...)
		}
	case interface{ Unwrap() error }:
		if wrapped := wraps.Unwrap(); wrapped != nil {
			found = refusals(wrapped)
		}
	}
	return found
}

// plainly says what a result code of SQLite means for the user.
func plainly(code int) string {
	switch code & 0xff {
	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
		return "try again when the other process has ended"
	case sqlite3.SQLITE_FULL:
		return "the disk is full"
	case sqlite3.SQLITE_IOERR:
		return "the disk could not be read or written"
	case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB:
		return "the database file is damaged"
	case sqlite3.SQLITE_READONLY:
		return "the database file, or its folder, cannot be written"
	case sqlite3.SQLITE_CANTOPEN:
		return "the database file, or a file beside it, cannot be opened"
	}
	return "the database refused it; --log-level info shows its answer"
}
