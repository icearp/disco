package app_test

import (
	"bytes"
	"crypto/ecdsa"
	sha2 "crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/release"
	"github.com/icearp/disco/internal/release/releasetest"
	"github.com/icearp/disco/plugin"
)

// installed is a plugin folder with the test's plugin in it, as fake and as other.
type installed struct {
	app.Plugins

	log     *bytes.Buffer
	ran     string
	warned  []string
	reasons []error
}

// install makes the folder. The plugin inherits the environment that the test sets, so
// a test that calls it runs alone.
func install(t *testing.T) *installed {
	t.Helper()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	made := &installed{log: &bytes.Buffer{}, ran: filepath.Join(t.TempDir(), "ran")}
	t.Setenv(ranVariable, made.ran)
	made.Plugins = app.Plugins{
		// A command that a message prints has to quote this path.
		Folder: filepath.Join(t.TempDir(), "the plugins"), AllowUnverified: true,
		Warn: func(key, executable string, reason error) {
			made.warned = append(made.warned, key+" "+executable)
			made.reasons = append(made.reasons, reason)
		},
		Redact: func(_, text string) string { return strings.ReplaceAll(text, "hunter2", "[gone]") },
		Log:    slog.New(slog.NewTextHandler(made.log, nil)),
	}
	if err := os.Mkdir(made.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"fake", "other"} {
		folder := filepath.Join(made.Folder, "disco-"+key)
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(self, filepath.Join(folder, "disco-"+key)); err != nil {
			t.Fatal(err)
		}
	}
	return made
}

// neverRan fails the test where the plugin's executable was started.
func (i *installed) neverRan(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(i.ran); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the plugin ran: looking for what it leaves gave the error %v", err)
	}
}

// docs/architecture.md, "Decisions", at Unverified plugins: with the setting on, the
// plugin runs, after a warning that names it.
//
//nolint:paralleltest // the plugin inherits the environment that the test sets
func TestAnUnverifiedPluginRunsWhenAllowed(t *testing.T) {
	plugins := install(t)
	warnedBefore := false
	warn := plugins.Warn
	plugins.Warn = func(key, executable string, reason error) {
		_, err := os.Stat(plugins.ran)
		warnedBefore = errors.Is(err, fs.ErrNotExist)
		warn(key, executable, reason)
	}
	running, err := plugins.Start(t.Context(), "fake")
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}
	if name := running.Provider.Descriptor().ServiceProviderName; name != "Fake" {
		t.Errorf("the plugin describes the provider %q", name)
	}
	executable := filepath.Join(plugins.Folder, "disco-fake", "disco-fake")
	content, err := os.ReadFile(executable) //nolint:gosec // the test's own link
	if err != nil {
		t.Fatal(err)
	}
	sum := sha2.Sum256(content)
	if want := hex.EncodeToString(sum[:]); running.SHA256 != want {
		t.Errorf("the plugin's SHA-256 is %s, want %s", running.SHA256, want)
	}
	if err := running.Close(t.Context()); err != nil {
		t.Errorf("Close gave the error %v", err)
	}
	if running.Version != "" {
		t.Errorf("the plugin has the version %q, and nothing states one", running.Version)
	}
	if len(plugins.warned) != 1 || plugins.warned[0] != "fake "+executable || !errors.Is(plugins.reasons[0], app.ErrNoManifest) || !warnedBefore {
		t.Errorf("the warnings are %q, the first before the start: %t", plugins.warned, warnedBefore)
	}
}

// docs/architecture.md, "Installing and verifying a plugin", at Check at each start: a
// plugin whose signed manifest names its executable runs with no setting and no warning.
//
//nolint:paralleltest // the plugin inherits the environment that the test sets
func TestAFirstPartyPluginRuns(t *testing.T) {
	plugins, key, manifest := signed(t)
	releasetest.WriteManifest(t, filepath.Join(plugins.Folder, "disco-fake"), manifest, key)
	running, err := plugins.Start(t.Context(), "fake")
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}
	if err := running.Close(t.Context()); err != nil {
		t.Errorf("Close gave the error %v", err)
	}
	if running.Version != "1.2.3" || len(plugins.warned) > 0 {
		t.Errorf("the plugin has the version %q, and the warnings are %q", running.Version, plugins.warned)
	}
}

