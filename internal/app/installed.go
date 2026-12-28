package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/icearp/disco/internal/release"
)

// The files beside the executable of an installed plugin. They are as the release has
// them.
const (
	manifestFile  = "manifest.json"
	signatureFile = "manifest.json.sig"
)

// maxManifestBytes is the most bytes that a manifest or its signature may have.
const maxManifestBytes = 1 << 20

var (
	// ErrNoManifest is why a plugin with no manifest is not verified, and the error for a
	// release that has none.
	ErrNoManifest = errors.New("it has no " + manifestFile)

	// ErrNotSigned is why a plugin is not verified whose manifest has no signature.
	ErrNotSigned = errors.New("it has no " + signatureFile)

	// ErrReplaced is why a plugin is not verified whose executable is another one than its
	// manifest names.
	ErrReplaced = errors.New("its executable is not the one that its manifest names")

	// ErrOtherName is why a plugin is not verified whose manifest is that of another.
	ErrOtherName = errors.New("its manifest is that of another plugin")
)

// Keys are the public keys that make a plugin first-party.
type Keys = release.Keys

// TrustedKeys returns the keys that this build of disco embeds. It embeds none yet, so no
// plugin is first-party.
func TrustedKeys() Keys { return nil }

// Installed is a plugin in the plugin folder.
type Installed struct {
	// Key is the plugin's key, such as aws.
	Key string

	// Version is the version of its release. It is empty where its manifest does not name
	// its executable, because the manifest then says nothing of what runs.
	Version string

	// Executable is the path of its executable, and SHA256 that file's SHA-256 in
	// hexadecimal.
	Executable string
	SHA256     string

	// Source is the GitHub repository that the plugin is from. It is empty where disco does
	// not know it.
	Source string

	// Unverified says why the plugin is not first-party. It is nil for one that is.
	Unverified error
}

// Inspect looks at the plugin with the key and does not start it.
func (p Plugins) Inspect(key string) (Installed, error) {
	if err := checkKey(key); err != nil {
		return Installed{}, err
	}
	executable := p.executable(key)
	if err := canRun(key, executable); err != nil {
		return Installed{}, err
	}
	sum, err := sha256OfFile(executable)
	if errors.Is(err, fs.ErrPermission) {
		return Installed{}, fmt.Errorf("read the plugin %s, whose SHA-256 each scan records: %w; let your user read the file", key, err)
	}
	if err != nil {
		return Installed{}, fmt.Errorf("read the plugin %s, whose SHA-256 each scan records: %w", key, err)
	}
	version, unverified := p.verify(key, filepath.Dir(executable), sum)
	there := Installed{Key: key, Version: version, Executable: executable, SHA256: sum, Unverified: unverified}
	repository, err := p.repositoryOf(key)
	if err != nil {
		p.Log.Warn("could not tell where a plugin is from", "error", err)
	}
	// Of a plugin that is not verified, the first-party repository would be a guess.
	if err == nil && (unverified == nil || !strings.HasPrefix(string(repository), firstPartyPrefix)) {
		there.Source = string(repository)
	}
	return there, nil
}

// checkKey gives ErrPluginKey for what cannot be a plugin's key.
func checkKey(key string) error {
	if !pluginKey.MatchString(key) {
		return fmt.Errorf("%w: %q; a key has lower-case letters, digits and single hyphens, as in aws", ErrPluginKey, Printable(key))
	}
	return nil
}

// List inspects every plugin in the plugin folder, in the order of their keys. One that
// cannot run is in the list too, and Unverified says what is wrong with it.
func (p Plugins) List() ([]Installed, error) {
	entries, err := os.ReadDir(p.Folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list the installed plugins: %w", err)
	}
	var all []Installed
	for _, entry := range entries {
		key, isPlugin := strings.CutPrefix(entry.Name(), "disco-")
		if !isPlugin || !pluginKey.MatchString(key) {
			continue
		}
		one, err := p.Inspect(key)
		if err != nil {
			one = Installed{Key: key, Executable: p.executable(key), Unverified: err}
		}
		all = append(all, one)
	}
	return all, nil
}

func (p Plugins) folderOf(key string) string { return filepath.Join(p.Folder, "disco-"+key) }

func (p Plugins) executable(key string) string { return filepath.Join(p.folderOf(key), "disco-"+key) }

