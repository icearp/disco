package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/plugin"
)

// installed is a folder with disco on a path of its own, and a data folder with the
// plugin fake.
type installed struct {
	t       *testing.T
	bin     string
	data    string
	running string
	env     []string
}

func install(t *testing.T) *installed {
	t.Helper()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	made := &installed{t: t, bin: t.TempDir(), data: filepath.Join(t.TempDir(), "the data"), running: filepath.Join(t.TempDir(), "running")}
	plugins := filepath.Join(made.data, "disco", "plugins", "disco-fake")
	if err := os.MkdirAll(plugins, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{filepath.Join(made.bin, "disco"), filepath.Join(plugins, "disco-fake")} {
		if err := os.Symlink(self, link); err != nil {
			t.Fatal(err)
		}
	}
	made.env = []string{
		"PATH=" + made.bin + ":" + os.Getenv("PATH"), "XDG_DATA_HOME=" + made.data, "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(),
		runningVariable + "=" + made.running, "DISCO_ALLOW_UNVERIFIED_PLUGINS=true",
	}
	return made
}

// ran is a run of disco that has ended.
type ran struct {
	code           int
	stdout, stderr string
}

// begun is a run of disco that has begun.
type begun struct {
	t              *testing.T
	command        *exec.Cmd
	stdout, stderr bytes.Buffer
}

// begin starts a program with the test's environment.
func (i *installed) begin(program string, args ...string) *begun {
	i.t.Helper()

	run := &begun{t: i.t, command: exec.CommandContext(i.t.Context(), program, args...)} //nolint:gosec // disco, or a shell that runs what disco printed
	run.command.Env, run.command.Stdout, run.command.Stderr = i.env, &run.stdout, &run.stderr
	if err := run.command.Start(); err != nil {
		i.t.Fatalf("start %s: %v", program, err)
	}
	return run
}

// end waits for the run's end.
func (b *begun) end() ran {
	b.t.Helper()

	err := b.command.Wait()
	if status, failed := errors.AsType[*exec.ExitError](err); err != nil && (!failed || !status.Exited()) {
		b.t.Fatalf("disco did not exit by itself: %v\n%s", err, b.stderr.String())
	}
	return ran{b.command.ProcessState.ExitCode(), b.stdout.String(), b.stderr.String()}
}

func (i *installed) disco(args ...string) ran {
	i.t.Helper()
	return i.begin(filepath.Join(i.bin, "disco"), args...).end()
}

// want runs disco, which must exit with the code.
func (i *installed) want(code int, args ...string) ran {
	i.t.Helper()

	run := i.disco(args...)
	if run.code != code {
		i.t.Fatalf("disco %q exited with %d, want %d\nstdout:\n%s\nstderr:\n%s", args, run.code, code, run.stdout, run.stderr)
	}
	return run
}

// awaitRunning returns the plugin's process ID once it has made its file.
func (i *installed) awaitRunning() int {
	i.t.Helper()

	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		if text, err := os.ReadFile(i.running); err == nil && len(text) > 0 {
			id, err := strconv.Atoi(string(text))
			if err != nil {
				i.t.Fatal(err)
			}
			return id
		}
		<-time.After(10 * time.Millisecond)
	}
	i.t.Fatal("the plugin did not make its file")
	return 0
}

// printed returns the command that a message prints, which is the only line with two
// spaces before disco.
func printed(t *testing.T, stderr string) string {
	t.Helper()

	found := regexp.MustCompile(`(?m)^  (disco .*)$`).FindAllStringSubmatch(stderr, -1)
	if len(found) != 1 {
		t.Fatalf("the messages print %d commands, want one:\n%s", len(found), stderr)
	}
	return found[0][1]
}

func wantMatch(t *testing.T, what, text, pattern string) {
	t.Helper()
	if !regexp.MustCompile(pattern).MatchString(text) {
		t.Errorf("%s is\n%s\nwant a match of %s", what, text, pattern)
	}
}

