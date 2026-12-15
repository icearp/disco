package change_test

import (
	"testing"

	"github.com/icearp/disco/internal/change/changetest"
)

// TestGoldenScenarios plays the golden scenarios of the change rules against this
// package alone, with an inventory in memory and no store.
func TestGoldenScenarios(t *testing.T) {
	t.Parallel()

	changetest.Run(t, func(*testing.T) changetest.Ledger { return changetest.NewMemory() })
}
