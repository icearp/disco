package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

// lockTests returns the tests of the scan locks.
func lockTests() map[string]func(*testing.T, *played) {
	return map[string]func(*testing.T, *played){
		"ALockedSubAccount":      lockedSubAccount,
		"ALockGivenUp":           lockGivenUp,
		"ALockThatIsAskedAfter":  lockThatIsAskedAfter,
		"AHeartbeat":             heartbeat,
		"ALockTakenOver":         lockTakenOver,
		"AHeartbeatWithoutALock": heartbeatWithoutALock,
		"AUnitWithoutItsLock":    unitWithoutItsLock,
		"OneHeartbeatForAScan":   oneHeartbeatForAScan,
		"AHeartbeatToTheSecond":  heartbeatToTheSecond,
		"ALockTakenBack":         lockTakenBack,
		"ASupersededSubAccount":  supersededSubAccount,
		"ALockTakenAgain":        lockTakenAgain,
		"ALockOfNoSubAccount":    lockOfNoSubAccount,
		"AUnitAfterATakeOver":    unitAfterATakeOver,
	}
}

// accountX is the Sub Account that the suite's units write.
func accountX() store.SubAccount {
	return store.SubAccount{ServiceProviderName: provider, SubAccountId: "111122223333"}
}

// accountY and accountZ are two more Sub Accounts of the lock tests.
func accountY() store.SubAccount {
	return store.SubAccount{ServiceProviderName: provider, SubAccountId: "444455556666"}
}

func accountZ() store.SubAccount {
	return store.SubAccount{ServiceProviderName: provider, SubAccountId: "123456789012"}
}

// lockTime is when the first lock of a lock test is taken.
func lockTime() time.Time { return time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC) }

// lock takes scan locks, and must get them.
func (p *played) lock(scanId int64, now time.Time, subAccounts ...store.SubAccount) {
	p.t.Helper()

	if err := p.store.Lock(p.t.Context(), scanId, subAccounts, now.In(elsewhere())); err != nil {
		p.t.Fatalf("Lock gave the error %v", err)
	}
}

// wantLocked asks for scan locks, and must be told that one Sub Account is held.
func (p *played) wantLocked(scanId int64, now time.Time, subAccounts []store.SubAccount, want store.LockedError) {
	p.t.Helper()

	for call, err := range map[string]error{
		"Lock":   p.store.Lock(p.t.Context(), scanId, subAccounts, now),
		"Locked": p.store.Locked(p.t.Context(), subAccounts, now),
	} {
		var locked *store.LockedError
		if !errors.As(err, &locked) {
			p.t.Fatalf("%s gave the error %v, want a *store.LockedError", call, err)
		}
		if locked.SubAccount != want.SubAccount || locked.ScanId != want.ScanId ||
			!locked.Heartbeat.Equal(want.Heartbeat) || locked.Heartbeat.Location() != time.UTC {
			p.t.Errorf("%s named the holder %+v, want %+v", call, *locked, want)
		}
	}
}

// lockThatIsAskedAfter covers the wait under --wait, in "Scan locks": the store says
// that no scan holds a lock where none does, and where the holder's heartbeat is stale,
// and the question takes no lock and keeps none from its holder.
func lockThatIsAskedAfter(t *testing.T, p *played) {
	t.Helper()

	first, second := p.scan(), p.scan()
	free := func(now time.Time, subAccounts ...store.SubAccount) {
		t.Helper()
		if err := p.store.Locked(t.Context(), subAccounts, now.In(elsewhere())); err != nil {
			t.Errorf("Locked gave the error %v, want none", err)
		}
	}
	free(lockTime(), accountX(), accountY())
	free(lockTime())
	p.lock(first, lockTime(), accountX())
	free(lockTime(), accountY())
	free(lockTime().Add(store.StaleAfter+time.Second), accountX())
	if err := p.store.Heartbeat(t.Context(), first, lockTime().Add(time.Minute)); err != nil {
		t.Errorf("the holder's heartbeat after the question gave the error %v", err)
	}
	p.wantLocked(second, lockTime().Add(time.Minute), []store.SubAccount{accountY(), accountX()},
		store.LockedError{SubAccount: accountX(), ScanId: first, Heartbeat: lockTime().Add(time.Minute)})
	p.lock(second, lockTime().Add(time.Minute), accountY())
}

