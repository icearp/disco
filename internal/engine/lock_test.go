package engine_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/icearp/disco/internal/engine"
	"github.com/icearp/disco/internal/redact"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// asks has a scan that begins now ask for the lock of a Sub Account, and returns the
// scan that holds it, or zero when the scan that asks got the lock. A unit may call
// it, so it does not end the test: where it cannot ask, the test fails and it
// returns -1.
func (s *staged) asks(subAccountId string, now time.Time) int64 {
	s.t.Helper()

	asking, err := s.store.BeginScan(s.t.Context(), store.NewScan{Started: now})
	if err != nil {
		s.t.Errorf("BeginScan gave the error %v", err)
		return -1
	}
	wanted := []store.SubAccount{{ServiceProviderName: provider, SubAccountId: subAccountId}}
	err = s.store.Lock(s.t.Context(), asking, wanted, now)
	var locked *store.LockedError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &locked):
		return locked.ScanId
	}
	s.t.Errorf("Lock gave the error %v", err)
	return -1
}

// asked is a store that notes the Sub Accounts whose locks it is asked for.
type asked struct {
	store.Store

	of *[]string
}

func (a asked) Lock(ctx context.Context, scanId int64, subAccounts []store.SubAccount, now time.Time) error {
	for _, subAccount := range subAccounts {
		*a.of = append(*a.of, subAccount.SubAccountId)
	}
	return a.Store.Lock(ctx, scanId, subAccounts, now)
}

// TestAScanHoldsTheLocksOfItsSubAccounts covers "Scan locks" under "Operations" in the
// design, "A scan takes a lock row for each Sub Account it will write": the scan asks
// for the lock of each Sub Account of its units once, holds them while the units run,
// and holds none when it has ended.
func TestAScanHoldsTheLocksOfItsSubAccounts(t *testing.T) {
	t.Parallel()

	const other = "444455556666"
	noon := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	s := stage(t, nil, entry("a.one", plugin.PerSubAccount))
	places := []engine.Place{{SubAccountId: account}, {SubAccountId: other}}
	catalog := []plugin.Collector{entry("a.one", plugin.PerSubAccount), entry("a.two", plugin.PerSubAccount)}
	units, err := engine.Plan(s.scanId, plugin.Descriptor{ServiceProviderName: provider, Collectors: catalog}, places, engine.Only{})
	if err != nil {
		t.Fatalf("Plan gave the error %v", err)
	}
	var during []int64
	s.course.parts = map[string][]part{"a.one": {{atStart: func() {
		during = append(during, s.asks(account, noon), s.asks(other, noon))
	}}}}
	var wanted []string
	runner := engine.Runner{Redactor: redact.None{}, From: s.course, Into: asked{s.store, &wanted}, Now: func() time.Time { return noon }}

	if _, err := runner.Run(t.Context(), units); err != nil {
		t.Fatalf("Run gave the error %v", err)
	}

	same(t, "the Sub Accounts whose locks the scan asked for", wanted, []string{account, other})

	if want := []int64{s.scanId, s.scanId, s.scanId, s.scanId}; !slices.Equal(during, want) {
		t.Errorf("while the units ran, the locks were held by the scans %d, want %d", during, want)
	}
	if after := []int64{s.asks(account, noon), s.asks(other, noon)}; !slices.Equal(after, []int64{0, 0}) {
		t.Errorf("after the scan, the locks were held by the scans %d, want them free", after)
	}
}

