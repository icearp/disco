package sqlite

import (
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

// redactPage is how many rows Redact holds in memory at once.
const redactPage = 256

// Redact redacts what is stored again. One transaction holds every change of a row, so a
// Redact that fails has changed none. The file is rewritten after it, because an update
// leaves copies of the old text in the free parts of the file's pages.
func (s *Store) Redact(ctx context.Context, now time.Time, by store.Redacting) (store.Redacted, error) {
	var done store.Redacted
	var redaction int64
	err := s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) (err error) {
		if err = noScan(ctx, tx, now); err != nil {
			return err
		}
		if done, err = redactRows(ctx, tx, by); err != nil {
			return err
		}
		const begun = "INSERT INTO Redaction (RulesSHA256, RedactedTime) VALUES (?, ?) RETURNING RedactionKey"
		if err = tx.QueryRowContext(ctx, begun, by.RulesSHA256, timeText(now)).Scan(&redaction); err != nil {
			return fmt.Errorf("record the redaction: %w", err)
		}
		return nil
	})
	if err != nil {
		return store.Redacted{}, fmt.Errorf("redact what is stored: %w", err)
	}
	if err = s.rewriteFile(ctx); err != nil {
		return done, fmt.Errorf("%w: %w", store.ErrUnfinished, err)
	}
	err = s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		_, err = tx.ExecContext(ctx, "UPDATE Redaction SET FinishedTime = ? WHERE RedactionKey = ?", timeText(now), redaction)
		return err //nolint:wrapcheck // wrapped below
	})
	if err != nil {
		return done, fmt.Errorf("%w: record that the redaction got to its end: %w", store.ErrUnfinished, err)
	}
	return done, nil
}

// redactRows redacts every version and every diff, and notes with what.
func redactRows(ctx context.Context, tx *sql.Tx, by store.Redacting) (done store.Redacted, err error) {
	uses, err := schemaUses(ctx, tx)
	if err != nil {
		return done, err
	}
	schemas := withLatestSecrets(uses)
	if done.Versions, done.VersionsChanged, err = redactVersions(ctx, tx, schemas, by); err != nil {
		return done, err
	}
	if done.Diffs, done.DiffsChanged, err = redactDiffs(ctx, tx, schemas, by); err != nil {
		return done, err
	}
	// What a collector has stored now has at least the secret paths of the schema that it
	// used last. A collector that has stored nothing gets no row.
	const note = `
INSERT OR IGNORE INTO RedactedWith (CollectorSchemaKey, RulesSHA256)
SELECT ?1, ?2 WHERE EXISTS (SELECT 1 FROM ResourceVersion v JOIN CollectorSchema s USING (CollectorSchemaKey)
  WHERE s.ServiceProviderName = ?3 AND s.CollectorId = ?4)`
	if _, err = tx.ExecContext(ctx, "DELETE FROM RedactedWith"); err != nil {
		return done, fmt.Errorf("note what the stored data was redacted with: %w", err)
	}
	for collector, latest := range latestOf(uses) {
		if _, err = tx.ExecContext(ctx, note, latest.key, by.RulesSHA256, collector[0], collector[1]); err != nil {
			return done, fmt.Errorf("note what the stored data was redacted with: %w", err)
		}
	}
	return done, nil
}

// noScan gives a *store.RunningError while a scan runs. A scan that has begun and holds no
// lock yet runs too. One whose heartbeat is stale is taken for dead.
func noScan(ctx context.Context, tx *sql.Tx, now time.Time) error {
	const running = "SELECT ScanId, Heartbeat FROM Scan WHERE State = 'Running' AND Heartbeat >= ? ORDER BY ScanId LIMIT 1"
	var found store.RunningError
	var heartbeat string
	err := tx.QueryRowContext(ctx, running, timeText(now.Add(-store.StaleAfter))).Scan(&found.ScanId, &heartbeat)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look for a scan that runs: %w", err)
	}
	if found.Heartbeat, err = readTime(heartbeat); err != nil {
		return fmt.Errorf("read the heartbeat of scan %d: %w", found.ScanId, err)
	}
	return &found
}

// schemaUse is a collector schema, and the last scan that used it.
type schemaUse struct {
	key       int64
	collector [2]string
	schema    change.Schema
	last      int64
}

// querier is a pool or a transaction.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	rowReader
}

