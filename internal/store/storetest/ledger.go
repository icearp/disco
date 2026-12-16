package storetest

import (
	"context"
	"fmt"
	"time"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/change/changetest"
	"github.com/icearp/disco/internal/store"
)

// provider is the service provider of every resource the suite stores, unless a test
// says otherwise.
const provider = "Test"

// clock gives each call the next minute, so that every scan and every unit of a test
// has a time of its own.
type clock struct {
	minutes int
}

func (c *clock) next() time.Time {
	c.minutes++
	return time.Date(2026, time.December, 1, 6, c.minutes, 0, 0, time.UTC)
}

// ledger plays the scans of a golden scenario into a store, as the engine would: it
// hashes each record, stages it and ends the unit with the change rules.
type ledger struct {
	store  store.Store
	clock  clock
	scanId int64
}

// BeginScan starts the next scan. The scan before it gives up its scan locks, as a
// scan does when it ends.
func (l *ledger) BeginScan(ctx context.Context) error {
	if err := l.store.Unlock(ctx, l.scanId); err != nil {
		return fmt.Errorf("give up the scan locks: %w", err)
	}
	scanId, err := l.store.BeginScan(ctx, store.NewScan{Started: l.clock.next()})
	if err != nil {
		return fmt.Errorf("begin a scan: %w", err)
	}
	l.scanId = scanId
	return nil
}

// Unit stages what one unit sent and ends the unit with its outcome.
func (l *ledger) Unit(ctx context.Context, unit changetest.Unit, records []change.Version) error {
	subAccount := store.SubAccount{ServiceProviderName: provider, SubAccountId: unit.SubAccountId}
	if err := l.store.Lock(ctx, l.scanId, []store.SubAccount{subAccount}, l.clock.next()); err != nil {
		return fmt.Errorf("lock the unit's Sub Account: %w", err)
	}
	staging, err := l.store.BeginUnit(ctx, store.Unit{
		ScanId: l.scanId, ServiceProviderName: provider, CollectorId: unit.CollectorId, ServiceName: "Test Service",
		SubAccountId: unit.SubAccountId, RegionId: unit.RegionId, ResourceTypes: unit.ResourceTypes,
		Schema: unit.Schema, Replacement: unit.Replacement, Started: l.clock.next(),
	})
	if err != nil {
		return fmt.Errorf("begin the unit: %w", err)
	}
	for _, record := range records {
		record.ContentHash, err = unit.Schema.ContentHash(record)
		if err != nil {
			return fmt.Errorf("hash the record %s: %w", record.ResourceId, err)
		}
		if err := staging.Stage(ctx, store.Record{Version: record}); err != nil {
			return fmt.Errorf("stage the record %s: %w", record.ResourceId, err)
		}
	}
	end := store.End{Outcome: store.Outcome(unit.Outcome), Ended: l.clock.next()}
	if err := staging.Complete(ctx, end, change.Apply); err != nil {
		return fmt.Errorf("end the unit: %w", err)
	}
	return nil
}

// Changes returns what the scan has logged so far.
func (l *ledger) Changes(ctx context.Context) ([]change.Change, error) {
	logged, err := l.store.Changes(ctx, l.scanId)
	if err != nil {
		return nil, fmt.Errorf("read the changes: %w", err)
	}
	changes := make([]change.Change, 0, len(logged))
	for _, entry := range logged {
		changes = append(changes, entry.Change)
	}
	return changes, nil
}
