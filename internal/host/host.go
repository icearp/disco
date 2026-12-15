// Package host starts a provider plugin's executable and gives the core the plugin as a
// plugin.Provider. It owns the plugin's process and its three pipes. The design is
// docs/architecture.md, sections "System shape" and "Transports", and
// .claude/rules/plugin-process.instructions.md holds the facts about Go's os/exec that
// this package respects.
package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/icearp/disco/plugin"
)

const (
	// drainTime is how long the readers of a plugin's output get, after the plugin has
	// exited, to read what the pipes still hold. The host then closes its ends. A
	// candidate value that the project owner has not confirmed.
	drainTime = 2 * time.Second

	// exitWait is how long a plugin gets to exit after the host has closed its stdin.
	// The host then kills the plugin's process group. A candidate value that the
	// project owner has not confirmed.
	exitWait = 5 * time.Second

	// transport is the one transport the core speaks today.
	transport = "jsonl"
)

// ErrKilled is the error of a plugin that the host killed: one that did not exit after
// its stdin was closed, one whose start was given up, one that did not describe itself,
// and one that Kill ended.
var ErrKilled = errors.New("the host killed the plugin")

// ErrStderrCut is the error of a plugin whose stderr the host had not read to its end
// when the drain time after the plugin's exit had passed. Either a process that the
// plugin started holds it, or the stderr writer held the reading up for that long: the
// host cannot tell which. It has closed its end, and what the pipe still held is lost.
var ErrStderrCut = errors.New("the stderr of the plugin was cut off")

// Plugin is one running plugin executable. Its caller closes it: until then the host
// holds the plugin's stdin open, and the system keeps the entry of a plugin that has
// exited.
type Plugin struct {
	executable string
	provider   plugin.Provider
	hangUp     io.Closer
	command    *exec.Cmd

	// The host's ends of the plugin's pipes.
	stdin, stdout, stderr *os.File

	drain, exitWait time.Duration

	// outputEnded is closed when a read of the plugin's stdout has failed or met the
	// end. stderrEnded is closed when the reading of its stderr has ended, and
	// stderrWritten when the stderr writer has taken all that was read.
	outputEnded, stderrEnded, stderrWritten chan struct{}

	// exited is closed when the host has seen that the plugin's process has ended.
	exited chan struct{}

	outputOnce, stdinOnce sync.Once

	// done is closed when the plugin has exited, the host has closed its ends of the
	// plugin's stdout and stderr, and the stderr writer has taken what was copied.
	done chan struct{}

	// work holds the three goroutines of a plugin: the one that reads its stderr, the
	// one that writes what was read, and the one that watches for its exit.
	work sync.WaitGroup

	closeOnce, collectOnce sync.Once
	closed                 error

	// mu guards the fields below.
	mu sync.Mutex
	// collecting is set before the plugin's exit is collected. From then on the host
	// sends no kill.
	collecting bool
	exit       error
	killed     string
	faults     []error
}

// Start starts a plugin's executable in a process group of its own and returns it once
// the plugin has described itself. The plugin inherits the core's environment. What
// it writes to stderr goes to the writer as it comes, which is not line by line. The
// plugin is not done, and Close does not return, before the writer has taken it: a
// writer that never returns keeps both waiting.
//
// The context bounds the start only: when it ends before Start returns, the plugin is
// killed and Start gives an error. A plugin that never describes itself keeps Start
// waiting for as long as the context lasts.
func Start(ctx context.Context, executable string, stderr io.Writer) (*Plugin, error) {
	return startWith(ctx, executable, stderr, drainTime, exitWait)
}