// lockedSubAccount covers "Scan locks" in the design's section "Data model": a second
// scan of a locked Sub Account is refused and told who holds it, and a scan of other
// Sub Accounts is not. A scan that is refused one lock has taken none. One Sub Account
// ID under two service providers is two Sub Accounts.
func lockedSubAccount(t *testing.T, p *played) {
	t.Helper()

	first, second, third := p.scan(), p.scan(), p.scan()
	p.lock(first, lockTime(), accountX(), accountY())

	p.wantLocked(second, lockTime().Add(time.Minute), []store.SubAccount{accountZ(), accountX()},
		store.LockedError{SubAccount: accountX(), ScanId: first, Heartbeat: lockTime()})
	p.wantLocked(second, lockTime().Add(time.Minute), []store.SubAccount{accountY()},
		store.LockedError{SubAccount: accountY(), ScanId: first, Heartbeat: lockTime()})

	p.lock(third, lockTime().Add(2*time.Minute), accountZ())
	p.lock(second, lockTime().Add(2*time.Minute), store.SubAccount{ServiceProviderName: "Other", SubAccountId: accountX().SubAccountId})
}

// lockGivenUp covers "Scan locks" in the design's section "Data model": a scan gives
// its locks up, and another scan takes them at once. A scan that holds none gives up
// nothing, without an error. The locks of other scans stay.
func lockGivenUp(t *testing.T, p *played) {
	t.Helper()

	first, second, third := p.scan(), p.scan(), p.scan()
	p.lock(first, lockTime(), accountX(), accountY())
	p.lock(third, lockTime(), accountZ())

	for range 2 {
		if err := p.store.Unlock(t.Context(), first); err != nil {
			t.Fatalf("Unlock gave the error %v", err)
		}
	}
	p.lock(second, lockTime().Add(time.Minute), accountX(), accountY())
	p.wantLocked(second, lockTime().Add(time.Minute), []store.SubAccount{accountZ()},
		store.LockedError{SubAccount: accountZ(), ScanId: third, Heartbeat: lockTime()})
}

// heartbeat covers "Scan locks" in the design's section "Data model", "refreshes a
// heartbeat" and "A lock whose heartbeat has stopped is taken over": a lock is held
// while its heartbeat is no older than store.StaleAfter, and a scan refreshes the
// heartbeat with Heartbeat and by taking the lock again. A scan's heartbeat is its
// own: it keeps no other scan's lock.
func heartbeat(t *testing.T, p *played) {
	t.Helper()

	first, second, third := p.scan(), p.scan(), p.scan()
	p.lock(first, lockTime(), accountX())
	p.lock(third, lockTime(), accountZ())
	heard := lockTime().Add(4 * time.Minute)
	if err := p.store.Heartbeat(t.Context(), first, heard.In(elsewhere())); err != nil {
		t.Fatalf("Heartbeat gave the error %v", err)
	}
	p.wantLocked(second, heard.Add(store.StaleAfter), []store.SubAccount{accountX()},
		store.LockedError{SubAccount: accountX(), ScanId: first, Heartbeat: heard})
	p.lock(second, lockTime().Add(store.StaleAfter+time.Second), accountZ())

	again := heard.Add(3 * time.Minute)
	p.lock(first, again, accountX(), accountY())
	p.wantLocked(second, again.Add(store.StaleAfter), []store.SubAccount{accountX()},
		store.LockedError{SubAccount: accountX(), ScanId: first, Heartbeat: again})

	p.lock(second, again.Add(store.StaleAfter+time.Second), accountX())
}

