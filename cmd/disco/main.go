// Command disco inventories the resources of cloud accounts into a local database.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/icearp/disco/internal/app"
)

// The exit codes, as docs/architecture.md gives them under CLI surface.
const (
	exitError       = 1
	exitChanges     = 2
	exitFailOn      = 3
	exitLocked      = 4
	exitExpired     = 5
	exitInterrupted = 130
)

func main() {
	os.Exit(start(app.TrustedKeys()))
}

// start runs the command line of the process with the keys, and returns its exit code. With an
// error of the keys it runs nothing.
func start(keys app.Keys, err error) int {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return exitError
	}
	// Room for both interrupts that mean something.
	interrupts := make(chan os.Signal, 2)
	signal.Notify(interrupts, os.Interrupt)
	return run(os.Args[1:], keys, os.Stdout, os.Stderr, interrupts)
}

// run runs one command line and returns its exit code. A plugin that one of the keys signed
// is first-party. The first interrupt cancels the
// command, which then ends in order. The second does not wait for that: it kills the
// plugin and what the plugin started, and returns. It says nothing, because a write to a
// stderr that nobody reads can wait for ever.
func run(args []string, keys app.Keys, stdout, stderr io.Writer, interrupts <-chan os.Signal) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &program{keys: keys, stdout: stdout, stderr: &wholeWrites{to: stderr}}
	ended := make(chan int, 1)
	go func() { ended <- p.execute(ctx, args) }()
	select {
	case code := <-ended:
		return code
	case <-interrupts:
		cancel()
	}
	select {
	case code := <-ended:
		return code
	case <-interrupts:
	}
	if running := p.running.Load(); running != nil {
		running.Kill()
	}
	return exitInterrupted
}

// program is one run of disco.
type program struct {
	stdout, stderr io.Writer
	globals        globals
	keys           app.Keys

	// log is the log, once a command has made it.
	log *slog.Logger

	// code is the exit code of a command that has said what went wrong. It is zero for
	// any other.
	code int

	// running is the plugin that runs, for the second interrupt.
	running atomic.Pointer[app.Plugin]
}

// execute runs the command line and says what went wrong, where something did.
func (p *program) execute(ctx context.Context, args []string) int {
	root := p.root() //nolint:contextcheck // the commands get it from ExecuteContext
	root.SetArgs(args)
	err := root.ExecuteContext(ctx)
	if p.code == 0 && ctx.Err() != nil && errors.Is(err, context.Canceled) {
		p.say("Interrupted.")
		return exitInterrupted
	}
	if err != nil {
		p.sayError("", err, "")
	}
	if err != nil && p.code == 0 {
		return exitError
	}
	return p.code
}

// sayError says what went wrong with the scan that is named, and then what follows. The
// database's own text goes to the log alone.
func (p *program) sayError(named string, err error, then string) {
	text := app.Plain(err)
	if text != err.Error() && p.log != nil {
		p.log.Info("an error that disco printed in plain words", "error", err)
	}
	if then != "" {
		text += "\n" + then
	}
	// The lines of joined errors stay apart. An error can hold text of a plugin or an account.
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		lines = append(lines, app.Printable(strings.ReplaceAll(line, "\t", "  ")))
	}
	p.say("error: %s%s", named, strings.Join(lines, "\n"))
}

// say writes a line for a person.
func (p *program) say(format string, args ...any) {
	fmt.Fprintf(p.stderr, format+"\n", args...) //nolint:errcheck // there is no other place to say that stderr failed
}

// wholeWrites keeps the writes of several goroutines apart.
type wholeWrites struct {
	mu sync.Mutex
	to io.Writer
}

func (w *wholeWrites) Write(text []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.to.Write(text) //nolint:wrapcheck // a writer passes on what its writer says
}
