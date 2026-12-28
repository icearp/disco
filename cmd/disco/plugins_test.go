package main

import (
	"crypto/ecdsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/release/releasetest"
)

// firstParty is install with no plugin in the folder, with unverified plugins refused, and
// with a key that disco trusts.
func firstParty(t *testing.T) (*installed, *ecdsa.PrivateKey) {
	t.Helper()
	i := install(t)
	if err := os.RemoveAll(filepath.Join(i.data, "disco", "plugins")); err != nil {
		t.Fatal(err)
	}
	key := releasetest.Key(t)
	public, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	i.env = append(i.env, "DISCO_ALLOW_UNVERIFIED_PLUGINS=false", keyVariable+"="+base64.StdEncoding.EncodeToString(public))
	return i, key
}

// self returns a release of the fake plugin whose executable is the test binary.
func self(t *testing.T, version string, key *ecdsa.PrivateKey) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.ReadFile(path) //nolint:gosec // the test binary
	if err != nil {
		t.Fatal(err)
	}
	return releasetest.Release(t, "fake", version, string(executable), key)
}

// list returns what service-provider list prints as JSON.
func (i *installed) list() []map[string]any {
	i.t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal([]byte(i.want(0, "service-provider", "list", "--output", "json").stdout), &rows); err != nil {
		i.t.Fatal(err)
	}
	return rows
}

// docs/architecture.md, "Build order", step 4, and "CLI surface": a release installs from a
// file, and a scan then runs with the plugin and without the setting for unverified ones.
func TestInstallScanAndUninstall(t *testing.T) {
	t.Parallel()

	i, key := firstParty(t)
	if rows := i.list(); rows == nil || len(rows) != 0 {
		t.Errorf("with no plugin, the list is %v, want an empty one", rows)
	}
	i.want(exitError, "scan", "start", "fake")
	i.want(0, "install", "fake", "--from", self(t, "1.2.3", key))
	run := i.want(0, "scan", "start", "fake", "--regions", "1")
	if strings.Contains(run.stderr, "warning: the plugin") {
		t.Errorf("a first-party plugin was warned of:\n%s", run.stderr)
	}
	wantMatch(t, "scan show", i.want(0, "scan", "show", "1").stdout, `(?m)^PluginVersion +1\.2\.3$`)

	executable := filepath.Join(i.data, "disco", "plugins", "disco-fake", "disco-fake")
	want := map[string]any{
		"Key": "fake", "Version": "1.2.3", "Verified": true, "Source": "icearp/disco-fake", "Reason": nil, "Executable": executable,
	}
	rows := i.list()
	if len(rows) != 1 {
		t.Fatalf("the list is %v, want one plugin", rows)
	}
	if sum, ok := rows[0]["SHA256"].(string); !ok || len(sum) != 64 {
		t.Errorf("the SHA256 is %v", rows[0]["SHA256"])
	}
	delete(rows[0], "SHA256")
	if !reflect.DeepEqual(rows[0], want) {
		t.Errorf("the list has %v, want %v", rows[0], want)
	}
	wantMatch(t, "service-provider list", i.want(0, "service-provider", "list").stdout, `^Key +Version +Verified +Source\nfake +1\.2\.3 +yes +icearp/disco-fake\n$`)

	i.want(0, "uninstall", "fake")
	if len(i.list()) != 0 {
		t.Error("the plugin is still in the list")
	}
	i.want(0, "scan", "show", "1")
	i.want(exitError, "uninstall", "fake")
}

