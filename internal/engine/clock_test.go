package engine_test

import (
	"testing"
	"time"

	"github.com/icearp/disco/internal/engine"
)

// TestAStoppedClockLeavesItsSet covers the unit time-out under "What the engine leaves
// open" in the design, "The clock of a unit that has ended is none of them any more":
// each record that a unit stages stops every live clock of the set and starts it
// again, so the clock of a unit that has ended must not stay among them. A scan of many
// units would otherwise do work for each record that grows with the units that have
// ended.
//
// Its limit: it reads the set through exports for tests, because no caller of the
// engine can see what a clock that stayed would cost.
func TestAStoppedClockLeavesItsSet(t *testing.T) {
	t.Parallel()

	set := engine.NewClocks()
	never := func() {}
	first, second := set.Start(time.Minute, never), set.Start(time.Minute, never)
	if live := set.Live(); live != 2 {
		t.Errorf("the set holds %d live clocks after two units began, want 2", live)
	}
	first.Stop()
	if live := set.Live(); live != 1 {
		t.Errorf("the set holds %d live clocks after one of two units ended, want 1", live)
	}
	second.Stop()
	if live := set.Live(); live != 0 {
		t.Errorf("the set holds %d live clocks after both units ended, want 0", live)
	}
}
