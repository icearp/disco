package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/icearp/disco/internal/store"
)

// scanTests returns the tests of the scan rows.
func scanTests() map[string]func(*testing.T, *played) {
	return map[string]func(*testing.T, *played){
		"AScanRow":                 scanRow,
		"AScanTheStoreDoesNotHold": noSuchScan,
		"AScanThatEnds":            scanThatEnds,
		"AHeartbeatInTheScanRow":   heartbeatInTheScanRow,
		"AScanThatDied":            scanThatDied,
		"AScanThatIsResumed":       scanThatIsResumed,
		"ADeadScanThatStillRuns":   deadScanThatStillRuns,
	}
}

// began is the scan that the scan-row tests begin: one with every fact a row holds.
func began(started time.Time) store.NewScan {
	return store.NewScan{
		ServiceProviderName: provider, PrincipalId: "role/audit", PluginVersion: "1.2.3",
		PluginSHA256: "4f1c9a0e7d2b6c8a3e5f9b1d0c7a2e4f6b8d1c3a5e7f9b0d2c4a6e8f1b3d5c7a",
		Options:      `{"Regions":["r-1"]}`, Started: started,
	}
}

// begun begins a scan, and must get its ScanId.
func (p *played) begun(scan store.NewScan) int64 {
	p.t.Helper()

	scan.Started = scan.Started.In(elsewhere())
	scanId, err := p.store.BeginScan(p.t.Context(), scan)
	if err != nil {
		p.t.Fatalf("BeginScan gave the error %v", err)
	}
	return scanId
}

// withoutTimes returns a scan's row with its times left out, which compare by Equal.
func withoutTimes(scan store.Scan) store.Scan {
	scan.Started, scan.Heartbeat, scan.Ended = time.Time{}, time.Time{}, time.Time{}
	return scan
}

// wantRow reads a scan's row, and must find it as wanted.
func (p *played) wantRow(want store.Scan) {
	p.t.Helper()

	got, found, err := p.store.ReadScan(p.t.Context(), want.ScanId)
	if err != nil || !found {
		p.t.Fatalf("ReadScan of scan %d found a row: %t, with the error %v", want.ScanId, found, err)
	}
	facts := withoutTimes(got) == withoutTimes(want)
	// A time comes back in UTC, whatever zone it was given in.
	times := got.Started.Equal(want.Started) && got.Heartbeat.Equal(want.Heartbeat) && got.Ended.Equal(want.Ended) &&
		got.Started.Location() == time.UTC && got.Heartbeat.Location() == time.UTC && got.Ended.Location() == time.UTC
	if !facts || !times {
		p.t.Errorf("the row of scan %d is\n%+v, want\n%+v", want.ScanId, got, want)
	}
}

// scanRow covers the row `Scan` of the table under "Tables" in the design's section
// "Data model", and "A scan row holds a state and a heartbeat" under "Operations": a
// scan's row holds what the scan began with, the scan runs, and its first heartbeat
// is its start. Times are kept to the second.
func scanRow(t *testing.T, p *played) {
	t.Helper()

	scanId := p.begun(began(lockTime().Add(900 * time.Millisecond)))

	p.wantRow(store.Scan{NewScan: began(lockTime()), ScanId: scanId, State: store.ScanRunning, Heartbeat: lockTime()})
}

// noSuchScan covers "What the store leaves open" in the design's section "Data model":
// a scan that the store does not hold has no row to read, to resume or to end.
func noSuchScan(t *testing.T, p *played) {
	t.Helper()

	const absent = 99
	if _, found, err := p.store.ReadScan(t.Context(), absent); found || err != nil {
		t.Errorf("ReadScan found a row: %t, with the error %v, want none of either", found, err)
	}
	if _, err := p.store.ResumeScan(t.Context(), absent, lockTime()); !errors.Is(err, store.ErrNoScan) {
		t.Errorf("ResumeScan gave the error %v, want store.ErrNoScan", err)
	}
	if err := p.store.EndScan(t.Context(), absent, store.ScanEnded, lockTime()); !errors.Is(err, store.ErrNoScan) {
		t.Errorf("EndScan gave the error %v, want store.ErrNoScan", err)
	}
}

