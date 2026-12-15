package host_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/internal/host"
	"github.com/icearp/disco/plugin"
)

// patience is how long a test waits for something that must happen, before it fails
// and says what did not happen.
const patience = 30 * time.Second

// program returns the path of the test binary under the name of a role, in a folder
// that also holds it as the helper.
func program(t *testing.T, role string) string {
	t.Helper()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	folder := t.TempDir()
	for _, name := range []string{role, roleHelper} {
		if err := os.Symlink(self, filepath.Join(folder, name)); err != nil {
			t.Fatalf("link the test binary as %s: %v", name, err)
		}
	}
	return filepath.Join(folder, role)
}

// started starts the test plugin with a drain time and an exit wait, and ends it when
// the test ends.
func started(t *testing.T, stderr io.Writer, drain, exitWait time.Duration) *host.Plugin {
	t.Helper()

	running, err := host.StartWith(t.Context(), program(t, rolePlugin), stderr, drain, exitWait)
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}
	// The test's context has ended by then, so Close kills what is left.
	t.Cleanup(func() {
		_ = running.Close(t.Context()) //nolint:errcheck // the test is over, and a test that wants the error has read it
	})
	return running
}

// opened opens a session of the plugin with the options a test gives.
func opened(t *testing.T, running *host.Plugin, opts map[string]string) plugin.Session {
	t.Helper()

	session, err := running.Provider().Open(t.Context(), opts)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	return session
}

// stream is what one unit gave.
type stream struct {
	resources []plugin.Resource
	complete  bool
	err       error
}

// collect reads one unit of a collector to its end.
func collect(ctx context.Context, session plugin.Session, collectorId string) (stream, plugin.Unit) {
	unit := plugin.Unit{CollectorId: collectorId, SubAccountId: fakeprovider.SubAccountId, RegionId: fakeprovider.RegionId}
	var got stream
	for record, err := range session.Collect(ctx, unit) {
		switch record := record.(type) {
		case plugin.Resource:
			got.resources = append(got.resources, record)
		case plugin.Complete:
			got.complete = true
		}
		if err != nil {
			got.err = err
		}
	}
	return got, unit
}

// helper is the test's end of the socket that a plugin's helper connects to.
type helper struct {
	t        *testing.T
	name     string
	listener *net.UnixListener
}

