package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/icearp/disco/internal/store"
)

// Lock takes the scan locks of a scan, all of them or none: one transaction takes
// them.
func (s *Store) Lock(ctx context.Context, scanId int64, subAccounts []store.SubAccount, now time.Time) error {
	err := s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		for _, subAccount := range subAccounts {
			if err := takeLock(ctx, tx, scanId, subAccount, now); err != nil {
				return err
			}
		}
		// A scan has one heartbeat. The locks it took earlier get it too, so that no
		// other scan reads an old row of a scan that runs as a stopped heartbeat.
		_, err := heard(ctx, tx, scanId, now)
		return err
	})
	if err != nil {
		return fmt.Errorf("take the scan locks of scan %d: %w", scanId, err)
	}
	return nil
}

// heard sets the heartbeat of a scan's row and of every lock the scan holds, and
// returns how many locks it holds. A scan that is heard of runs, whatever its row
// said: the row of a scan that was taken for dead and was only slow says again what
// its process does.
func heard(ctx context.Context, tx *sql.Tx, scanId int64, now time.Time) (locks int64, err error) {
	const runs = "UPDATE Scan SET State = 'Running', Heartbeat = ?, ScanEnd = NULL WHERE ScanId = ?"
	if _, err = tx.ExecContext(ctx, runs, timeText(now), scanId); err != nil {
		return 0, fmt.Errorf("set the heartbeat of the row of scan %d: %w", scanId, err)
	}
	refreshed, err := tx.ExecContext(ctx, "UPDATE ScanLock SET Heartbeat = ? WHERE ScanId = ?", timeText(now), scanId)
	if err != nil {
		return 0, fmt.Errorf("set the heartbeat of scan %d: %w", scanId, err)
	}
	locks, err = refreshed.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count the locks of scan %d: %w", scanId, err)
	}
	return locks, nil
}

// takeLock takes the scan lock of one Sub Account, unless a later scan has written the
// Sub Account, or another scan holds the lock and has a heartbeat that is not stale.
func takeLock(ctx context.Context, tx *sql.Tx, scanId int64, subAccount store.SubAccount, now time.Time) error {
	var (
		holder    int64
		heartbeat string
	)
	err := tx.QueryRowContext(ctx, lockOf, subAccount.ServiceProviderName, subAccount.SubAccountId).Scan(&holder, &heartbeat)
	free := errors.Is(err, sql.ErrNoRows)
	if err != nil && !free {
		return fmt.Errorf("read who holds %s: %w", named(subAccount), err)
	}
	if !free && holder == scanId {
		// Lock sets the heartbeat of every lock the scan holds, this one among them.
		return nil
	}
	// Asked first: a scan that is told to wait for the holder would wait for nothing.
	if err := notSuperseded(ctx, tx, scanId, subAccount); err != nil {
		return err
	}
	if !free {
		if err := takeOver(ctx, tx, subAccount, holder, heartbeat, now); err != nil {
			return err
		}
	}
	const take = "INSERT INTO ScanLock (ServiceProviderName, SubAccountId, ScanId, Heartbeat) VALUES (?, ?, ?, ?)"
	if _, err := tx.ExecContext(ctx, take, subAccount.ServiceProviderName, subAccount.SubAccountId, scanId, timeText(now)); err != nil {
		return fmt.Errorf("lock %s: %w", named(subAccount), err)
	}
	return nil
}

// named names a Sub Account in an error.
func named(subAccount store.SubAccount) string {
	return fmt.Sprintf("the Sub Account %s of %s", subAccount.SubAccountId, subAccount.ServiceProviderName)
}

// notSuperseded gives store.ErrSuperseded where a later scan has written a unit of a
// Sub Account. ScanIds go up with time, and what the store keeps of a resource is
// ordered by them, so a scan must not write a Sub Account after a later scan has.
func notSuperseded(ctx context.Context, tx *sql.Tx, scanId int64, subAccount store.SubAccount) error {
	const written = "SELECT ScanId FROM ScanUnit WHERE ServiceProviderName = ? AND SubAccountId = ? AND ScanId > ? LIMIT 1"
	var later int64
	err := tx.QueryRowContext(ctx, written, subAccount.ServiceProviderName, subAccount.SubAccountId, scanId).Scan(&later)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the scans that wrote %s: %w", named(subAccount), err)
	}
	return fmt.Errorf("%w: scan %d wrote %s", store.ErrSuperseded, later, named(subAccount))
}

