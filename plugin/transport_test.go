package plugin_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/plugin"
)

// childVariable marks a run of this test binary as the plugin of the Serve tests, and
// names what that plugin does.
const childVariable = "DISCO_PLUGIN_TEST_CHILD"

const (
	// childServes is a plugin that serves and cannot open a session.
	childServes = "serves"

	// childClosesStdout is a plugin that closes its own stdout when asked to open a
	// session, so that Serve cannot close it at its end.
	childClosesStdout = "closes its stdout"
)

// TestMain runs the tests, or, in a child process that a Serve test started, a plugin.
func TestMain(m *testing.M) {
	mode := os.Getenv(childVariable)
	if mode == "" {
		os.Exit(m.Run())
	}
	if err := plugin.Serve(childProvider(mode)); err != nil {
		fmt.Fprintln(os.Stderr, "the child plugin:", err)
		os.Exit(1)
	}
}

// childProvider is the plugin a Serve test talks to. It cannot open a session.
func childProvider(mode string) plugin.Provider {
	return scripted{
		descriptor: plugin.Descriptor{Key: "child"},
		open: func(context.Context, map[string]string) (plugin.Session, error) {
			if mode == childClosesStdout {
				if err := os.Stdout.Close(); err != nil {
					return nil, fmt.Errorf("the child could not close its stdout: %w", err)
				}
			}
			return nil, fmt.Errorf("the child's own cause: %w", plugin.ErrCredentialsExpired)
		},
	}
}

// notSet stands for an environment in which the transport's variable is not set at all.
const notSet = "\x00not set"

// child starts this test binary as a plugin of one mode, with the transport the core
// would name, and returns its pipes and what it writes to stderr.
func child(t *testing.T, mode, transport string) (cmd *exec.Cmd, pipes end, stderr *bytes.Buffer) {
	t.Helper()

	cmd = exec.CommandContext(t.Context(), os.Args[0]) //nolint:gosec // the test binary itself
	cmd.Env = append(os.Environ(), childVariable+"="+mode)
	if transport != notSet {
		// The name is written out, as the core of another build writes it.
		cmd.Env = append(cmd.Env, "DISCO_TRANSPORT="+transport)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("make the child's stdin: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("make the child's stdout: %v", err)
	}
	stderr = &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the child: %v", err)
	}
	return cmd, end{Reader: stdout, Writer: stdin, closing: stdin.Close}, stderr
}

// TestServe covers plugin.Serve in a process of its own: it speaks JSON Lines on stdin
// and stdout when the core names that transport, when the variable is empty and when it
// is not set, it writes the cause of an error to stderr, and it exits when its stdin
// closes.
func TestServe(t *testing.T) {
	t.Parallel()

	if _, inherited := os.LookupEnv(plugin.TransportVariable); inherited {
		t.Fatalf("%s is set in the test's own environment, so no child can run without it", plugin.TransportVariable)
	}
	for name, transport := range map[string]string{"not set": notSet, "empty": "", "named": "jsonl"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cmd, pipes, stderr := child(t, childServes, transport)
			core, closer, err := jsonLines(t).Dial(pipes)
			if err != nil {
				t.Fatalf("dial the child: %v", err)
			}
			if key := core.Descriptor().Key; key != "child" {
				t.Errorf("the descriptor's key is %q, want the child's", key)
			}
			if _, err := core.Open(t.Context(), nil); !errors.Is(err, plugin.ErrCredentialsExpired) {
				t.Errorf("Open gave %v, want ErrCredentialsExpired", err)
			}

			if err := closer.Close(); err != nil {
				t.Errorf("hang up: %v", err)
			}
			if err := cmd.Wait(); err != nil {
				t.Errorf("the child ended with %v, want a clean exit after its stdin closed", err)
			}
			if !strings.Contains(stderr.String(), "the child's own cause") {
				t.Errorf("the child's stderr does not hold the cause of the failed open:\n%s", stderr)
			}
		})
	}
}