// docs/architecture.md, "Installing and verifying a plugin", at Downgrade, and "CLI
// surface": upgrade does all replacing.
func TestInstallAndUpgradeCommands(t *testing.T) {
	t.Parallel()

	i, key := firstParty(t)
	of := func(version string) string { return releasetest.Release(t, "zoo", version, "program "+version, key) }
	version := func(want string) {
		t.Helper()
		wantMatch(t, "service-provider show", i.want(0, "service-provider", "show", "zoo").stdout, `(?m)^Version +`+strings.ReplaceAll(want, ".", `\.`)+`$`)
	}
	i.want(exitError, "upgrade", "zoo", "--from", of("1.0.0"))
	i.want(0, "install", "zoo", "--from", of("1.0.0"))
	i.want(exitError, "install", "zoo", "--from", of("1.1.0"))
	version("1.0.0")
	i.want(0, "upgrade", "zoo", "--from", of("1.1.0"))
	version("1.1.0")
	wantMatch(t, "disco upgrade", i.want(0, "upgrade", "zoo", "--from", of("1.1.0")).stderr, `already`)
	i.want(exitError, "upgrade", "zoo", "--from", of("1.0.0"))
	version("1.1.0")
	i.want(0, "upgrade", "zoo", "--from", of("1.0.0"), "--allow-downgrade")
	version("1.0.0")

	for _, wrong := range [][]string{
		{"install"},
		{"install", "zoo"},
		{"install", "zoo", "farm", "--from", "x"},
		{"install", "farm", "--from", ""},
		{"install", "farm", "--from", "missing.tar.gz"},
		{"upgrade"},
		{"upgrade", "zoo"},
		{"uninstall"},
		{"uninstall", "zoo", "farm"},
		{"service-provider", "show"},
		{"service-provider", "show", "farm"},
		{"service-provider", "show", "zoo", "--output", "csv"},
	} {
		if run := i.want(exitError, wrong...); run.stdout != "" || !strings.Contains(run.stderr, "error: ") {
			t.Errorf("disco %q printed %q on stdout and on stderr\n%s", wrong, run.stdout, run.stderr)
		}
	}
	version("1.0.0")
	// "disco upgrade with no key is an error that says how to upgrade a plugin and how to
	// upgrade disco itself."
	bare := i.want(exitError, "upgrade").stderr
	wantMatch(t, "disco upgrade", bare, `disco upgrade aws`)
	wantMatch(t, "disco upgrade", bare, `upgrade disco itself`)
}

// docs/architecture.md, "Build order", step 4: a plugin whose executable was replaced is
// refused at start by default, and runs after a warning when unverified plugins are
// allowed. The list says that it is not verified, and show says why.
func TestAReplacedPlugin(t *testing.T) {
	t.Parallel()

	i, key := firstParty(t)
	i.want(0, "install", "fake", "--from", self(t, "1.2.3", key))
	executable := filepath.Join(i.data, "disco", "plugins", "disco-fake", "disco-fake")
	file, err := os.OpenFile(executable, os.O_APPEND|os.O_WRONLY, 0) //nolint:gosec // the test installed it
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString("x")
	if err = errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	refused := i.want(exitError, "scan", "start", "fake")
	if _, err := os.Stat(filepath.Join(i.data, "disco", "disco.db")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused plugin left a database: %v", err)
	}
	wantMatch(t, "the refusal", refused.stderr, `disco upgrade fake`)
	wantMatch(t, "the refusal", refused.stderr, `--allow-unverified-plugins`)
	wantMatch(t, "service-provider list", i.want(0, "service-provider", "list").stdout, `(?m)^fake +- +no +icearp/disco-fake$`)
	shown := i.want(0, "service-provider", "show", "fake").stdout
	wantMatch(t, "service-provider show", shown, `(?m)^Verified +no$`)
	wantMatch(t, "service-provider show", shown, `(?m)^Reason +\w`)
	run := i.want(0, "scan", "start", "fake", "--regions", "1", "--allow-unverified-plugins")
	wantMatch(t, "the scan", run.stderr, `(?m)^warning: the plugin fake `)

	i.want(0, "upgrade", "fake", "--from", self(t, "1.2.3", key))
	i.want(0, "scan", "start", "fake", "--regions", "1")

	// Each message names the command that then works, also that of a signature by a key
	// which this disco does not trust.
	releasetest.Write(t, filepath.Join(filepath.Dir(executable), "manifest.json.sig"), []byte("of a retired key"))
	wantMatch(t, "the refusal", i.want(exitError, "scan", "start", "fake").stderr, `run disco upgrade fake`)
	i.want(0, "upgrade", "fake", "--from", self(t, "1.2.3", key))
	releasetest.Write(t, filepath.Join(filepath.Dir(executable), "manifest.json"), []byte("{"))
	wantMatch(t, "the refusal", i.want(exitError, "scan", "start", "fake").stderr, `run disco uninstall fake and then disco install fake`)
	archive := self(t, "1.2.3", key)
	wantMatch(t, "disco upgrade", i.want(exitError, "upgrade", "fake", "--from", archive).stderr, `run disco upgrade fake --allow-downgrade --from `+regexp.QuoteMeta(archive))
	i.want(0, "upgrade", "fake", "--allow-downgrade", "--from", archive)
	if err := os.Remove(executable); err != nil {
		t.Fatal(err)
	}
	wantMatch(t, "the refusal", i.want(exitError, "scan", "start", "fake").stderr, `run disco upgrade fake`)
	i.want(0, "upgrade", "fake", "--from", self(t, "1.2.3", key))
	i.want(0, "uninstall", "fake")
	wantMatch(t, "the refusal", i.want(exitError, "scan", "start", "fake").stderr, `run disco install fake`)
	i.want(0, "install", "fake", "--from", self(t, "1.2.3", key))
}