// docs/architecture.md, "Secret redaction": until disco redacts, scan start warns that
// secrets are stored as they are, once however many scans it runs and also with --quiet,
// before the first of them, and names the file. The scan's row has no rules.
func TestAScanWarnsThatNothingIsRedacted(t *testing.T) {
	t.Parallel()

	i := install(t)
	database := filepath.Join(t.TempDir(), "mine.db")
	run := i.want(0, "scan", "start", "fake", "--db", database, "--profile", "one", "--profile", "two", "--quiet")
	if strings.Count(run.stderr, "does not redact secrets") != 1 || !strings.Contains(run.stderr, ": "+database+"\n") {
		t.Errorf("the command does not warn once, with the file %s:\n%s", database, run.stderr)
	}
	run = i.want(0, "scan", "show", "1", "--db", database, "--output", "json")
	if !strings.Contains(run.stdout, `"RulesSHA256":null`) {
		t.Errorf("the scan has redaction rules:\n%s", run.stdout)
	}
	run = i.want(0, "scan", "start", "fake", "--regions", "2", "--profile", profileDenied, "--db", filepath.Join(t.TempDir(), "a\x1b[31mb.db"))
	wantMatch(t, "stderr", run.stderr, `(?m)^warning: disco does not redact secrets .*/a\[31mb\.db\n(.|\n)*^Denied `)
}

// docs/architecture.md, "Operations", at What the use cases leave open: the summary at
// the end of a scan is on stdout, and nothing else is.
func TestTheSummaryOfAScan(t *testing.T) {
	t.Parallel()

	i := install(t)
	run := i.want(0, "scan", "start", "fake", "--regions", "2")
	wantMatch(t, "stdout", run.stdout, `^Scan 1 ended after \d+s\nUnits: 2 complete\nChanges: 6 discovered\n$`)
	wantMatch(t, "stderr", run.stderr, `^warning: the plugin fake is not verified as first-party: \S+.*/disco-fake\nwarning: disco does not redact .*\n$`)
	run = i.want(0, "scan", "start", "fake", "--regions", "2")
	wantMatch(t, "stdout", run.stdout, `^Scan 2 ended after \d+s\nUnits: 2 complete\nChanges: none\n$`)

	run = i.want(0, "scan", "start", "fake", "--regions=2", "--things=4", "--profile", profileDenied, "--output", "json")
	var got map[string]any
	if err := json.Unmarshal([]byte(run.stdout), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, run.stdout)
	}
	for _, name := range []string{"ScanStart", "ScanEnd"} {
		text, _ := got[name].(string) //nolint:errcheck // a value that is no text does not parse below
		if _, err := time.Parse(time.RFC3339, text); err != nil {
			t.Errorf("%s is %v: %v", name, got[name], err)
		}
		delete(got, name)
	}
	want := map[string]any{
		"ScanId": 3.0, "State": "Ended", "Units": map[string]any{"Complete": 1.0, "Denied": 1.0}, "Changes": map[string]any{"Created": 1.0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the summary is %v, want %v", got, want)
	}
}

// The same section: a line for each unit that did not end complete, unless --quiet, and
// exit code 3 for an outcome that --fail-on names.
func TestAUnitThatIsDenied(t *testing.T) {
	t.Parallel()

	i := install(t)
	const line = "Denied  123456789012 fake-region-2 fake.thing\n"
	start := []string{"scan", "start", "fake", "--regions", "2", "--profile", profileDenied}
	run := i.want(0, start...)
	if !strings.Contains(run.stderr, line) {
		t.Errorf("stderr lacks %q:\n%s", line, run.stderr)
	}
	// What the plugin logs of the unit shows too.
	wantMatch(t, "stderr", run.stderr, `(?m)level=WARN .*plugin=fake`)
	if quiet := i.want(0, append(start, "--fail-on", "failed,not-run", "--quiet")...); strings.Contains(quiet.stderr, line) {
		t.Errorf("stderr shows the unit in spite of --quiet:\n%s", quiet.stderr)
	}
	run = i.want(exitFailOn, append(start, "--fail-on", "failed,denied")...)
	wantMatch(t, "stdout", run.stdout, `^Scan 3 ended after \d+s\nUnits: 1 complete, 1 denied\nChanges: none\n$`)
}