func startWith(ctx context.Context, executable string, stderr io.Writer, drain, wait time.Duration) (*Plugin, error) {
	wire, known := plugin.Lookup(transport)
	if !known {
		return nil, fmt.Errorf("start the plugin %s: this build of disco lacks the transport %s", executable, transport)
	}
	started := &Plugin{
		executable: executable, drain: drain, exitWait: wait,
		outputEnded: make(chan struct{}), stderrEnded: make(chan struct{}), stderrWritten: make(chan struct{}),
		exited: make(chan struct{}), done: make(chan struct{}),
	}
	if err := started.run(ctx); err != nil {
		return nil, fmt.Errorf("start the plugin %s: %w", executable, err)
	}
	// The reading is apart from the writing, so that a slow writer does not keep the
	// host from seeing the end of the plugin's stderr.
	read, toWriter := io.Pipe()
	started.work.Go(func() { started.readStderr(toWriter) })
	started.work.Go(func() { started.writeStderr(read, stderr) })
	started.work.Go(started.watch)

	giveUp := context.AfterFunc(ctx, func() { started.kill("its start was given up") })
	provider, hangUp, err := wire.Dial(pipes{started})
	giveUp()
	// Asked after the kill at the context's end is called off: a context that has not
	// ended here has killed nothing, and one that has ended may have killed a plugin
	// that had described itself.
	givenUp := ctx.Err()
	if err == nil && givenUp == nil {
		started.provider, started.hangUp = provider, hangUp
		return started, nil
	}
	if err != nil {
		// Dial has closed the plugin's stdin. A plugin that does not exit for that
		// would keep Start waiting.
		started.kill("it did not describe itself")
	} else {
		started.kill("its start was given up")
		err = hangUp.Close()
	}
	started.work.Wait()
	started.collect()
	return nil, fmt.Errorf("start the plugin %s: %w", executable, errors.Join(err, givenUp, started.ending()))
}

// run makes the three pipes and starts the executable with the plugin's ends of them.
// The host makes the pipes itself, because os/exec's own would keep Wait from
// returning while a process that the plugin started holds one.
func (p *Plugin) run(ctx context.Context) error {
	var ends [3]struct{ read, write *os.File }
	for i := range ends {
		var err error
		if ends[i].read, ends[i].write, err = os.Pipe(); err != nil {
			return errors.Join(fmt.Errorf("make a pipe: %w", err), closeAll(ends[0].read, ends[0].write, ends[1].read, ends[1].write))
		}
	}
	// The host ends the plugin itself, by a kill of its whole group. The context of
	// os/exec would kill the one process, so the command gets a context that never
	// ends.
	p.command = exec.CommandContext(context.WithoutCancel(ctx), p.executable) //nolint:gosec // the executable is the plugin that the caller chose to run
	p.command.Stdin, p.command.Stdout, p.command.Stderr = ends[0].read, ends[1].write, ends[2].write
	p.command.Env = append(os.Environ(), plugin.TransportVariable+"="+transport)
	p.command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p.stdin, p.stdout, p.stderr = ends[0].write, ends[1].read, ends[2].read

	err := p.command.Start()
	// The plugin has its own copies now. While the host held these, no read would see
	// the end of a pipe.
	theirs := closeAll(ends[0].read, ends[1].write, ends[2].write)
	if err != nil {
		return errors.Join(err, theirs, closeAll(p.stdin, p.stdout, p.stderr))
	}
	if theirs != nil {
		p.fault(fmt.Errorf("close the plugin's ends of its pipes: %w", theirs))
	}
	return nil
}

// closeAll closes the files that were made, and returns the errors of those that did
// not close.
func closeAll(files ...*os.File) error {
	var failed []error
	for _, file := range files {
		if file != nil {
			failed = append(failed, file.Close())
		}
	}
	return errors.Join(failed...)
}

// Provider returns the plugin as the core calls it. After the plugin is gone, every
// call fails.
func (p *Plugin) Provider() plugin.Provider { return p.provider }

// Done returns a channel that is closed when the plugin has exited, the host has closed
// its ends of the plugin's stdout and stderr, and the stderr writer has taken what the
// host copied.
func (p *Plugin) Done() <-chan struct{} { return p.done }

