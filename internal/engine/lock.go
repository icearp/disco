package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/icearp/disco/internal/store"
)

// heartbeatEvery is how often a scan sets the heartbeat of its scan locks. It is a
// fifth of [store.StaleAfter]: after three heartbeats in a row that did not arrive,
// the fourth still comes about a minute before the lock is stale.
const heartbeatEvery = store.StaleAfter / 5

// held is the scan locks of a scan that runs, and the goroutine that keeps their
// heartbeat.
type held struct {
	runner Runner
	scanId int64

	// stop stops the scan. quiet ends the heartbeat, and beats waits for its
	// goroutine.
	stop  context.CancelFunc
	quiet context.CancelFunc
	beats sync.WaitGroup

	// lost is the fault that ended the heartbeat, and first says that the scan's
	// context had not ended when that fault stopped the scan. The goroutine of the
	// heartbeat writes them, and they are read when release has waited for it.
	lost  error
	first bool
}

// SubAccounts returns the Sub Account of each unit, each once. A scan of the units
// takes their scan locks.
func SubAccounts(units []Unit) []store.SubAccount {
	var subAccounts []store.SubAccount
	listed := make(map[store.SubAccount]bool)
	for _, unit := range units {
		subAccount := store.SubAccount{ServiceProviderName: unit.ServiceProviderName, SubAccountId: unit.SubAccountId}
		if !listed[subAccount] {
			listed[subAccount] = true
			subAccounts = append(subAccounts, subAccount)
		}
	}
	return subAccounts
}

// hold takes the scan lock of each unit's Sub Account, all of them or none, and
// starts the heartbeat. The context it returns is for the scan: it ends when ctx
// does, and when the heartbeat fails. The heartbeat goes on until the locks are
// released, also when ctx has ended, because the units that are cancelled then still
// write their ends. The caller releases what it gets.
func (r Runner) hold(ctx context.Context, units []Unit) (context.Context, *held, error) {
	scanId := units[0].ScanId
	if err := r.Into.Lock(ctx, scanId, SubAccounts(units), r.Now()); err != nil {
		return nil, nil, fmt.Errorf("before the scan's units ran: %w", err)
	}

	flight, stop := context.WithCancel(ctx)
	beating, quiet := context.WithCancel(context.WithoutCancel(ctx))
	h := &held{runner: r, scanId: scanId, stop: stop, quiet: quiet}
	h.beats.Go(func() {
		h.lost = h.beat(beating)
		if h.lost != nil {
			h.first = flight.Err() == nil
			stop()
		}
	})
	return flight, h, nil
}

// beat sets the heartbeat of the scan's locks every heartbeatEvery, until ctx ends,
// and returns the failure that ended it before that. A scan whose locks another scan
// took over ends that way, with [store.ErrNoLock].
//
// A heartbeat that finds the database busy is left out: the next one is its second
// try. The engine has no log, so beat keeps the error of the last such heartbeat until
// one arrives, and returns it with the failure.
func (h *held) beat(ctx context.Context) error {
	ticker := time.NewTicker(heartbeatEvery)
	defer ticker.Stop()
	var busy error
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		err := h.runner.Into.Heartbeat(ctx, h.scanId, h.runner.Now())
		switch {
		case err == nil:
			busy = nil
		case errors.Is(err, store.ErrBusy):
			busy = err
		case givenUp(ctx, err) == nil:
			return fmt.Errorf("while the scan ran: %w", errors.Join(err, busy))
		}
	}
}

// release ends the heartbeat and gives the scan's locks up, also when ctx has ended.
// It returns the fault that ended the heartbeat, and the error of giving the locks up.
func (h *held) release(ctx context.Context) error {
	h.quiet()
	h.beats.Wait()
	h.stop()
	err := h.runner.Into.Unlock(context.WithoutCancel(ctx), h.scanId)
	if err != nil {
		err = fmt.Errorf("at the end of the scan: %w", err)
	}
	return errors.Join(h.lost, err)
}