// takeOver removes every lock of a scan whose heartbeat is stale. It gives a
// *store.LockedError for a scan whose heartbeat is not.
func takeOver(ctx context.Context, tx *sql.Tx, subAccount store.SubAccount, holder int64, text string, now time.Time) error {
	if err := notStale(subAccount, holder, text, now); err != nil {
		return err
	}
	// The scan is taken for dead, so it loses the locks of its other Sub Accounts too.
	// A heartbeat then finds none, unless the scan has taken a lock since.
	if _, err := tx.ExecContext(ctx, "DELETE FROM ScanLock WHERE ScanId = ?", holder); err != nil {
		return fmt.Errorf("take the locks of scan %d over: %w", holder, err)
	}
	return nil
}

// notStale gives a *store.LockedError for a lock whose heartbeat, as the database has
// it, is not stale.
func notStale(subAccount store.SubAccount, holder int64, text string, now time.Time) error {
	heartbeat, err := readTime(text)
	if err != nil {
		return fmt.Errorf("read the heartbeat of scan %d: %w", holder, err)
	}
	// A heartbeat is stored to the second, rounded down. With now rounded down too, no
	// lock is taken over before its heartbeat is as old as StaleAfter.
	if now.Truncate(time.Second).Sub(heartbeat) <= store.StaleAfter {
		return &store.LockedError{SubAccount: subAccount, ScanId: holder, Heartbeat: heartbeat}
	}
	return nil
}

// lockOf finds the scan lock of a Sub Account.
const lockOf = "SELECT ScanId, Heartbeat FROM ScanLock WHERE ServiceProviderName = ? AND SubAccountId = ?"

// Locked says whether a scan holds the scan lock of one of the Sub Accounts.
func (s *Store) Locked(ctx context.Context, subAccounts []store.SubAccount, now time.Time) error {
	if err := s.open(); err != nil {
		return err
	}
	for _, subAccount := range subAccounts {
		var holder int64
		var heartbeat string
		err := s.read.QueryRowContext(ctx, lockOf, subAccount.ServiceProviderName, subAccount.SubAccountId).Scan(&holder, &heartbeat)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read who holds %s: %w", named(subAccount), err)
		}
		if err := notStale(subAccount, holder, heartbeat, now); err != nil {
			return err
		}
	}
	return nil
}

// Heartbeat says that a scan runs at now, for every lock it holds.
func (s *Store) Heartbeat(ctx context.Context, scanId int64, now time.Time) error {
	err := s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		locks, err := heard(ctx, tx, scanId, now)
		if err == nil && locks == 0 {
			return store.ErrNoLock
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("refresh the heartbeat of scan %d: %w", scanId, err)
	}
	return nil
}

// Unlock gives up the locks that a scan holds.
func (s *Store) Unlock(ctx context.Context, scanId int64) error {
	err := s.inWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM ScanLock WHERE ScanId = ?", scanId)
		return err //nolint:wrapcheck // wrapped below, with the scan
	})
	if err != nil {
		return fmt.Errorf("give up the scan locks of scan %d: %w", scanId, err)
	}
	return nil
}

// holdsLock gives store.ErrNoLock unless a unit's scan holds the scan lock of the
// unit's Sub Account.
func holdsLock(ctx context.Context, tx *sql.Tx, unit store.Unit) error {
	const held = "SELECT count(*) FROM ScanLock WHERE ServiceProviderName = ? AND SubAccountId = ? AND ScanId = ?"
	var locks int
	if err := tx.QueryRowContext(ctx, held, unit.ServiceProviderName, unit.SubAccountId, unit.ScanId).Scan(&locks); err != nil {
		return fmt.Errorf("read the scan lock of the Sub Account %s of %s: %w", unit.SubAccountId, unit.ServiceProviderName, err)
	}
	if locks == 0 {
		return fmt.Errorf("%w of the Sub Account %s of %s", store.ErrNoLock, unit.SubAccountId, unit.ServiceProviderName)
	}
	return nil
}