func schemaUses(ctx context.Context, from querier) ([]schemaUse, error) {
	const find = `
SELECT CollectorSchemaKey, ServiceProviderName, CollectorId, SchemaHash, Volatile, SecretPaths, Ordered, LastUsedScanId
FROM CollectorSchema ORDER BY CollectorSchemaKey`
	rows, err := from.QueryContext(ctx, find)
	if err != nil {
		return nil, fmt.Errorf("read the collector schemas: %w", err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	var uses []schemaUse
	for rows.Next() {
		var use schemaUse
		var volatile, secret, ordered string
		if err := rows.Scan(&use.key, &use.collector[0], &use.collector[1], &use.schema.Hash, &volatile, &secret, &ordered, &use.last); err != nil {
			return nil, fmt.Errorf("read the collector schemas: %w", err)
		}
		var failed [3]error
		use.schema.Volatile, failed[0] = readPaths(volatile)
		use.schema.Secret, failed[1] = readPaths(secret)
		use.schema.Ordered, failed[2] = readPaths(ordered)
		if err := errors.Join(failed[:]...); err != nil {
			return nil, err
		}
		uses = append(uses, use)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the collector schemas: %w", err)
	}
	return uses, nil
}

// latestOf returns the schema that each collector used last.
func latestOf(uses []schemaUse) map[[2]string]schemaUse {
	latest := map[[2]string]schemaUse{}
	for _, use := range uses {
		if use.last >= latest[use.collector].last {
			latest[use.collector] = use
		}
	}
	return latest
}

// withLatestSecrets returns the schemas by key. Each has its own secret paths and those
// of the schema that its collector used last.
func withLatestSecrets(uses []schemaUse) map[int64]change.Schema {
	latest := latestOf(uses)
	schemas := make(map[int64]change.Schema, len(uses))
	for _, use := range uses {
		use.schema.Secret = slices.Concat(use.schema.Secret, missingFrom(use.schema.Secret, latest[use.collector].schema.Secret))
		schemas[use.key] = use.schema
	}
	return schemas
}

// missingFrom returns the wanted paths that a list does not have.
func missingFrom(list, wanted []canon.Path) []canon.Path {
	has := pathTexts(list)
	return slices.DeleteFunc(slices.Clone(wanted), func(path canon.Path) bool { return slices.Contains(has, path.String()) })
}

// redactable is one row to redact: a version, or the entries of a change.
type redactable struct {
	row, schemaKey int64
	version        change.Version
	entries        []canon.Entry
	changed        bool
}

func redactVersions(ctx context.Context, tx *sql.Tx, schemas map[int64]change.Schema, by store.Redacting) (read, changed int, err error) {
	const page = `
SELECT v.rowid,` + storedColumns + `
FROM ResourceVersion v JOIN Resource r ON r.ResourceKey = v.ResourceKey
WHERE v.rowid > ? ORDER BY v.rowid LIMIT ?`
	const update = "UPDATE ResourceVersion SET Tags = ?, Properties = ?, ContentHash = ? WHERE rowid = ?"
	return redactPages(ctx, tx, page, func(rows *sql.Rows) (redactable, error) {
		var one redactable
		var row storedRow
		if err := rows.Scan(append([]any{&one.row}, row.columns()...)...); err != nil {
			return one, err //nolint:wrapcheck // redactPages says what was read
		}
		one.schemaKey = row.schemaKey
		version, err := row.decoded()
		one.version = version
		return one, err
	}, func(one *redactable) error {
		redacted, err := by.Version(one.version, schemas[one.schemaKey])
		one.changed = string(redacted.Properties) != string(one.version.Properties) || !maps.Equal(redacted.Tags, one.version.Tags)
		one.version = redacted
		return err //nolint:wrapcheck // redactPages says what was done
	}, func(one redactable) error {
		var tags any
		if len(one.version.Tags) > 0 {
			text, err := jsonText(one.version.Tags)
			if err != nil {
				return err
			}
			tags = text
		}
		_, err := tx.ExecContext(ctx, update, tags, string(one.version.Properties), one.version.ContentHash[:], one.row)
		return err //nolint:wrapcheck // redactPages says what was done
	})
}

// redactDiffs redacts the entries of the changes. The entries of a change are under the
// schema of the version that the change began, or else of the one before it.
func redactDiffs(ctx context.Context, tx *sql.Tx, schemas map[int64]change.Schema, by store.Redacting) (read, changed int, err error) {
	const page = `
SELECT c.ChangeId, c.Diff,
  (SELECT v.CollectorSchemaKey FROM ResourceVersion v
   WHERE v.ResourceKey = c.ResourceKey AND v.ValidFromScanId <= c.ScanId ORDER BY v.VersionNumber DESC LIMIT 1)
FROM Change c WHERE c.ChangeId > ? AND c.Diff IS NOT NULL ORDER BY c.ChangeId LIMIT ?`
	return redactPages(ctx, tx, page, func(rows *sql.Rows) (redactable, error) {
		var one redactable
		var diff string
		if err := rows.Scan(&one.row, &diff, &one.schemaKey); err != nil {
			return one, err //nolint:wrapcheck // redactPages says what was read
		}
		return one, json.Unmarshal([]byte(diff), &one.entries)
	}, func(one *redactable) error {
		redacted, err := by.Diff(one.entries, schemas[one.schemaKey])
		one.changed = !slices.EqualFunc(redacted, one.entries, func(a, b canon.Entry) bool {
			return string(a.Before) == string(b.Before) && string(a.After) == string(b.After)
		})
		one.entries = redacted
		return err //nolint:wrapcheck // redactPages says what was done
	}, func(one redactable) error {
		diff, err := jsonText(one.entries)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE Change SET Diff = ? WHERE ChangeId = ?", diff, one.row)
		return err //nolint:wrapcheck // redactPages says what was done
	})
}

// redactPages reads rows page by page, redacts those of a page side by side, and writes
// the ones that changed. page is a query that takes the last row read and a limit.
func redactPages(
	ctx context.Context, tx *sql.Tx, page string,
	scan func(*sql.Rows) (redactable, error), redact func(*redactable) error, write func(redactable) error,
) (read, changed int, err error) {
	after := int64(0)
	for {
		rows, err := readPage(ctx, tx, page, after, scan)
		if err != nil {
			return read, changed, fmt.Errorf("read a page of what is stored: %w", err)
		}
		if len(rows) == 0 {
			return read, changed, nil
		}
		if err := sideBySide(rows, redact); err != nil {
			return read, changed, fmt.Errorf("redact a page of what is stored: %w", err)
		}
		for _, one := range rows {
			if !one.changed {
				continue
			}
			if err := write(one); err != nil {
				return read, changed, fmt.Errorf("write what was redacted: %w", err)
			}
			changed++
		}
		read += len(rows)
		after = rows[len(rows)-1].row
	}
}

func readPage(ctx context.Context, tx *sql.Tx, page string, after int64, scan func(*sql.Rows) (redactable, error)) ([]redactable, error) {
	rows, err := tx.QueryContext(ctx, page, after, redactPage)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller says what was read
	}
	defer rows.Close() //nolint:errcheck // rows.Err below has the error of the read

	var read []redactable
	for rows.Next() {
		one, err := scan(rows)
		if err != nil {
			return nil, err
		}
		read = append(read, one)
	}
	return read, rows.Err() //nolint:wrapcheck // the caller says what was read
}

// sideBySide redacts rows on every processor, because the rules take far longer than the
// database.
func sideBySide(rows []redactable, redact func(*redactable) error) error {
	failed := make([]error, len(rows))
	var working sync.WaitGroup
	for first := range min(runtime.GOMAXPROCS(0), len(rows)) {
		working.Go(func() {
			for index := first; index < len(rows); index += runtime.GOMAXPROCS(0) {
				failed[index] = redact(&rows[index])
			}
		})
	}
	working.Wait()
	return errors.Join(failed...)
}

// rewriteFile writes the database file anew and empties its write-ahead log, so that
// neither holds anything but what is stored now.
func (s *Store) rewriteFile(ctx context.Context) error {
	return s.onWriter(ctx, func() error {
		err := s.whileBusy(ctx, "rewrite the database file", func() error {
			_, err := s.writer.ExecContext(ctx, "VACUUM")
			return err //nolint:wrapcheck // whileBusy wraps it, with what was tried
		})
		if err != nil {
			return err
		}
		giveUp := time.Now().Add(s.busyWait)
		for {
			if done, err := s.emptyLog(ctx); done || err != nil {
				return err
			}
			if !time.Now().Before(giveUp) {
				return fmt.Errorf("empty the write-ahead log after %v of tries: %w", s.busyWait, store.ErrBusy)
			}
			<-time.After(busyTry)
		}
	})
}

// emptyLog empties the write-ahead log. SQLite gives no error where another connection
// keeps it from that, and says so in the pragma's row.
func (s *Store) emptyLog(ctx context.Context) (done bool, err error) {
	var busy, pages, moved int
	if err := s.writer.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &pages, &moved); err != nil {
		return false, fmt.Errorf("empty the write-ahead log: %w", err)
	}
	return busy == 0, nil
}

