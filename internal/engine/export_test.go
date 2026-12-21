package engine

import "time"

// Clocks is the set of the read clocks of the units that run at once.
type Clocks = clocks

// ReadClock is the read clock of one unit.
type ReadClock = readClock

// NewClocks returns a set with no clock in it.
func NewClocks() *Clocks { return newClocks() }

// Start returns the clock of a unit that waits for its first record, and puts it
// into the set.
func (s *clocks) Start(limit time.Duration, expire func()) *ReadClock { return s.start(limit, expire) }

// Stop ends the clock for good and waits for its goroutine.
func (c *readClock) Stop() { c.stop() }

// Live returns how many clocks the set holds as live.
func (s *clocks) Live() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.live)
}
