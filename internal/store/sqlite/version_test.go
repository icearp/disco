package sqlite_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
)

// errStopped ends a write of a test, which then rolls back.
var errStopped = errors.New("the test stopped the write")

// TestASchemaVersionRollsBackWithItsTransaction covers "Migrations" in the design's
// section "Data model", "A change to `user_version` must roll back with its
// transaction", on the driver that the repository pins. The version is read on the
// write connection, and on a new connection after the store is closed. The second
// half shows that the change is real when its transaction commits, so the first half
// cannot pass because the statement did nothing.
func TestASchemaVersionRollsBackWithItsTransaction(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	for _, write := range []struct {
		then    error
		version string
		reopen  error
	}{
		{then: errStopped, version: "1", reopen: nil},
		{then: nil, version: "2", reopen: store.ErrNewerFile},
	} {
		database, err := sqlite.Open(t.Context(), path)
		if err != nil {
			t.Fatalf("Open gave the error %v", err)
		}
		if err = database.StatementInWrite(t.Context(), "PRAGMA user_version = 2", func() error { return write.then }); !errors.Is(err, write.then) {
			t.Errorf("the write gave the error %v, want %v", err, write.then)
		}
		if version, failed := database.WriterSetting(t.Context(), "user_version"); failed != nil || version != write.version {
			t.Errorf("after a write that ended with %v the schema version is %s, and the error %v, want %s",
				write.then, version, failed, write.version)
		}
		if err = database.Close(); err != nil {
			t.Fatalf("Close gave the error %v", err)
		}
		if version := versionInFile(t, path); version != write.version {
			t.Errorf("after a write that ended with %v the file has the schema version %s, want %s",
				write.then, version, write.version)
		}

		again, err := sqlite.Open(t.Context(), path)
		if !errors.Is(err, write.reopen) {
			t.Fatalf("Open after a write that ended with %v gave the error %v, want %v", write.then, err, write.reopen)
		}
		if err == nil {
			if err = again.Close(); err != nil {
				t.Fatalf("Close gave the error %v", err)
			}
		}
	}
}

// versionInFile reads the schema version of a database file on a connection of its
// own, opened as Open opens one to examine a file.
func versionInFile(t *testing.T, path string) string {
	t.Helper()

	file, err := sqlite.Examiner(path)
	if err != nil {
		t.Fatalf("open the file to read its schema version: %v", err)
	}
	defer func() {
		if failed := file.Close(); failed != nil {
			t.Errorf("close the connection that read the schema version: %v", failed)
		}
	}()
	var version string
	if err = file.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read the schema version of the file: %v", err)
	}
	return version
}
