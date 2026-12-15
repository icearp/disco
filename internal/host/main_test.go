package host_test

import (
	"context"
	"fmt"
	"io"
	"iter"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/plugin"
)

// The test binary is also every program that the tests start. A test makes a link to
// it under one of these names, and the name says what the program does.
const (
	// rolePlugin serves the fake provider as a plugin, with the faults below.
	rolePlugin = "disco-test-plugin"

	// roleMute exits at once and describes nothing.
	roleMute = "disco-test-mute"

	// roleSilent answers nothing until its stdin ends.
	roleSilent = "disco-test-silent"

	// roleBabble answers with a line that is no JSON, and does not exit when its stdin
	// closes.
	roleBabble = "disco-test-babble"

	// roleHelper is a process that a plugin starts. It holds the plugin's stdout and
	// stderr, and runs until the test hangs up on it.
	roleHelper = "disco-test-helper"
)

// The collectors with which a test asks the plugin for a fault.
const (
	// exitWatched connects to the test's socket, starts a helper and exits. The test
	// accepts the plugin's connection first and the helper's second.
	exitWatched = "test.exit.watched"

	// aboutProcess yields one resource that says what the plugin's process sees.
	aboutProcess = "test.process"

	// exitWithHelper starts a helper, yields one resource and ends the process.
	exitWithHelper = "test.exit"

	// startHelper starts a helper and yields the complete claim.
	startHelper = "test.helper"

	// stayWithHelper starts a helper, and keeps the process from exiting when its
	// stdin closes.
	stayWithHelper = "test.stay"

	// leaveGroup moves the process into the group of the test, and keeps it from
	// exiting when its stdin closes.
	leaveGroup = "test.leave"

	// talk writes more to stderr than the host reads at once and less than a pipe
	// holds, so the write ends also where nobody reads. It yields the complete claim.
	talk = "test.talk"

	// loud writes more to stderr than a pipe holds, and yields the complete claim.
	loud = "test.loud"
)

const (
	// socketOption is the session option that names the socket a helper connects to.
	socketOption = "helperSocket"

	// socketVariable hands that name to the helper.
	socketVariable = "DISCO_TEST_HELPER_SOCKET"

	// exitStatus is the status with which the plugin ends for exitWithHelper.
	exitStatus = 3

	// loudBytes is more than the 64 KiB that a pipe holds on Linux.
	loudBytes = 1 << 20

	// talkBytes is what talk writes: 48 KiB. io.Copy, with which the host reads,
	// takes 32 KiB at once, and a pipe on Linux holds 64 KiB.
	talkBytes = 48 << 10
)

func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case rolePlugin:
		os.Exit(servePlugin())
	case roleMute:
		os.Exit(0)
	case roleSilent:
		os.Exit(readToTheEnd(os.Stdin))
	case roleBabble:
		if _, err := os.Stdout.WriteString("this line is no JSON\n"); err != nil {
			os.Exit(1)
		}
		stay()
	case roleHelper:
		os.Exit(helpUntilHungUp())
	}
	// The test's plugins say whether they got this from the core's environment.
	if err := os.Setenv(inheritedVariable, inheritedValue); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// inheritedVariable is a variable of the tests' own environment.
const (
	inheritedVariable = "DISCO_TEST_INHERITED"
	inheritedValue    = "from-the-core"
)

// servePlugin is the plugin's main.
func servePlugin() int {
	fmt.Fprintln(os.Stderr, upLine)
	served := &faulty{Provider: fakeprovider.New()}
	if err := plugin.Serve(served); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if served.stays.Load() {
		stay()
	}
	return 0
}

// stay waits for a signal that nobody sends: the kill ends the process.
func stay() {
	never := make(chan os.Signal, 1)
	signal.Notify(never, syscall.SIGUSR1)
	<-never
}

// upLine is what the plugin writes to stderr when it starts.
const upLine = "the test plugin is up"

func readToTheEnd(from io.Reader) int {
	if _, err := io.Copy(io.Discard, from); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// helpUntilHungUp connects to the test's socket and runs until the test closes the
// connection. The test reads from the same connection that the helper is gone.
func helpUntilHungUp() int {
	var dialer net.Dialer
	test, err := dialer.DialContext(context.Background(), "unix", os.Getenv(socketVariable))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return readToTheEnd(test)
}

// faulty is the fake provider with the faults of a process added.
type faulty struct {
	plugin.Provider

	// stays says that the process is not to exit when its stdin closes.
	stays atomic.Bool
}

func (f *faulty) Open(ctx context.Context, opts map[string]string) (plugin.Session, error) {
	opened, err := f.Provider.Open(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &faultySession{Session: opened, of: f, socket: opts[socketOption]}, nil
}

type faultySession struct {
	plugin.Session

	of     *faulty
	socket string
}

func (s *faultySession) Collect(ctx context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	if !strings.HasPrefix(unit.CollectorId, "test.") {
		return s.Session.Collect(ctx, unit)
	}
	return func(yield func(plugin.Record, error) bool) {
		if err := s.fault(ctx, unit, yield); err != nil {
			yield(nil, err)
			return
		}
		yield(plugin.Complete{}, nil)
	}
}

// fault does what a test's collector asks for, before the complete claim.
func (s *faultySession) fault(ctx context.Context, unit plugin.Unit, yield func(plugin.Record, error) bool) error {
	switch unit.CollectorId {
	case aboutProcess:
		leads := syscall.Getpgrp() == os.Getpid()
		saw := fmt.Sprintf("%s leads=%t inherited=%s", os.Getenv(plugin.TransportVariable), leads, os.Getenv(inheritedVariable))
		yield(plugin.Resource{ResourceId: "process", ResourceName: saw}, nil)
	case exitWithHelper:
		if err := s.startHelper(ctx); err != nil {
			return err
		}
		yield(fakeprovider.Thing(unit, 0), nil)
		os.Exit(exitStatus) //nolint:revive // the fault is a process that ends in the middle of a request
	case exitWatched:
		// The test reads from this connection that the plugin's process has ended.
		var dialer net.Dialer
		if _, err := dialer.DialContext(ctx, "unix", s.socket); err != nil {
			return err
		}
		if err := s.startHelper(ctx); err != nil {
			return err
		}
		os.Exit(exitStatus) //nolint:revive // the fault is a process that ends in the middle of a request
	case startHelper:
		return s.startHelper(ctx)
	case stayWithHelper:
		s.of.stays.Store(true)
		return s.startHelper(ctx)
	case leaveGroup:
		s.of.stays.Store(true)
		ofTheTest, err := syscall.Getpgid(os.Getppid())
		if err != nil {
			return err
		}
		return syscall.Setpgid(0, ofTheTest)
	case talk:
		_, err := os.Stderr.Write(make([]byte, talkBytes))
		return err
	case loud:
		_, err := os.Stderr.Write(make([]byte, loudBytes))
		return err
	}
	return nil
}

// startHelper starts a helper with the plugin's own stdout and stderr, and does not
// wait for it. The helper outlives the request, so the end of the request's context
// must not end it.
func (s *faultySession) startHelper(ctx context.Context) error {
	beside := filepath.Join(filepath.Dir(os.Args[0]), roleHelper)
	helper := exec.CommandContext(context.WithoutCancel(ctx), beside) //nolint:gosec // the test's own binary, linked beside the plugin
	helper.Env = append(os.Environ(), socketVariable+"="+s.socket)
	helper.Stdout, helper.Stderr = os.Stdout, os.Stderr
	return helper.Start()
}