// Close hangs up: it closes the plugin's stdin, waits for the plugin to exit, and
// kills the plugin's process group when the plugin has not exited in time. It returns
// when the plugin is done, as Done says it. The error is nil for a plugin that exited
// with status 0 and that the host met no fault with. It wraps ErrKilled for a plugin
// that the host killed, ErrStderrCut for a stderr that the host did not read to its
// end, and the writer's error where the stderr writer failed.
//
// When the context ends before the plugin is done, Close kills the plugin's group at
// once, with what a plugin that has exited left in it. It still returns only when the
// plugin is done. After a kill that is soon, except where the stderr writer does not
// return. A second call returns what the first did, and its context is not used.
func (p *Plugin) Close(ctx context.Context) error {
	p.closeOnce.Do(func() {
		givenUp := context.AfterFunc(ctx, func() { p.kill("its close was given up") })
		defer givenUp()

		// Close can wait longer than the exit wait for a plugin that exited in time:
		// for the drain time, and for the stderr writer. The kill is for a plugin
		// that has not exited, and not for what an exited plugin left.
		late := time.AfterFunc(p.exitWait, func() {
			select {
			case <-p.exited:
			default:
				p.kill(fmt.Sprintf("it did not exit within %s after its input was closed", p.exitWait))
			}
		})
		defer late.Stop()

		// Closes the plugin's stdin, and returns when the plugin's output has ended.
		if err := p.hangUp.Close(); err != nil {
			p.fault(fmt.Errorf("hang up on the plugin: %w", err))
		}
		p.work.Wait()
		p.collect()
		p.closed = p.ending()
	})
	return p.closed
}

// Kill kills the plugin's process group now, also when the plugin has exited and has
// left a process that it started. It does not wait: Done says when the plugin is gone.
// After Close it does nothing.
func (p *Plugin) Kill() { p.kill("the core ended it") }

// kill sends the kill to the plugin's whole group, so that a process the plugin
// started ends with it. The group has the plugin's process ID. It does nothing once
// the collecting of the plugin's exit has begun: when no process of the group is left
// by then, the system can give that ID to another process, and the host cannot tell
// whether one is left.
func (p *Plugin) kill(why string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.collecting {
		return
	}
	err := syscall.Kill(-p.command.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		// No process is in the plugin's group. The plugin's exit is not collected, so
		// the plugin is still a process of its own: it has left its group.
		err = p.command.Process.Kill()
	}
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		p.faults = append(p.faults, fmt.Errorf("kill the plugin: %w", err))
		return
	}
	if p.killed == "" {
		p.killed = why
	}
}

// watch waits for the plugin's exit. It then gives the readers the drain time, closes
// the host's ends of the plugin's stdout and stderr, and so ends every read that a
// process the plugin left behind would keep waiting. The plugin is done when the
// stderr writer has taken what was read.
func (p *Plugin) watch() {
	p.awaitExit()
	close(p.exited)

	drained := make(chan struct{})
	drain := time.AfterFunc(p.drain, func() { close(drained) })
	for _, ended := range []chan struct{}{p.outputEnded, p.stderrEnded} {
		select {
		case <-ended:
		case <-drained:
		}
	}
	drain.Stop()

	if err := errors.Join(p.stdout.Close(), p.stderr.Close()); err != nil {
		p.fault(fmt.Errorf("close the host's ends of the plugin's stdout and stderr: %w", err))
	}
	<-p.stderrWritten
	close(p.done)
}

// awaitExit returns when the plugin's process has ended. It does not collect the exit:
// an ended process that nobody has collected keeps its ID, so a kill of the plugin's
// group can hit no other process until Close collects it.
func (p *Plugin) awaitExit() {
	for {
		var ended unix.Siginfo
		err := unix.Waitid(unix.P_PID, p.command.Process.Pid, &ended, unix.WEXITED|unix.WNOWAIT, nil)
		if errors.Is(err, unix.EINTR) {
			// A signal to the core interrupted the wait.
			continue
		}
		if err != nil {
			// The host cannot watch this plugin, so it ends it: the kill is safe now,
			// and is not once the exit is collected.
			p.fault(fmt.Errorf("wait for the exit of the plugin without collecting it: %w", err))
			p.kill("the host could not watch for its exit")
			p.collect()
		}
		return
	}
}