// docs/architecture.md, "Operations", at Expired credentials: the message names the
// identity and prints the scan's command, with the flags it was given. A POSIX shell
// runs that command here, and it does the same again.
func TestExpiredCredentials(t *testing.T) {
	t.Parallel()

	i := install(t)
	database := filepath.Join(t.TempDir(), "it's here.db")
	run := i.want(exitExpired, "--db", database, "scan", "start", "fake", "--regions=2", "--profile", profileExpired,
		"--fail-on", "denied,failed", "--wait", "--quiet", "--allow-unverified-plugins", "--region", "fake-region-1", "--region", "fake-region-2",
		"--service", "Fake Things", "--resource-type", "Fake::Thing", "--unit-timeout", "90s")
	wantMatch(t, "stdout", run.stdout, `^Scan 1 was cut short after \d+s\n`)
	wantMatch(t, "stderr", run.stderr, `fake:principal/expired expired`)
	command := printed(t, run.stderr)
	for _, given := range []string{
		" --profile expired", " --fail-on 'denied,failed'", " --wait", " --region fake-region-2", " --allow-unverified-plugins", ` --db '`,
		" --service 'Fake Things'", " --resource-type Fake::Thing", " --unit-timeout 1m30s",
	} {
		if !strings.Contains(command, given) {
			t.Errorf("the command %q lacks%s", command, given)
		}
	}
	for _, other := range []string{"--quiet", "--concurrency"} {
		if strings.Contains(command, other) {
			t.Errorf("the command %q has %s, which was not given or changes nothing", command, other)
		}
	}
	second := i.begin("sh", "-c", command).end()
	if second.code != exitExpired {
		t.Fatalf("the command %q exited with %d: %s", command, second.code, second.stderr)
	}
	wantMatch(t, "stdout", second.stdout, `^Scan 2 was cut short`)
	if again := printed(t, second.stderr); again != command {
		t.Errorf("the second run prints %q, want %q", again, command)
	}
}

// The same section: the printed command has a time-out only where one was given, and a zero that
// was given stays, because without it the command would have the default one.
func TestTheTimeOutOfTheCommandToRunAgain(t *testing.T) {
	t.Parallel()

	i := install(t)
	for given, want := range map[string]string{"": "", "--unit-timeout=0": " --unit-timeout 0s"} {
		args := []string{"scan", "start", "fake", "--regions=2", "--profile", profileExpired}
		if given != "" {
			args = append(args, given)
		}
		command := printed(t, i.want(exitExpired, args...).stderr)
		if !strings.Contains(command, want) || strings.Contains(command, "--unit-timeout") != (want != "") {
			t.Errorf("with %q the command is %q, want%q in it, or no time-out for an empty one", given, command, want)
		}
	}
}

// docs/architecture.md, "CLI surface", at One identity per scan: one scan for each
// value, in sequence. One that does not succeed does not keep the next from running, and
// its code is the run's.
func TestAScanForEachIdentity(t *testing.T) {
	t.Parallel()

	i := install(t)
	run := i.want(exitExpired, "scan", "start", "fake", "--regions", "2", "--fail-on", "denied",
		"--profile", "one", "--profile", profileExpired, "--profile", profileDenied)
	wantMatch(t, "stdout", run.stdout, `(?s)^Scan 1 ended .*\nScan 2 was cut short .*\nScan 3 ended `)
	if command := printed(t, run.stderr); !strings.Contains(command, "--profile expired") || strings.Count(command, "--profile") != 1 {
		t.Errorf("the command to run again is %q, want one for the profile that expired", command)
	}
	wantMatch(t, "stderr", run.stderr, `(?m)^error: --profile expired: the credentials of `)
	wantMatch(t, "stderr", run.stderr, `(?m)^error: --profile denied: 1 of the scan's units `)
}