// TestServeRefusesATransportItLacks covers "A plugin asked for one it lacks exits with
// an error".
func TestServeRefusesATransportItLacks(t *testing.T) {
	t.Parallel()

	cmd, pipes, stderr := child(t, childServes, "carrier-pigeon")
	type output struct {
		written []byte
		err     error
	}
	read := make(chan output, 1)
	go func() {
		written, err := io.ReadAll(pipes)
		read <- output{written: written, err: err}
	}()
	var got output
	select {
	case got = <-read:
	case <-time.After(patience):
		t.Errorf("waited %s for the child to exit while its stdin was open", patience)
		// A child that serves after all exits when its stdin closes.
		if err := pipes.Close(); err != nil {
			t.Fatalf("close the child's stdin: %v", err)
		}
		got = <-read
	}
	written, err := got.written, got.err
	if err != nil {
		t.Fatalf("read the child's stdout: %v", err)
	}

	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Errorf("the child ended with %v, want exit code 1", err)
	}
	if len(written) != 0 {
		t.Errorf("the child wrote to stdout: %s", written)
	}
	if !strings.Contains(stderr.String(), "carrier-pigeon") {
		t.Errorf("the child's stderr does not name the transport it was asked for:\n%s", stderr)
	}
}

// TestServeEndsWithAnErrorAfterALineItCannotRead covers the error that Serve returns
// when the transport stops with one: the plugin's main exits with code 1.
func TestServeEndsWithAnErrorAfterALineItCannotRead(t *testing.T) {
	t.Parallel()

	cmd, pipes, stderr := child(t, childServes, "jsonl")
	if _, err := io.WriteString(pipes, "this is no request\n"); err != nil {
		t.Fatalf("write to the child's stdin: %v", err)
	}
	if err := pipes.Close(); err != nil {
		t.Fatalf("close the child's stdin: %v", err)
	}
	if _, err := io.ReadAll(pipes); err != nil {
		t.Fatalf("read the child's stdout: %v", err)
	}

	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Errorf("the child ended with %v, want exit code 1\n%s", err, stderr)
	}
}

// TestServeReportsAStdoutItCannotClose covers the end of Serve in a process of its own:
// an error of closing stdin and stdout is returned, and so reaches the exit code. No
// other error is in play: the child's stdin ends cleanly and it holds no session.
func TestServeReportsAStdoutItCannotClose(t *testing.T) {
	t.Parallel()

	cmd, pipes, stderr := child(t, childClosesStdout, "jsonl")
	if _, err := io.WriteString(pipes, `{"id":1,"op":"open"}`+"\n"); err != nil {
		t.Fatalf("write to the child's stdin: %v", err)
	}
	if err := pipes.Close(); err != nil {
		t.Fatalf("close the child's stdin: %v", err)
	}

	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Errorf("the child ended with %v, want exit code 1\n%s", err, stderr)
	}
}

// TestServeErrorIsErrUnknownTransport covers the error Serve returns for a transport
// the plugin lacks, in this process.
func TestServeErrorIsErrUnknownTransport(t *testing.T) {
	t.Setenv(plugin.TransportVariable, "carrier-pigeon")

	if err := plugin.Serve(childProvider(childServes)); !errors.Is(err, plugin.ErrUnknownTransport) {
		t.Errorf("Serve gave %v, want ErrUnknownTransport", err)
	}
}

// named is a transport that carries nothing, for the tests of the list of transports.
type named string

func (n named) Name() string { return string(n) }

func (named) Serve(plugin.Provider, io.ReadWriteCloser) error { return errors.ErrUnsupported }

func (named) Dial(io.ReadWriteCloser) (plugin.Provider, io.Closer, error) {
	return nil, nil, errors.ErrUnsupported
}

// TestLookup covers the transports a program has without registering any.
func TestLookup(t *testing.T) {
	t.Parallel()

	found, known := plugin.Lookup("jsonl")
	if !known || found.Name() != "jsonl" {
		t.Errorf("Lookup of jsonl gave %v and %t, want the JSON Lines transport", found, known)
	}
	if _, known := plugin.Lookup("never-registered"); known {
		t.Error("Lookup knows a transport that nobody registered")
	}
}

// TestRegister covers "Another transport registers when it is linked", and a second
// transport of a name that is taken.
func TestRegister(t *testing.T) {
	t.Parallel()

	// The list of transports lasts as long as the process, and a test may run more than
	// once in one.
	fresh := "test-" + rand.Text()
	plugin.Register(named(fresh))
	if found, known := plugin.Lookup(fresh); !known || found != plugin.Transport(named(fresh)) {
		t.Errorf("Lookup after Register gave %v and %t, want the registered transport", found, known)
	}

	for _, taken := range []string{fresh, "jsonl"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Register of a second transport named %s did not panic", taken)
				}
			}()
			plugin.Register(named(taken))
		}()
	}
}
