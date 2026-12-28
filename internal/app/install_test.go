package app_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/release"
	"github.com/icearp/disco/internal/release/releasetest"
)

// folder is an empty plugin folder, and a key that its plugins trust.
type folder struct {
	app.Plugins

	key    *ecdsa.PrivateKey
	log    bytes.Buffer
	warned []error

	downloads []string
}

// Install and Upgrade take the release from the archive at a path.
func (f *folder) Install(ctx context.Context, key, archive string) (app.Installed, error) {
	return f.Plugins.Install(ctx, key, app.From{File: archive})
}

func (f *folder) Upgrade(ctx context.Context, key, archive string, downgrade bool) (app.Upgraded, error) {
	return f.Plugins.Upgrade(ctx, key, app.From{File: archive}, downgrade)
}

func emptyFolder(t *testing.T) *folder {
	t.Helper()
	made := &folder{key: releasetest.Key(t)}
	made.Plugins = app.Plugins{
		Downloading: func(repository, version string) { made.downloads = append(made.downloads, repository+" "+version) },
		Log:         slog.New(slog.NewTextHandler(&made.log, nil)),
		Folder:      filepath.Join(t.TempDir(), "the plugins"), Keys: app.Keys{&made.key.PublicKey},
		Warn:   func(_, _ string, reason error) { made.warned = append(made.warned, reason) },
		Redact: func(_, text string) string { return text },
	}
	return made
}