// verify holds the executable with the SHA-256 against the manifest in the folder. It
// returns the version, where the manifest names that executable, and why the plugin is
// not first-party, which is nil only where nothing is wrong.
func (p Plugins) verify(key, folder, sum string) (version string, unverified error) {
	read, err := readPapers(folder)
	if err != nil {
		return "", err
	}
	unsigned := read.signedBy(p.Keys)
	manifest, archive, err := read.forPlugin(key)
	if err != nil {
		if unsigned != nil {
			err = fmt.Errorf("%w, and %w", unsigned, err)
		}
		return "", err
	}
	if archive.ExecutableSHA256 != sum {
		return "", ErrReplaced
	}
	return manifest.Version, unsigned
}

// statedVersion returns the version that the manifest of an installed plugin gives, also
// where the executable is not the one that it names. An error is why the version cannot be
// told, as for a plugin that was put there by hand and has no manifest.
func (p Plugins) statedVersion(key string) (string, error) {
	text, err := readSmall(filepath.Join(p.folderOf(key), manifestFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrNoManifest
	}
	if err != nil {
		return "", fmt.Errorf("read its manifest: %w", err)
	}
	manifest, err := release.Parse(text)
	if err != nil {
		return "", err //nolint:wrapcheck // the caller names the plugin
	}
	if manifest.Name != key {
		return "", ErrOtherName
	}
	return manifest.Version, nil
}

// papers are a manifest and its signature, as they were read.
type papers struct {
	manifest []byte

	// signature is nil where there is none.
	signature []byte
}

// readPapers reads the manifest in a folder, and its signature where there is one.
func readPapers(folder string) (papers, error) {
	manifest, err := readSmall(filepath.Join(folder, manifestFile))
	if errors.Is(err, fs.ErrNotExist) {
		return papers{}, ErrNoManifest
	}
	if err != nil {
		return papers{}, fmt.Errorf("read its manifest: %w", err)
	}
	signature, err := readSmall(filepath.Join(folder, signatureFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return papers{}, fmt.Errorf("read the signature of its manifest: %w", err)
	}
	return papers{manifest, signature}, nil
}

// signedBy gives an error unless one of the keys made the signature.
func (p papers) signedBy(keys Keys) error {
	if p.signature == nil {
		return ErrNotSigned
	}
	return keys.Verify(p.manifest, p.signature) //nolint:wrapcheck // the caller names the plugin
}

// forPlugin reads the manifest, which must be that of the plugin with the key, or of any
// plugin where the key is empty, and finds the archive for this machine.
func (p papers) forPlugin(key string) (release.Manifest, release.Archive, error) {
	manifest, err := release.Parse(p.manifest)
	if err != nil {
		return release.Manifest{}, release.Archive{}, err //nolint:wrapcheck // the caller names the plugin
	}
	if key == "" {
		key = manifest.Name
	}
	if err = checkKey(manifest.Name); err != nil {
		return release.Manifest{}, release.Archive{}, err
	}
	if manifest.Name != key {
		return release.Manifest{}, release.Archive{}, fmt.Errorf("%w: it names %q and not %s", ErrOtherName, Printable(manifest.Name), key)
	}
	archive, err := manifest.For(runtime.GOOS, runtime.GOARCH)
	return manifest, archive, err //nolint:wrapcheck // the caller names the plugin
}

// readSmall reads a regular file of at most maxManifestBytes.
func readSmall(path string) (content []byte, err error) {
	file, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	content, err = io.ReadAll(io.LimitReader(file, maxManifestBytes+1))
	if err != nil {
		return nil, err //nolint:wrapcheck // the error has the path
	}
	if len(content) > maxManifestBytes {
		return nil, fmt.Errorf("%s has more than %d bytes", path, maxManifestBytes)
	}
	return content, nil
}

// openRegular opens a file to read, and refuses what is not a regular file. It looks
// first: to open a named pipe is to wait for its writer.
func openRegular(path string) (*os.File, error) {
	about, err := os.Stat(path)
	if err != nil {
		return nil, err //nolint:wrapcheck // the error has the path
	}
	if !about.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return os.Open(path) //nolint:gosec,wrapcheck // the user or the plugin folder names it, and the error has the path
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
