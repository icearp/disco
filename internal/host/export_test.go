package host

import (
	"context"
	"io"
	"time"
)

// StartWith is Start with a drain time and an exit wait of the test's choice.
func StartWith(ctx context.Context, executable string, stderr io.Writer, drain, exitWait time.Duration) (*Plugin, error) {
	return startWith(ctx, executable, stderr, drain, exitWait)
}