// holds fails the test unless the plugin zoo is the one with the version and the content,
// or is not there where the version is empty. Nothing else may be in the plugin folder.
func (f *folder) holds(t *testing.T, version, content string) {
	t.Helper()
	entries, err := os.ReadDir(f.Folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if version == "" {
		if len(names) > 0 {
			t.Errorf("the plugin folder has %q, want nothing", names)
		}
		return
	}
	if !slices.Equal(names, []string{"disco-zoo"}) {
		t.Errorf("the plugin folder has %q, want disco-zoo alone", names)
	}
	there, err := f.Inspect("zoo")
	if err != nil || there.Version != version {
		t.Errorf("the plugin has the version %q and Inspect gave the error %v, want %s", there.Version, err, version)
	}
	got, err := os.ReadFile(filepath.Join(f.Folder, "disco-zoo", "disco-zoo"))
	if err != nil || string(got) != content {
		t.Errorf("the executable holds %q, error %v, want %q", got, err, content)
	}
}

// docs/architecture.md, "Build order", step 4: a release installs from a file. Its files
// are then beside the executable, for the check at each start.
func TestInstallFromAFile(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	made, err := f.Install(t.Context(), "zoo", releasetest.Release(t, "zoo", "1.2.3", "a program", f.key))
	if err != nil {
		t.Fatalf("Install gave the error %v", err)
	}
	if made.Key != "zoo" || made.Version != "1.2.3" || made.Unverified != nil || made.Source != "icearp/disco-zoo" || len(f.warned) > 0 {
		t.Errorf("Install gave %+v with the source %q, and warned %v", made, made.Source, f.warned)
	}
	f.holds(t, "1.2.3", "a program")
	about, err := os.Stat(made.Executable)
	if err != nil || about.Mode().Perm() != 0o700 {
		t.Errorf("the executable has the mode %v, error %v, want 0700", about.Mode(), err)
	}
}

// The same check: an altered archive, an archive whose manifest signature does not verify,
// and a plugin that speaks another major version of the contract are each refused. So is
// what is no release of this plugin for this machine. Nothing is left of any.
func TestAReleaseThatIsNotInstalled(t *testing.T) {
	t.Parallel()

	program := []byte("a program")
	for name, wrong := range map[string]struct {
		want  error
		allow bool
		alter func(t *testing.T, f *folder, archive string)
	}{
		"AnAlteredArchive": {release.ErrArchive, true, func(t *testing.T, _ *folder, archive string) {
			t.Helper()
			releasetest.Write(t, archive, releasetest.Pack(t, "zoo", []byte("another program")))
		}},
		"AnAlteredManifest": {app.ErrUnverifiedPlugin, false, func(t *testing.T, _ *folder, archive string) {
			t.Helper()
			path := filepath.Join(filepath.Dir(archive), "manifest.json")
			text, err := os.ReadFile(path) //nolint:gosec // the test made it
			if err != nil {
				t.Fatal(err)
			}
			releasetest.Write(t, path, append(text, '\n'))
		}},
		"AnotherKey": {release.ErrSignature, false, func(t *testing.T, _ *folder, archive string) {
			t.Helper()
			releasetest.WriteManifest(t, filepath.Dir(archive), releasetest.Manifest("zoo", "1.2.3", releasetest.Pack(t, "zoo", program), program), releasetest.Key(t))
		}},
		"NoSignature": {app.ErrNotSigned, false, func(t *testing.T, _ *folder, archive string) {
			t.Helper()
			if err := os.Remove(filepath.Join(filepath.Dir(archive), "manifest.json.sig")); err != nil {
				t.Fatal(err)
			}
		}},
		"NoManifest": {app.ErrNoManifest, true, func(t *testing.T, _ *folder, archive string) {
			t.Helper()
			if err := os.Remove(filepath.Join(filepath.Dir(archive), "manifest.json")); err != nil {
				t.Fatal(err)
			}
		}},
		"ANewerContract": {app.ErrNewerContract, true, func(t *testing.T, f *folder, archive string) {
			t.Helper()
			manifest := releasetest.Manifest("zoo", "1.2.3", releasetest.Pack(t, "zoo", program), program)
			manifest.ContractVersion = "1.0"
			releasetest.WriteManifest(t, filepath.Dir(archive), manifest, f.key)
		}},
		"AnotherPlugin": {app.ErrOtherName, true, func(t *testing.T, f *folder, archive string) {
			t.Helper()
			releasetest.WriteManifest(t, filepath.Dir(archive), releasetest.Manifest("farm", "1.2.3", releasetest.Pack(t, "zoo", program), program), f.key)
		}},
		"AnotherMachine": {release.ErrPlatform, true, func(t *testing.T, f *folder, archive string) {
			t.Helper()
			manifest := releasetest.Manifest("zoo", "1.2.3", releasetest.Pack(t, "zoo", program), program)
			manifest.Archives[0].OS = "plan9"
			releasetest.WriteManifest(t, filepath.Dir(archive), manifest, f.key)
		}},
		"NoArchive": {fs.ErrNotExist, true, func(t *testing.T, _ *folder, archive string) {
			t.Helper()
			if err := os.Remove(archive); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := emptyFolder(t)
			f.AllowUnverified = wrong.allow
			archive := releasetest.Release(t, "zoo", "1.2.3", string(program), f.key)
			wrong.alter(t, f, archive)
			if _, err := f.Install(t.Context(), "zoo", archive); !errors.Is(err, wrong.want) {
				t.Errorf("Install gave the error %v, want %v", err, wrong.want)
			}
			f.holds(t, "", "")

			// An upgrade asks the same, and leaves the plugin that was there.
			if _, err := f.Install(t.Context(), "zoo", releasetest.Release(t, "zoo", "1.0.0", "the first", f.key)); err != nil {
				t.Fatalf("the install of a good release gave the error %v", err)
			}
			if _, err := f.Upgrade(t.Context(), "zoo", archive, false); !errors.Is(err, wrong.want) {
				t.Errorf("Upgrade gave the error %v, want %v", err, wrong.want)
			}
			f.holds(t, "1.0.0", "the first")
			if len(f.warned) > 0 {
				t.Errorf("a plugin that was not installed was warned of: %v", f.warned)
			}
		})
	}
}

// docs/architecture.md, "Decisions", at Unverified plugins: with the setting on, a plugin
// with no signature is installed, after a warning.
func TestAnUnverifiedReleaseIsInstalledWhenAllowed(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	f.AllowUnverified = true
	made, err := f.Install(t.Context(), "zoo", releasetest.Release(t, "zoo", "1.2.3", "a program", nil))
	if err != nil {
		t.Fatalf("Install gave the error %v", err)
	}
	if !errors.Is(made.Unverified, app.ErrNotSigned) || made.Source != "" || len(f.warned) != 1 || !errors.Is(f.warned[0], app.ErrNotSigned) {
		t.Errorf("Install gave %+v with the source %q, and warned %v", made, made.Source, f.warned)
	}
	f.holds(t, "1.2.3", "a program")
}

// docs/architecture.md, "CLI surface": install only adds a plugin, and upgrade replaces
// one. Anything in the plugin's place counts, as an executable does that was put there by
// hand.
func TestInstallReplacesNothing(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	if err := os.MkdirAll(filepath.Join(f.Folder, "disco-zoo"), 0o700); err != nil {
		t.Fatal(err)
	}
	byHand := filepath.Join(f.Folder, "disco-zoo", "disco-zoo")
	releasetest.Write(t, byHand, []byte("by hand"))
	archive := releasetest.Release(t, "zoo", "1.2.3", "a program", f.key)
	if _, err := f.Install(t.Context(), "zoo", archive); !errors.Is(err, app.ErrInstalled) || !strings.Contains(err.Error(), "run disco upgrade zoo --from "+archive) {
		t.Errorf("Install gave the error %v, want app.ErrInstalled", err)
	}
	if content, err := os.ReadFile(byHand); err != nil || string(content) != "by hand" { //nolint:gosec // the test made it
		t.Errorf("the file put there by hand holds %q, error %v", content, err)
	}
	if _, err := f.Upgrade(t.Context(), "zoo", archive, false); !errors.Is(err, app.ErrVersionUnknown) {
		t.Errorf("Upgrade gave the error %v, want app.ErrVersionUnknown", err)
	}
	done, err := f.Upgrade(t.Context(), "zoo", archive, true)
	if err != nil || done.Was != "" || done.Is.Version != "1.2.3" {
		t.Errorf("Upgrade gave %+v and the error %v", done, err)
	}
	f.holds(t, "1.2.3", "a program")
}

// docs/architecture.md, "Build order", step 4: an upgrade to an older plugin version is
// refused without the downgrade flag.
func TestUpgrade(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	of := func(version string) string { return releasetest.Release(t, "zoo", version, "program "+version, f.key) }
	if _, err := f.Upgrade(t.Context(), "zoo", of("1.9.0"), false); !errors.Is(err, app.ErrNoPlugin) {
		t.Errorf("Upgrade of a plugin that is not there gave the error %v, want app.ErrNoPlugin", err)
	}
	f.holds(t, "", "")
	if _, err := f.Install(t.Context(), "zoo", of("1.9.0")); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		from, to  string
		downgrade bool
	}{{"1.9.0", "1.10.0", false}, {"1.10.0", "1.9.0", true}} {
		done, err := f.Upgrade(t.Context(), "zoo", of(step.to), step.downgrade)
		if err != nil || done.Was != step.from || done.Is.Version != step.to || done.Already {
			t.Errorf("Upgrade from %s to %s gave %+v and the error %v", step.from, step.to, done, err)
		}
		f.holds(t, step.to, "program "+step.to)
	}
	if _, err := f.Upgrade(t.Context(), "zoo", of("1.8.9"), false); !errors.Is(err, app.ErrOlderVersion) {
		t.Errorf("Upgrade to an older version gave the error %v, want app.ErrOlderVersion", err)
	}
	f.holds(t, "1.9.0", "program 1.9.0")
}

