package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/icearp/disco/internal/release"
)

var (
	// ErrInstalled is the error for the install of a plugin that is there already.
	ErrInstalled = errors.New("the plugin is already installed")

	// ErrOlderVersion is the error for an upgrade to an older version, where the user has
	// not allowed one.
	ErrOlderVersion = errors.New("the release is older than the installed plugin")

	// ErrInstallBusy is the error for an install, upgrade or uninstall while another
	// process does one.
	ErrInstallBusy = errors.New("another disco is changing the installed plugins")

	// ErrNotDisco is the error for what is in the place of a plugin, or in its folder, and
	// was not put there by disco.
	ErrNotDisco = errors.New("disco did not put this there, and does not remove it")
)

// unfinished starts the names of the folders in the plugin folder that an install works
// in. It is no name of a plugin.
const unfinished = ".unfinished-"

// Install installs the plugin with the key from the archive at a path. The manifest of the
// release and its signature are the files manifest.json and manifest.json.sig beside it.
//
// A plugin that cannot be verified as first-party gives ErrUnverifiedPlugin, unless
// unverified plugins are allowed. An install that ends early leaves no plugin.
func (p Plugins) Install(ctx context.Context, key, archive string) (made Installed, err error) {
	err = p.change(key, func() error {
		if there := p.notInstalled(key); there != nil {
			return there
		}
		_, folder, failed := p.prepare(ctx, key, archive)
		if failed != nil {
			return failed
		}
		if failed = os.Rename(folder, p.folderOf(key)); failed != nil {
			return fmt.Errorf("put the plugin %s in its place: %w", key, failed)
		}
		made, failed = p.Inspect(key)
		return failed
	})
	return made, err
}

// Upgrade replaces the installed plugin with the key by the one in the archive at a path,
// in one step: an upgrade that ends early leaves the plugin that was there. What it asks
// of a release is what Install does. An older version gives ErrOlderVersion unless
// downgrade is set, also where the installed executable is not the one of its manifest.
// The same version is installed again. A folder with a file in it that
// disco did not put there gives ErrNotDisco, and is left as it is.
//
// It returns the plugin that was there and the one that is.
func (p Plugins) Upgrade(ctx context.Context, key, archive string, downgrade bool) (was, is Installed, err error) {
	err = p.change(key, func() error {
		failed := p.onlyDiscos(key)
		if errors.Is(failed, ErrNoPlugin) {
			return fmt.Errorf("%w; run disco install %s", failed, key)
		}
		if failed != nil {
			return failed
		}
		// An error is of a plugin that cannot run, which is one that an upgrade mends.
		if there, broken := p.Inspect(key); broken == nil {
			was = there
		}
		manifest, folder, failed := p.prepare(ctx, key, archive)
		if failed != nil {
			return failed
		}
		if stated := p.statedVersion(key); release.Older(manifest.Version, stated) && !downgrade {
			return fmt.Errorf("%w: %s %s is installed, and the release is %s; give --allow-downgrade to install it all the same", ErrOlderVersion, key, stated, manifest.Version)
		}
		if failed = exchange(folder, p.folderOf(key)); failed != nil {
			return fmt.Errorf("put the plugin %s in its place: %w", key, failed)
		}
		is, failed = p.Inspect(key)
		return failed
	})
	return was, is, err
}

// Uninstall removes the plugin with the key, and nothing else. A folder with a file in it
// that disco did not put there gives ErrNotDisco, and is left as it is.
func (p Plugins) Uninstall(key string) error {
	return p.change(key, func() error {
		err := p.onlyDiscos(key)
		if errors.Is(err, ErrNoPlugin) {
			return fmt.Errorf("%w; disco service-provider list has those that are", err)
		}
		if err != nil {
			return err
		}
		// Renamed over an empty folder, so that a plugin is there whole or not at all. Change
		// then clears it away.
		empty, err := os.MkdirTemp(p.Folder, unfinished)
		if err != nil {
			return fmt.Errorf("remove the plugin %s: %w", key, err)
		}
		if err = unix.Rename(p.folderOf(key), empty); err != nil {
			return fmt.Errorf("remove the plugin %s, at %s: %w", key, p.folderOf(key), err)
		}
		return nil
	})
}

// onlyDiscos gives ErrNotDisco where the plugin's folder is none, or has a file in it that
// disco did not put there, because the folder is about to be removed.
func (p Plugins) onlyDiscos(key string) error {
	folder := p.folderOf(key)
	about, err := os.Lstat(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNoPlugin, key)
	}
	if err == nil && !about.IsDir() {
		return fmt.Errorf("%w: %s is a link or a file, and not a folder; move it to another place first", ErrNotDisco, folder)
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return fmt.Errorf("look at the plugin %s: %w", key, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !slices.Contains([]string{"disco-" + key, manifestFile, signatureFile}, entry.Name()) {
			return fmt.Errorf("%w: %s; move it to another place first", ErrNotDisco, filepath.Join(folder, Printable(entry.Name())))
		}
	}
	return nil
}