// docs/architecture.md, "Data model", at Scan locks: a scan of a locked Sub Account
// exits with 4, or waits under --wait.
func TestALockedSubAccount(t *testing.T) {
	t.Parallel()

	i := install(t)
	holder := i.begin(filepath.Join(i.bin, "disco"), "scan", "start", "fake", "--regions", "2", "--profile", profileSlow)
	i.awaitRunning()
	run := i.want(exitLocked, "scan", "start", "fake")
	if run.stdout != "" {
		t.Errorf("a scan that did not run printed %q", run.stdout)
	}
	wantMatch(t, "stderr", run.stderr, `scan 1 has the Sub Account 123456789012 of Fake locked`)
	if command := printed(t, run.stderr); command != "disco scan start fake" {
		t.Errorf("the command to run again is %q", command)
	}

	// What else went wrong shows too: this session does not close.
	run = i.want(exitLocked, "scan", "start", "fake", "--profile", profileLate, "--profile", "one")
	wantMatch(t, "stderr", run.stderr, `(?m)^error: --profile late: scan 1 has (.|\n)*^error: --profile late: close the session `)

	waiter := i.begin(filepath.Join(i.bin, "disco"), "scan", "start", "fake", "--wait", "--quiet")
	quitter := i.begin(filepath.Join(i.bin, "disco"), "scan", "start", "fake", "--wait", "--profile", "one", "--profile", "two")
	<-time.After(3 * time.Second)
	interrupt(t, quitter)
	run = quitter.end()
	if run.code != exitInterrupted || run.stdout != "" {
		t.Errorf("the scan that gave up its wait exited with %d and printed %q", run.code, run.stdout)
	}
	wantMatch(t, "stderr", run.stderr, `(?m)^--profile one: Waiting for scan 1(.|\n)*^--profile one: Interrupted\. Nothing was scanned\.`)
	interrupt(t, holder)
	holder.end()
	run = waiter.end()
	if run.code != 0 || strings.Count(run.stderr, "Waiting for scan 1") != 1 {
		t.Errorf("the scan that waited exited with %d and printed on stderr\n%s", run.code, run.stderr)
	}
	wantMatch(t, "stdout", run.stdout, `^Scan 5 ended`)
}

func interrupt(t *testing.T, run *begun) {
	t.Helper()
	if err := run.command.Process.Signal(os.Interrupt); err != nil {
		t.Fatalf("interrupt disco: %v", err)
	}
}

// docs/architecture.md, "Operations", at Cancellation: the first interrupt ends the scan
// in order, with exit code 130 and the command to run it again.
func TestAnInterrupt(t *testing.T) {
	t.Parallel()

	i := install(t)
	scan := i.begin(filepath.Join(i.bin, "disco"), "scan", "start", "fake", "--regions", "3", "--concurrency", "1", "--profile", profileSlow, "--profile", "next")
	plugin := i.awaitRunning()
	interrupt(t, scan)
	run := scan.end()
	if run.code != exitInterrupted {
		t.Errorf("disco exited with %d, want 130: %s", run.code, run.stderr)
	}
	wantMatch(t, "stdout", run.stdout, `^Scan 1 was cut short after \d+s\nUnits: 1 complete, 1 (partial|failed), 1 not finished\nChanges: \d discovered\n$`)
	if command := printed(t, run.stderr); !strings.HasSuffix(command, "--concurrency 1 --profile slow --regions 3") {
		t.Errorf("the command to run again is %q", command)
	}
	wantMatch(t, "stderr", run.stderr, `Scans that did not run: 1`)
	if strings.Contains(run.stderr, "error") {
		t.Errorf("an interrupt that went well shows an error:\n%s", run.stderr)
	}
	wantGone(t, plugin)
}

// A scan whose summary cannot be printed has still ended, so there is nothing to run
// again.
func TestASummaryThatIsNotPrinted(t *testing.T) {
	t.Parallel()

	i := install(t)
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer full.Close() //nolint:errcheck // nothing was written
	for profile, code := range map[string]int{"good": exitError, profileExpired: exitExpired} {
		var stderr bytes.Buffer
		command := exec.CommandContext(t.Context(), filepath.Join(i.bin, "disco"), "scan", "start", "fake", "--regions", "2", "--profile", profile) //nolint:gosec // the test installed disco
		command.Env, command.Stdout, command.Stderr = i.env, full, &stderr
		if err := command.Run(); command.ProcessState == nil || command.ProcessState.ExitCode() != code {
			t.Errorf("disco ended with %v, want exit code %d", err, code)
		}
		wantMatch(t, "stderr", stderr.String(), `(?m)^error: print the summary: `)
		if code == exitError && strings.Contains(stderr.String(), "disco scan start") {
			t.Errorf("disco printed a command to run a scan that ended again:\n%s", stderr.String())
		}
	}
}

// The same section: what stopped the scan first decides, and here that is the interrupt.
func TestCredentialsThatExpireAfterAnInterrupt(t *testing.T) {
	t.Parallel()

	i := install(t)
	scan := i.begin(filepath.Join(i.bin, "disco"), "scan", "start", "fake", "--regions", "2", "--profile", profileLate)
	i.awaitRunning()
	interrupt(t, scan)
	run := scan.end()
	if run.code != exitInterrupted {
		t.Errorf("disco exited with %d, want 130: %s", run.code, run.stderr)
	}
	wantMatch(t, "stderr", run.stderr, `(?m)^Interrupted\. (.|\n)*^error: close the session `)
}

