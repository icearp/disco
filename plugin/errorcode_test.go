package plugin_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/icearp/disco/plugin"
)

// TestErrorCode checks each code against the comments of the error block in
// docs/architecture.md, under Provider contract: "Each travels as the code in its
// comment ... Anything else travels as Internal, and context.Canceled as Canceled."
func TestErrorCode(t *testing.T) {
	t.Parallel()

	cases := []struct {
		err  error
		want string
	}{
		{nil, ""},
		{plugin.ErrAccessDenied, "AccessDenied"},
		{plugin.ErrNotEnabled, "NotEnabled"},
		{plugin.ErrUnsupported, "Unsupported"},
		{plugin.ErrCredentialsExpired, "CredentialsExpired"},
		{plugin.ErrThrottled, "Throttled"},
		{plugin.ErrUnavailable, "Unavailable"},
		{plugin.ErrRecordTooLarge, "RecordTooLarge"},
		{context.Canceled, "Canceled"},
		{fmt.Errorf("describe instances: %w", plugin.ErrAccessDenied), "AccessDenied"},
		{fmt.Errorf("list: %w", context.Canceled), "Canceled"},
		{errors.New("made-up fault"), "Internal"},
		{context.DeadlineExceeded, "Internal"},
		{plugin.ErrDerivedIdPart, "Internal"},
	}

	for _, c := range cases {
		if got := plugin.ErrorCode(c.err); got != c.want {
			t.Errorf("ErrorCode(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}
