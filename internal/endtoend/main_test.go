// Package endtoend_test runs the core as a whole: the scan use cases, the plugin host,
// the fake provider as a plugin executable and the SQLite store, each core and each
// plugin in a process of its own, as the crash test and the million-resource test of
// build step 1 need. docs/architecture.md, "Build order", has their check.
package endtoend_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/internal/host"
	"github.com/icearp/disco/internal/redact"
	"github.com/icearp/disco/internal/store/sqlite"
	"github.com/icearp/disco/plugin"
)

// The test binary is also the core and the plugin. A test makes a link to it under one
// of these names, and the name says which one it is.
const (
	// roleCore runs one scan, as the command `disco scan start` will: its arguments
	// are the database file, then "start" and the options of the fake provider as
	// name=value. It exits with 0 when the scan ran to its end, and with 1 and the
	// error on stderr when it did not.
	roleCore = "disco-test-core"

	// rolePlugin serves the fake provider as a plugin.
	rolePlugin = "disco-test-plugin"
)

// The environment through which a test steers the core and the plugin. The plugin
// inherits the core's environment.
const (
	// clockVariable holds a duration that the core adds to the time it reads. A test
	// moves the clock on so that the scan locks which a killed core left behind are
	// stale, and the next scan takes them over, without waiting for store.StaleAfter.
	clockVariable = "DISCO_TEST_CLOCK_AHEAD"

	// deathVariable holds how many records the plugin yields, over all its units,
	// before it kills itself with SIGKILL as it is about to yield the next. The
	// plugin kills itself, and the test does not kill it by its process ID, which could
	// by then be another process's. A count, not a time, puts the kill inside a
	// stream. With kills at random times, a core that recorded a cut stream as
	// complete passed the crash test, as the plugin yields a unit's records far faster
	// than the core stores them, so that the kill mostly came after it had yielded them
	// all; the last is inferred, not measured.
	deathVariable = "DISCO_TEST_PLUGIN_DIES_AFTER"

	// memoryVariable names a file into which the core writes, as it exits, the peak
	// of its resident memory in bytes, as the kernel counts it.
	memoryVariable = "DISCO_TEST_MEMORY_FILE"
)

// dyingLine is what the plugin writes to stderr, which is the core's, just before it
// kills itself.
const dyingLine = "the test plugin kills itself"

// readyLine is what the core writes to stdout once it has loaded the rules of its
// redactor, and before it opens the database file. The crash test counts the time to a
// kill from there: loading the rules takes about as long as the scan, and a kill in
// that time would test nothing.
const readyLine = "ready"

// concurrency is how many units the core runs at once.
const concurrency = 2

func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case roleCore:
		if err := runCore(context.Background(), os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	case rolePlugin:
		if err := servePlugin(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runCore is the core's main.
func runCore(ctx context.Context, args []string) (err error) {
	if len(args) < 2 {
		return fmt.Errorf("the core takes a database file and a verb, not %q", args)
	}
	// Deferred first, so that it reads the peak once everything else has closed.
	defer func() { err = errors.Join(err, writePeakMemory()) }()
	ahead, err := durationOf(clockVariable)
	if err != nil {
		return err
	}
	executable := filepath.Join(filepath.Dir(os.Args[0]), rolePlugin)
	sum, err := sha256Of(executable)
	if err != nil {
		return err
	}
	redactor, err := redact.NewScanner()
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(os.Stdout, readyLine); err != nil {
		return err
	}
	inventory, err := sqlite.Open(ctx, args[0])
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, inventory.Close()) }()
	running, err := host.Start(ctx, executable, os.Stderr)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, running.Close(ctx)) }()

	scanner := app.Scanner{
		Provider: running.Provider(), PluginVersion: "test", PluginSHA256: sum, Redactor: redactor, Store: inventory,
		Now: func() time.Time { return time.Now().Add(ahead) },
	}
	switch verb, rest := args[1], args[2:]; verb {
	case "start":
		options, err := optionsOf(rest)
		if err != nil {
			return err
		}
		_, err = scanner.Start(ctx, app.Request{Options: options, Concurrency: concurrency})
		return err
	default:
		return fmt.Errorf("the core has no verb %q", verb)
	}
}

// servePlugin is the plugin's main.
func servePlugin() error {
	text := os.Getenv(deathVariable)
	if text == "" {
		return plugin.Serve(fakeprovider.New())
	}
	records, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return fmt.Errorf("%s: %w", deathVariable, err)
	}
	return plugin.Serve(dying{Provider: fakeprovider.New(), records: records, yielded: &atomic.Int64{}})
}

// dying is the fake provider in a plugin that kills itself as it is about to yield
// one record more than records, counted over all its units.
type dying struct {
	plugin.Provider

	records int64
	yielded *atomic.Int64
}

func (d dying) Open(ctx context.Context, opts map[string]string) (plugin.Session, error) {
	session, err := d.Provider.Open(ctx, opts)
	if err != nil {
		return nil, err
	}
	return dyingSession{Session: session, of: d}, nil
}

// dyingSession is a session of dying.
type dyingSession struct {
	plugin.Session

	of dying
}

func (s dyingSession) Collect(ctx context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	return func(yield func(plugin.Record, error) bool) {
		for record, err := range s.Session.Collect(ctx, unit) {
			if s.of.yielded.Add(1) > s.of.records {
				die()
			}
			if !yield(record, err) {
				return
			}
		}
	}
}

// die kills the plugin. Its line on stderr tells the test that the kill came. The kill
// ends the process: nothing runs after it.
func die() {
	fmt.Fprintln(os.Stderr, dyingLine)
	if err := syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1) //nolint:revive // the plugin ends here, as the kill would have ended it
	}
	// Wait for the signal, so that no record goes out after the line.
	select {}
}

// durationOf reads a duration from the environment, and zero where it is not set.
func durationOf(variable string) (time.Duration, error) {
	text := os.Getenv(variable)
	if text == "" {
		return 0, nil
	}
	duration, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", variable, err)
	}
	return duration, nil
}

func optionsOf(args []string) (map[string]string, error) {
	options := map[string]string{}
	for _, arg := range args {
		name, value, found := strings.Cut(arg, "=")
		if !found {
			return nil, fmt.Errorf("an option is name=value, not %q", arg)
		}
		options[name] = value
	}
	return options, nil
}

func sha256Of(path string) (string, error) {
	file, err := os.Open(path) //nolint:gosec // the test's own binary, linked beside the core
	if err != nil {
		return "", err
	}
	defer file.Close() //nolint:errcheck // read only
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// writePeakMemory writes the peak of the process's resident memory, VmHWM in
// /proc/self/status, to the file that memoryVariable names, where it names one.
func writePeakMemory() error {
	into := os.Getenv(memoryVariable)
	if into == "" {
		return nil
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(status)) {
		if kilobytes, found := strings.CutPrefix(line, "VmHWM:"); found {
			count, err := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(kilobytes), "kB")), 10, 64)
			if err != nil {
				return fmt.Errorf("VmHWM: %w", err)
			}
			return os.WriteFile(into, []byte(strconv.FormatInt(count<<10, 10)), 0o600) //nolint:gosec // the file that the test named
		}
	}
	return errors.New("/proc/self/status has no line VmHWM")
}

// program links the test binary under every role into a folder of its own, and
// returns the path of the core.
func program(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	for _, role := range []string{roleCore, rolePlugin} {
		if err := os.Symlink(self, filepath.Join(folder, role)); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(folder, roleCore)
}
