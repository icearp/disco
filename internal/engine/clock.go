package engine

import (
	"errors"
	"sync"
	"time"
)

// ErrUnitTimedOut is what ended a unit that the engine cancelled because its provider
// kept the engine waiting for longer than the unit's time-out.
var ErrUnitTimedOut = errors.New("the unit timed out")

// readClock counts the time that a unit's read loop waits for a record, over the whole
// unit, and calls expire when that time reaches the limit. It stands while the loop
// works on a record. A nil readClock is a unit with no time-out. Its methods are for
// the one goroutine of the read loop.
type readClock struct {
	// left is what remains of the limit when the present wait began.
	left time.Duration

	// since is when the present wait began.
	since time.Time

	timer *time.Timer

	// quit ends the goroutine that waits for the timer, and watch waits for it.
	quit  chan struct{}
	watch sync.WaitGroup
}

// startClock returns a clock that runs, or nil for a limit of zero or less. The caller
// stops the clock it gets.
func startClock(limit time.Duration, expire func()) *readClock {
	if limit <= 0 {
		return nil
	}
	c := &readClock{left: limit, since: time.Now(), timer: time.NewTimer(limit), quit: make(chan struct{})}
	c.watch.Go(func() {
		select {
		case <-c.timer.C:
			expire()
		case <-c.quit:
		}
	})
	return c
}

// stand halts the clock: the loop has a record to work on, or the stream has ended.
func (c *readClock) stand() {
	if c == nil {
		return
	}
	if c.timer.Stop() {
		c.left -= time.Since(c.since)
	}
}

// run starts the clock again: the loop is ready to read the next record.
func (c *readClock) run() {
	if c == nil {
		return
	}
	c.since = time.Now()
	c.timer.Reset(c.left)
}

// stop ends the clock for good and waits for its goroutine.
func (c *readClock) stop() {
	if c == nil {
		return
	}
	c.timer.Stop()
	close(c.quit)
	c.watch.Wait()
}