// awaitHelper listens on a socket of this test. The socket has a name and no file, so
// its path cannot be too long.
func awaitHelper(t *testing.T) *helper {
	t.Helper()

	name := fmt.Sprintf("@disco-host-test-%d-%s", os.Getpid(), t.Name())
	var config net.ListenConfig
	listener, err := config.Listen(t.Context(), "unix", name)
	if err != nil {
		t.Fatalf("listen for the helper: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() }) //nolint:errcheck // the test is over
	unix, isUnix := listener.(*net.UnixListener)
	if !isUnix {
		t.Fatalf("the listener is a %T, want a *net.UnixListener", listener)
	}
	return &helper{t: t, name: name, listener: unix}
}

// connected waits for the helper, and hangs up on it when the test ends, which ends
// the helper.
func (h *helper) connected() net.Conn {
	h.t.Helper()

	if err := h.listener.SetDeadline(time.Now().Add(patience)); err != nil {
		h.t.Fatalf("set the time to wait for the helper: %v", err)
	}
	conn, err := h.listener.Accept()
	if err != nil {
		h.t.Fatalf("the plugin's helper did not connect: %v", err)
	}
	h.t.Cleanup(func() { _ = conn.Close() }) //nolint:errcheck // the test is over
	return conn
}

// runsFor reads from the helper's connection for a time, and reports whether the
// helper was still there when the time had passed. A helper that is gone ends the read
// at once.
func runsFor(t *testing.T, conn net.Conn, wait time.Duration) bool {
	t.Helper()

	if err := conn.SetReadDeadline(time.Now().Add(wait)); err != nil {
		t.Fatalf("set the time to wait on the helper: %v", err)
	}
	_, err := conn.Read(make([]byte, 1))
	return errors.Is(err, os.ErrDeadlineExceeded)
}

// TestAPluginServesTheCore covers "plugin host" in the design's section "System
// shape" and, under "Transports", "The core picks a transport both sides have and
// starts the plugin with `DISCO_TRANSPORT` set", "A process group per plugin" and
// "Shutdown has one order": a plugin that the host started answers the core, leads a
// process group of its own, and exits when the host hangs up. The host then sees the
// end of the plugin's output at once, and does not wait for the drain time: it holds
// no copy of the plugin's ends of the pipes.
func TestAPluginServesTheCore(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	running := started(t, &stderr, patience, patience)
	if key := running.Provider().Descriptor().Key; key != "fake" {
		t.Errorf("the plugin describes itself with the key %q, want fake", key)
	}
	session := opened(t, running, nil)

	got, unit := collect(t.Context(), session, fakeprovider.Things)
	var want []plugin.Resource
	for number := range fakeprovider.ThingCount {
		want = append(want, fakeprovider.Thing(unit, number))
	}
	if !reflect.DeepEqual(got.resources, want) || !got.complete || got.err != nil {
		t.Errorf("the unit gave\n%+v\nwant the complete claim, no error and the resources\n%+v", got, want)
	}
	about, _ := collect(t.Context(), session, aboutProcess)
	if len(about.resources) != 1 || about.resources[0].ResourceName != "jsonl leads=true inherited="+inheritedValue || about.err != nil {
		t.Errorf("the plugin's process says %+v, want the transport jsonl and a group of its own", about)
	}

	if err := session.Close(); err != nil {
		t.Errorf("the session's Close gave the error %v", err)
	}
	began := time.Now()
	for range 2 {
		if err := running.Close(t.Context()); err != nil {
			t.Errorf("Close gave the error %v", err)
		}
	}
	if lasted := time.Since(began); lasted >= patience {
		t.Errorf("Close took %v: it waited for the drain time of %v, want the end of the plugin's output", lasted, patience)
	}
	select {
	case <-running.Done():
	default:
		t.Error("the plugin is not done after Close")
	}
	if !bytes.Contains(stderr.Bytes(), []byte(upLine)) {
		t.Errorf("the plugin's stderr reached the writer as %q, want the line %q in it", stderr.String(), upLine)
	}
	if _, err := running.Provider().Open(t.Context(), nil); err == nil {
		t.Error("Open on a plugin that is gone gave no error")
	}
}

// TestAPluginThatExitsLeavesAHelper covers "The host owns the pipes" in the design's
// section "Transports", and the test that .claude/rules/plugin-process.instructions.md
// asks for: a plugin exits in the middle of a request and leaves a process holding its
// stdout. The host returns after the drain time, and the request ends with an error
// and not with the complete claim. The process that was left lives on. A kill then
// ends it, as the design measured: "a kill sent to the group ended a helper that had
// outlived its plugin".
func TestAPluginThatExitsLeavesAHelper(t *testing.T) {
	t.Parallel()

	const drain = 300 * time.Millisecond
	socket := awaitHelper(t)
	running := started(t, io.Discard, drain, patience)
	session := opened(t, running, map[string]string{socketOption: socket.name})

	began := time.Now()
	got, unit := collect(t.Context(), session, exitWithHelper)
	lasted := time.Since(began)
	left := socket.connected()

	if got.err == nil || got.complete {
		t.Errorf("the unit of a plugin that exited gave %+v, want an error and no complete claim", got)
	}
	if code := plugin.ErrorCode(got.err); code != "Internal" {
		t.Errorf("the unit ended with the code %q, want Internal", code)
	}
	if want := []plugin.Resource{fakeprovider.Thing(unit, 0)}; !reflect.DeepEqual(got.resources, want) {
		t.Errorf("the unit gave the resources %+v, want the one the plugin sent before it exited", got.resources)
	}
	// Without a process that holds the pipe, the read ends when the plugin exits.
	if lasted < drain {
		t.Errorf("the unit ended after %v, want the drain time of %v first: nothing held the plugin's stdout", lasted, drain)
	}
	if !runsFor(t, left, 100*time.Millisecond) {
		t.Error("the helper that the plugin left is gone")
	}

	<-running.Done()
	running.Kill()
	if runsFor(t, left, patience) {
		t.Error("the helper that the plugin left still runs after the kill")
	}
	err := running.Close(t.Context())
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != exitStatus || errors.Is(err, host.ErrKilled) {
		t.Errorf("Close gave the error %v, want the plugin's exit with status %d", err, exitStatus)
	}
	// The helper held the plugin's stderr when the host closed its end.
	if !errors.Is(err, host.ErrStderrCut) {
		t.Errorf("Close gave the error %v, want host.ErrStderrCut in it", err)
	}
}

// TestKillAfterCloseDoesNothing covers the limit of a kill that "What the host leaves
// open" records under "Transports" in the design: after Close the host sends no kill,
// because it cannot tell whether the group's ID is still the group's. A process that
// the plugin left lives on.
func TestKillAfterCloseDoesNothing(t *testing.T) {
	t.Parallel()

	socket := awaitHelper(t)
	running := started(t, io.Discard, 100*time.Millisecond, patience)
	session := opened(t, running, map[string]string{socketOption: socket.name})
	if got, _ := collect(t.Context(), session, exitWithHelper); got.err == nil {
		t.Fatalf("the unit of a plugin that exited gave %+v, want an error", got)
	}
	left := socket.connected()

	var exit *exec.ExitError
	if err := running.Close(t.Context()); !errors.As(err, &exit) || exit.ExitCode() != exitStatus {
		t.Errorf("Close gave the error %v, want the plugin's exit with status %d", err, exitStatus)
	}
	running.Kill()
	if !runsFor(t, left, 200*time.Millisecond) {
		t.Error("a kill after Close ended the helper that the plugin left")
	}
}

// TestCloseLeavesWhatAPluginLeftBehind covers the exit wait that "What the host leaves
// open" records under "Transports" in the design: the wait is for the plugin's exit.
// A plugin that exited in time is not killed, also where Close waits longer than the
// exit wait for the drain time to pass. So the process that the plugin left lives on.
func TestCloseLeavesWhatAPluginLeftBehind(t *testing.T) {
	t.Parallel()

	socket := awaitHelper(t)
	running := started(t, io.Discard, 2*time.Second, 500*time.Millisecond)
	session := opened(t, running, map[string]string{socketOption: socket.name})
	var unit sync.WaitGroup
	// The unit ends when the drain time has passed. Close must come before that.
	unit.Go(func() { collect(t.Context(), session, exitWatched) })
	itself, left := socket.connected(), socket.connected()
	if runsFor(t, itself, patience) {
		t.Fatal("the plugin did not exit")
	}

	err := running.Close(t.Context())
	unit.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != exitStatus || errors.Is(err, host.ErrKilled) {
		t.Errorf("Close gave the error %v, want the plugin's exit with status %d", err, exitStatus)
	}
	if !runsFor(t, left, 200*time.Millisecond) {
		t.Error("Close ended the helper that a plugin left, though the plugin had exited in time")
	}
}

// TestTheStartContextEndsWithTheStart covers the context of Start that "What the host
// leaves open" records under "Transports" in the design: it bounds the start only. Its
// end after Start has returned does nothing to the plugin.
func TestTheStartContextEndsWithTheStart(t *testing.T) {
	t.Parallel()

	starting, endOfStart := context.WithCancel(t.Context())
	running, err := host.StartWith(starting, program(t, rolePlugin), io.Discard, patience, patience)
	endOfStart()
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}
	// The test's context has ended by then, so Close kills what is left.
	t.Cleanup(func() {
		_ = running.Close(t.Context()) //nolint:errcheck // the test is over
	})

	select {
	case <-running.Done():
		t.Fatal("the plugin is gone after the end of the context of its start")
	case <-time.After(300 * time.Millisecond):
	}
	session := opened(t, running, nil)
	if got, _ := collect(t.Context(), session, fakeprovider.Things); got.err != nil || !got.complete {
		t.Errorf("the unit of a plugin whose start context has ended gave %+v, want the complete claim", got)
	}
}

// TestKillEndsThePluginsGroup covers "A process group per plugin" in the design's
// section "Transports", and the test that .claude/rules/plugin-process.instructions.md
// asks for: a process that the plugin started is gone after the host has killed the
// plugin.
func TestKillEndsThePluginsGroup(t *testing.T) {
	t.Parallel()

	socket := awaitHelper(t)
	running := started(t, io.Discard, time.Second, patience)
	session := opened(t, running, map[string]string{socketOption: socket.name})
	if got, _ := collect(t.Context(), session, startHelper); got.err != nil || !got.complete {
		t.Fatalf("the unit that starts a helper gave %+v", got)
	}
	left := socket.connected()
	if !runsFor(t, left, 100*time.Millisecond) {
		t.Fatal("the helper is gone before the kill")
	}

	running.Kill()
	if runsFor(t, left, patience) {
		t.Error("the plugin's helper still runs after the kill")
	}
	<-running.Done()
	if err := running.Close(t.Context()); !errors.Is(err, host.ErrKilled) {
		t.Errorf("Close after Kill gave the error %v, want host.ErrKilled", err)
	}
}

// TestAPluginThatDoesNotExitIsKilled covers "Shutdown has one order" in the design's
// section "Transports", and the wait that is a candidate there: a plugin that does not
// exit when its stdin closes is killed with its group when the exit wait has passed.
func TestAPluginThatDoesNotExitIsKilled(t *testing.T) {
	t.Parallel()

	const exitWait = 300 * time.Millisecond
	socket := awaitHelper(t)
	running := started(t, io.Discard, time.Second, exitWait)
	session := opened(t, running, map[string]string{socketOption: socket.name})
	if got, _ := collect(t.Context(), session, stayWithHelper); got.err != nil || !got.complete {
		t.Fatalf("the unit that makes the plugin stay gave %+v", got)
	}
	left := socket.connected()

	began := time.Now()
	err := running.Close(t.Context())
	if !errors.Is(err, host.ErrKilled) {
		t.Errorf("Close gave the error %v, want host.ErrKilled", err)
	}
	if lasted := time.Since(began); lasted < exitWait {
		t.Errorf("Close returned after %v, want the exit wait of %v first", lasted, exitWait)
	}
	if again := running.Close(t.Context()); !errors.Is(again, host.ErrKilled) {
		t.Errorf("a second Close gave the error %v, want what the first gave, host.ErrKilled", again)
	}
	if runsFor(t, left, patience) {
		t.Error("the plugin's helper still runs after the kill")
	}
}

// TestAPluginThatDoesNotStart covers "plugin host" in the design's section "System
// shape": Start gives an error, and leaves no process, for an executable that is not
// there, for one that exits without describing itself, and for one that has not
// described itself when the caller gives up.
func TestAPluginThatDoesNotStart(t *testing.T) {
	t.Parallel()

	t.Run("NoFile", func(t *testing.T) {
		t.Parallel()

		_, err := host.Start(t.Context(), filepath.Join(t.TempDir(), "disco-none"), io.Discard)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Start gave the error %v, want fs.ErrNotExist", err)
		}
	})
	t.Run("ExitsAtOnce", func(t *testing.T) {
		t.Parallel()

		_, err := host.Start(t.Context(), program(t, roleMute), io.Discard)
		if err == nil || errors.Is(err, host.ErrKilled) {
			t.Errorf("Start gave the error %v, want an error that is not host.ErrKilled", err)
		}
	})
	t.Run("NeverDescribesItself", func(t *testing.T) {
		t.Parallel()

		soon, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		_, err := host.Start(soon, program(t, roleSilent), io.Discard)
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, host.ErrKilled) {
			t.Errorf("Start gave the error %v, want context.DeadlineExceeded and host.ErrKilled", err)
		}
	})
	// The plugin's first line breaks the protocol, and the plugin does not exit when
	// its stdin closes. Start kills it and does not wait for the caller to give up.
	t.Run("AnswersWithNoJSON", func(t *testing.T) {
		t.Parallel()

		later, cancel := context.WithTimeout(t.Context(), patience)
		defer cancel()
		_, err := host.Start(later, program(t, roleBabble), io.Discard)
		if !errors.Is(err, host.ErrKilled) || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Start gave the error %v, want host.ErrKilled and no end of the context", err)
		}
	})
	// The caller gives up at the moment the plugin has described itself. Start must
	// not return a plugin then: it kills the plugin and gives the context's error.
	t.Run("GivenUpAsItDescribesItself", func(t *testing.T) {
		t.Parallel()

		running, err := host.Start(lastMoment{t.Context()}, program(t, rolePlugin), io.Discard)
		if !errors.Is(err, host.ErrKilled) || !errors.Is(err, context.Canceled) || running != nil {
			t.Errorf("Start gave a plugin (%t) and the error %v, want no plugin, host.ErrKilled and context.Canceled",
				running != nil, err)
		}
		if running != nil {
			running.Kill()
			_ = running.Close(t.Context()) //nolint:errcheck // the test has failed already
		}
	})
}

