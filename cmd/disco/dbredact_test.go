package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/app"
)

const redactWarning = "warning: the database can hold secrets"

// docs/architecture.md, "Secret redaction", at Rule upgrades: a scan whose plugin
// declares a new secret path prints a warning with the command that redacts what is
// stored. Once that has run, no scan prints it.
func TestANewSecretPath(t *testing.T) {
	t.Parallel()

	i := install(t)
	database := filepath.Join(t.TempDir(), "it's here.db")
	start := []string{"scan", "start", "fake", "--db", database}
	if run := i.want(0, start...); strings.Contains(run.stderr, redactWarning) {
		t.Errorf("the first scan warns of what is stored:\n%s", run.stderr)
	}
	i.env = append(i.env, secretVariable+"=Size")
	for range 2 {
		run := i.want(0, append(start, "--quiet")...)
		if strings.Count(run.stderr, redactWarning) != 1 {
			t.Fatalf("the scan does not warn once:\n%s", run.stderr)
		}
		if command := printed(t, run.stderr); command != `disco db redact --db '`+strings.ReplaceAll(database, "'", `'\''`)+`'` {
			t.Fatalf("the command that the scan prints is %q", command)
		}
	}

	config := filepath.Join(t.TempDir(), "config.toml")
	write(t, config, "db = \""+database+"\"\n")
	if command := printed(t, i.want(0, "scan", "start", "fake", "--config", config).stderr); command != "disco db redact --config "+config {
		t.Errorf("with a config file the command that the scan prints is %q", command)
	}

	run := i.begin("sh", "-c", printed(t, i.want(0, start...).stderr)).end()

	// The things have three versions from before the path, and three since.
	if run.code != 0 || run.stdout != "Versions: 3 of 6 changed\nDiffs: 0 of 0 changed\n" {
		t.Errorf("the command exited with %d and printed %q and %q", run.code, run.stdout, run.stderr)
	}
	if later := i.want(0, start...); strings.Contains(later.stderr, redactWarning) {
		t.Errorf("a scan warns of what is stored after it was redacted:\n%s", later.stderr)
	}
	run = i.want(0, "db", "redact", "--db", database, "--output", "json")
	if want := `{"Versions":6,"VersionsChanged":0,"Diffs":0,"DiffsChanged":0}` + "\n"; run.stdout != want {
		t.Errorf("a second redaction printed %q, want %q", run.stdout, want)
	}
}

// The same section: while a scan runs, a redaction changes nothing and exits with 4.
func TestARedactionWhileAScanRuns(t *testing.T) {
	t.Parallel()

	i := install(t)
	holder := i.begin(filepath.Join(i.bin, "disco"), "scan", "start", "fake", "--regions", "2", "--profile", profileSlow)
	i.awaitRunning()
	run := i.want(exitLocked, "db", "redact")
	wantMatch(t, "stderr", run.stderr, `^error: scan 1 runs, `)
	if command := printed(t, run.stderr); run.stdout != "" || command != "disco db redact" {
		t.Errorf("the redaction printed %q on stdout, and the command %q", run.stdout, command)
	}
	interrupt(t, holder)
	holder.end()
	i.want(0, "db", "redact")
}

// A redaction makes no database, and what its command line has wrong is an error.
func TestARedactionThatIsWrong(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.want(exitError, "db", "redact")
	i.want(0, "scan", "start", "fake")
	i.want(exitError, "db", "redact", "--output", "csv")
	i.want(exitError, "db", "redact", "fake")
	i.want(exitError, "db", "redacted")
}

// Where a redaction did not get to its end, the message says what was changed, and has
// the command to run it again.
func TestARedactionThatStops(t *testing.T) {
	t.Parallel()

	failed := errors.New("no rule could be read") //nolint:err113 // any error does
	for _, c := range []struct {
		err    error
		code   int
		stderr string
	}{
		{context.Canceled, exitInterrupted, `^Interrupted\. Nothing was changed\.`},
		{fmt.Errorf("%w: %w", app.ErrUnfinished, context.Canceled), exitInterrupted, `^Interrupted\. The secrets are replaced, but `},
		{failed, exitError, `^error: no rule could be read\nNothing was changed\.`},
		{fmt.Errorf("%w: %w", app.ErrUnfinished, failed), exitError, `^error: .*no rule could be read\nThe secrets are replaced, but `},
	} {
		var stderr bytes.Buffer
		p := &program{stderr: &stderr}
		interrupted, interrupt := context.WithCancel(t.Context())
		interrupt()
		if err := p.notRedacted(interrupted, c.err, "disco db redact"); err != nil || p.code != c.code {
			t.Errorf("%v gave the exit code %d and the error %v, want %d", c.err, p.code, err, c.code)
		}
		wantMatch(t, "stderr", stderr.String(), c.stderr)
		printed(t, stderr.String())
	}
}