// scanThatEnds covers "A scan row holds a state and a heartbeat" under "Operations" in
// the design: a scan ends as ended or as interrupted, at the time given, and keeps its
// last heartbeat. A scan that ended is not taken for dead later, and can be ended
// again, in another way. A scan cannot end as a scan that runs, or in a state the store
// does not know.
func scanThatEnds(t *testing.T, p *played) {
	t.Helper()

	end := lockTime().Add(7 * time.Minute)
	var ended []store.Scan
	for _, state := range []store.ScanState{store.ScanEnded, store.ScanInterrupted} {
		scanId := p.begun(began(lockTime()))
		if err := p.store.EndScan(t.Context(), scanId, state, end.In(elsewhere())); err != nil {
			t.Fatalf("EndScan gave the error %v", err)
		}
		ended = append(ended, store.Scan{NewScan: began(lockTime()), ScanId: scanId, State: state, Heartbeat: lockTime(), Ended: end})
		p.wantRow(ended[len(ended)-1])
	}
	p.begun(began(end.Add(time.Hour)))
	for _, row := range ended {
		p.wantRow(row)
	}
	again := ended[0]
	again.State, again.Ended = store.ScanInterrupted, end.Add(time.Minute)
	if err := p.store.EndScan(t.Context(), again.ScanId, again.State, again.Ended); err != nil {
		t.Fatalf("EndScan of a scan that had ended gave the error %v", err)
	}
	p.wantRow(again)

	scanId := p.begun(began(lockTime()))
	for _, state := range []store.ScanState{store.ScanRunning, "Done"} {
		if err := p.store.EndScan(t.Context(), scanId, state, end); !errors.Is(err, store.ErrScanState) {
			t.Errorf("EndScan as %q gave the error %v, want store.ErrScanState", state, err)
		}
		p.wantRow(store.Scan{NewScan: began(lockTime()), ScanId: scanId, State: store.ScanRunning, Heartbeat: lockTime()})
	}
}

// heartbeatInTheScanRow covers "A scan row holds a state and a heartbeat" under
// "Operations" in the design: a scan's row is heard of when the scan takes a lock and
// when it sends a heartbeat, and not by a heartbeat that finds no lock. Another scan's
// row is left alone.
func heartbeatInTheScanRow(t *testing.T, p *played) {
	t.Helper()

	scanId, other := p.begun(began(lockTime())), p.begun(began(lockTime()))
	locked := lockTime().Add(time.Minute)
	p.lock(scanId, locked, accountX())
	p.wantRow(store.Scan{NewScan: began(lockTime()), ScanId: scanId, State: store.ScanRunning, Heartbeat: locked})

	heard := locked.Add(time.Minute)
	if err := p.store.Heartbeat(t.Context(), scanId, heard.In(elsewhere())); err != nil {
		t.Fatalf("Heartbeat gave the error %v", err)
	}
	p.wantRow(store.Scan{NewScan: began(lockTime()), ScanId: scanId, State: store.ScanRunning, Heartbeat: heard})

	if err := p.store.Unlock(t.Context(), scanId); err != nil {
		t.Fatalf("Unlock gave the error %v", err)
	}
	if err := p.store.Heartbeat(t.Context(), scanId, heard.Add(time.Minute)); !errors.Is(err, store.ErrNoLock) {
		t.Fatalf("Heartbeat gave the error %v, want store.ErrNoLock", err)
	}
	p.wantRow(store.Scan{NewScan: began(lockTime()), ScanId: scanId, State: store.ScanRunning, Heartbeat: heard})
	p.wantRow(store.Scan{NewScan: began(lockTime()), ScanId: other, State: store.ScanRunning, Heartbeat: lockTime()})
}

// scanThatDied covers "Scan resume" under "Operations" in the design, "the next
// command marks a scan whose process died as interrupted": a scan that says it runs
// and whose heartbeat is older than store.StaleAfter is marked when the next scan
// begins or is resumed, and ended when it was last heard of. A heartbeat is stale as
// a scan lock's is, to the second. A scan that is resumed has one heartbeat again: the
// lock it still holds is heard of with its row.
func scanThatDied(t *testing.T, p *played) {
	t.Helper()

	// The first scan's heartbeat is kept as lockTime.
	first := p.begun(began(lockTime().Add(900 * time.Millisecond)))
	p.lock(first, lockTime().Add(900*time.Millisecond), accountX())
	running := store.Scan{NewScan: began(lockTime()), ScanId: first, State: store.ScanRunning, Heartbeat: lockTime()}

	notYet := lockTime().Add(store.StaleAfter)
	second := p.begun(began(notYet.Add(950 * time.Millisecond)))
	p.wantRow(running)

	stale := lockTime().Add(store.StaleAfter + time.Second)
	third := p.begun(began(stale))
	dead := running
	dead.State, dead.Ended = store.ScanInterrupted, lockTime()
	p.wantRow(dead)
	p.wantRow(store.Scan{NewScan: began(notYet), ScanId: second, State: store.ScanRunning, Heartbeat: notYet})

	// The second and the third scan are dead by now, and the first is resumed.
	later := stale.Add(store.StaleAfter + time.Second)
	if _, err := p.store.ResumeScan(t.Context(), first, later.In(elsewhere())); err != nil {
		t.Fatalf("ResumeScan gave the error %v", err)
	}
	p.wantRow(store.Scan{NewScan: began(lockTime()), ScanId: first, State: store.ScanRunning, Heartbeat: later})
	p.wantRow(store.Scan{NewScan: began(notYet), ScanId: second, State: store.ScanInterrupted, Heartbeat: notYet, Ended: notYet})
	p.wantRow(store.Scan{NewScan: began(stale), ScanId: third, State: store.ScanInterrupted, Heartbeat: stale, Ended: stale})
	p.wantLocked(third, later.Add(time.Second), []store.SubAccount{accountX()},
		store.LockedError{SubAccount: accountX(), ScanId: first, Heartbeat: later})
}

