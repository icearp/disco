package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/icearp/disco/internal/redact"
	"github.com/icearp/disco/internal/store/sqlite"
)

// NewRedactor returns the redactor of the disco command. It replaces nothing, because
// redaction is not built: a redactor that does is to be made here.
func NewRedactor() Redactor { return redact.None{} }

// Database is an open database file.
type Database struct {
	path  string
	store *sqlite.Store
}

// OpenDatabase opens the database file at a path, which is made when there is none. The
// caller closes it.
//
// It has SQLite keep its temporary files beside the database, by setting SQLITE_TMPDIR
// in the environment of the process where that is not set. They hold the records of a
// scan before those are stored, so they belong on the disk that the user chose for the
// inventory, and the system's folder for temporary files can be held in memory. SQLite
// reads its environment when the process opens its first database.
func OpenDatabase(ctx context.Context, path string) (*Database, error) {
	return openDatabase(ctx, path, sqlite.Open)
}

func openDatabase(ctx context.Context, path string, open func(context.Context, string) (*sqlite.Store, error)) (*Database, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("find the database %s: %w", path, err)
	}
	path = absolute
	if os.Getenv(temporaryFolder) == "" {
		if err = os.Setenv(temporaryFolder, filepath.Dir(path)); err != nil {
			return nil, fmt.Errorf("set the folder of SQLite's temporary files: %w", err)
		}
	}
	store, err := open(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("open the database %s: %w", path, err)
	}
	return &Database{path: path, store: store}, nil
}

// temporaryFolder is the environment variable that names SQLite's folder for temporary
// files.
const temporaryFolder = "SQLITE_TMPDIR"

// Path returns the absolute path of the database file.
func (d *Database) Path() string { return d.path }

// Close closes the database.
func (d *Database) Close() error {
	if err := d.store.Close(); err != nil {
		return fmt.Errorf("close the database %s: %w", d.path, err)
	}
	return nil
}

// Scanner returns a scanner of a running plugin into the database. A plugin that cannot
// be verified has no manifest, which is what would state its version, so the scanner has
// none.
func (d *Database) Scanner(running *Plugin, redactor Redactor) Scanner {
	return Scanner{Provider: running.Provider, PluginSHA256: running.SHA256, Redactor: redactor, Store: d.store, Now: time.Now}
}

// Plain returns the text of an error for a person, with nothing of the database's own
// text in it. That text belongs in the log.
func Plain(err error) string { return sqlite.Plain(err) }

// DataFolder returns disco's data folder: the folder disco in $XDG_DATA_HOME, or in
// ~/.local/share where that is not set. A path there that is not absolute is ignored,
// as the XDG base directory specification asks.
func DataFolder() (string, error) {
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.Join(errors.New("disco has no data folder; set XDG_DATA_HOME to an absolute path"), err)
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "disco"), nil
}
