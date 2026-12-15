package plugin_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/icearp/disco/plugin"
	"github.com/icearp/disco/plugin/transporttest"
)

// TestInProcessTransport runs the conformance suite of docs/architecture.md, under
// Testing, against the in-process transport.
func TestInProcessTransport(t *testing.T) {
	t.Parallel()

	transporttest.Run(t, func(_ *testing.T, served plugin.Provider) (plugin.Provider, func() error) {
		core, closer := plugin.InProcess(served)
		return core, closer.Close
	})
}

// failing is a provider that cannot open a session.
type failing struct{ err error }

func (failing) Descriptor() plugin.Descriptor { return plugin.Descriptor{} }

func (f failing) Open(context.Context, map[string]string) (plugin.Session, error) {
	return nil, f.err
}

// TestInProcessErrorsKeepTheProvidersText covers the one thing an error keeps of the
// provider's when it crosses the in-process transport: its text.
func TestInProcessErrorsKeepTheProvidersText(t *testing.T) {
	t.Parallel()

	cause := fmt.Errorf("sign in as audit: %w", plugin.ErrCredentialsExpired)
	core, closer := plugin.InProcess(failing{err: cause})
	t.Cleanup(func() {
		if err := closer.Close(); err != nil {
			t.Errorf("hang up: %v", err)
		}
	})

	_, err := core.Open(t.Context(), nil)
	if !errors.Is(err, plugin.ErrCredentialsExpired) {
		t.Fatalf("Open gave %v, want ErrCredentialsExpired", err)
	}
	if err.Error() != cause.Error() {
		t.Errorf("the error reads %q, want the provider's text %q", err.Error(), cause.Error())
	}
}