// scanThatIsResumed covers "Scan resume" under "Operations" in the design, and "Scan
// locks" under "What the store leaves open" in its section "Data model": a scan that
// ended or was interrupted runs again when it is resumed, and has no end. A scan that
// runs is not resumed, unless it died.
func scanThatIsResumed(t *testing.T, p *played) {
	t.Helper()

	scanId := p.begun(began(lockTime()))
	running := store.Scan{NewScan: began(lockTime()), ScanId: scanId, State: store.ScanRunning, Heartbeat: lockTime()}
	if _, err := p.store.ResumeScan(t.Context(), scanId, lockTime().Add(store.StaleAfter)); !errors.Is(err, store.ErrScanRuns) {
		t.Errorf("ResumeScan of a scan that runs gave the error %v, want store.ErrScanRuns", err)
	}
	p.wantRow(running)

	for at, state := range []store.ScanState{store.ScanEnded, store.ScanInterrupted} {
		ended := lockTime().Add(time.Duration(2*at+1) * time.Minute)
		if err := p.store.EndScan(t.Context(), scanId, state, ended); err != nil {
			t.Fatalf("EndScan gave the error %v", err)
		}
		resumed := ended.Add(time.Minute)
		before, err := p.store.ResumeScan(t.Context(), scanId, resumed)
		if err != nil {
			t.Fatalf("ResumeScan of a scan that is %s gave the error %v", state, err)
		}
		want := running
		want.State, want.Ended = state, ended
		if withoutTimes(before) != withoutTimes(want) || !before.Ended.Equal(ended) {
			t.Errorf("ResumeScan gave the row before as\n%+v, want\n%+v", before, want)
		}
		running.Heartbeat = resumed
		p.wantRow(running)
	}

	died := running.Heartbeat.Add(store.StaleAfter + time.Second)
	before, err := p.store.ResumeScan(t.Context(), scanId, died)
	if err != nil {
		t.Fatalf("ResumeScan of a scan that died gave the error %v", err)
	}
	// The scan is marked as interrupted first, as ended at its last heartbeat.
	want := running
	want.State, want.Ended = store.ScanInterrupted, running.Heartbeat
	if withoutTimes(before) != withoutTimes(want) || !before.Ended.Equal(want.Ended) {
		t.Errorf("ResumeScan gave the row before as\n%+v, want\n%+v", before, want)
	}
	running.Heartbeat = died
	p.wantRow(running)
}

// deadScanThatStillRuns covers "The scan row" under "What the store leaves open" in the
// design's section "Data model": a scan that was taken for dead, was only slow and
// still holds a lock runs again as soon as it is heard of, by a heartbeat or by taking
// a lock, and is then not resumed by another process.
func deadScanThatStillRuns(t *testing.T, p *played) {
	t.Helper()

	for name, heardOf := range map[string]func(scanId int64, now time.Time) error{
		"a heartbeat": func(scanId int64, now time.Time) error { return p.store.Heartbeat(t.Context(), scanId, now) },
		"a lock": func(scanId int64, now time.Time) error {
			return p.store.Lock(t.Context(), scanId, []store.SubAccount{accountY()}, now)
		},
	} {
		slow := p.begun(began(lockTime()))
		p.lock(slow, lockTime(), accountX())
		taken := lockTime().Add(store.StaleAfter + time.Minute)
		p.begun(began(taken))
		p.wantRow(store.Scan{
			NewScan: began(lockTime()), ScanId: slow, State: store.ScanInterrupted, Heartbeat: lockTime(), Ended: lockTime(),
		})

		woke := taken.Add(10 * time.Second)
		if err := heardOf(slow, woke); err != nil {
			t.Fatalf("after %s: the error %v", name, err)
		}
		p.wantRow(store.Scan{NewScan: began(lockTime()), ScanId: slow, State: store.ScanRunning, Heartbeat: woke})
		if _, err := p.store.ResumeScan(t.Context(), slow, woke.Add(10*time.Second)); !errors.Is(err, store.ErrScanRuns) {
			t.Errorf("after %s, ResumeScan gave the error %v, want store.ErrScanRuns", name, err)
		}
		if err := p.store.Unlock(t.Context(), slow); err != nil {
			t.Fatalf("Unlock gave the error %v", err)
		}
	}
}