// TestAScanThatGetsNoLock covers "Scan locks" under "Data model" in the design: a scan
// gets no lock of a Sub Account that another scan holds, or that a later scan has
// written a unit of. Run then gives the store's error and runs nothing.
func TestAScanThatGetsNoLock(t *testing.T) {
	t.Parallel()

	t.Run("OfASubAccountThatAnotherScanHolds", func(t *testing.T) {
		t.Parallel()

		s := stage(t, nil, entry("a.one", plugin.PerRegion))
		holder, err := s.store.BeginScan(t.Context(), store.NewScan{Started: s.now()})
		if err != nil {
			t.Fatalf("BeginScan gave the error %v", err)
		}
		held := []store.SubAccount{{ServiceProviderName: provider, SubAccountId: account}}
		if err = s.store.Lock(t.Context(), holder, held, s.now()); err != nil {
			t.Fatalf("Lock gave the error %v", err)
		}

		results, err := s.run(t.Context(), 1)

		var locked *store.LockedError
		if !errors.As(err, &locked) || locked.ScanId != holder {
			t.Errorf("Run gave the error %v, want a *store.LockedError that names scan %d", err, holder)
		}
		same(t, "the results", ends(results), []string{"a.one r-1  0"})
		same(t, "the units that began", s.course.order(), nil)
	})

	t.Run("OfASubAccountThatALaterScanHasWritten", func(t *testing.T) {
		t.Parallel()

		s := stage(t, nil, entry("a.one", plugin.PerRegion))
		earlier := s.scanId
		s.nextScan()
		if _, err := s.run(t.Context(), 1); err != nil {
			t.Fatalf("Run of the later scan gave the error %v", err)
		}
		for at := range s.units {
			s.units[at].ScanId = earlier
		}
		s.course = &course{parts: map[string][]part{}}

		results, err := s.run(t.Context(), 1)

		if !errors.Is(err, store.ErrSuperseded) {
			t.Errorf("Run gave the error %v, want store.ErrSuperseded", err)
		}
		same(t, "the results", ends(results), []string{"a.one r-1  0"})
		same(t, "the units that began", s.course.order(), nil)
	})
}

// beats is a store whose heartbeats a test can have fail.
type beats struct {
	store.Store

	// fails gives the error of a heartbeat, by its number from one, or nil for a
	// heartbeat that goes to the store. It is called from one goroutine.
	fails func(number int) error
	sent  *int
}

func (b beats) Heartbeat(ctx context.Context, scanId int64, now time.Time) error {
	*b.sent++
	if err := b.fails(*b.sent); err != nil {
		return err
	}
	return b.Store.Heartbeat(ctx, scanId, now)
}

// TestTheHeartbeatOfAScan covers "Scan locks" under "Operations" in the design, "A
// scan takes a lock row for each Sub Account it will write and refreshes a heartbeat",
// and "What the engine leaves open" under "Unit outcomes": a heartbeat each minute, a
// busy database tried again at the next one, and any other failure the end of the scan.
// The clock of each case is fake.
//
// a.one is silent for twelve and a half minutes, which is longer than a lock stays
// fresh with no heartbeat. a.two runs after it, and another scan asks for the lock
// when a.two begins.
func TestTheHeartbeatOfAScan(t *testing.T) {
	t.Parallel()

	const silence = 12*time.Minute + 30*time.Second
	cases := []struct {
		name string

		// fails is as in beats, and gone has the scan give its locks up as it begins.
		fails func(number int) error
		gone  bool

		// want is the error of Run, took is how long the scan takes, and fresh says
		// that the scan still holds its lock when a.two begins. busy says that the
		// error of Run also holds that of a heartbeat that found the database busy.
		want  error
		took  time.Duration
		fresh bool
		busy  bool
	}{
		{"ThatArrives", func(int) error { return nil }, false, nil, silence, true, false},
		{
			// The heartbeats of the first eight minutes find the database busy.
			"ThatFindsTheDatabaseBusy", func(number int) error {
				if number <= 8 {
					return store.ErrBusy
				}
				return nil
			}, false, nil, silence, true, false,
		},
		{
			"ThatFails", func(number int) error {
				if number == 2 {
					return errDisk
				}
				return nil
			}, false, errDisk, 2 * time.Minute, false, false,
		},
		{
			// The heartbeat before the one that fails found the database busy.
			"ThatFailsAfterABusyOne", func(number int) error {
				return []error{nil, store.ErrBusy, errDisk}[number-1]
			}, false, errDisk, 3 * time.Minute, false, true,
		},
		{
			// A heartbeat arrived between the busy one and the one that fails.
			"ThatFailsAfterOneThatArrived", func(number int) error {
				return []error{store.ErrBusy, nil, errDisk}[number-1]
			}, false, errDisk, 3 * time.Minute, false, false,
		},
		{"OfAScanThatLostItsLocks", func(int) error { return nil }, true, store.ErrNoLock, time.Minute, false, false},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				s := stage(t, nil, entry("a.one", plugin.PerRegion), entry("a.two", plugin.PerRegion, "a.one"))
				const notAsked = -2
				holder := int64(notAsked)
				s.course.parts = map[string][]part{
					"a.one": {{records: 1, silence: silence, atStart: func() {
						if !one.gone {
							return
						}
						if err := s.store.Unlock(t.Context(), s.scanId); err != nil {
							t.Errorf("Unlock gave the error %v", err)
						}
					}}},
					"a.two": {{atStart: func() { holder = s.asks(account, time.Now()) }}},
				}
				runner := engine.Runner{Redactor: redact.None{}, From: s.course, Into: beats{s.store, one.fails, new(int)}, Now: time.Now}

				began := time.Now()
				_, err := runner.Run(t.Context(), s.units)

				if !errors.Is(err, one.want) || errors.Is(err, context.Canceled) {
					t.Errorf("Run gave the error %v, want %v and no cancellation", err, one.want)
				}
				if errors.Is(err, store.ErrBusy) != one.busy {
					t.Errorf("Run gave the error %v, want the error of a busy heartbeat in it: %t", err, one.busy)
				}
				if took := time.Since(began); took != one.took {
					t.Errorf("the scan took %s, want %s", took, one.took)
				}
				if one.fresh && holder != s.scanId {
					t.Errorf("when a.two began, scan %d held the lock, want scan %d", holder, s.scanId)
				}
				if !one.fresh && holder != notAsked {
					t.Errorf("a.two began, want the scan stopped before it")
				}
			})
		})
	}
}

