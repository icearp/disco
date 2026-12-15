package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/icearp/disco/internal/store"
)

// stageRecord stages one record. A record staged again under its ResourceId takes the
// place of the first.
const stageRecord = `
INSERT OR REPLACE INTO temp.Staged (
  UnitKey, ResourceId, ResourceType, SubAccountId, RegionId, ParentResourceId, UniqueId, CreatedTime,
  ManagedBy, OwnerAccountId, OwnerAccountName, ResourceName, AvailabilityZone, Tags, Properties,
  Relationships, Unread, ContentHash)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// BeginScan records a new scan and returns its ScanId.
func (s *Store) BeginScan(ctx context.Context, started time.Time) (int64, error) {
	var scanId int64
	err := s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		inserted, err := tx.ExecContext(ctx, "INSERT INTO Scan (ScanStart) VALUES (?)", timeText(started))
		if err != nil {
			return fmt.Errorf("record the scan: %w", err)
		}
		scanId, err = inserted.LastInsertId()
		if err != nil {
			return fmt.Errorf("read the new ScanId: %w", err)
		}
		return nil
	})
	return scanId, err
}

// staging is the staging of one unit.
type staging struct {
	store *Store
	unit  store.Unit

	// key is the unit's key in the table of staged records.
	key int64

	// staged counts the records staged.
	staged int
	ended  bool
}

// BeginUnit opens the staging of one unit of a scan.
func (s *Store) BeginUnit(_ context.Context, unit store.Unit) (store.Staging, error) {
	if err := s.open(); err != nil {
		return nil, err
	}
	return &staging{store: s, unit: unit, key: s.units.Add(1)}, nil
}

// Stage keeps one record until the unit ends.
func (g *staging) Stage(ctx context.Context, record store.Record) error {
	if g.ended {
		return fmt.Errorf("stage the record %s: %w", record.ResourceId, store.ErrEnded)
	}
	if record.ResourceId == "" {
		return fmt.Errorf("stage a record of the type %s: %w", record.ResourceType, store.ErrNoResourceId)
	}
	row, err := g.row(record)
	if err != nil {
		return err
	}
	err = g.store.onWriter(ctx, func() error {
		_, failed := g.store.stage.ExecContext(ctx, row...)
		return failed //nolint:wrapcheck // wrapped below, with the record's name
	})
	if err != nil {
		return fmt.Errorf("stage the record %s: %w", record.ResourceId, err)
	}
	g.staged++
	return nil
}

// row returns the values of a record's row in the table of staged records. Text that
// is absent is empty there, but for the tags and the unread calls, which the database
// holds as null when there are none.
func (g *staging) row(record store.Record) ([]any, error) {
	var tags, unread sql.NullString
	if len(record.Tags) > 0 {
		text, err := jsonText(record.Tags)
		if err != nil {
			return nil, err
		}
		tags = sql.NullString{String: text, Valid: true}
	}
	if text := string(record.Unread); text != "" && text != "[]" {
		unread = sql.NullString{String: text, Valid: true}
	}
	edges, err := jsonText(record.Relationships)
	if err != nil {
		return nil, err
	}
	properties := string(record.Properties)
	if properties == "" {
		properties = "{}"
	}
	return []any{
		g.key, record.ResourceId, record.ResourceType, record.SubAccountId, record.RegionId, record.ParentResourceId,
		record.UniqueId, record.CreatedTime, record.ManagedBy, record.OwnerAccountId, record.OwnerAccountName,
		record.ResourceName, record.AvailabilityZone, tags, properties, edges, unread, record.ContentHash[:],
	}, nil
}

// Complete ends the unit in one transaction.
func (g *staging) Complete(ctx context.Context, end store.End, rules store.Rules) error {
	if g.ended {
		return fmt.Errorf("end the unit of %s: %w", g.unit.CollectorId, store.ErrEnded)
	}
	g.ended = true
	err := g.store.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		// Read inside the unit's transaction: a scan that takes the lock over does so
		// before this transaction or after it.
		if err := holdsLock(ctx, tx, g.unit); err != nil {
			return err
		}
		inventory, err := newView(ctx, tx, g, end)
		if err != nil {
			return err
		}
		if err := rules(ctx, inventory, inventory.rulesUnit()); err != nil {
			return fmt.Errorf("run the change rules: %w", err)
		}
		return inventory.finish(ctx)
	})
	if err != nil {
		// The staged records were not removed with the transaction, and the caller may
		// have given up by now.
		return errors.Join(err, g.drop(context.WithoutCancel(ctx)))
	}
	return nil
}

// Discard ends the staging and stores nothing of the unit.
func (g *staging) Discard(ctx context.Context) error {
	if g.ended {
		return fmt.Errorf("discard the unit of %s: %w", g.unit.CollectorId, store.ErrEnded)
	}
	g.ended = true
	return g.drop(ctx)
}

// drop removes the unit's staged records.
func (g *staging) drop(ctx context.Context) error {
	err := g.store.onWriter(ctx, func() error {
		_, err := g.store.writer.ExecContext(ctx, "DELETE FROM temp.Staged WHERE UnitKey = ?", g.key)
		return err //nolint:wrapcheck // wrapped below, with the unit's name
	})
	if err != nil {
		return fmt.Errorf("drop the staged records of %s: %w", g.unit.CollectorId, err)
	}
	return nil
}
