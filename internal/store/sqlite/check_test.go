package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
)

// damaged makes a disco database, runs the statements on it with the driver alone,
// which enforces no foreign key, and returns the store opened on it again.
func damaged(t *testing.T, statements ...string) *sqlite.Store {
	t.Helper()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	if err = database.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open the file with the driver: %v", err)
	}
	raw.SetMaxOpenConns(1)
	for _, statement := range statements {
		if _, err = raw.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err = raw.Close(); err != nil {
		t.Fatalf("close the file: %v", err)
	}
	if database, err = sqlite.Open(t.Context(), path); err != nil {
		t.Fatalf("Open of the damaged file gave the error %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close gave the error %v", err)
		}
	})
	return database
}

// TestCheck covers point 4 of "Crash safety" under "Operations" in the design: the
// check runs SQLite's integrity_check and its foreign_key_check and fails when either
// reports a problem, and passes a file that has none.
func TestCheck(t *testing.T) {
	t.Parallel()

	const orphan = `
INSERT INTO ScanUnit (ScanId, ServiceProviderName, CollectorId, SubAccountId, Outcome, Attempts, RecordCount, UnreadCount, UnitStart, UnitEnd)
VALUES (99, 'Test', 't.thing', '111122223333', 'Complete', 1, 0, 0, '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`
	for name, test := range map[string]struct {
		statements []string

		// findings is how many things the check finds, and references is what it
		// finds of references that name no row.
		findings   int
		references []store.BrokenReferences
	}{
		"AFileWithNoDamage": {},
		"ARowThatRefersToNoRow": {
			statements: []string{orphan}, findings: 1,
			references: []store.BrokenReferences{{From: "ScanUnit", To: "Scan", Count: 1}},
		},
		"RowsOfTwoTablesThatReferToNoRow": {
			statements: []string{orphan, strings.Replace(orphan, "t.thing", "t.other", 1), `
INSERT INTO ScanLock (ServiceProviderName, SubAccountId, ScanId, Heartbeat) VALUES ('Test', '111122223333', 98, '2026-12-01T00:00:00Z')`},
			findings: 2,
			references: []store.BrokenReferences{
				{From: "ScanLock", To: "Scan", Count: 1}, {From: "ScanUnit", To: "Scan", Count: 2},
			},
		},
		"AnIndexThatLacksARow": {
			statements: []string{
				`INSERT INTO Scan (ServiceProviderName, PrincipalId, PluginVersion, PluginSHA256, RulesSHA256, Options, State, ScanStart, Heartbeat)
VALUES ('Test', '', '', '', '', '', 'Running', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
				strings.Replace(orphan, "(99,", "(1,", 1),
				// The index then holds the Sub Account where its definition has the
				// collector, which integrity_check reports as a row missing from it.
				`PRAGMA writable_schema = ON`,
				`UPDATE sqlite_schema SET sql = replace(sql, 'SubAccountId, ScanId', 'CollectorId, ScanId') WHERE name = 'ScanUnit_SubAccount'`,
			},
			findings: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := damaged(t, test.statements...).Check(t.Context())
			if test.findings == 0 {
				if err != nil {
					t.Errorf("Check gave the error %v, want none", err)
				}
				return
			}
			var found *store.DamagedError
			if !errors.As(err, &found) || len(found.Findings)+len(found.References) != test.findings {
				t.Fatalf("Check gave the error %v, want a *store.DamagedError with %d findings", err, test.findings)
			}
			if !slices.Equal(found.References, test.references) {
				t.Errorf("Check found the broken references %+v, want %+v", found.References, test.references)
			}
		})
	}
}

// TestACheckThatCannotRun covers "The check" under "What the store leaves open" in the
// design: a check that could not run, here because its caller had given up, gives the
// error of that and reports no damage.
func TestACheckThatCannotRun(t *testing.T) {
	t.Parallel()

	gaveUp, cancel := context.WithCancel(t.Context())
	cancel()
	err := damaged(t).Check(gaveUp)
	var found *store.DamagedError
	if !errors.Is(err, context.Canceled) || errors.As(err, &found) {
		t.Errorf("Check gave the error %v, want one that wraps context.Canceled and is no *store.DamagedError", err)
	}
}

// overwrite writes eight bytes that no SQLite page begins with into a file.
func overwrite(t *testing.T, path string, at int64) {
	t.Helper()

	file, err := os.OpenFile(path, os.O_WRONLY, 0) //nolint:gosec // the test's own file, in its temporary folder
	if err != nil {
		t.Fatalf("open the file to overwrite it: %v", err)
	}
	if _, err = file.WriteAt([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, at); err != nil {
		t.Fatalf("overwrite the file: %v", err)
	}
	if err = file.Close(); err != nil {
		t.Fatalf("close the overwritten file: %v", err)
	}
}

// TestCheckOfAFileThatIsNoDatabaseAnyMore covers "The check" under "What the store
// leaves open" in the design: a file whose first bytes are overwritten after the store
// opened it is damaged, and not a file that could not be checked. The file is closed
// once before, so that its first page is in the file itself and not in the
// write-ahead log, where SQLite would read it instead.
func TestCheckOfAFileThatIsNoDatabaseAnyMore(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	if err = database.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	if database, err = sqlite.Open(t.Context(), path); err != nil {
		t.Fatalf("Open of the closed file gave the error %v", err)
	}
	t.Cleanup(func() {
		if closed := database.Close(); closed != nil {
			t.Errorf("Close gave the error %v", closed)
		}
	})
	// The first 16 bytes of the file are SQLite's mark of a database.
	overwrite(t, path, 0)
	overwrite(t, path, 8)

	var found *store.DamagedError
	if err = database.Check(t.Context()); !errors.As(err, &found) {
		t.Errorf("Check gave the error %v, want a *store.DamagedError", err)
	}
}

// TestCheckOfAPageThatIsOverwritten covers point 4 of "Crash safety" under "Operations"
// in the design, and "The check" under "What the store leaves open": a file in which
// the first page of a table is overwritten, so that SQLite stops its check with an
// error, is damaged, and not a file that could not be checked. What the check gave
// before the error is kept: the findings are that, and the error of each of the two
// checks.
func TestCheckOfAPageThatIsOverwritten(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	if err = database.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open the file with the driver: %v", err)
	}
	var root, pageSize int64
	const place = `SELECT rootpage, (SELECT page_size FROM pragma_page_size) FROM sqlite_schema WHERE name = 'ScanUnit'`
	if err = raw.QueryRowContext(t.Context(), place).Scan(&root, &pageSize); err != nil {
		t.Fatalf("find the first page of the table: %v", err)
	}
	if err = raw.Close(); err != nil {
		t.Fatalf("close the file: %v", err)
	}
	overwrite(t, path, (root-1)*pageSize)

	if database, err = sqlite.Open(t.Context(), path); err != nil {
		t.Fatalf("Open of the overwritten file gave the error %v", err)
	}
	t.Cleanup(func() {
		if closed := database.Close(); closed != nil {
			t.Errorf("Close gave the error %v", closed)
		}
	})
	var found *store.DamagedError
	if err = database.Check(t.Context()); !errors.As(err, &found) || len(found.Findings)+len(found.References) != 3 {
		t.Errorf("Check gave the error %v, want a *store.DamagedError with 3 findings", err)
	}
}