// waiting is a store whose heartbeats do not come back before their context ends, as
// one that waits behind the end of a large unit.
type waiting struct{ store.Store }

func (waiting) Heartbeat(ctx context.Context, _ int64, _ time.Time) error {
	<-ctx.Done()
	return context.Cause(ctx)
}

// TestAHeartbeatThatTheEndOfAScanCutsShort covers "What the engine leaves open" under
// "Unit outcomes" in the design: a heartbeat that is under way when the scan ends is
// given up, and that is no error of the scan. The clock is fake.
func TestAHeartbeatThatTheEndOfAScanCutsShort(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := stage(t, nil, entry("a.one", plugin.PerRegion))
		s.course.parts = map[string][]part{"a.one": {{records: 1, silence: 90 * time.Second}}}
		runner := engine.Runner{Redactor: redact.None{}, From: s.course, Into: waiting{s.store}, Now: time.Now}

		results, err := runner.Run(t.Context(), s.units)
		if err != nil {
			t.Errorf("Run gave the error %v, want none", err)
		}
		same(t, "the results", ends(results), []string{"a.one r-1 Complete 1"})
	})
}

// failing is a store whose heartbeats do not come back before their context ends, and
// then fail for a reason of their own.
type failing struct{ store.Store }

func (failing) Heartbeat(ctx context.Context, _ int64, _ time.Time) error {
	<-ctx.Done()
	return errDisk
}

// TestAHeartbeatThatFailsAndAnInterrupt covers the row "Exit codes" of the design's
// decisions, "What stopped the scan first decides", for a heartbeat that fails and a
// caller that interrupts. The clock of each case is fake.
func TestAHeartbeatThatFailsAndAnInterrupt(t *testing.T) {
	t.Parallel()

	t.Run("TheHeartbeatFirst", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			s := stage(t, nil, entry("a.one", plugin.PerRegion))
			// The unit is held until the failed heartbeat stops the scan, and the
			// caller interrupts while the unit winds down.
			s.course.gate = make(chan struct{})
			s.course.parts = map[string][]part{"a.one": {{then: interrupt}}}
			fails := func(int) error { return errDisk }
			runner := engine.Runner{Redactor: redact.None{}, From: s.course, Into: beats{s.store, fails, new(int)}, Now: time.Now}

			_, err := runner.Run(ctx, s.units)

			if !errors.Is(err, errDisk) || errors.Is(err, context.Canceled) {
				t.Errorf("Run gave the error %v, want that of the heartbeat and no cancellation", err)
			}
		})
	})

	t.Run("TheInterruptFirst", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			s := stage(t, nil, entry("a.one", plugin.PerRegion))
			// The heartbeat of the first minute is under way when the caller
			// interrupts, and fails after that.
			s.course.parts = map[string][]part{"a.one": {{silence: 5 * time.Minute}}}
			time.AfterFunc(90*time.Second, interrupt)
			runner := engine.Runner{Redactor: redact.None{}, From: s.course, Into: failing{s.store}, Now: time.Now}

			_, err := runner.Run(ctx, s.units)

			if !errors.Is(err, context.Canceled) || !errors.Is(err, errDisk) {
				t.Errorf("Run gave the error %v, want the cancellation, and the heartbeat's error behind it", err)
			}
		})
	})
}