// lastMoment is a context that has ended as soon as it is asked whether it has. Start
// asks once, when the plugin has described itself, so this is a caller that gives up
// at that moment. Its Done channel is its parent's, and stays open.
type lastMoment struct{ context.Context }

func (lastMoment) Err() error { return context.Canceled }

// gate is a writer that waits in its first Write until the test lets it go on.
type gate struct {
	entered, release chan struct{}
	once             sync.Once
}

func (g *gate) Write(p []byte) (int, error) {
	g.once.Do(func() { close(g.entered) })
	<-g.release
	return len(p), nil
}

// TestThePluginIsDoneWhenItsStderrIsWritten covers the stderr writer that "What the
// host leaves open" records under "Transports" in the design: the plugin is not done,
// and Close does not return, while the caller's writer still takes what the plugin
// wrote. So the writer gets no write after either.
func TestThePluginIsDoneWhenItsStderrIsWritten(t *testing.T) {
	t.Parallel()

	slow := &gate{entered: make(chan struct{}), release: make(chan struct{})}
	running := started(t, slow, 50*time.Millisecond, patience)
	<-slow.entered

	running.Kill()
	closed := make(chan struct{})
	var closing sync.WaitGroup
	closing.Go(func() {
		defer close(closed)
		// The writer was slower than the drain time. The host had read the plugin's
		// stderr to its end all the same, so nothing was cut off.
		if err := running.Close(t.Context()); !errors.Is(err, host.ErrKilled) || errors.Is(err, host.ErrStderrCut) {
			t.Errorf("Close after Kill gave the error %v, want host.ErrKilled and not host.ErrStderrCut", err)
		}
	})
	select {
	case <-running.Done():
		t.Error("the plugin is done while the writer still takes its stderr")
	case <-closed:
		t.Error("Close returned while the writer still takes the plugin's stderr")
	case <-time.After(500 * time.Millisecond):
	}
	close(slow.release)
	closing.Wait()
	<-running.Done()
}