// signed is install with unverified plugins refused, a key that is trusted, and the
// manifest that names the executable of the plugin fake.
func signed(t *testing.T) (*installed, *ecdsa.PrivateKey, release.Manifest) {
	t.Helper()
	plugins := install(t)
	key := releasetest.Key(t)
	plugins.AllowUnverified, plugins.Keys = false, app.Keys{&key.PublicKey}
	executable, err := os.ReadFile(filepath.Join(plugins.Folder, "disco-fake", "disco-fake"))
	if err != nil {
		t.Fatal(err)
	}
	return plugins, key, releasetest.Manifest("fake", "1.2.3", nil, executable)
}

// docs/architecture.md, "Build order", step 4: an installed plugin whose executable was
// replaced, and a plugin with no signed manifest, are each refused at start by default,
// and run after a warning when unverified plugins are allowed.
//
//nolint:paralleltest // the plugin inherits the environment that the test sets
func TestAPluginThatIsNotFirstParty(t *testing.T) {
	plugins, key, manifest := signed(t)
	folder := filepath.Join(plugins.Folder, "disco-fake")
	of := func(change func(*release.Manifest)) release.Manifest {
		changed := manifest
		changed.Archives = slices.Clone(manifest.Archives)
		change(&changed)
		return changed
	}
	replaced := of(func(m *release.Manifest) { m.Archives[0].ExecutableSHA256 = strings.Repeat("a", 64) })
	for name, wrong := range map[string]struct {
		manifest release.Manifest
		key      *ecdsa.PrivateKey
		want     error
		version  string
	}{
		"Replaced":           {replaced, key, app.ErrReplaced, ""},
		"ReplacedNotSigned":  {replaced, nil, app.ErrReplaced, ""},
		"NotSigned":          {manifest, nil, app.ErrNotSigned, "1.2.3"},
		"AnotherKey":         {manifest, releasetest.Key(t), release.ErrSignature, "1.2.3"},
		"OfAnotherPlugin":    {of(func(m *release.Manifest) { m.Name = "other" }), key, app.ErrOtherName, ""},
		"OfAnotherMachine":   {of(func(m *release.Manifest) { m.Archives[0].Arch = "z80" }), key, release.ErrPlatform, ""},
		"NotAWholeManifest":  {of(func(m *release.Manifest) { m.Version = "new" }), key, release.ErrManifest, ""},
		"OfAnotherAndNoSign": {of(func(m *release.Manifest) { m.Name = "other" }), nil, app.ErrOtherName, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.Remove(filepath.Join(folder, "manifest.json.sig")); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			releasetest.WriteManifest(t, folder, wrong.manifest, wrong.key)
			plugins.AllowUnverified, plugins.warned, plugins.reasons = false, nil, nil
			if err := os.Remove(plugins.ran); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			if _, err := plugins.Start(t.Context(), "fake"); !errors.Is(err, app.ErrUnverifiedPlugin) || !errors.Is(err, wrong.want) {
				t.Errorf("Start gave the error %v, want app.ErrUnverifiedPlugin and %v", err, wrong.want)
			}
			plugins.neverRan(t)
			plugins.AllowUnverified = true
			running, err := plugins.Start(t.Context(), "fake")
			if err != nil {
				t.Fatalf("Start with unverified plugins allowed gave the error %v", err)
			}
			if err := running.Close(t.Context()); err != nil {
				t.Errorf("Close gave the error %v", err)
			}
			if strings.Contains(plugins.reasons[0].Error(), "\n") {
				t.Errorf("the warning takes more than one line:\n%v", plugins.reasons[0])
			}
			if running.Version != wrong.version || len(plugins.reasons) != 1 || !errors.Is(plugins.reasons[0], wrong.want) {
				t.Errorf("the plugin has the version %q, want %q, and the warnings give %v", running.Version, wrong.version, plugins.reasons)
			}
		})
	}
}

// The same decision: without the setting, a plugin that cannot be verified is refused.
//
//nolint:paralleltest // the plugin inherits the environment that the test sets
func TestAPluginThatIsRefusedBeforeItRuns(t *testing.T) {
	plugins := install(t)
	refused := plugins.Plugins
	refused.AllowUnverified = false
	if _, err := refused.Start(t.Context(), "fake"); !errors.Is(err, app.ErrUnverifiedPlugin) {
		t.Errorf("Start gave the error %v, want app.ErrUnverifiedPlugin", err)
	}
	if _, err := plugins.Start(t.Context(), "missing"); !errors.Is(err, app.ErrNoPlugin) {
		t.Errorf("Start of a plugin that is not there gave the error %v, want app.ErrNoPlugin", err)
	}
	for _, key := range []string{"", "../disco-fake/disco-fake", "fake/", "Fake", ".", "fake-", "-fake"} {
		if _, err := plugins.Start(t.Context(), key); !errors.Is(err, app.ErrPluginKey) {
			t.Errorf("Start with the key %q gave the error %v, want app.ErrPluginKey", key, err)
		}
	}
	plugins.neverRan(t)
	if len(plugins.warned) > 0 {
		t.Errorf("a plugin that did not run was warned of: %q", plugins.warned)
	}
}

