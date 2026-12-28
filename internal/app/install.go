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

	// ErrVersionUnknown is the error for an upgrade of a plugin that has no manifest of its
	// own that can be read, where the user has not allowed an older version.
	ErrVersionUnknown = errors.New("disco cannot tell which version is installed")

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

// Install installs a plugin that is not there yet: the first-party one with the key, or
// the one in the GitHub repository where the name is OWNER/REPO.
//
// A plugin that cannot be verified as first-party gives ErrUnverifiedPlugin, unless
// unverified plugins are allowed. An install that ends early leaves no plugin.
func (p Plugins) Install(ctx context.Context, name string, from From) (made Installed, err error) {
	key, repository, err := named(name)
	if err != nil {
		return Installed{}, err
	}
	if key == "" && from.File != "" {
		return Installed{}, fmt.Errorf("%w: %s; a release in a file is installed by the plugin's key, and not from a repository", ErrPluginKey, name)
	}
	source, err := p.origin(from, repository)
	if err != nil {
		return Installed{}, err
	}
	err = p.change(func() error {
		if key != "" {
			if there := p.notInstalled(key, name); there != nil {
				return there
			}
		}
		folder, failed := p.takeIn(ctx, key, source, func(found offer) (bool, error) {
			key = found.manifest.Name
			return true, p.notInstalled(key, name)
		})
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

// named returns what a name to install says: the key of a first-party plugin with its
// repository, or a repository of another publisher, whose manifest has the key.
func named(name string) (key string, repository release.Repository, err error) {
	if !strings.Contains(name, "/") {
		return name, release.Repository(firstPartyPrefix + name), checkKey(name)
	}
	repository, err = release.ParseRepository(name)
	if err != nil {
		return "", "", err //nolint:wrapcheck // it names the text
	}
	key, firstParty := strings.CutPrefix(name, firstPartyPrefix)
	if firstParty {
		return key, repository, checkKey(key)
	}
	return "", repository, nil
}

// Upgraded is what an upgrade did.
type Upgraded struct {
	// Was is the version that the manifest of the plugin gave before. It is empty where
	// disco could not tell it.
	Was string

	// Is is the plugin that is installed now.
	Is Installed

	// Already is set where the plugin was verified, and had the version and the executable
	// of the release, so that nothing was changed.
	Already bool
}

// Upgrade replaces the installed plugin with the key by another release of it, in one
// step: an upgrade that ends early leaves the plugin that was there. A release that is
// downloaded comes from the repository that the installed one came from. What it asks of a
// release is what Install does. A verified plugin that is that of the release already
// stays as it is.
//
// A downgrade must name the release, or gives ErrDowngradeOfWhat. Unless downgrade is set, an older version gives ErrOlderVersion, also where the
// installed executable is not the one of its manifest, and ErrVersionUnknown says that
// no manifest of the plugin can be read. A folder with a file in it that disco did not put there
// gives ErrNotDisco, and is left as it is.
func (p Plugins) Upgrade(ctx context.Context, key string, from From, downgrade bool) (done Upgraded, err error) {
	if err = checkKey(key); err != nil {
		return Upgraded{}, err
	}
	if downgrade && from == (From{}) {
		return Upgraded{}, fmt.Errorf("%w; give --version or --from beside --allow-downgrade", ErrDowngradeOfWhat)
	}
	err = p.change(func() error {
		failed := p.onlyDiscos(key)
		if errors.Is(failed, ErrNoPlugin) {
			return fmt.Errorf("%w; run disco install %s", failed, key)
		}
		if failed != nil {
			return failed
		}
		source, failed := p.originOf(key, from)
		if failed != nil {
			return failed
		}
		folder, failed := p.takeIn(ctx, key, source, func(found offer) (bool, error) {
			var compared error
			done, compared = p.compare(key, found, source, downgrade)
			return !done.Already, compared
		})
		if failed != nil || done.Already {
			return failed
		}
		if failed = p.exchange(key, folder); failed != nil {
			return failed
		}
		done.Is, failed = p.Inspect(key)
		return failed
	})
	return done, err
}

// compare holds a release against the plugin that is installed.
func (p Plugins) compare(key string, found offer, source origin, downgrade bool) (Upgraded, error) {
	version := found.manifest.Version
	all := "run disco upgrade " + key + " --allow-downgrade " + source.flag(version) + " to install it all the same"
	was, err := p.statedVersion(key)
	if err != nil && !downgrade {
		return Upgraded{}, fmt.Errorf("%w: %s: %w; the release is %s; %s", ErrVersionUnknown, key, err, version, all)
	}
	if err == nil && release.Older(version, was) && !downgrade {
		return Upgraded{}, fmt.Errorf("%w: %s %s is installed, and the release is %s; %s", ErrOlderVersion, key, was, version, all)
	}
	// An error is of a plugin that cannot run, which is one that an upgrade mends.
	there, err := p.Inspect(key)
	same := err == nil && there.Unverified == nil && there.Version == version && there.SHA256 == found.archive.ExecutableSHA256
	return Upgraded{Was: was, Is: there, Already: same}, nil
}

// Uninstall removes the plugin with the key, and nothing else. A folder with a file in it
// that disco did not put there gives ErrNotDisco, and is left as it is.
func (p Plugins) Uninstall(key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	return p.change(func() error {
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
		if entry.IsDir() || !slices.Contains([]string{"disco-" + key, manifestFile, signatureFile, sourceFile}, entry.Name()) {
			return fmt.Errorf("%w: %s; move it to another place first", ErrNotDisco, filepath.Join(folder, Printable(entry.Name())))
		}
	}
	return nil
}

// change makes a change to the installed plugins, while no other process makes one. It
// then clears away what is left of this change and of earlier ones.
func (p Plugins) change(do func() error) (err error) {
	if err = os.MkdirAll(p.Folder, 0o700); err != nil {
		return fmt.Errorf("make the plugin folder: %w", err)
	}
	folder, err := os.Open(p.Folder)
	if err != nil {
		return fmt.Errorf("open the plugin folder: %w", err)
	}
	defer func() { err = errors.Join(err, folder.Close()) }()
	err = unix.Flock(int(folder.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return fmt.Errorf("%w in %s; try again when it has ended", ErrInstallBusy, p.Folder)
	}
	if err != nil {
		return fmt.Errorf("lock the plugin folder %s: %w", p.Folder, err)
	}
	// Given up here and not by the close: a program that this process starts meanwhile has
	// the folder open too, until it runs. The system gives it up where disco is killed.
	defer func() { err = errors.Join(err, unix.Flock(int(folder.Fd()), unix.LOCK_UN)) }()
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

// notInstalled gives ErrInstalled where anything is in the place of the plugin that is to be
// installed under the name.
func (p Plugins) notInstalled(key, name string) error {
	_, err := os.Lstat(p.folderOf(key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look for the plugin %s: %w", key, err)
	}
	version, source := "with no version that disco knows", ""
	if there, err := p.Inspect(key); err == nil && there.Version != "" {
		version, source = there.Version, there.Source
	}
	// An upgrade stays with the publisher.
	mend := "run disco upgrade " + key + " to replace it"
	if strings.Contains(name, "/") && name != source {
		mend = "run disco uninstall " + key + " and then disco install " + name + " to replace it by that one"
	}
	return fmt.Errorf("%w: %s, %s, in %s; %s", ErrInstalled, key, version, p.folderOf(key), mend)
}

// offer is a release that has passed every check but that of its archive.
type offer struct {
	papers papers

	manifest release.Manifest
	archive  release.Archive

	// unsigned is why the release is not verified, where that is allowed.
	unsigned error
}

// takeIn makes a folder in the plugin folder with everything in it that an installed
// plugin has. The key is empty where only the manifest has it. It asks before it takes
// the archive whether the release is wanted, and makes nothing for one that is not.
func (p Plugins) takeIn(ctx context.Context, key string, source origin, wanted func(offer) (bool, error)) (folder string, err error) {
	found, err := p.examine(ctx, key, source)
	if err != nil {
		return "", err
	}
	if yes, refused := wanted(found); refused != nil || !yes {
		return "", refused
	}
	if found.unsigned != nil {
		p.Warn(found.manifest.Name, source.String(), found.unsigned)
	}
	archive, err := source.archive(ctx, found)
	if err != nil {
		return "", fmt.Errorf("get the archive of %s: %w", source, err)
	}
	defer func() { err = errors.Join(err, archive.Close()) }()
	folder, err = p.unpack(ctx, found, archive)
	if err != nil {
		return "", fmt.Errorf("install %s: %w", source, err)
	}
	if err = p.recordSource(folder, found, source); err != nil {
		return "", fmt.Errorf("record where the plugin is from: %w", err)
	}
	return folder, nil
}

// recordSource writes the repository of another publisher's plugin into its new folder. A
// release that the project signed is the project's, wherever it came from. A file does not
// say where it is from, so the publisher of the installed plugin stays.
func (p Plugins) recordSource(folder string, found offer, source origin) error {
	if found.unsigned == nil {
		return nil
	}
	var repository release.Repository
	if from, is := source.(download); is {
		repository = from.repository
	} else {
		installed, err := p.repositoryOf(found.manifest.Name)
		if err != nil {
			return err
		}
		repository = installed
	}
	if strings.HasPrefix(string(repository), firstPartyPrefix) {
		return nil
	}
	return os.WriteFile(filepath.Join(folder, sourceFile), []byte(repository+"\n"), 0o600) //nolint:wrapcheck // the caller says what was written
}

// examine checks everything of a release but its archive.
func (p Plugins) examine(ctx context.Context, key string, source origin) (offer, error) {
	read, err := source.papers(ctx)
	if err != nil {
		return offer{}, fmt.Errorf("%s cannot be installed: %w", source, err)
	}
	unsigned := read.signedBy(p.Keys)
	if unsigned != nil && !p.AllowUnverified {
		return offer{}, refusal(key, source.String(), unsigned, "; get the files of the release again")
	}
	manifest, packed, err := read.forPlugin(key)
	if err != nil {
		return offer{}, fmt.Errorf("%s cannot be installed: %w", source, err)
	}
	if err = p.checkContract(manifest.Name, manifest.ContractVersion, contractMajor); err != nil {
		return offer{}, err
	}
	return offer{read, manifest, packed, unsigned}, nil
}

// unpack makes the folder that takeIn returns.
func (p Plugins) unpack(ctx context.Context, from offer, archive *os.File) (folder string, err error) {
	key := from.manifest.Name
	folder, err = os.MkdirTemp(p.Folder, unfinished)
	if err != nil {
		return "", fmt.Errorf("make a folder for the plugin: %w", err)
	}
	for name, content := range map[string][]byte{manifestFile: from.papers.manifest, signatureFile: from.papers.signature} {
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
	if err := errors.Join(from.archive.Unpack(ctx, key, archive, executable), executable.Close()); err != nil {
		return "", err
	}
	return folder, nil
}

// exchange has the folder and the one of the installed plugin change places, in one step.
func (p Plugins) exchange(key, folder string) error {
	err := unix.Renameat2(unix.AT_FDCWD, folder, unix.AT_FDCWD, p.folderOf(key), unix.RENAME_EXCHANGE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) {
		return fmt.Errorf("the file system of %s cannot swap two folders in one step; run disco uninstall %s and then disco install %s: %w", p.Folder, key, key, err)
	}
	if err != nil {
		return fmt.Errorf("put the plugin %s in its place, %s: %w", key, p.folderOf(key), err)
	}
	return nil
}