// TestAStderrNotReadToItsEndIsCut covers the fault that "What the host leaves open"
// records under "Transports" in the design: the plugin ends with more on its stderr
// than the host has read, and the writer holds the reading up for longer than the
// drain time. The host closes its end, and Close gives ErrStderrCut.
func TestAStderrNotReadToItsEndIsCut(t *testing.T) {
	t.Parallel()

	slow := &gate{entered: make(chan struct{}), release: make(chan struct{})}
	running := started(t, slow, 20*time.Millisecond, patience)
	// The writer holds the plugin's first line. The host reads once more, and waits
	// with that in its hands. The rest of what the plugin writes stays in the pipe.
	<-slow.entered
	session := opened(t, running, nil)
	if got, _ := collect(t.Context(), session, talk); got.err != nil || !got.complete {
		t.Fatalf("the unit that makes the plugin write to stderr gave %+v", got)
	}

	running.Kill()
	select {
	case <-running.Done():
		t.Error("the plugin is done while the writer still takes its stderr")
	case <-time.After(500 * time.Millisecond):
	}
	close(slow.release)
	if err := running.Close(t.Context()); !errors.Is(err, host.ErrKilled) || !errors.Is(err, host.ErrStderrCut) {
		t.Errorf("Close gave the error %v, want host.ErrKilled and host.ErrStderrCut", err)
	}
}