// docs/architecture.md, "CLI surface", at The commands for plugins: a plugin that is
// verified and is that of the release is left as it is, and its archive is not read.
func TestAnUpgradeToTheVersionThatIsThere(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	f.AllowUnverified = true
	of := func(version, program string, key *ecdsa.PrivateKey) string {
		return releasetest.Release(t, "zoo", version, program, key)
	}
	if _, err := f.Install(t.Context(), "zoo", of("1.0.0", "not signed", nil)); err != nil {
		t.Fatal(err)
	}
	if done, err := f.Upgrade(t.Context(), "zoo", of("1.0.0", "signed", f.key), false); err != nil || done.Already {
		t.Errorf("Upgrade of a plugin that is not verified gave %+v and the error %v", done, err)
	}
	f.holds(t, "1.0.0", "signed")
	f.warned = nil
	archive := of("1.0.0", "signed", nil)
	releasetest.Write(t, archive, []byte("no archive"))
	done, err := f.Upgrade(t.Context(), "zoo", archive, false)
	if err != nil || !done.Already || done.Was != "1.0.0" || done.Is.Version != "1.0.0" || len(f.warned) > 0 {
		t.Errorf("Upgrade gave %+v and the error %v, and warned %v", done, err, f.warned)
	}
	f.holds(t, "1.0.0", "signed")

	// One version with two executables is not the same release.
	if done, err = f.Upgrade(t.Context(), "zoo", of("1.0.0", "another", f.key), false); err != nil || done.Already {
		t.Errorf("Upgrade to another executable of the version gave %+v and the error %v", done, err)
	}
	f.holds(t, "1.0.0", "another")
	// Nor is one executable under two versions.
	if done, err = f.Upgrade(t.Context(), "zoo", of("1.0.1", "another", f.key), false); err != nil || done.Already {
		t.Errorf("Upgrade to a version with the same executable gave %+v and the error %v", done, err)
	}
	f.holds(t, "1.0.1", "another")
}