// TestTheHeartbeatOfAScanThatWasCutShort covers "What the engine leaves open" under
// "Unit outcomes" in the design: the heartbeat goes on while the units of a scan that
// was cut short wind down, because they still write their ends. The clock is fake.
func TestTheHeartbeatOfAScanThatWasCutShort(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx, interrupt := context.WithCancel(t.Context())
		defer interrupt()
		s := stage(t, nil, entry("a.one", plugin.PerRegion))
		// The unit is held, the caller interrupts at once, and the unit takes seven
		// minutes to wind down, which is longer than a lock stays fresh.
		var holder int64
		s.course.gate = make(chan struct{})
		s.course.parts = map[string][]part{"a.one": {{atStart: interrupt, then: func() {
			<-time.After(7 * time.Minute)
			holder = s.asks(account, time.Now())
		}}}}
		runner := engine.Runner{Redactor: redact.None{}, From: s.course, Into: s.store, Now: time.Now}

		if _, err := runner.Run(ctx, s.units); !errors.Is(err, context.Canceled) {
			t.Errorf("Run gave the error %v, want context.Canceled", err)
		}
		if holder != s.scanId {
			t.Errorf("after seven minutes of winding down, scan %d held the lock, want scan %d", holder, s.scanId)
		}
	})
}

// stuck is a store that cannot give a scan's locks up.
type stuck struct{ store.Store }

func (stuck) Unlock(context.Context, int64) error { return errDisk }

// TestAScanGivesItsLocksUp covers "What the engine leaves open" under "Unit outcomes"
// in the design: a scan gives its locks up however it ends, and a failure to do so is
// in the error of Run.
func TestAScanGivesItsLocksUp(t *testing.T) {
	t.Parallel()

	noon := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	fixed := func() time.Time { return noon }

	t.Run("WhenItWasCutShort", func(t *testing.T) {
		t.Parallel()

		ctx, interrupt := context.WithCancel(t.Context())
		defer interrupt()
		s := stage(t, nil, entry("a.one", plugin.PerRegion))
		s.course.parts = map[string][]part{"a.one": {{atStart: interrupt}}}
		runner := engine.Runner{Redactor: redact.None{}, From: s.course, Into: s.store, Now: fixed}

		if _, err := runner.Run(ctx, s.units); !errors.Is(err, context.Canceled) {
			t.Errorf("Run gave the error %v, want context.Canceled", err)
		}
		if holder := s.asks(account, noon); holder != 0 {
			t.Errorf("after the scan, scan %d held the lock, want it free", holder)
		}
	})

	t.Run("WhenAUnitEndedInAFault", func(t *testing.T) {
		t.Parallel()

		s := stage(t, nil, entry("a.one", plugin.PerRegion))
		s.course.parts = map[string][]part{"a.one": {{breaks: true}}}
		runner := engine.Runner{Redactor: redact.None{}, From: s.course, Into: s.store, Now: fixed}

		if _, err := runner.Run(t.Context(), s.units); !errors.Is(err, engine.ErrBrokenStream) {
			t.Errorf("Run gave the error %v, want engine.ErrBrokenStream", err)
		}
		if holder := s.asks(account, noon); holder != 0 {
			t.Errorf("after the scan, scan %d held the lock, want it free", holder)
		}
	})

	t.Run("AndSaysSoWhenItCannot", func(t *testing.T) {
		t.Parallel()

		s := stage(t, nil, entry("a.one", plugin.PerRegion))
		runner := engine.Runner{Redactor: redact.None{}, From: s.course, Into: stuck{s.store}, Now: fixed}

		results, err := runner.Run(t.Context(), s.units)

		if !errors.Is(err, errDisk) {
			t.Errorf("Run gave the error %v, want the error of Unlock", err)
		}
		same(t, "the results", ends(results), []string{"a.one r-1 Complete 1"})
	})
}

// TestAScanOfNoUnit covers "What the engine leaves open" under "Unit outcomes" in the
// design: a scan of no unit takes no lock and is no error. The runner of this test has
// no store to ask.
func TestAScanOfNoUnit(t *testing.T) {
	t.Parallel()

	results, err := engine.Runner{}.Run(t.Context(), nil)

	if err != nil || len(results) != 0 {
		t.Errorf("Run gave %d results and the error %v, want none of either", len(results), err)
	}
}