// lockTakenOver covers "Scan locks" in the design's section "Data model", "A lock
// whose heartbeat has stopped is taken over": the scan that held it has lost every
// lock it held, and is told so by its next heartbeat.
func lockTakenOver(t *testing.T, p *played) {
	t.Helper()

	first, second, third := p.scan(), p.scan(), p.scan()
	other := store.SubAccount{ServiceProviderName: "Other", SubAccountId: accountX().SubAccountId}
	p.lock(first, lockTime(), accountX(), accountY(), other)
	stale := lockTime().Add(store.StaleAfter + time.Second)
	p.lock(second, stale, accountX())

	if err := p.store.Heartbeat(t.Context(), first, stale); !errors.Is(err, store.ErrNoLock) {
		t.Errorf("Heartbeat of the scan that lost its locks gave the error %v, want store.ErrNoLock", err)
	}
	// At this time the first scan's other locks would still be held, had the first
	// scan kept them: one of its service provider, and one of another.
	p.lock(third, lockTime().Add(time.Minute), accountY(), other)
	p.wantLocked(first, stale, []store.SubAccount{accountX()},
		store.LockedError{SubAccount: accountX(), ScanId: second, Heartbeat: stale})
}

// heartbeatWithoutALock covers a scan that says it runs and holds no lock.
func heartbeatWithoutALock(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	if err := p.store.Heartbeat(t.Context(), scanId, lockTime()); !errors.Is(err, store.ErrNoLock) {
		t.Errorf("Heartbeat of a scan with no lock gave the error %v, want store.ErrNoLock", err)
	}
}

// wantNoUnit plays a unit that must end with store.ErrNoLock, and must leave nothing
// of itself in the store.
func (p *played) wantNoUnit(scanId int64, unit *run) {
	p.t.Helper()

	unit.unlocked = true
	unit.records = []store.Record{p.thing("thing/a", `{"Size":1}`)}
	if err := p.unit(scanId, unit); !errors.Is(err, store.ErrNoLock) {
		p.t.Errorf("Complete gave the error %v, want store.ErrNoLock", err)
	}
	if _, found := p.current(provider, "thing/a"); found {
		p.t.Errorf("the unit's resource is stored")
	}
	runs, err := p.store.UnitRuns(p.t.Context(), scanId)
	if err != nil {
		p.t.Fatalf("UnitRuns gave the error %v", err)
	}
	if len(runs) != 0 {
		p.t.Errorf("the unit left the outcome rows %+v", runs)
	}
}

// unitWithoutItsLock covers "Scan locks" in the design's section "Data model", "A
// scan takes a lock row for each Sub Account it will write", and "Scan locks" under
// "What the store leaves open": a unit is stored only while its scan holds the lock
// of the unit's Sub Account. No lock, the lock of another Sub Account and the lock of
// that Sub Account ID under another service provider do not count, and neither does a
// lock that was given up.
func unitWithoutItsLock(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	p.wantNoUnit(scanId, &run{})

	p.lock(scanId, lockTime(), accountY(), store.SubAccount{ServiceProviderName: "Other", SubAccountId: accountX().SubAccountId})
	p.wantNoUnit(scanId, &run{})

	p.lock(scanId, lockTime(), accountX())
	if err := p.store.Unlock(t.Context(), scanId); err != nil {
		t.Fatalf("Unlock gave the error %v", err)
	}
	p.wantNoUnit(scanId, &run{})

	p.lock(scanId, lockTime(), accountX())
	p.complete(scanId, &run{unlocked: true, records: []store.Record{p.thing("thing/a", `{"Size":1}`)}})
	if _, found := p.current(provider, "thing/a"); !found {
		t.Errorf("the unit of a scan that holds the lock is not stored")
	}
}