// The same, where the executable that is there was altered or cannot run. disco names an
// upgrade as what mends that, and it must not become a downgrade unseen.
func TestAnUpgradeOfABrokenPluginIsNoDowngrade(t *testing.T) {
	t.Parallel()

	manifest := func(path string) string { return filepath.Join(filepath.Dir(path), "manifest.json") }
	for name, spoil := range map[string]func(path string) error{
		"Altered":              func(path string) error { return os.WriteFile(path, []byte("altered"), 0o600) },
		"CannotRun":            func(path string) error { return os.Chmod(path, 0o600) },
		"Gone":                 os.Remove,
		"NoSignature":          func(path string) error { return os.Remove(manifest(path) + ".sig") },
		"SignatureNotReadable": func(path string) error { return os.Chmod(manifest(path)+".sig", 0) },
		"ManifestGone":         func(path string) error { return os.Remove(manifest(path)) },
		"ManifestOfAnother": func(path string) error {
			text, err := os.ReadFile(manifest(path))
			return errors.Join(err, os.WriteFile(manifest(path), bytes.Replace(text, []byte(`"zoo"`), []byte(`"farm"`), 1), 0o600)) //nolint:gosec // the test installed it
		},
		"ManifestCutOff":      func(path string) error { return os.Truncate(manifest(path), 20) },
		"ManifestNotReadable": func(path string) error { return os.Chmod(manifest(path), 0) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := emptyFolder(t)
			made, err := f.Install(t.Context(), "zoo", releasetest.Release(t, "zoo", "2.0.0", "a program", f.key))
			if err != nil {
				t.Fatal(err)
			}
			if err = spoil(made.Executable); err != nil {
				t.Fatal(err)
			}
			want := app.ErrOlderVersion
			if strings.HasPrefix(name, "Manifest") {
				want = app.ErrVersionUnknown
			}
			if _, err = f.Upgrade(t.Context(), "zoo", releasetest.Release(t, "zoo", "1.0.0", "older", f.key), false); !errors.Is(err, want) {
				t.Errorf("Upgrade gave the error %v, want %v", err, want)
			}
			done, err := f.Upgrade(t.Context(), "zoo", releasetest.Release(t, "zoo", "2.0.0", "a program", f.key), errors.Is(want, app.ErrVersionUnknown))
			if err != nil || done.Already {
				t.Errorf("Upgrade to the same version gave %+v and the error %v", done, err)
			}
			f.holds(t, "2.0.0", "a program")
		})
	}
}