// What else went wrong with a scan that was stopped shows beside what stopped it, and
// the summary does not give changes that were not counted as none.
func TestWhatElseWentWrong(t *testing.T) {
	t.Parallel()

	one := oneScan{named: "--profile dev: ", again: func() string { return "disco scan start fake" }}
	also := errors.New("the count failed") //nolint:err113 // any error does
	for stopped, code := range map[error]int{plugin.ErrCredentialsExpired: exitExpired, context.Canceled: exitInterrupted, plugin.ErrUnavailable: exitError} {
		var stderr bytes.Buffer
		p := &program{stderr: &stderr}
		if got := p.failed(app.Report{ScanId: 7, Stopped: stopped, Also: also}, errors.Join(stopped, also), one); got != code {
			t.Errorf("a scan stopped by %v gives the exit code %d, want %d", stopped, got, code)
		}
		wantMatch(t, "stderr", stderr.String(), `^(error: )?--profile dev: `)
		wantMatch(t, "stderr", stderr.String(), `the count failed`)
	}

	for output, want := range map[string]string{asTable: `\nChanges: not counted\n$`, asJSON: `"Changes":null`} {
		var stdout bytes.Buffer
		p := &program{stdout: &stdout, globals: globals{output: oneOf{value: output}}}
		if err := p.summarise(app.Summary{ScanId: 7, Uncounted: true}); err != nil {
			t.Fatal(err)
		}
		wantMatch(t, "stdout", stdout.String(), want)
	}
}

// Of several scans, a message says which one it is about, also where the scan came to
// no Sub Account that would tell.
func TestAnIdentityThatIsRefused(t *testing.T) {
	t.Parallel()

	i := install(t)
	run := i.want(exitError, "scan", "start", "fake", "--profile", "one", "--profile", profileRefused, "--profile", "two")
	wantMatch(t, "stdout", run.stdout, `(?s)^Scan 1 ended .*\nScan 2 ended `)
	wantMatch(t, "stderr", run.stderr, `(?m)^error: --profile refused: `)
}

// A reader of stderr that has gone, as head is after its last line, does not end a scan.
func TestAStderrThatNobodyHolds(t *testing.T) {
	t.Parallel()

	i := install(t)
	gone, stderr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = gone.Close(); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), filepath.Join(i.bin, "disco"), "scan", "start", "fake", "--regions", "2", "--profile", profileDenied) //nolint:gosec // the test installed disco
	command.Env, command.Stderr = i.env, stderr
	stdout, err := command.Output()
	if err != nil || !strings.HasPrefix(string(stdout), "Scan 1 ended ") {
		t.Errorf("disco ended with the error %v and printed %q", err, stdout)
	}
}

// The same section: an interrupt exits with 130 also before there is a scan.
func TestAnInterruptWhileThePluginStarts(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.env = append(i.env, muteVariable+"=1")
	scan := i.begin(filepath.Join(i.bin, "disco"), "scan", "start", "fake")
	plugin := i.awaitRunning()
	interrupt(t, scan)
	run := scan.end()
	if run.code != exitInterrupted || run.stdout != "" || strings.Contains(run.stderr, "error") {
		t.Errorf("disco exited with %d and printed %q and\n%s", run.code, run.stdout, run.stderr)
	}
	wantGone(t, plugin)
}

// The same section: the second interrupt kills the plugin and does not wait for it.
func TestASecondInterrupt(t *testing.T) {
	t.Parallel()

	i := install(t)
	scan := i.begin(filepath.Join(i.bin, "disco"), "scan", "start", "fake", "--regions", "2", "--profile", profileStuck)
	plugin := i.awaitRunning()
	wantInterrupted(t, scan)
	wantGone(t, plugin)
}

// The same where nobody reads disco's stderr, so that a write to it never returns.
func TestASecondInterruptWithABlockedStderr(t *testing.T) {
	t.Parallel()

	i := install(t)
	unread, stderr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer unread.Close() //nolint:errcheck // nothing was read
	i.env = append(i.env, muteVariable+"=1")
	scan := &begun{t: t, command: exec.CommandContext(t.Context(), filepath.Join(i.bin, "disco"), "scan", "start", "fake")} //nolint:gosec // the test installed disco
	scan.command.Env, scan.command.Stderr = i.env, stderr
	if err := scan.command.Start(); err != nil {
		t.Fatal(err)
	}
	plugin := i.awaitRunning()
	fill(t, stderr)
	wantInterrupted(t, scan)
	wantGone(t, plugin)
}

