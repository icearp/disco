package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

// write makes a file with a text, and its folder.
func write(t *testing.T, path, text string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// docs/architecture.md, "Operations", at Configuration: a flag wins over an environment
// variable, which wins over the file.
func TestTheConfigFileGivesAFlagItsValue(t *testing.T) {
	t.Parallel()

	i := install(t)
	// With no variable and no setting, the plugin is refused.
	i.env = slices.DeleteFunc(i.env, func(variable string) bool { return strings.HasPrefix(variable, "DISCO_") })
	i.want(exitError, "scan", "start", "fake")

	folder := t.TempDir()
	i.env = append(i.env, "XDG_CONFIG_HOME="+folder)
	database := filepath.Join(folder, "from the file.db")
	write(t, filepath.Join(folder, "disco", "config.toml"),
		"db = \""+database+"\"\noutput = \"json\"\ncsv-raw = true\nquiet = true\nlog-level = \"error\"\nlog-format = \"json\"\n[plugins]\nallow-unverified = true\n")
	run := i.want(0, "scan", "start", "fake", "--regions", "2", "--profile", profileDenied)
	if !strings.HasPrefix(run.stdout, "{") || strings.Contains(run.stderr, "Denied  ") || strings.Contains(run.stderr, "WARN") {
		t.Errorf("the file's output, quiet or log-level did not count:\n%s\n%s", run.stdout, run.stderr)
	}
	if _, err := os.Stat(database); err != nil {
		t.Errorf("the file's db did not count: %v", err)
	}
	if run := i.want(0, "scan", "start", "fake", "--regions", "2", "--profile", profileDenied, "--log-level", "warn"); !strings.Contains(run.stderr, `"level":"WARN"`) {
		t.Errorf("the file's log-format did not count:\n%s", run.stderr)
	}

	// The one that gave the form is named where a command does not have it.
	i.env = append(i.env, "DISCO_OUTPUT=csv")
	wantMatch(t, "stderr", i.want(exitError, "scan", "show", "1").stderr, `DISCO_OUTPUT`)
	wantMatch(t, "stderr", i.want(exitError, "scan", "show", "1", "--output", "jsonl").stderr, `from --output`)
	if run := i.want(0, "scan", "list"); !strings.HasPrefix(run.stdout, "ScanId,") {
		t.Errorf("the variable did not win over the file:\n%s", run.stdout)
	}
	if run := i.want(0, "scan", "list", "--output", "table"); !strings.HasPrefix(run.stdout, "ScanId  ") {
		t.Errorf("the flag did not win over the variable:\n%s", run.stdout)
	}
}

// Raw CSV shows only in a cell that starts as a formula does, so this looks at the flag.
func TestTheConfigFileSetsRawCSV(t *testing.T) {
	t.Parallel()

	named := filepath.Join(t.TempDir(), "config.toml")
	write(t, named, "csv-raw = true\n")
	var g globals
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	g.add(flags)
	if err := flags.Parse([]string{"--config", named}); err != nil {
		t.Fatal(err)
	}
	if err := g.settle(flags); err != nil || !g.csvRaw {
		t.Errorf("settle gave the error %v, and csvRaw is %t, want true", err, g.csvRaw)
	}
}

// A user with no home folder has no config file, and needs none.
func TestNoHomeFolderIsNoConfigFile(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.want(0, "scan", "start", "fake")
	i.env = append(i.env, "HOME=", "XDG_CONFIG_HOME=")
	i.want(0, "scan", "list", "--log-level", "INFO", "--db", filepath.Join(i.data, "disco", "disco.db"))
}

// The user's own file is in ~/.config where XDG_CONFIG_HOME is not an absolute path. A
// link there whose file is gone is no file that need not be there.
func TestTheUsersOwnConfigFile(t *testing.T) {
	t.Parallel()

	i, home := install(t), t.TempDir()
	i.want(0, "scan", "start", "fake")
	own := filepath.Join(home, ".config", "disco", "config.toml")
	write(t, own, "output = \"json\"\n")
	i.env = append(i.env, "HOME="+home)
	for _, folder := range []string{"", "a/relative/one"} {
		i.env = append(i.env, "XDG_CONFIG_HOME="+folder)
		if run := i.want(0, "scan", "list"); !strings.HasPrefix(run.stdout, "[") {
			t.Errorf("with XDG_CONFIG_HOME=%q the file in ~/.config did not count:\n%s", folder, run.stdout)
		}
	}
	if err := os.Rename(own, own+".away"); err != nil {
		t.Fatal(err)
	}
	i.want(0, "scan", "list")
	if err := os.Symlink("gone.toml", own); err != nil {
		t.Fatal(err)
	}
	i.want(exitError, "scan", "list")
	folder := filepath.Dir(own)
	if err := os.Rename(folder, folder+".away"); err != nil {
		t.Fatal(err)
	}
	i.want(0, "scan", "list")
	if err := os.Symlink("gone", folder); err != nil {
		t.Fatal(err)
	}
	i.want(exitError, "scan", "list")
}

// The same section: --config names another file, which must be there. The command to run
// a scan again names it too.
func TestAConfigFileThatIsNamed(t *testing.T) {
	t.Parallel()

	i := install(t)
	named := filepath.Join(t.TempDir(), "other.toml")
	i.want(exitError, "scan", "start", "fake", "--config", named)
	write(t, named, "output = \"json\"\n")
	run := i.want(exitExpired, "scan", "start", "fake", "--regions", "2", "--profile", profileExpired, "--config", named)
	if command := printed(t, run.stderr); !strings.HasPrefix(run.stdout, "{") || !strings.HasSuffix(command, " --config "+named) {
		t.Errorf("disco printed %q and the command %q", run.stdout, command)
	}
	i.env = append(i.env, "DISCO_CONFIG="+named)
	if run := i.want(0, "scan", "list"); !strings.HasPrefix(run.stdout, "[") {
		t.Errorf("DISCO_CONFIG did not count:\n%s", run.stdout)
	}
}

// A file with a setting that disco does not know, or cannot take, is an error, so that a
// slip never leaves a setting off.
func TestAConfigFileThatIsWrong(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.want(0, "scan", "start", "fake")
	path := filepath.Join(t.TempDir(), "config.toml")
	write(t, path, "output = \"csv\"\n")
	wantMatch(t, "stderr", i.want(exitError, "scan", "show", "1", "--config", path).stderr, regexp.QuoteMeta(path))
	write(t, path, "slip = 1\n")
	if run := i.want(exitError, "scan", "start", "fake", "--help", "--config", path); !strings.Contains(run.stdout, "--fail-on") {
		t.Errorf("a wrong config file keeps the help from the user:\n%s", run.stdout)
	}
	write(t, path, "log-level = \"loud\"\n")
	i.want(exitError, "scan", "list", "--config", path, "--log-level", "info")
	for text, names := range map[string]string{
		"quiet = true\nlog-lvel = \"info\"\n":                                        `line 2: .*"log-lvel"`,
		"\nQuiet = true\n":                                                           `line 2: .*"Quiet"`,
		"[plugins]\nallow-unverified = false\nALLOW-UNVERIFIED = true\n":             `line 3: .*"ALLOW-UNVERIFIED"`,
		"[Plugins]\nallow-unverified = true\n":                                       `line 1: .*"Plugins"`,
		"quiet = true\n[[plugins]]\n":                                                `line 2: `,
		"\"plugins.allow-unverified\" = true\n[plugins]\nallow-unverified = false\n": `line 1: .*"plugins.allow-unverified"`,
		"db = \"a.db\"\n[quiet.x]\ny = 1\n":                                          `line 2: .*quiet`,
		"quiet = true\ndb = \"~/disco.db\"\n":                                        `line 2: .*db .*"~/disco.db"`,
		"plugins = []\n":                                                             `line 1: `,
		"\"a\\u001b\" = 1\n\"a\\u001b\" = 2\n":                                       `: `,
		"[plugins]\nallow = true\n":                                                  `line 2: .*"allow" in the section \[plugins\]`,
		"plugins = true\n":                                                           `line 1: `,
		"db = \"a.db\n":                                                              `line 1: `,
		"quiet = true\nquiet = false\n":                                              `: .*quiet`,
		"quiet = \"true\"\n":                                                         `line 1: .*quiet`,
		"db = 3\n":                                                                   `line 1: .*db`,
		"log-level = \"loud\"\n":                                                     `line 1: .*log-level .*"loud"`,
		"[plugins]\nallow-unverified = \"true\"\n":                                   `line 2: .*plugins.allow-unverified`,
	} {
		write(t, path, text)
		run := i.want(exitError, "scan", "list", "--config", path)
		if run.stdout != "" {
			t.Errorf("with %q disco printed %q", text, run.stdout)
		}
		wantMatch(t, "stderr", run.stderr, names)
		if strings.Contains(run.stderr, "struct") || strings.Contains(run.stderr, "\x1b") {
			t.Errorf("with %q the message has a name of the code, or a control character:\n%q", text, run.stderr)
		}
	}
}