// What cannot be cleared away is said, and neither hides a change that was made nor stops
// the next one.
func TestALeftoverThatCannotBeRemoved(t *testing.T) {
	t.Parallel()

	if os.Getuid() == 0 {
		t.Skip("root may remove what a mode forbids")
	}
	f := emptyFolder(t)
	of := func(version string) string { return releasetest.Release(t, "zoo", version, "program "+version, f.key) }
	stuck := func() {
		t.Helper()
		if err := os.Chmod(filepath.Join(f.Folder, "disco-zoo"), 0o500); err != nil { //nolint:gosec // a folder must be entered
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		left, err := filepath.Glob(filepath.Join(f.Folder, ".unfinished-*"))
		for _, folder := range left {
			err = errors.Join(err, os.Chmod(folder, 0o700)) //nolint:gosec // as above
		}
		if err != nil || len(left) != 2 {
			t.Errorf("%q were left, error %v, want two", left, err)
		}
	})
	if _, err := f.Install(t.Context(), "zoo", of("1.0.0")); err != nil {
		t.Fatal(err)
	}
	stuck()
	if done, err := f.Upgrade(t.Context(), "zoo", of("2.0.0"), false); err != nil || done.Is.Version != "2.0.0" {
		t.Errorf("Upgrade gave %+v and the error %v", done, err)
	}
	if !strings.Contains(f.log.String(), ".unfinished-") {
		t.Errorf("the log does not name what is left:\n%s", f.log.String())
	}
	stuck()
	if err := f.Uninstall("zoo"); err != nil {
		t.Errorf("Uninstall gave the error %v", err)
	}
	if _, err := f.Install(t.Context(), "zoo", of("1.0.0")); err != nil {
		t.Errorf("Install gave the error %v", err)
	}
}

// Whatever stands in the plugin's place, following what the messages say must end. A link
// is the user's, and is left as it is.
func TestALinkInThePlaceOfAPlugin(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	if err := os.Mkdir(f.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.Folder, "disco-zoo")
	if err := os.Symlink("nowhere", link); err != nil {
		t.Fatal(err)
	}
	archive := releasetest.Release(t, "zoo", "1.0.0", "a program", f.key)
	_, installing := f.Install(t.Context(), "zoo", archive)
	_, upgrading := f.Upgrade(t.Context(), "zoo", archive, false)
	if !errors.Is(installing, app.ErrInstalled) || !errors.Is(upgrading, app.ErrNotDisco) || !errors.Is(f.Uninstall("zoo"), app.ErrNotDisco) {
		t.Errorf("Install gave the error %v and Upgrade %v", installing, upgrading)
	}
	if to, err := os.Readlink(link); err != nil || to != "nowhere" {
		t.Errorf("the link leads to %q, error %v", to, err)
	}
}