// docs/architecture.md, "Provider contract": the core runs a plugin only when the major
// number of its contract version matches.
func TestAPluginOfAnotherContractIsRefused(t *testing.T) {
	plugins := install(t)
	t.Setenv(contractVariable, "1.0")
	if _, err := plugins.Start(t.Context(), "fake"); !errors.Is(err, app.ErrNewerContract) {
		t.Errorf("Start of a plugin that speaks 1.0 gave the error %v, want app.ErrNewerContract", err)
	}
	for _, version := range []string{"", "x", "0", "0.x", "0.1.0", "1.0.0", "00.1", "\x1b[1m0\x1b[0m.1"} {
		t.Setenv(contractVariable, version)
		if _, err := plugins.Start(t.Context(), "fake"); !errors.Is(err, app.ErrNoContract) {
			t.Errorf("Start of a plugin that speaks %q gave the error %v, want app.ErrNoContract", version, err)
		}
	}
	t.Setenv(contractVariable, "0.99")
	running, err := plugins.Start(t.Context(), "fake")
	if err != nil {
		t.Fatalf("Start of a plugin with another minor number gave the error %v", err)
	}
	if err := running.Close(t.Context()); err != nil {
		t.Errorf("Close gave the error %v", err)
	}
}

// docs/architecture.md, "Distribution and trust": the core says which side to upgrade.
// The core speaks 0 now, which no plugin can be older than, so the test gives it 2.
func TestWhichSideOfTheContractIsOlder(t *testing.T) {
	t.Parallel()

	for stated, want := range map[string]error{
		"2.0": nil, "2.7": nil, "1.9": app.ErrOlderContract, "0.1": app.ErrOlderContract, "3.0": app.ErrNewerContract,
		"99999999999999999999.0": app.ErrNewerContract,
	} {
		if err := app.CheckContract("fake", stated, 2); !errors.Is(err, want) {
			t.Errorf("a plugin that speaks %s gave the error %v, want %v", stated, err, want)
		}
	}
}

// A refused plugin has already run, so what it started must go with it.
func TestARefusedPluginIsGone(t *testing.T) {
	plugins := install(t)
	t.Setenv(contractVariable, "1.0")
	t.Setenv(childVariable, "yes")
	if _, err := plugins.Start(t.Context(), "fake"); !errors.Is(err, app.ErrNewerContract) {
		t.Fatalf("Start gave the error %v, want app.ErrNewerContract", err)
	}
	ran, err := os.ReadFile(plugins.ran)
	if err != nil {
		t.Fatal(err)
	}
	processes := strings.Fields(string(ran))
	if len(processes) != 2 {
		t.Fatalf("the plugin named the processes %q, want its own and one more", processes)
	}
	for _, process := range processes {
		id, err := strconv.Atoi(process)
		if err != nil {
			t.Fatal(err)
		}
		// The system collects the exit of a process whose parent is gone a moment later.
		deadline := time.Now().Add(10 * time.Second)
		for !errors.Is(syscall.Kill(id, 0), syscall.ESRCH) {
			if time.Now().After(deadline) {
				t.Fatalf("the process %d, of %q, still runs", id, processes)
			}
			<-time.After(10 * time.Millisecond)
		}
	}
}

// .claude/rules/error-messages.instructions.md: text that came from a plugin passes
// through the redactor before a message shows it.
func TestARefusalShowsNoSecretOfThePlugin(t *testing.T) {
	plugins := install(t)
	for variable, refusal := range map[string]error{contractVariable: app.ErrNoContract, keyVariable: app.ErrOtherKey} {
		t.Run(variable, func(t *testing.T) {
			t.Setenv(variable, "hun\x1b[36mter2")
			_, err := plugins.Start(t.Context(), "fake")
			if !errors.Is(err, refusal) {
				t.Fatalf("Start gave the error %v, want %v", err, refusal)
			}
			if strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "[gone]") {
				t.Errorf("the error shows what the plugin sent: %v", err)
			}
		})
	}
}