// wantInterrupted interrupts a run until it ends, which must be with 130. One interrupt
// can come before disco has taken the one before it.
func wantInterrupted(t *testing.T, scan *begun) {
	t.Helper()

	ended := make(chan error, 1)
	go func() { ended <- scan.command.Wait() }()
	deadline := time.After(10 * time.Second)
	for {
		if err := scan.command.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Fatalf("interrupt disco: %v", err)
		}
		select {
		case err := <-ended:
			if code := scan.command.ProcessState.ExitCode(); code != exitInterrupted {
				t.Errorf("disco exited with %d and the error %v, want 130:\n%s", code, err, scan.stderr.String())
			}
			return
		case <-time.After(100 * time.Millisecond):
		case <-deadline:
			t.Fatal("disco still runs after many interrupts")
		}
	}
}

// fill writes to a pipe until it takes no more. It opens the pipe again for that,
// because the way in that disco holds must stay one on which a write waits.
func fill(t *testing.T, held *os.File) {
	t.Helper()

	pipe, err := os.OpenFile("/proc/self/fd/"+strconv.Itoa(int(held.Fd())), os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close() //nolint:errcheck // the test reads nothing from it
	if err := pipe.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := pipe.Write(make([]byte, 4096)); err != nil {
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal(err)
			}
			return
		}
	}
}

func wantGone(t *testing.T, process int) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for !errors.Is(syscall.Kill(process, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			t.Fatalf("the plugin, process %d, still runs", process)
		}
		<-time.After(10 * time.Millisecond)
	}
}

// SQLite's temporary files hold a scan's records before they are stored, so they are in
// the database's folder. Each is a file with no name left, which /proc still shows.
func TestTheTemporaryFilesOfAScan(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	t.Run("BesideTheDatabase", func(t *testing.T) {
		t.Parallel()
		wantTemporaryFilesIn(t, install(t), folder, folder)
	})
	t.Run("WhereTheUserSays", func(t *testing.T) {
		t.Parallel()

		i, chosen := install(t), t.TempDir()
		i.env = append(i.env, "SQLITE_TMPDIR="+chosen)
		wantTemporaryFilesIn(t, i, t.TempDir(), chosen)
	})
}

// wantTemporaryFilesIn scans into a database in a folder, and looks where the temporary
// files are. The scan's records are 4 MB, because SQLite writes such a file only once
// they no longer fit in its memory: measured on December 23, 2026, from about 2 MB on.
// They are few and large, because the time of a scan grows with their number.
func wantTemporaryFilesIn(t *testing.T, i *installed, database, folder string) {
	t.Helper()

	scan := i.begin(filepath.Join(i.bin, "disco"), "scan", "start", "fake", "--regions", "2", "--things", "80",
		"--profile", profileLarge, "--db", filepath.Join(database, "disco.db"))
	i.awaitRunning()
	open := filepath.Join("/proc", strconv.Itoa(scan.command.Process.Pid), "fd")
	entries, err := os.ReadDir(open)
	if err != nil {
		t.Fatal(err)
	}
	unnamed := 0
	for _, entry := range entries {
		path, err := os.Readlink(filepath.Join(open, entry.Name()))
		if err != nil || !strings.HasSuffix(path, " (deleted)") {
			continue // a file that was closed since, or one that has a name
		}
		unnamed++
		if filepath.Dir(path) != folder {
			t.Errorf("a temporary file is at %s, want one in %s", path, folder)
		}
	}
	if unnamed == 0 {
		t.Error("disco has no temporary file open, so the test shows nothing")
	}
	interrupt(t, scan)
	scan.end()
}