// unitAfterATakeOver covers "Scan locks" in the design's section "Data model", "A
// lock whose heartbeat has stopped is taken over", and "Scan locks" under "What the
// store leaves open": a unit that was in flight when its scan lost the lock is not
// stored, and the unit of the scan that took the lock over is.
func unitAfterATakeOver(t *testing.T, p *played) {
	t.Helper()

	first, second := p.scan(), p.scan()
	p.lock(first, lockTime(), accountX())
	inFlight := &run{unlocked: true}
	staging := p.begin(first, inFlight)
	if err := staging.Stage(t.Context(), p.thing("thing/a", `{"Size":1}`)); err != nil {
		t.Fatalf("Stage gave the error %v", err)
	}

	p.lock(second, lockTime().Add(store.StaleAfter+time.Second), accountX())
	end := store.End{Outcome: store.Complete, Ended: p.clock.next()}
	if err := staging.Complete(t.Context(), end, change.Apply); !errors.Is(err, store.ErrNoLock) {
		t.Errorf("Complete of the scan that lost the lock gave the error %v, want store.ErrNoLock", err)
	}
	if _, found := p.current(provider, "thing/a"); found {
		t.Errorf("the unit of the scan that lost the lock is stored")
	}

	p.complete(second, &run{unlocked: true, records: []store.Record{p.thing("thing/b", `{"Size":1}`)}})
	if _, found := p.current(provider, "thing/b"); !found {
		t.Errorf("the unit of the scan that took the lock over is not stored")
	}
}

// oneHeartbeatForAScan covers "Scan locks" in the design's section "Data model", "A
// lock whose heartbeat has stopped is taken over": a scan that takes one lock again
// has said that it runs, so none of its locks is taken over, also not one that it did
// not name again.
func oneHeartbeatForAScan(t *testing.T, p *played) {
	t.Helper()

	first, second := p.scan(), p.scan()
	p.lock(first, lockTime(), accountX(), accountY())
	again := lockTime().Add(4 * time.Minute)
	p.lock(first, again, accountX())

	p.wantLocked(second, lockTime().Add(store.StaleAfter+time.Second), []store.SubAccount{accountY()},
		store.LockedError{SubAccount: accountY(), ScanId: first, Heartbeat: again})
}

// heartbeatToTheSecond covers "Scan locks" under "What the store leaves open" in the
// design's section "Data model": a store keeps a heartbeat to the second, and still
// takes no lock over whose heartbeat is younger than store.StaleAfter.
func heartbeatToTheSecond(t *testing.T, p *played) {
	t.Helper()

	first, second := p.scan(), p.scan()
	heard := lockTime().Add(900 * time.Millisecond)
	p.lock(first, heard, accountX())

	young := heard.Add(store.StaleAfter - 400*time.Millisecond)
	p.wantLocked(second, young, []store.SubAccount{accountX()},
		store.LockedError{SubAccount: accountX(), ScanId: first, Heartbeat: lockTime()})
	p.lock(second, heard.Add(store.StaleAfter+time.Second), accountX())
}

// wantSuperseded asks for a scan lock, and must be told that a later scan has written
// the Sub Account.
func (p *played) wantSuperseded(scanId int64, now time.Time, subAccounts ...store.SubAccount) {
	p.t.Helper()

	if err := p.store.Lock(p.t.Context(), scanId, subAccounts, now); !errors.Is(err, store.ErrSuperseded) {
		p.t.Errorf("Lock gave the error %v, want store.ErrSuperseded", err)
	}
}

// lockTakenBack covers "Scan locks" under "What the store leaves open" in the
// design's section "Data model": a scan that lost its lock cannot take it back once
// the scan that took it over has written the Sub Account. So the older scan's unit,
// in flight all the while, is never stored over the newer scan's.
func lockTakenBack(t *testing.T, p *played) {
	t.Helper()

	slow, later := p.scan(), p.scan()
	p.lock(slow, lockTime(), accountX())
	staging := p.begin(slow, &run{unlocked: true})
	if err := staging.Stage(t.Context(), p.thing("thing/a", `{"Size":1}`)); err != nil {
		t.Fatalf("Stage gave the error %v", err)
	}

	stale := lockTime().Add(store.StaleAfter + time.Second)
	p.lock(later, stale, accountX())
	p.complete(later, &run{unlocked: true, records: []store.Record{p.thing("thing/a", `{"Size":2}`)}})
	if err := p.store.Unlock(t.Context(), later); err != nil {
		t.Fatalf("Unlock gave the error %v", err)
	}

	p.wantSuperseded(slow, stale.Add(time.Minute), accountX())
	end := store.End{Outcome: store.Complete, Ended: p.clock.next()}
	if err := staging.Complete(t.Context(), end, change.Apply); !errors.Is(err, store.ErrNoLock) {
		t.Errorf("Complete of the older scan gave the error %v, want store.ErrNoLock", err)
	}
	stored, found := p.current(provider, "thing/a")
	if !found || string(stored.Properties) != `{"Size":2}` {
		t.Errorf("the resource is stored as %s (found %t), want what the later scan sent", stored.Properties, found)
	}
}