// docs/architecture.md, "Operations", at Network: disco installs over the proxy that the
// environment names.
func TestInstallOverAProxy(t *testing.T) {
	t.Parallel()

	i, key := firstParty(t)
	site := releasetest.NewSite(t)
	i.env = append(i.env, "HTTPS_PROXY="+site.Proxy, "NO_PROXY=", "SSL_CERT_FILE="+site.Certificate)
	site.Publish(t, "icearp/disco-fake", "1.0.0", self(t, "1.0.0", key))
	wantMatch(t, "disco install", i.want(0, "install", "fake").stderr, `^Downloading 1\.0\.0 from https://github\.com/icearp/disco-fake\nThe plugin fake 1\.0\.0 is installed\.\n$`)
	i.want(0, "scan", "start", "fake", "--regions", "1")
	site.Publish(t, "icearp/disco-fake", "1.0.1", self(t, "1.0.1", key))
	i.want(0, "upgrade", "fake")
	wantMatch(t, "service-provider list", i.want(0, "service-provider", "list").stdout, `(?m)^fake +1\.0\.1 +yes +icearp/disco-fake$`)
	wantMatch(t, "disco upgrade", i.want(0, "upgrade", "fake").stderr, `^The plugin fake 1\.0\.1 is already installed`)
	i.want(exitError, "upgrade", "fake", "--version", "1.0.0", "--from", "x")
	i.want(exitError, "upgrade", "fake", "--version", "")
	wantMatch(t, "disco upgrade", i.want(exitError, "upgrade", "fake", "--version", "1.0.0").stderr, `run disco upgrade fake --allow-downgrade --version 1\.0\.0`)

	// Another publisher's plugin does not take the key, and what the message says works.
	i.env = append(i.env, "DISCO_ALLOW_UNVERIFIED_PLUGINS=true")
	site.Publish(t, "acme/fake", "3.0.0", self(t, "3.0.0", nil))
	wantMatch(t, "disco install", i.want(exitError, "install", "acme/fake").stderr, `run disco uninstall fake and then disco install acme/fake`)
	i.want(0, "uninstall", "fake")
	i.want(0, "install", "acme/fake")
	wantMatch(t, "disco install", i.want(exitError, "install", "acme/fake").stderr, `run disco upgrade fake to`)
	wantMatch(t, "disco install", i.want(exitError, "install", "fake").stderr, `run disco uninstall fake and then disco install fake`)
	wantMatch(t, "disco upgrade", i.want(exitError, "upgrade", "fake", "--version", "2.0.0", "--from", "x").stderr, `version`)
	site.Publish(t, "acme/fake", "2.0.0", self(t, "2.0.0", nil))
	wantMatch(t, "disco upgrade", i.want(exitError, "upgrade", "fake").stderr, `run disco upgrade fake --allow-downgrade --version 2\.0\.0 --allow-unverified-plugins`)
	wantMatch(t, "service-provider list", i.want(0, "service-provider", "list").stdout, `(?m)^fake +3\.0\.0 +no +acme/fake$`)
	i.want(0, "uninstall", "fake")
	i.want(0, "install", "fake", "--version", "1.0.1")
	i.want(0, "upgrade", "fake", "--version", "1.0.0", "--allow-downgrade")
}

// docs/architecture.md, "Operations", at Network: disco uses the proxy that the
// environment names, and does not go around one that it cannot read or reach.
func TestInstallWithNoWayOut(t *testing.T) {
	t.Parallel()

	i, _ := firstParty(t)
	i.env = append(i.env, "NO_PROXY=", "https_proxy=")
	env := i.env
	i.env = append(env, "HTTPS_PROXY=http://127.0.0.1:1") //nolint:gocritic // each run has its own proxy
	wantMatch(t, "disco install", i.want(exitError, "install", "fake").stderr, `the download failed`)
	i.env = append(env, "HTTPS_PROXY=http://user:s3cr%et@proxy") //nolint:gocritic // as above
	refused := i.want(exitError, "install", "fake").stderr
	wantMatch(t, "disco install", refused, `HTTPS_PROXY`)
	if strings.Contains(refused, "s3cr") {
		t.Errorf("the message holds the password:\n%s", refused)
	}
	if len(i.list()) != 0 {
		t.Error("a plugin was installed")
	}
}