// TestCloseGivenUpKillsThePlugin covers the context of Close that "What the host
// leaves open" records under "Transports" in the design: when it ends, Close does not
// wait for the exit wait, and kills the plugin's group at once.
func TestCloseGivenUpKillsThePlugin(t *testing.T) {
	t.Parallel()

	socket := awaitHelper(t)
	running := started(t, io.Discard, time.Second, patience)
	session := opened(t, running, map[string]string{socketOption: socket.name})
	if got, _ := collect(t.Context(), session, stayWithHelper); got.err != nil || !got.complete {
		t.Fatalf("the unit that makes the plugin stay gave %+v", got)
	}
	left := socket.connected()

	givenUp, giveUp := context.WithCancel(t.Context())
	giveUp()
	began := time.Now()
	if err := running.Close(givenUp); !errors.Is(err, host.ErrKilled) {
		t.Errorf("Close gave the error %v, want host.ErrKilled", err)
	}
	if lasted := time.Since(began); lasted > patience/3 {
		t.Errorf("Close returned after %v, want it well before the exit wait of %v", lasted, patience)
	}
	if runsFor(t, left, patience) {
		t.Error("the plugin's helper still runs after the kill")
	}
}

// TestAPluginThatLeftItsGroupIsKilled covers the kill that "What the host leaves open"
// records under "Transports" in the design: a plugin that has moved itself out of its
// process group is killed as the one process it is.
func TestAPluginThatLeftItsGroupIsKilled(t *testing.T) {
	t.Parallel()

	running := started(t, io.Discard, time.Second, patience)
	session := opened(t, running, nil)
	if got, _ := collect(t.Context(), session, leaveGroup); got.err != nil || !got.complete {
		t.Fatalf("the unit that makes the plugin leave its group gave %+v", got)
	}

	running.Kill()
	select {
	case <-running.Done():
	case <-time.After(patience):
		t.Fatal("the plugin that left its group still runs after the kill")
	}
	if err := running.Close(t.Context()); !errors.Is(err, host.ErrKilled) {
		t.Errorf("Close gave the error %v, want host.ErrKilled", err)
	}
}

// errFull is the error of a writer that takes nothing.
var errFull = errors.New("the writer is full")

type full struct{}

func (full) Write([]byte) (int, error) { return 0, errFull }

// TestAStderrWriterThatFails covers "Logging" in the design's section "Operations",
// "Plugin stderr passes through", at the host's end of it: when the writer for a
// plugin's stderr fails, the plugin is not left waiting on a full pipe, and Close
// gives the writer's error.
func TestAStderrWriterThatFails(t *testing.T) {
	t.Parallel()

	running := started(t, full{}, time.Second, patience)
	session := opened(t, running, nil)

	soon, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	if got, _ := collect(soon, session, loud); got.err != nil || !got.complete {
		// Fatal: a plugin that waits on its stderr answers nothing more, and the
		// session's Close would wait for it.
		t.Fatalf("the unit of a plugin that fills its stderr gave %+v, want the complete claim", got)
	}
	if err := session.Close(); err != nil {
		t.Errorf("the session's Close gave the error %v", err)
	}
	if err := running.Close(t.Context()); !errors.Is(err, errFull) {
		t.Errorf("Close gave the error %v, want the error of the stderr writer", err)
	}
}
