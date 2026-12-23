package sqlite_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/store/sqlite"
)

// .claude/rules/error-messages.instructions.md: no raw text of the database in what a
// person reads.
func TestPlainHasNoTextOfSQLite(t *testing.T) {
	t.Parallel()

	// SQLite cannot read a folder as a file.
	_, refused := sqlite.Open(t.Context(), t.TempDir())
	if refused == nil || !strings.Contains(refused.Error(), "disk I/O error") {
		t.Fatalf("Open of a folder gave the error %v, want one with SQLite's text", refused)
	}
	first := errors.New("first")
	got := sqlite.Plain(errors.Join(first, fmt.Errorf("read the scan: %w", fmt.Errorf("%w: %w", first, refused))))
	if strings.Contains(got, "disk I/O error") || !strings.HasPrefix(got, "first\nread the scan: first: ") ||
		!strings.Contains(got, "the disk could not be read") {
		t.Errorf("the plain text is %q", got)
	}
	if got := sqlite.Plain(first); got != "first" {
		t.Errorf("the plain text of an error of no database is %q", got)
	}
}