// What is at a plugin's path need not be a program. None of these runs, and none keeps
// Start waiting, as a pipe would that nobody writes to.
//
//nolint:paralleltest // the plugin inherits the environment that the test sets
func TestAFileThatIsNoPlugin(t *testing.T) {
	plugins := install(t)
	at := func(key string) string {
		path := filepath.Join(plugins.Folder, "disco-"+key, "disco-"+key)
		if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if err := os.Mkdir(at("folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(at("pipe"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"folder", "pipe"} {
		if _, err := plugins.Start(t.Context(), key); !errors.Is(err, app.ErrNoPlugin) {
			t.Errorf("Start of a %s gave the error %v, want app.ErrNoPlugin", key, err)
		}
	}

	// The message prints the command that mends this one, so the test runs it.
	plain := at("plain")
	// Others may run it, and its owner may not.
	if err := os.WriteFile(plain, []byte("#!/bin/sh\nexit 1\n"), 0o601); err != nil { //nolint:gosec // what is tested
		t.Fatal(err)
	}
	_, err := plugins.Start(t.Context(), "plain")
	if !errors.Is(err, app.ErrNotExecutable) {
		t.Fatalf("Start of a file that is not executable gave the error %v, want app.ErrNotExecutable", err)
	}
	_, command, _ := strings.Cut(err.Error(), "; run ")
	if out, err := exec.CommandContext(t.Context(), "sh", "-c", command).CombinedOutput(); err != nil { //nolint:gosec // running the command is the test
		t.Fatalf("sh could not run %q: %v: %s", command, err, out)
	}
	if _, err := plugins.Start(t.Context(), "plain"); err == nil || errors.Is(err, app.ErrNotExecutable) {
		t.Errorf("after the command, Start gave the error %v, want one of a plugin that ran and ended", err)
	}

	if os.Getuid() == 0 {
		return // the superuser can read every file
	}
	if err := os.Chmod(plain, 0o100); err != nil { //nolint:gosec // a program that its user cannot read
		t.Fatal(err)
	}
	if _, err := plugins.Start(t.Context(), "plain"); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Start of a file that cannot be read gave the error %v, want fs.ErrPermission", err)
	}
}

//nolint:paralleltest // the plugin inherits the environment that the test sets
func TestAPluginUnderAnotherKeyIsRefused(t *testing.T) {
	plugins := install(t)
	if _, err := plugins.Start(t.Context(), "other"); !errors.Is(err, app.ErrOtherKey) {
		t.Errorf("Start gave the error %v, want app.ErrOtherKey", err)
	}
}

// docs/architecture.md, "Operations", at Logging: what a plugin writes to stderr passes
// through the redactor into the log.
func TestThePluginsStderrIsRedactedIntoTheLog(t *testing.T) {
	plugins := install(t)
	// The long line ends in the middle of a word that would be redacted, had it been
	// cut there and not left out.
	long := strings.Repeat("x", 64<<10-3) + "hunter2"
	t.Setenv(stderrVariable, "first hunter2\n\n"+long+"\n\x1b[1;36mhun\x1b[0mter2\x1b]8;;x\x1b\\\tcoloured\nlast hunter2")
	running, err := plugins.Start(t.Context(), "fake")
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}
	if err := running.Close(t.Context()); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	logged := plugins.log.String()
	for _, want := range []string{
		`level=WARN msg="first [gone]" plugin=fake`, `level=WARN msg="[gone] coloured" plugin=fake`, `level=WARN msg="last [gone]" plugin=fake`, "limitBytes=65536",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("the log lacks %q", want)
		}
	}
	if lines := strings.Count(logged, "\n"); lines != 4 {
		t.Errorf("the log has %d lines, want 4", lines)
	}
	if strings.Contains(logged, "hun") || strings.Contains(logged, "xxx") {
		t.Error("the log holds a part of what should be left out")
	}
}

// A line that a plugin did not finish before it was killed, or before it failed, can end
// in the middle of a secret, where no rule finds it. The log then says that it was left
// out.
func TestALineThatAPluginDidNotFinish(t *testing.T) {
	for name, variables := range map[string]map[string]string{
		"Refused": {contractVariable: "1.0"},
		"Died":    {dieVariable: "yes"},
	} {
		t.Run(name, func(t *testing.T) {
			plugins := install(t)
			t.Setenv(stderrVariable, "whole hunter2\ncut hun")
			for variable, value := range variables {
				t.Setenv(variable, value)
			}
			if _, err := plugins.Start(t.Context(), "fake"); err == nil {
				t.Fatal("Start gave no error")
			}
			logged := plugins.log.String()
			if !strings.Contains(logged, `msg="whole [gone]"`) || strings.Contains(logged, "hun") {
				t.Errorf("the log does not hold the whole line alone:\n%s", logged)
			}
			if lines := strings.Count(logged, "\n"); lines != 2 {
				t.Errorf("the log has %d lines, want 2: the whole line, and that one was left out", lines)
			}
		})
	}
}

