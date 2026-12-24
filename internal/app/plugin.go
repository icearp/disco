package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"

	"golang.org/x/sys/unix"

	"github.com/icearp/disco/internal/host"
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

	// Warn is given the path of an unverified plugin before it starts. It must not be
	// nil.
	Warn func(key, executable string)

	// Redact is the redactor that what a plugin says passes: a line that it writes to
	// stderr, and what an error shows of its description.
	Redact func(name, text string) string

	// Log gets each line that a plugin writes to stderr.
	Log *slog.Logger
}

// Plugin is a plugin that runs.
type Plugin struct {
	// Provider is the plugin, through its transport.
	Provider plugin.Provider

	// SHA256 is the SHA-256 of the plugin's executable, in hexadecimal.
	SHA256 string

	running *host.Plugin
	stderr  *pluginLog
	ended   sync.Once
}

// Start starts the plugin with the key. No plugin can be verified as first-party yet, so
// it gives ErrUnverifiedPlugin unless unverified plugins are allowed.
//
// The context bounds the start only. The caller closes the plugin.
func (p Plugins) Start(ctx context.Context, key string) (*Plugin, error) {
	if !pluginKey.MatchString(key) {
		return nil, fmt.Errorf("%w: %q; a key has lower-case letters, digits and single hyphens, as in aws", ErrPluginKey, Printable(key))
	}
	executable := filepath.Join(p.Folder, "disco-"+key, "disco-"+key)
	if err := canRun(key, executable); err != nil {
		return nil, err
	}
	if !p.AllowUnverified {
		return nil, fmt.Errorf("%w: %s, at %s: this version of disco cannot verify any plugin; to run it anyway, give --allow-unverified-plugins, or set DISCO_ALLOW_UNVERIFIED_PLUGINS=true, or allow-unverified = true in the section [plugins] of config.toml; the first of the three that is given counts", ErrUnverifiedPlugin, key, executable)
	}
	sum, err := sha256OfFile(executable)
	if errors.Is(err, fs.ErrPermission) {
		return nil, fmt.Errorf("read the plugin %s, whose SHA-256 each scan records: %w; let your user read the file", key, err)
	}
	if err != nil {
		return nil, fmt.Errorf("read the plugin %s, whose SHA-256 each scan records: %w", key, err)
	}
	p.Warn(key, executable)

	stderr := &pluginLog{log: p.Log.With("plugin", key), redact: p.Redact}
	running, err := host.Start(ctx, executable, stderr)
	if err != nil {
		stderr.end(err)
		return nil, err //nolint:wrapcheck // host names the plugin's executable
	}
	started := &Plugin{Provider: running.Provider(), SHA256: sum, running: running, stderr: stderr}
	if err := p.accept(key, started.Provider.Descriptor()); err != nil {
		// Killed first, because a plugin that is only closed leaves what it started.
		running.Kill()
		return nil, errors.Join(err, started.Close(ctx))
	}
	return started, nil
}

// canRun gives an error for what the system would not run as a plugin. It looks before
// anything opens the file: to open a named pipe is to wait for its writer.
func canRun(key, executable string) error {
	file, err := os.Stat(executable)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %s has no file %s; put the plugin's executable there", ErrNoPlugin, key, executable)
	case err != nil:
		return fmt.Errorf("look for the plugin %s: %w", key, err)
	case !file.Mode().IsRegular():
		return fmt.Errorf("%w: %s, for %s, is not a regular file; put the plugin's executable there", ErrNoPlugin, executable, key)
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

// sha256OfFile returns the SHA-256 of a file, in hexadecimal.
func sha256OfFile(path string) (sum string, err error) {
	file, err := os.Open(path) //nolint:gosec // the plugin that the user names, in the plugin folder
	if err != nil {
		return "", err //nolint:wrapcheck // the caller says which plugin, and the error has the path
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err //nolint:wrapcheck // as above
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