// docs/architecture.md, "Operations", at Configuration: a flag wins over an environment
// variable.
func TestTheEnvironmentGivesAFlagItsValue(t *testing.T) {
	t.Parallel()

	i := install(t)
	folder := t.TempDir()
	i.env = append(i.env, "DISCO_DB="+filepath.Join(folder, "environment.db"), "DISCO_OUTPUT=json")
	if run := i.want(0, "scan", "start", "fake"); !strings.HasPrefix(run.stdout, "{") {
		t.Errorf("DISCO_OUTPUT did not count: %s", run.stdout)
	}
	if run := i.want(0, "scan", "start", "fake", "--output", "table", "--db", filepath.Join(folder, "flag.db")); !strings.HasPrefix(run.stdout, "Scan 1 ") {
		t.Errorf("the flags did not count: %s", run.stdout)
	}
	for _, name := range []string{"environment.db", "flag.db"} {
		if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
			t.Error(err)
		}
	}
	i.env = append(i.env, "DISCO_QUIET=perhaps")
	i.want(exitError, "scan", "start", "fake")
	i.env = append(i.env, "DISCO_QUIET=", "DISCO_ALLOW_UNVERIFIED_PLUGINS=false")
	i.want(exitError, "scan", "start", "fake")
	i.want(0, "scan", "start", "fake", "--allow-unverified-plugins")
	i.env = append(i.env, "DISCO_ALLOW_UNVERIFIED_PLUGINS=")
	i.want(exitError, "scan", "start", "fake")
}

// A command line that cannot be carried out exits with 1, prints nothing on stdout and
// leaves no scan.
func TestACommandLineThatIsWrong(t *testing.T) {
	t.Parallel()

	i := install(t)
	for _, args := range [][]string{
		{"scna"},
		{"scan", "begin", "fake"},
		{"scan", "start"},
		{"scan", "start", "--quite", "fake"},
		{"scan", "start", "missing"},
		{"scan", "start", "fake", "other"},
		{"scan", "start", "fake", "--no-such-flag"},
		{"scan", "start", "fake", "--no-such-flag", "value"},
		{"scan", "start", "fake", "--regions", "none"},
		{"scan", "start", "fake", "--regions", "1", "--regions", "2"},
		{"scan", "start", "fake", "--fail-on", "complete"},
		{"scan", "start", "fake", "--fail-on", ""},
		{"scan", "start", "fake", "--db", i.data},
		{"scan", "start", "fake", "--db", ""},
		{"scan", "start", "fake", "--config", ""},
		{"scan", "start", "fake", "--concurrency", "0"},
		{"scan", "start", "fake", "--unit-timeout", "-1s"},
		{"scan", "start", "fake", "--output", "csv"},
		{"scan", "start", "fake", "--log-level", "loud"},
		{"scan", "start", "fake", "--log-format", "xml"},
		{"scan", "start", "fake", "--region", "no-such-region"},
	} {
		run := i.want(exitError, args...)
		if run.stdout != "" || !strings.Contains(run.stderr, "error: ") || strings.Contains(run.stderr, "\n  disco ") || strings.Contains(run.stderr, "disk I/O error") {
			t.Errorf("disco %q printed %q on stdout, and on stderr\n%s", args, run.stdout, run.stderr)
		}
	}
	// The log has the text of the database that the message leaves out.
	run := i.want(exitError, "scan", "start", "fake", "--db", i.data, "--log-level", "info")
	wantMatch(t, "stderr", run.stderr, `(?m)^time=\S+ level=INFO .*disk I/O error`)
	i.env = append(i.env, clashVariable+"=yes")
	i.want(exitError, "scan", "start", "fake")
	i.env = append(i.env, clashVariable+"=")
	if run := i.want(0, "scan", "start", "fake"); !strings.HasPrefix(run.stdout, "Scan 1 ") {
		t.Errorf("a command line that was wrong left a scan: %s", run.stdout)
	}
}

// docs/architecture.md, "CLI surface", at Provider options are generated.
func TestTheHelpListsTheProvidersOptions(t *testing.T) {
	t.Parallel()

	i := install(t)
	run := i.want(0, "scan", "start", "fake", "--help")
	for _, want := range []string{"--profile", "--things", "--fail-on", "--db", "(default 32)", "(default 5m0s)", `(default "warn")`} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("the help lacks %s:\n%s", want, run.stdout)
		}
	}
	if _, err := os.Stat(filepath.Join(i.data, "disco", "disco.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the help left a database: %v", err)
	}
	if run := i.want(0, "help", "scan", "start"); !strings.Contains(run.stdout, "--fail-on") {
		t.Errorf("disco help scan start is\n%s", run.stdout)
	}
	if run := i.want(0, "scan", "start", "--help"); strings.Contains(run.stdout, "--things") || !strings.Contains(run.stdout, "--fail-on") {
		t.Errorf("the help with no plugin is\n%s", run.stdout)
	}
	if run := i.want(exitError, "scan", "start", "missing", "--help"); !strings.Contains(run.stdout, "--fail-on") {
		t.Errorf("the help for a plugin that is not there is\n%s", run.stdout)
	}
}