// supersededSubAccount covers "Scan locks" under "What the store leaves open" in the
// design's section "Data model": a scan gets no lock of a Sub Account that a later
// scan has written, also where it never held that lock, and gets none of the other
// locks it asked for with it. A later scan that wrote nothing shuts nobody out, and
// neither does one that wrote another Sub Account, or that Sub Account ID under
// another service provider.
func supersededSubAccount(t *testing.T, p *played) {
	t.Helper()

	earlier, later, third := p.scan(), p.scan(), p.scan()
	other := store.SubAccount{ServiceProviderName: "Other", SubAccountId: accountX().SubAccountId}
	p.lock(later, lockTime(), accountX(), accountY())
	p.complete(later, &run{unlocked: true, records: []store.Record{p.thing("thing/a", `{"Size":1}`)}})
	// The later scan still holds the lock. The earlier one is told that it is
	// superseded, and not that the Sub Account is held: to wait would not help it.
	p.wantSuperseded(earlier, lockTime().Add(time.Minute), accountX())
	if err := p.store.Unlock(t.Context(), later); err != nil {
		t.Fatalf("Unlock gave the error %v", err)
	}

	p.wantSuperseded(earlier, lockTime().Add(time.Minute), accountZ(), accountX())
	p.lock(third, lockTime().Add(time.Minute), accountZ())
	p.lock(earlier, lockTime().Add(time.Minute), accountY(), other)
}

// lockTakenAgain covers "Scan locks" under "What the store leaves open" in the
// design's section "Data model": a scan that gave its locks up takes the lock of a
// Sub Account it has written again, and writes on. Only a later scan's unit shuts a
// scan out, never its own.
func lockTakenAgain(t *testing.T, p *played) {
	t.Helper()

	scanId := p.scan()
	p.complete(scanId, &run{region: "us-east-1", records: []store.Record{p.thing("thing/a", `{"Size":1}`)}})
	if err := p.store.Unlock(t.Context(), scanId); err != nil {
		t.Fatalf("Unlock gave the error %v", err)
	}

	p.lock(scanId, lockTime(), accountX())
	p.complete(scanId, &run{unlocked: true, region: "us-west-2", records: []store.Record{p.thing("thing/b", `{"Size":1}`)}})
	if _, found := p.current(provider, "thing/b"); !found {
		t.Error("the unit that the scan ended after it took its lock again stored nothing")
	}
}

// lockOfNoSubAccount covers "Scan locks" under "What the store leaves open" in the
// design's section "Data model": a Lock that names no Sub Account sets the scan's
// heartbeat on the locks the scan holds, and gives no error to a scan that holds none.
func lockOfNoSubAccount(t *testing.T, p *played) {
	t.Helper()

	first, second := p.scan(), p.scan()
	p.lock(first, lockTime(), accountX())
	heard := lockTime().Add(4 * time.Minute)
	p.lock(first, heard)
	p.wantLocked(second, lockTime().Add(store.StaleAfter+time.Minute), []store.SubAccount{accountX()},
		store.LockedError{SubAccount: accountX(), ScanId: first, Heartbeat: heard})

	p.lock(second, heard)
	if err := p.store.Heartbeat(t.Context(), second, heard); !errors.Is(err, store.ErrNoLock) {
		t.Errorf("Heartbeat after a Lock of no Sub Account gave the error %v, want store.ErrNoLock", err)
	}
}
