package engine

import (
	"errors"
	"sync"
	"time"
)

// ErrUnitTimedOut is what ended a unit that the engine cancelled because its provider
// kept the engine waiting for longer than the unit's time-out.
var ErrUnitTimedOut = errors.New("the unit timed out")

// clocks is the set of the read clocks of the units that run at once: those of one
// scan, or the one of a unit that runs alone.
//
// A unit's clock runs only while the core is ready to read. The units of one session
// may share a pipe, on which the lines of one unit wait while the core stages a record
// of another. So the core is ready to read only while it stages no record of any unit,
// and every clock of the set stands while one of the units stages.
type clocks struct {
	mu sync.Mutex

	// staging counts the units that stage a record.
	staging int

	// live holds the clocks that are not stopped. They all run while staging is zero,
	// and none of them runs otherwise.
	live map[*readClock]struct{}
}

func newClocks() *clocks {
	return &clocks{live: make(map[*readClock]struct{})}
}

// readClock counts the time that a unit's read loop waits for its next record while the core
// is ready to read, and calls expire when that time reaches the limit. It counts from the
// start again with each record. A nil readClock is a unit with no time-out.
//
// start, stand, run and stop are for the goroutine of the unit's read loop. They halt
// and restart the timers of the other clocks of the set too, so the set's mutex guards
// every field but quit and watch, which only start and stop use.
type readClock struct {
	set *clocks

	// stages says that the unit stages a record, and so is counted in the set's
	// staging.
	stages bool

	// runs says that the timer runs.
	runs bool

	// limit is how long the unit may wait for one record. left is what remained of it when
	// the timer last began to run, and since is when that was.
	limit time.Duration
	left  time.Duration
	since time.Time
	timer *time.Timer

	// quit ends the goroutine that waits for the timer, and watch waits for it.
	quit  chan struct{}
	watch sync.WaitGroup
}

// start returns the clock of a unit that waits for its first record, or nil for a
// limit of zero or less. The caller stops the clock it gets.
func (s *clocks) start(limit time.Duration, expire func()) *readClock {
	if limit <= 0 {
		return nil
	}
	c := &readClock{set: s, limit: limit, left: limit, timer: time.NewTimer(limit), quit: make(chan struct{})}
	c.timer.Stop()
	c.watch.Go(func() {
		select {
		case <-c.timer.C:
			expire()
		case <-c.quit:
		}
	})

	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[c] = struct{}{}
	if s.staging == 0 {
		c.resume()
	}
	return c
}

// stand says that the unit has a record to work on, or that its stream has ended. Its wait
// is over, so the next one has the whole limit. Until the unit's next call, no clock of the
// set runs.
func (c *readClock) stand() {
	if c == nil {
		return
	}
	c.set.mu.Lock()
	defer c.set.mu.Unlock()

	c.stages = true
	c.set.staging++
	for clock := range c.set.live {
		clock.pause()
	}
	c.left = c.limit
}

// run says that the unit is ready to read its next record.
func (c *readClock) run() {
	if c == nil {
		return
	}
	c.set.mu.Lock()
	defer c.set.mu.Unlock()

	c.leave()
}

// stop ends the clock for good and waits for its goroutine.
func (c *readClock) stop() {
	if c == nil {
		return
	}
	c.set.mu.Lock()
	delete(c.set.live, c)
	c.leave()
	c.set.mu.Unlock()

	close(c.quit)
	c.watch.Wait()
}

// leave ends the unit's work on a record, if it has one: when no unit of the set
// stages any more, the clocks of the set run again. The caller holds the set's mutex.
func (c *readClock) leave() {
	if !c.stages {
		return
	}
	c.stages = false
	c.set.staging--
	if c.set.staging == 0 {
		for clock := range c.set.live {
			clock.resume()
		}
	}
}

// pause halts the timer, if it runs. The caller holds the set's mutex.
func (c *readClock) pause() {
	if !c.runs {
		return
	}
	c.runs = false
	if c.timer.Stop() {
		c.left -= time.Since(c.since)
	}
}

// resume lets the timer run for what is left of the limit. The caller holds the set's
// mutex.
func (c *readClock) resume() {
	c.runs = true
	c.since = time.Now()
	c.timer.Reset(c.left)
}