// docs/architecture.md, "Operations", at What the use cases leave open: a count of the
// units and resources so far, from time to time.
func TestTheCountOfAScan(t *testing.T) {
	t.Parallel()

	said := make(chan string)
	shown := &progress{every: time.Millisecond, say: func(format string, args ...any) { said <- fmt.Sprintf(format, args...) }}
	shown.planned(1, 1930)
	var complete app.Result
	complete.Ended.Outcome, complete.Ended.Records = "Complete", 509102
	shown.settled(complete)
	shown.settled(complete)
	// A count that began before the two units were settled can come first.
	const want = "2 of 1,930 units, 1,018,204 resources"
	deadline := time.After(10 * time.Second)
	for got := ""; got != want; {
		select {
		case got = <-said:
		case <-deadline:
			t.Fatalf("the count is %q at the last, want %q", got, want)
		}
	}
	ended := make(chan struct{})
	go func() {
		shown.end()
		close(ended)
	}()
	for {
		select {
		case <-said:
		case <-ended:
			return
		}
	}
}

func TestTheWordsOfASummary(t *testing.T) {
	t.Parallel()

	counts := []app.Count{{Name: "Complete", Count: 1902}, {Name: "NotRun", Count: 8}, {Name: "NotEnabled", Count: 100}}
	if got, want := listed(counts), "1,902 complete, 8 not run, 100 not enabled"; got != want {
		t.Errorf("the counts are %q, want %q", got, want)
	}
}

func TestTheRequestsOfACommandLine(t *testing.T) {
	t.Parallel()

	options := []plugin.Option{{Name: "profile", Identity: true}, {Name: "role", Identity: true}, {Name: "partition"}}
	ask := asked{options: map[string]*texts{"profile": {"a", "b"}, "role": {"r"}, "partition": {}}}
	requests, err := ask.requests(options)
	if err != nil {
		t.Fatalf("requests gave the error %v", err)
	}
	var got []map[string]string
	for _, request := range requests {
		got = append(got, request.Options)
	}
	if want := []map[string]string{{"profile": "a", "role": "r"}, {"profile": "b", "role": "r"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("the options are %v, want %v", got, want)
	}
	ask.options["role"] = &texts{"r", "s"}
	if requests, err := ask.requests(options); err == nil {
		t.Errorf("two options that are both repeated gave %d requests and no error", len(requests))
	}
}

// The command to run a scan again has a value that reads like a switch as a value.
func TestADatabaseNamedTrue(t *testing.T) {
	t.Parallel()

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	new(asked).add(flags)
	new(globals).add(flags)
	if err := flags.Parse([]string{"--db", "true", "--allow-unverified-plugins=false"}); err != nil {
		t.Fatal(err)
	}
	if got, want := again("fake", app.Request{}, flags), "disco scan start fake --db true '--allow-unverified-plugins=false'"; got != want {
		t.Errorf("the command is %q, want %q", got, want)
	}
}

// A plugin that fails as it ends has disco exit with 1, after a scan that is kept.
func TestAPluginThatFailsAtItsEnd(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.env = append(i.env, crashVariable+"=1")
	if run := i.want(exitError, "scan", "start", "fake"); !strings.HasPrefix(run.stdout, "Scan 1 ended ") {
		t.Errorf("stdout is\n%s", run.stdout)
	}
}

// Text of an account has no control character where it is printed.
func TestTheLineOfAUnit(t *testing.T) {
	t.Parallel()

	var said string
	shown := &progress{say: func(format string, args ...any) { said = fmt.Sprintf(format, args...) }}
	var denied app.Result
	denied.Ended.Outcome = "Denied"
	denied.Unit.SubAccountId, denied.Unit.RegionId, denied.Unit.Collector.CollectorId = "1\x1b[2J", "r\x07", "c\n"
	shown.settled(denied)
	if want := "Denied  1[2J r c"; said != want {
		t.Errorf("the line is %q, want %q", said, want)
	}
}