// collect collects the plugin's exit, with the one call of Wait. Its callers call it
// for a plugin that has ended or that they have killed. No kill is sent from its start
// on, so that none can meet a process ID that the system gave away after Wait.
func (p *Plugin) collect() {
	p.collectOnce.Do(func() {
		p.mu.Lock()
		p.collecting = true
		p.mu.Unlock()

		exit := p.command.Wait()

		p.mu.Lock()
		defer p.mu.Unlock()
		p.exit = exit
	})
}

// readStderr reads the plugin's stderr until its end, or until the host closes its end
// of the pipe, and hands what it reads to the goroutine that writes it.
func (p *Plugin) readStderr(toWriter *io.PipeWriter) {
	defer close(p.stderrEnded)

	_, err := io.Copy(toWriter, p.stderr)
	switch {
	case errors.Is(err, os.ErrClosed):
		// The host closed its end when the drain time had passed, and this read had
		// not met the end of the pipe: that is not the clean end of the plugin's
		// stderr.
		p.fault(fmt.Errorf("%w: the host had not read it to its end %s after the plugin's exit", ErrStderrCut, p.drain))
	case err != nil:
		p.fault(fmt.Errorf("read the stderr of the plugin: %w", err))
	}
	// Ends the writing, after what is in its hands.
	if err := toWriter.Close(); err != nil {
		p.fault(fmt.Errorf("end the writing of the plugin's stderr: %w", err))
	}
}

// writeStderr writes what was read of the plugin's stderr. When the writer fails it
// takes on what is read and drops it, so that the plugin never waits on a full pipe.
func (p *Plugin) writeStderr(read *io.PipeReader, to io.Writer) {
	defer close(p.stderrWritten)

	for _, sink := range []io.Writer{to, io.Discard} {
		_, err := io.Copy(sink, read)
		if err == nil {
			return
		}
		p.fault(fmt.Errorf("write the stderr of the plugin: %w", err))
	}
}

func (p *Plugin) closeStdin() error {
	var err error
	p.stdinOnce.Do(func() { err = p.stdin.Close() })
	if err != nil {
		return fmt.Errorf("close the stdin of the plugin: %w", err)
	}
	return nil
}

func (p *Plugin) fault(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.faults = append(p.faults, err)
}

// ending says how the plugin ended, once it is gone: nil for an exit with status 0.
func (p *Plugin) ending() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	var ended error
	switch {
	case p.killed != "" && killedBySignal(p.exit):
		ended = fmt.Errorf("%w %s: %s", ErrKilled, p.executable, p.killed)
	case p.exit != nil:
		ended = fmt.Errorf("the plugin %s ended: %w", p.executable, p.exit)
	}
	return errors.Join(append([]error{ended}, p.faults...)...)
}

// killedBySignal reports whether a process ended by the kill signal.
func killedBySignal(exit error) bool {
	var status *exec.ExitError
	if !errors.As(exit, &status) {
		return false
	}
	how, known := status.Sys().(syscall.WaitStatus)
	return known && how.Signaled() && how.Signal() == syscall.SIGKILL
}

// pipes is the plugin's stdin and stdout as the transport uses them: closing it closes
// the plugin's stdin and leaves the plugin's stdout readable.
type pipes struct{ of *Plugin }

func (p pipes) Read(into []byte) (int, error) {
	n, err := p.of.stdout.Read(into)
	if err != nil {
		p.of.outputOnce.Do(func() { close(p.of.outputEnded) })
	}
	return n, err //nolint:wrapcheck // an io.Reader passes io.EOF on unchanged
}

func (p pipes) Write(from []byte) (int, error) {
	return p.of.stdin.Write(from) //nolint:wrapcheck // an io.Writer passes its error on unchanged
}

func (p pipes) Close() error { return p.of.closeStdin() }