// An interrupt while the archive is unpacked leaves the plugin that was there, and what a
// killed install left goes with the next change.
func TestAnInstallThatEndsEarly(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	archive := releasetest.Release(t, "zoo", "2.0.0", "a program", f.key)
	if _, err := f.Install(ctx, "zoo", archive); !errors.Is(err, context.Canceled) {
		t.Errorf("Install gave the error %v, want context.Canceled", err)
	}
	f.holds(t, "", "")
	if _, err := f.Install(t.Context(), "zoo", releasetest.Release(t, "zoo", "1.0.0", "the first", f.key)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Upgrade(ctx, "zoo", archive, false); !errors.Is(err, context.Canceled) {
		t.Errorf("Upgrade gave the error %v, want context.Canceled", err)
	}
	f.holds(t, "1.0.0", "the first")

	left := filepath.Join(f.Folder, ".unfinished-123")
	if err := os.Mkdir(left, 0o700); err != nil {
		t.Fatal(err)
	}
	releasetest.Write(t, filepath.Join(left, "disco-zoo"), []byte("half"))
	if all, err := f.List(); err != nil || len(all) != 1 {
		t.Errorf("List gave %+v and the error %v, want zoo alone", all, err)
	}
	if _, err := f.Upgrade(t.Context(), "zoo", archive, false); err != nil {
		t.Errorf("Upgrade gave the error %v", err)
	}
	f.holds(t, "2.0.0", "a program")
}

func TestUninstall(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	if err := f.Uninstall("zoo"); !errors.Is(err, app.ErrNoPlugin) {
		t.Errorf("Uninstall of a plugin that is not there gave the error %v, want app.ErrNoPlugin", err)
	}
	if _, err := f.Install(t.Context(), "zoo", releasetest.Release(t, "zoo", "1.0.0", "a program", f.key)); err != nil {
		t.Fatal(err)
	}
	// What is not disco's stays, and the plugin with it.
	mine := filepath.Join(f.Folder, "disco-zoo", "notes.txt")
	releasetest.Write(t, mine, []byte("mine"))
	if err := f.Uninstall("zoo"); !errors.Is(err, app.ErrNotDisco) {
		t.Errorf("Uninstall of a folder with a file of the user's gave the error %v, want app.ErrNotDisco", err)
	}
	if _, err := f.Upgrade(t.Context(), "zoo", releasetest.Release(t, "zoo", "2.0.0", "another", f.key), false); !errors.Is(err, app.ErrNotDisco) {
		t.Errorf("Upgrade of a folder with a file of the user's gave the error %v, want app.ErrNotDisco", err)
	}
	if content, err := os.ReadFile(mine); err != nil || string(content) != "mine" { //nolint:gosec // the test made it
		t.Errorf("the user's file holds %q, error %v", content, err)
	}
	f.holds(t, "1.0.0", "a program")
	if err := os.Remove(mine); err != nil {
		t.Fatal(err)
	}
	// Nor does a folder count as disco's because of its name.
	executable := filepath.Join(f.Folder, "disco-zoo", "disco-zoo")
	if err := errors.Join(os.Rename(executable, executable+".aside"), os.Mkdir(executable, 0o700), os.Rename(executable+".aside", filepath.Join(executable, "mine"))); err != nil {
		t.Fatal(err)
	}
	if err := f.Uninstall("zoo"); !errors.Is(err, app.ErrNotDisco) {
		t.Errorf("Uninstall with a folder in the place of the executable gave the error %v, want app.ErrNotDisco", err)
	}
	if err := errors.Join(os.Rename(filepath.Join(executable, "mine"), executable+".aside"), os.Remove(executable), os.Rename(executable+".aside", executable)); err != nil {
		t.Fatal(err)
	}
	if err := f.Uninstall("zoo"); err != nil {
		t.Errorf("Uninstall gave the error %v", err)
	}
	f.holds(t, "", "")
}

// Two that change the plugin folder at once would clear away each other's work.
func TestOneChangeAtATime(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	if err := os.Mkdir(f.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(f.Folder)
	if err != nil {
		t.Fatal(err)
	}
	// Shared, so that a change must ask for the folder alone.
	if err = syscall.Flock(int(held.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	archive := releasetest.Release(t, "zoo", "1.0.0", "a program", f.key)
	_, installing := f.Install(t.Context(), "zoo", archive)
	_, upgrading := f.Upgrade(t.Context(), "zoo", archive, false)
	for _, err := range []error{installing, upgrading, f.Uninstall("zoo")} {
		if !errors.Is(err, app.ErrInstallBusy) {
			t.Errorf("a change while another runs gave the error %v, want app.ErrInstallBusy", err)
		}
	}
	if err = held.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Install(t.Context(), "zoo", archive); err != nil {
		t.Errorf("Install once the other had ended gave the error %v", err)
	}
}

// A program that is started while the folder is locked holds the open folder until it runs,
// and must not hold the lock with it.
func TestTheLockEndsWithTheChange(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	archive := releasetest.Release(t, "zoo", "1.0.0", "a program", f.key)
	var copied int
	f.Warn = func(string, string, error) {
		copied = copyOfTheFolder(t, f.Folder)
	}
	f.AllowUnverified, f.Keys = true, nil
	if _, err := f.Install(t.Context(), "zoo", archive); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(copied) //nolint:errcheck // the test is over
	if err := f.Uninstall("zoo"); err != nil {
		t.Errorf("Uninstall while a copy of the open folder is there gave the error %v", err)
	}
}

// copyOfTheFolder returns another descriptor of the plugin folder that this process has
// open, as a program that is just started has one.
func copyOfTheFolder(t *testing.T, folder string) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if to, err := os.Readlink("/proc/self/fd/" + entry.Name()); err != nil || to != folder {
			continue
		}
		number, err := strconv.Atoi(entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		copied, err := syscall.Dup(number)
		if err != nil {
			t.Fatal(err)
		}
		return copied
	}
	t.Fatal("the plugin folder is not open")
	return 0
}

// A key becomes a part of a path that is removed.
func TestAChangeOfWhatIsNoKey(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	archive := releasetest.Release(t, "zoo", "1.0.0", "a program", f.key)
	for _, key := range []string{"", ".", "..", "../x", "zoo/", "Zoo"} {
		if _, err := f.Install(t.Context(), key, archive); !errors.Is(err, app.ErrPluginKey) && !errors.Is(err, release.ErrRepository) {
			t.Errorf("Install of %q gave the error %v, want app.ErrPluginKey or release.ErrRepository", key, err)
		}
		_, upgrading := f.Upgrade(t.Context(), key, archive, false)
		_, inspecting := f.Inspect(key)
		for _, err := range []error{upgrading, inspecting, f.Uninstall(key)} {
			if !errors.Is(err, app.ErrPluginKey) {
				t.Errorf("the key %q gave the error %v, want app.ErrPluginKey", key, err)
			}
		}
	}
}

// docs/architecture.md, "CLI surface": the list has each installed plugin, also one that
// cannot run.
func TestList(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	if all, err := f.List(); err != nil || len(all) != 0 {
		t.Errorf("List with no plugin folder gave %+v and the error %v", all, err)
	}
	if _, err := f.Install(t.Context(), "zoo", releasetest.Release(t, "zoo", "1.0.0", "a program", f.key)); err != nil {
		t.Fatal(err)
	}
	for _, empty := range []string{"disco-farm", "other", "disco-No"} {
		if err := os.Mkdir(filepath.Join(f.Folder, empty), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	all, err := f.List()
	if err != nil || len(all) != 2 {
		t.Fatalf("List gave %+v and the error %v, want two plugins", all, err)
	}
	if all[0].Key != "farm" || !errors.Is(all[0].Unverified, app.ErrNoPlugin) || all[0].Source != "" {
		t.Errorf("the first is %+v, want farm, with nothing in it", all[0])
	}
	if all[1].Key != "zoo" || all[1].Version != "1.0.0" || all[1].Unverified != nil {
		t.Errorf("the second is %+v, want zoo 1.0.0", all[1])
	}
}

// A manifest is read whole into memory, and one that nobody writes would never end.
func TestAManifestThatCannotBeRead(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	f.AllowUnverified = true
	archive := releasetest.Release(t, "zoo", "1.0.0", "a program", f.key)
	path := filepath.Join(filepath.Dir(archive), "manifest.json")
	releasetest.Write(t, path, []byte(strings.Repeat(" ", 1<<20+1)))
	if _, err := f.Install(t.Context(), "zoo", archive); err == nil || errors.Is(err, release.ErrManifest) {
		t.Errorf("a manifest that is too large gave the error %v, want one of its size", err)
	}
	if err := errors.Join(os.Remove(path), syscall.Mkfifo(path, 0o600)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Install(t.Context(), "zoo", archive); err == nil {
		t.Error("a manifest that is a named pipe gave no error")
	}
	f.holds(t, "", "")
}