// change makes a change to the plugin with the key, while no other process makes one. It
// then clears away what is left of this change and of earlier ones.
func (p Plugins) change(key string, do func() error) (err error) {
	if !pluginKey.MatchString(key) {
		return fmt.Errorf("%w: %q; a key has lower-case letters, digits and single hyphens, as in aws", ErrPluginKey, Printable(key))
	}
	if err = os.MkdirAll(p.Folder, 0o700); err != nil {
		return fmt.Errorf("make the plugin folder: %w", err)
	}
	folder, err := os.Open(p.Folder)
	if err != nil {
		return fmt.Errorf("open the plugin folder: %w", err)
	}
	// The system gives the lock up when the file is closed, or when the process ends.
	defer func() { err = errors.Join(err, folder.Close()) }()
	err = unix.Flock(int(folder.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return fmt.Errorf("%w in %s; try again when it has ended", ErrInstallBusy, p.Folder)
	}
	if err != nil {
		return fmt.Errorf("lock the plugin folder %s: %w", p.Folder, err)
	}
	defer p.clear()
	return do()
}

// clear removes the folders of changes that did not come to their end, and of those that
// did. The caller holds the lock, so no other process works in one. One that cannot be
// removed is logged and is no error: it says nothing of the change, and is in the way of
// none.
func (p Plugins) clear() {
	entries, err := os.ReadDir(p.Folder)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), unfinished) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(p.Folder, entry.Name())))
		}
	}
	if err != nil {
		p.Log.Warn("could not remove what is left of a plugin; remove it by hand", "error", err)
	}
}

// notInstalled gives ErrInstalled where anything is in the place of the plugin.
func (p Plugins) notInstalled(key string) error {
	_, err := os.Lstat(p.folderOf(key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look for the plugin %s: %w", key, err)
	}
	version := "with no version that disco knows"
	if there, err := p.Inspect(key); err == nil && there.Version != "" {
		version = there.Version
	}
	return fmt.Errorf("%w: %s, %s, in %s; run disco upgrade %s to replace it", ErrInstalled, key, version, p.folderOf(key), key)
}

// prepare makes a folder in the plugin folder with everything in it that an installed
// plugin has, once the release has passed every check.
func (p Plugins) prepare(ctx context.Context, key, archive string) (made release.Manifest, folder string, err error) {
	file, err := openRegular(archive)
	if err != nil {
		return release.Manifest{}, "", fmt.Errorf("open the archive: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	beside := filepath.Dir(archive)
	read, err := readPapers(beside)
	if errors.Is(err, ErrNoManifest) {
		return release.Manifest{}, "", fmt.Errorf("the release in %s cannot be installed: %w; put the %s of the release beside the archive, and its %s", beside, err, manifestFile, signatureFile)
	}
	if err != nil {
		return release.Manifest{}, "", fmt.Errorf("the release in %s cannot be installed: %w", beside, err)
	}
	unsigned := read.signedBy(p.Keys)
	if unsigned != nil && !p.AllowUnverified {
		return release.Manifest{}, "", refusal(key, archive, unsigned, "; get the files of the release again")
	}
	manifest, packed, err := read.forPlugin(key)
	if err != nil {
		return release.Manifest{}, "", fmt.Errorf("the release in %s cannot be installed as %s: %w", beside, key, err)
	}
	if err = p.checkContract(key, manifest.ContractVersion, contractMajor); err != nil {
		return release.Manifest{}, "", err
	}
	if unsigned != nil {
		p.Warn(key, archive, unsigned)
	}
	folder, err = p.unpack(ctx, key, read, packed, file)
	return manifest, folder, err
}

// unpack makes the folder that prepare returns.
func (p Plugins) unpack(ctx context.Context, key string, read papers, packed release.Archive, archive *os.File) (folder string, err error) {
	folder, err = os.MkdirTemp(p.Folder, unfinished)
	if err != nil {
		return "", fmt.Errorf("make a folder for the plugin: %w", err)
	}
	for name, content := range map[string][]byte{manifestFile: read.manifest, signatureFile: read.signature} {
		if content == nil {
			continue
		}
		if err = os.WriteFile(filepath.Join(folder, name), content, 0o600); err != nil {
			return "", fmt.Errorf("write the plugin's %s: %w", name, err)
		}
	}
	executable, err := os.OpenFile(filepath.Join(folder, "disco-"+key), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700) //nolint:gosec // a plugin is a program
	if err != nil {
		return "", fmt.Errorf("write the plugin's executable: %w", err)
	}
	if err := errors.Join(packed.Unpack(ctx, key, archive, executable), executable.Close()); err != nil {
		return "", fmt.Errorf("install %s: %w", archive.Name(), err)
	}
	return folder, nil
}

// exchange has two folders change places, in one step.
func exchange(one, other string) error {
	err := unix.Renameat2(unix.AT_FDCWD, one, unix.AT_FDCWD, other, unix.RENAME_EXCHANGE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) {
		return fmt.Errorf("the file system of %s cannot swap two folders in one step; run disco uninstall and then disco install: %w", filepath.Dir(other), err)
	}
	return err //nolint:wrapcheck // the caller says what is put in its place
}