// The rules of a scanner find a secret by the words around it and by its own form, and a colour can
// break either: before it, in it or after it, with a word joined to it. The keys are made
// up.
func TestAColouredSecretStaysOutOfTheLog(t *testing.T) {
	t.Parallel()

	forms := regexp.MustCompile(`ghp_[A-Za-z0-9]{36}|\bnpm_[A-Za-z0-9]{36}\b`)
	besideSecret := regexp.MustCompile(`\bAKIA[A-Z0-9]{16}\b`)
	rules := func(_, text string) string {
		if strings.Contains(text, " secret=") {
			text = besideSecret.ReplaceAllString(text, "[gone]")
		}
		return forms.ReplaceAllString(text, "[gone]")
	}
	hidden := func(line, secret string) {
		t.Helper()
		if shown := app.Readable(line, rules); strings.Contains(shown, secret) || !strings.Contains(shown, "[gone]") {
			t.Errorf("%q is logged as %q", line, shown)
		}
	}
	const (
		token  = "ghp_" + "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3zA5" // known by its form
		word   = "npm_" + "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3zA5" // known only as a word of its own
		half   = "AKIA" + "Q3EGR7XWZN2LMT5V"                     // known only as a word, and beside a secret
		beside = " secret=" + "kJ8sD2fG5hK1lZ9xC4vB7nM0qW3eR6tY" + "uI8oP5aS"
	)
	for _, sequence := range []string{"\x1b[36m", "\u009b1m", "\x1b[40G", "\x1b]8;;x\x1b\\", "\x1bM"} {
		for _, secret := range []string{token, word} {
			for at := range len(secret) + 1 {
				broken := secret[:at] + sequence + secret[at:]
				hidden(broken, secret)
				hidden("word "+sequence+broken+sequence+" word", secret)
			}
			hidden("word"+sequence+secret+sequence+"word", secret)
		}
		hidden(sequence+half+sequence+beside, half)
		hidden("word"+sequence+half+sequence+"word"+beside, half)
	}
}

// Close can be called again, and from two places at once: at the end of a scan and at
// an interrupt.
func TestAPluginIsClosedTwiceAtOnce(t *testing.T) {
	plugins := install(t)
	t.Setenv(stderrVariable, "last")
	running, err := plugins.Start(t.Context(), "fake")
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}
	var closing sync.WaitGroup
	for range 4 {
		closing.Go(func() {
			if err := running.Close(t.Context()); err != nil {
				t.Errorf("Close gave the error %v", err)
			}
		})
	}
	closing.Wait()
	if lines := strings.Count(plugins.log.String(), "\n"); lines != 1 {
		t.Errorf("the log has %d lines, want 1", lines)
	}
}

// The core states its major number apart from go.mod, so the two must agree.
func TestTheContractVersionIsTheOneInGoMod(t *testing.T) {
	t.Parallel()

	out, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Version}}", "github.com/icearp/disco/plugin").Output()
	if err != nil {
		t.Fatalf("go list gave the error %v", err)
	}
	major, _, _ := strings.Cut(strings.TrimPrefix(string(out), "v"), ".")
	if major != app.ContractMajor() {
		t.Errorf("go.mod has the contract at %s, and the core speaks %s", strings.TrimSpace(string(out)), app.ContractMajor())
	}
}

// optioned is a provider with the options.
type optioned struct {
	plugin.Provider

	options []plugin.Option
}

func (o optioned) Descriptor() plugin.Descriptor { return plugin.Descriptor{Options: o.options} }

// An option becomes a flag of disco and its help is printed, so neither can be any text.
func TestTheOptionsOfAPlugin(t *testing.T) {
	t.Parallel()

	good := app.Plugin{Provider: optioned{options: []plugin.Option{{Name: "tenant-id", Help: "the \x1b[31mtenant"}}}}
	options, err := good.Options()
	if err != nil {
		t.Fatalf("Options gave the error %v", err)
	}
	if len(options) != 1 || strings.Contains(options[0].Help, "\x1b") {
		t.Errorf("the options are %+v", options)
	}
	for _, name := range []string{"", "Tenant", "a b", "-x", "a=b"} {
		wrong := app.Plugin{Provider: optioned{options: []plugin.Option{{Name: name}}}}
		if _, err := wrong.Options(); !errors.Is(err, app.ErrOptionName) {
			t.Errorf("the option %q gave the error %v, want ErrOptionName", name, err)
		}
	}
}