// NeedsRedaction says whether Redact would look at a stored record with other rules, or
// with more secret paths, than it was redacted with, or has to rewrite the file.
func (s *Store) NeedsRedaction(ctx context.Context, rulesSHA256 string) (bool, error) {
	if err := s.open(); err != nil {
		return false, err
	}
	const now = `
SELECT EXISTS (SELECT 1 FROM RedactedWith WHERE RulesSHA256 <> ?)
  OR COALESCE((SELECT FinishedTime IS NULL FROM Redaction ORDER BY RedactionKey DESC LIMIT 1), 0)`
	var needed bool
	if err := s.read.QueryRowContext(ctx, now, rulesSHA256).Scan(&needed); err != nil {
		return false, fmt.Errorf("read what the stored data was redacted with: %w", err)
	}
	if needed {
		return true, nil
	}
	return s.lacksSecretPath(ctx)
}

// lacksSecretPath says whether something was stored under a schema that lacks a secret
// path of the schema that its collector used last.
func (s *Store) lacksSecretPath(ctx context.Context) (bool, error) {
	uses, err := schemaUses(ctx, s.read)
	if err != nil {
		return false, err
	}
	latest := latestOf(uses)
	for _, use := range uses {
		if len(missingFrom(use.schema.Secret, latest[use.collector].schema.Secret)) == 0 {
			continue
		}
		var stored bool
		const under = "SELECT EXISTS (SELECT 1 FROM RedactedWith WHERE CollectorSchemaKey = ?)"
		if err := s.read.QueryRowContext(ctx, under, use.key).Scan(&stored); err != nil {
			return false, fmt.Errorf("read what the stored data was redacted with: %w", err)
		}
		if stored {
			return true, nil
		}
	}
	return false, nil
}
