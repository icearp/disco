package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"github.com/icearp/disco/internal/host"
	"github.com/icearp/disco/internal/release"
	"github.com/icearp/disco/plugin"
)

// contractMajor is the major number of the plugin contract that this build speaks: the
// first number of the version of the module github.com/icearp/disco/plugin in go.mod. A
// test holds the two together.
const contractMajor = 0

var (
	// ErrPluginKey is the error for a text that cannot be a plugin's key.
	ErrPluginKey = errors.New("not the key of a plugin")

	// ErrNoPlugin is the error for a key with no plugin in the plugin folder.
	ErrNoPlugin = errors.New("no such plugin is installed")

	// ErrNotExecutable is the error for a plugin whose file the system would not run.
	ErrNotExecutable = errors.New("the plugin is not executable")

	// ErrUnverifiedPlugin is the error for a plugin that disco cannot verify as
	// first-party, where the user has not allowed such plugins.
	ErrUnverifiedPlugin = errors.New("the plugin is not verified")

	// ErrOlderContract is the error for a plugin whose version of the plugin contract has
	// a lower major number than the core's.
	ErrOlderContract = errors.New("the plugin speaks an older version of the plugin contract")

	// ErrNewerContract is the error for one with a higher major number.
	ErrNewerContract = errors.New("the plugin speaks a newer version of the plugin contract")

	// ErrNoContract is the error for a plugin that states no version of the contract, or
	// one that cannot be read.
	ErrNoContract = errors.New("the plugin states no version of the plugin contract")

	// ErrOptionName is the error for an option of a plugin that cannot be a flag.
	ErrOptionName = errors.New("the plugin has an option that cannot be a flag")

	// ErrOtherKey is the error for a plugin that describes itself with another key than
	// the one it is installed under.
	ErrOtherKey = errors.New("the plugin has another key")
)

// pluginKey is the form of a plugin's key, and of the names of its options. A key
// becomes part of a path, so it holds no separator and no dot.
var pluginKey = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Plugins starts the plugins that are in the plugin folder.
type Plugins struct {
	// Folder is the plugin folder. The plugin aws is its file disco-aws/disco-aws.
	Folder string

	// AllowUnverified has a plugin run that disco cannot verify as first-party.
	AllowUnverified bool

	// Keys are the keys whose signature makes a plugin first-party.
	Keys Keys

	// Warn is given the path of an unverified plugin before it starts or is installed, and
	// why it is not verified. It must not be nil.
	Warn func(key, path string, reason error)

	// Redact is the redactor that what a plugin says passes: a line that it writes to
	// stderr, and what an error shows of its description.
	Redact func(name, text string) string

	// Transport carries the downloads. Where it is nil it is that of net/http, which uses
	// the proxy that the environment names.
	Transport http.RoundTripper

	// Downloading is told of an archive before its download. It must not be nil.
	Downloading func(repository, version string)

	// Log gets each line that a plugin writes to stderr, and what an install, an upgrade or
	// an uninstall could not clear away. It must not be nil.
	Log *slog.Logger
}

// Plugin is a plugin that runs.
type Plugin struct {
	// Provider is the plugin, through its transport.
	Provider plugin.Provider

	// Version is the version of the plugin's release, where its manifest names the
	// executable. It is empty otherwise.
	Version string

	// SHA256 is the SHA-256 of the plugin's executable, in hexadecimal.
	SHA256 string

	running *host.Plugin
	stderr  *pluginLog
	ended   sync.Once
}

// Start starts the plugin with the key. One that cannot be verified as first-party gives
// ErrUnverifiedPlugin, unless unverified plugins are allowed.
//
// The context bounds the start only. The caller closes the plugin.
func (p Plugins) Start(ctx context.Context, key string) (*Plugin, error) {
	there, err := p.Inspect(key)
	if err != nil {
		return nil, err
	}
	executable := there.Executable
	if there.Unverified != nil {
		if !p.AllowUnverified {
			return nil, refusal(key, executable, there.Unverified, p.mend(there))
		}
		p.Warn(key, executable, there.Unverified)
	}

	stderr := &pluginLog{log: p.Log.With("plugin", key), redact: p.Redact}
	running, err := host.Start(ctx, executable, stderr)
	if err != nil {
		stderr.end(err)
		return nil, err //nolint:wrapcheck // host names the plugin's executable
	}
	started := &Plugin{Provider: running.Provider(), Version: there.Version, SHA256: there.SHA256, running: running, stderr: stderr}
	if err := p.accept(key, started.Provider.Descriptor()); err != nil {
		// Killed first, because a plugin that is only closed leaves what it started.
		running.Kill()
		return nil, errors.Join(err, started.Close(ctx))
	}
	return started, nil
}

