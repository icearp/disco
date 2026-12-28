package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/icearp/disco/internal/release"
)

// firstPartyPrefix is what the repository of a first-party plugin has before the key.
const firstPartyPrefix = "icearp/disco-"

// sourceFile is the file beside an installed plugin that holds the repository of another
// publisher, from which it was downloaded.
const sourceFile = "source"

// silence is how long a download may bring nothing before it ends as failed.
const silence = 30 * time.Second

var (
	// ErrOtherPublisher is why a plugin from another publisher's repository is not verified.
	ErrOtherPublisher = errors.New("it is another publisher's, and disco can verify only the plugins of its own project")

	// ErrOtherVersion is the error for a release that is not of the version asked for.
	ErrOtherVersion = errors.New("the release is of another version than the one asked for")
)

// From says which release to install. The zero value is the latest one that can be
// downloaded.
type From struct {
	// File is the path of an archive, with manifest.json and manifest.json.sig in its
	// folder. Nothing is downloaded where it is given.
	File string

	// Version names the release to download. It has no meaning beside File.
	Version string
}

// origin is where a release comes from.
type origin interface {
	fmt.Stringer

	// papers returns the manifest and its signature.
	papers(ctx context.Context) (papers, error)

	// archive returns the archive that the manifest names, open to read. The caller closes
	// it.
	archive(ctx context.Context, found offer) (*os.File, error)
}

// localFile is a release in a folder of this machine, named by its archive.
type localFile string

func (l localFile) String() string { return string(l) }

func (l localFile) papers(context.Context) (papers, error) {
	folder := filepath.Dir(string(l))
	read, err := readPapers(folder)
	if errors.Is(err, ErrNoManifest) {
		return papers{}, fmt.Errorf("%w; put the %s of the release beside the archive, in %s, and its %s", err, manifestFile, folder, signatureFile)
	}
	return read, err
}

func (l localFile) archive(context.Context, offer) (*os.File, error) { return openRegular(string(l)) }

// download is a release in a GitHub repository.
type download struct {
	github     release.GitHub
	repository release.Repository

	// version is empty for the latest release.
	version string

	// folder is where the archive goes, under a name that is cleared away, and starting is
	// told of the archive before its download.
	folder   string
	starting func(repository, version string)
}

func (d download) String() string {
	if d.version == "" {
		return "the latest release of " + string(d.repository)
	}
	return "the release " + d.version + " of " + string(d.repository)
}

// papers asks for the signature under the version that the manifest states: the latest
// release may change between two requests.
func (d download) papers(ctx context.Context) (papers, error) {
	manifest, err := d.small(ctx, d.version, manifestFile)
	if errors.Is(err, release.ErrNoRelease) {
		return papers{}, fmt.Errorf("%w; the repository is missing or private, it has no such release, or the release has no %s", err, manifestFile)
	}
	if err != nil {
		return papers{}, err
	}
	stated, err := release.Parse([]byte(manifest))
	if err != nil {
		return papers{}, err //nolint:wrapcheck // the caller names the release
	}
	if d.version != "" && stated.Version != d.version {
		return papers{}, fmt.Errorf("%w: its manifest gives %s", ErrOtherVersion, stated.Version)
	}
	signature, err := d.small(ctx, stated.Version, signatureFile)
	if errors.Is(err, release.ErrNoRelease) {
		return papers{manifest: []byte(manifest)}, nil
	}
	if err != nil {
		return papers{}, err
	}
	return papers{[]byte(manifest), []byte(signature)}, nil
}

func (d download) small(ctx context.Context, version, name string) (string, error) {
	var text strings.Builder
	err := d.github.Fetch(ctx, d.repository, version, name, maxManifestBytes, &text)
	return text.String(), err
}

func (d download) archive(ctx context.Context, found offer) (*os.File, error) {
	d.starting(string(d.repository), found.manifest.Version)
	file, err := os.CreateTemp(d.folder, unfinished)
	if err != nil {
		return nil, fmt.Errorf("make a file for the archive: %w", err)
	}
	if err = d.github.Fetch(ctx, d.repository, found.manifest.Version, found.archive.FileName, release.MaxArchiveBytes, file); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// repositoryOf returns the repository that the installed plugin with the key was
// downloaded from, or that of the first-party plugin where none is recorded.
func (p Plugins) repositoryOf(key string) (release.Repository, error) {
	text, err := readSmall(filepath.Join(p.folderOf(key), sourceFile))
	if errors.Is(err, fs.ErrNotExist) {
		return release.Repository(firstPartyPrefix + key), nil
	}
	if err != nil {
		return "", fmt.Errorf("read which repository the plugin %s is from: %w", key, err)
	}
	repository, err := release.ParseRepository(strings.TrimSpace(string(text)))
	if err != nil {
		return "", fmt.Errorf("read which repository the plugin %s is from, in its file %s: %w; run disco uninstall %s, and then disco install with the repository", key, sourceFile, err, key)
	}
	return repository, nil
}

// originOf returns where a release of an installed plugin comes from.
func (p Plugins) originOf(key string, from From) (origin, error) {
	if from.File != "" {
		return localFile(from.File), nil
	}
	repository, err := p.repositoryOf(key)
	if err != nil {
		return nil, err
	}
	return p.origin(from, repository)
}

// origin returns where a release comes from. One of another publisher gives
// ErrUnverifiedPlugin before anything is downloaded, unless unverified plugins are
// allowed.
func (p Plugins) origin(from From, repository release.Repository) (origin, error) {
	if from.File != "" {
		return localFile(from.File), nil
	}
	if from.Version != "" && !release.IsVersion(from.Version) {
		return nil, fmt.Errorf("%w: %q; give it as MAJOR.MINOR.PATCH, such as 1.2.3", ErrOtherVersion, Printable(from.Version))
	}
	if !strings.HasPrefix(string(repository), firstPartyPrefix) && !p.AllowUnverified {
		return nil, refusal(string(repository), "https://github.com/"+string(repository), ErrOtherPublisher, "")
	}
	transport := p.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	return download{release.NewGitHub(transport, silence), repository, from.Version, p.Folder, p.Downloading}, nil
}