// mend says how to make an installed plugin a verified one, where that was one before.
func (p Plugins) mend(there Installed) string {
	switch {
	case errors.Is(there.Unverified, release.ErrManifest):
		// An upgrade cannot tell which version it would replace.
		name := there.Key
		if there.Source != "" && !strings.HasPrefix(there.Source, firstPartyPrefix) {
			name = there.Source
		}
		return "; run disco uninstall " + there.Key + " and then disco install " + name + " to install it afresh"
	case errors.Is(there.Unverified, release.ErrSignature), errors.Is(there.Unverified, ErrReplaced):
		return "; run disco upgrade " + there.Key + " to install it afresh"
	}
	return ""
}

// refusal is the error for a plugin that is not verified, at a path, and is not allowed.
// The text mend says what would make it a verified one, where disco knows that.
func refusal(key, path string, reason error, mend string) error {
	if errors.Is(reason, release.ErrSignature) {
		mend = " (it was changed, or the key that signed it is not in use any more)" + mend
	}
	return fmt.Errorf("%w: %s, at %s: %w%s; to use it anyway, give --allow-unverified-plugins, or set DISCO_ALLOW_UNVERIFIED_PLUGINS=true, or allow-unverified = true in the section [plugins] of config.toml; the first of the three that is given counts", ErrUnverifiedPlugin, key, path, reason, mend)
}

// whatPuts returns the command that puts a plugin into the folder: install refuses one
// that is there, also where it is empty.
func whatPuts(folder string) string {
	if _, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
		return "install"
	}
	return "upgrade"
}

// canRun gives an error for what the system would not run as a plugin. It looks before
// anything opens the file: to open a named pipe is to wait for its writer.
func canRun(key, executable string) error {
	file, err := os.Stat(executable)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %s has no file %s; run disco %s %s", ErrNoPlugin, key, executable, whatPuts(filepath.Dir(executable)), key)
	case err != nil:
		return fmt.Errorf("look for the plugin %s: %w", key, err)
	case !file.Mode().IsRegular():
		return fmt.Errorf("%w: %s, for %s, is not a regular file; move it to another place, and then run disco upgrade %s", ErrNoPlugin, executable, key, key)
	}
	err = unix.Access(executable, unix.X_OK)
	switch {
	case errors.Is(err, fs.ErrPermission) && file.Mode().Perm()&0o100 != 0:
		return fmt.Errorf("%w: the system does not let your user run %s, at %s; look at who owns the file, and whether its file system is mounted with noexec", ErrNotExecutable, key, executable)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("%w: %s, at %s; run chmod +x %s", ErrNotExecutable, key, executable, shellWord(executable))
	case err != nil:
		return fmt.Errorf("ask whether the plugin %s, at %s, may be run: %w", key, executable, err)
	}
	return nil
}

// contractVersion is the form of a contract version, MAJOR.MINOR.
var contractVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// accept refuses a plugin that disco cannot work with.
func (p Plugins) accept(key string, descriptor plugin.Descriptor) error {
	if err := p.checkContract(key, descriptor.ContractVersion, contractMajor); err != nil {
		return err
	}
	if descriptor.Key != key {
		return fmt.Errorf("%w: the plugin installed as %s says that it is %q; install it under its own key", ErrOtherKey, key, p.said(descriptor.Key))
	}
	return nil
}

// checkContract gives an error where the contract version that a plugin states is not
// one that a core with the major number own can work with.
func (p Plugins) checkContract(key, stated string, own uint64) error {
	numbers := contractVersion.FindStringSubmatch(stated)
	if numbers == nil {
		return fmt.Errorf("%w: the plugin %s gives %q, which is not of the form MAJOR.MINOR; install another build of the plugin", ErrNoContract, key, p.said(stated))
	}
	// The form leaves one error: a number that is too large.
	major, err := strconv.ParseUint(numbers[1], 10, 32)
	switch {
	case err != nil || major > own:
		return fmt.Errorf("%w: %s speaks %s and this disco speaks %d; upgrade disco", ErrNewerContract, key, stated, own)
	case major < own:
		return fmt.Errorf("%w: %s speaks %s and this disco speaks %d; upgrade the plugin", ErrOlderContract, key, stated, own)
	}
	return nil
}

// said returns a text of the plugin's description as an error may show it.
func (p Plugins) said(text string) string { return readable(text, p.Redact) }

// Close ends the plugin, and kills it when the context ends first. Another call gives
// the same error.
func (p *Plugin) Close(ctx context.Context) error {
	err := p.running.Close(ctx)
	// The host has given the log everything that it read of the plugin's stderr.
	p.ended.Do(func() { p.stderr.end(err) })
	return err //nolint:wrapcheck // host names the plugin's executable
}

// Kill kills the plugin's process group now, and does not wait. It is for a core that is
// about to exit.
func (p *Plugin) Kill() { p.running.Kill() }

// Options returns the flags that the plugin adds to scan start. Their help is as it can
// be shown.
func (p *Plugin) Options() ([]plugin.Option, error) {
	options := slices.Clone(p.Provider.Descriptor().Options)
	for index := range options {
		if !pluginKey.MatchString(options[index].Name) {
			return nil, fmt.Errorf("%w: %q; the plugin needs a fix", ErrOptionName, Printable(options[index].Name))
		}
		options[index].Help = Printable(options[index].Help)
	}
	return options, nil
}
