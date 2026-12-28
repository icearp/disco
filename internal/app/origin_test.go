package app_test

import (
	"crypto/ecdsa"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/release"
	"github.com/icearp/disco/internal/release/releasetest"
)

// online is an empty plugin folder with a stand-in for github.com.
func online(t *testing.T) (*folder, *releasetest.Site) {
	t.Helper()
	f, site := emptyFolder(t), releasetest.NewSite(t)
	f.Transport = site.Transport(t)
	return f, site
}

// publish publishes a release of the plugin zoo in a repository, where it is the latest.
func publish(t *testing.T, site *releasetest.Site, repository, version string, key *ecdsa.PrivateKey) {
	t.Helper()
	site.Publish(t, repository, version, releasetest.Release(t, "zoo", version, "program "+version, key))
}

// docs/architecture.md, "Build order", step 4: a release installs from the network, the
// latest one where no version is named.
func TestInstallAndUpgradeFromTheNetwork(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	for _, version := range []string{"1.0.0", "1.1.0"} {
		publish(t, site, "icearp/disco-zoo", version, f.key)
	}
	made, err := f.Plugins.Install(t.Context(), "zoo", app.From{Version: "1.0.0"})
	if err != nil || made.Version != "1.0.0" || made.Unverified != nil || made.Source != "icearp/disco-zoo" {
		t.Fatalf("Install gave %+v and the error %v", made, err)
	}
	f.holds(t, "1.0.0", "program 1.0.0")
	done, err := f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false)
	if err != nil || done.Was != "1.0.0" || done.Is.Version != "1.1.0" {
		t.Errorf("Upgrade gave %+v and the error %v", done, err)
	}
	f.holds(t, "1.1.0", "program 1.1.0")
	if want := []string{"icearp/disco-zoo 1.0.0", "icearp/disco-zoo 1.1.0"}; !slices.Equal(f.downloads, want) || len(f.warned) > 0 {
		t.Errorf("the downloads were %q, want %q, and the warnings %v", f.downloads, want, f.warned)
	}

	// The archive of a release that is installed is not downloaded again.
	before := len(site.Requests())
	if done, err = f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false); err != nil || !done.Already {
		t.Errorf("Upgrade to the version that is there gave %+v and the error %v", done, err)
	}
	if after := site.Requests()[before:]; len(f.downloads) != 2 || slices.ContainsFunc(after, func(one string) bool { return strings.HasSuffix(one, ".tar.gz") }) {
		t.Errorf("it asked for %q", after)
	}
	if _, err = f.Plugins.Upgrade(t.Context(), "zoo", app.From{Version: "1.0.0"}, false); !errors.Is(err, app.ErrOlderVersion) {
		t.Errorf("Upgrade to an older version gave the error %v, want app.ErrOlderVersion", err)
	}
	if _, err = f.Plugins.Upgrade(t.Context(), "zoo", app.From{Version: "1.0.0"}, true); err != nil {
		t.Errorf("Upgrade to an older version that is allowed gave the error %v", err)
	}
	f.holds(t, "1.0.0", "program 1.0.0")
}

// docs/architecture.md, "Installing and verifying a plugin", at Another publisher's
// plugin: it is refused before anything is downloaded unless unverified plugins are
// allowed, and its repository is recorded, so that an upgrade knows the source.
func TestAnotherPublishersPlugin(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	publish(t, site, "acme/Zoo.plugin", "1.0.0", nil)
	if _, err := f.Plugins.Install(t.Context(), "acme/Zoo.plugin", app.From{}); !errors.Is(err, app.ErrUnverifiedPlugin) || !errors.Is(err, app.ErrOtherPublisher) {
		t.Errorf("Install gave the error %v, want app.ErrUnverifiedPlugin and app.ErrOtherPublisher", err)
	}
	if asked := site.Requests(); len(asked) > 0 {
		t.Errorf("a refused plugin was asked for: %q", asked)
	}
	f.holds(t, "", "")

	f.AllowUnverified = true
	made, err := f.Plugins.Install(t.Context(), "acme/Zoo.plugin", app.From{})
	if err != nil || made.Key != "zoo" || made.Source != "acme/Zoo.plugin" || !errors.Is(made.Unverified, app.ErrNotSigned) || len(f.warned) != 1 {
		t.Fatalf("Install gave %+v and the error %v, and warned %v", made, err, f.warned)
	}
	publish(t, site, "acme/Zoo.plugin", "1.1.0", nil)
	if done, failed := f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false); failed != nil || done.Is.Version != "1.1.0" || done.Is.Source != "acme/Zoo.plugin" {
		t.Errorf("Upgrade gave %+v and the error %v", done, failed)
	}
	// One plugin per key, also where only the manifest has the key.
	if _, err = f.Plugins.Install(t.Context(), "acme/Zoo.plugin", app.From{}); !errors.Is(err, app.ErrInstalled) {
		t.Errorf("Install of a key that is there gave the error %v, want app.ErrInstalled", err)
	}
	before := len(site.Requests())
	if _, err = f.Plugins.Install(t.Context(), "zoo", app.From{}); !errors.Is(err, app.ErrInstalled) {
		t.Errorf("Install of a key that is there gave the error %v, want app.ErrInstalled", err)
	}
	f.AllowUnverified = false
	if _, err = f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false); !errors.Is(err, app.ErrOtherPublisher) {
		t.Errorf("Upgrade with unverified plugins refused gave the error %v, want app.ErrOtherPublisher", err)
	}
	if after := site.Requests()[before:]; len(after) > 0 {
		t.Errorf("a refused upgrade asked for %q", after)
	}
	if err = f.Uninstall("zoo"); err != nil {
		t.Errorf("Uninstall gave the error %v", err)
	}
	f.holds(t, "", "")
}

// What is signed by the project is the project's, wherever it was downloaded from: its next
// release comes from the project's repository.
func TestASignedReleaseInAnotherRepository(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	publish(t, site, "acme/mirror", "1.0.0", f.key)
	publish(t, site, "icearp/disco-zoo", "1.1.0", f.key)
	f.AllowUnverified = true
	made, err := f.Plugins.Install(t.Context(), "acme/mirror", app.From{})
	if err != nil || made.Unverified != nil || made.Source != "icearp/disco-zoo" {
		t.Errorf("Install gave %+v and the error %v", made, err)
	}
	f.AllowUnverified = false
	if _, err = f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false); err != nil {
		t.Errorf("Upgrade gave the error %v", err)
	}
	f.holds(t, "1.1.0", "program 1.1.0")
}

// docs/architecture.md, "Installing and verifying a plugin", at Downgrade: the user names
// the release too.
func TestADowngradeNamesTheRelease(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	publish(t, site, "icearp/disco-zoo", "2.0.0", f.key)
	if _, err := f.Plugins.Install(t.Context(), "zoo", app.From{}); err != nil {
		t.Fatal(err)
	}
	publish(t, site, "icearp/disco-zoo", "1.0.0", f.key)
	if _, err := f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, true); !errors.Is(err, app.ErrDowngradeOfWhat) {
		t.Errorf("Upgrade gave the error %v, want app.ErrDowngradeOfWhat", err)
	}
	f.holds(t, "2.0.0", "program 2.0.0")
}

// A plugin with no signature and no recorded source may be anyone's, so the project's does
// not take its place.
func TestAPluginOfAnUnknownPublisher(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	f.AllowUnverified = true
	publish(t, site, "icearp/disco-zoo", "5.0.0", f.key)
	if _, err := f.Install(t.Context(), "zoo", releasetest.Release(t, "zoo", "1.0.0", "a program", nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false); !errors.Is(err, app.ErrUnknownSource) {
		t.Errorf("Upgrade gave the error %v, want app.ErrUnknownSource", err)
	}
	if asked := site.Requests(); len(asked) > 0 {
		t.Errorf("it asked for %q", asked)
	}
	f.holds(t, "1.0.0", "a program")
	if _, err := f.Upgrade(t.Context(), "zoo", releasetest.Release(t, "zoo", "1.1.0", "newer", nil), false); err != nil {
		t.Errorf("Upgrade from a file gave the error %v", err)
	}
	f.holds(t, "1.1.0", "newer")

	// Nor where a verified plugin made way for a file, whoever signed that.
	verified := releasetest.Release(t, "zoo", "2.0.0", "the project's", f.key)
	stranger := releasetest.Release(t, "zoo", "3.0.0", "a stranger's", releasetest.Key(t))
	for _, archive := range []string{verified, stranger} {
		if _, err := f.Upgrade(t.Context(), "zoo", archive, false); err != nil {
			t.Fatal(err)
		}
	}
	f.AllowUnverified = false
	if _, err := f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false); !errors.Is(err, app.ErrUnknownSource) {
		t.Errorf("Upgrade of a stranger's plugin gave the error %v, want app.ErrUnknownSource", err)
	}
	f.holds(t, "3.0.0", "a stranger's")
}

// docs/architecture.md, "Signing key", at After a rotation: a plugin whose key was retired
// since is refused at start until it is upgraded.
func TestAnUpgradeAfterAKeyWasRetired(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	publish(t, site, "icearp/disco-zoo", "1.0.0", f.key)
	if _, err := f.Plugins.Install(t.Context(), "zoo", app.From{}); err != nil {
		t.Fatal(err)
	}
	next := releasetest.Key(t)
	f.Keys = app.Keys{&next.PublicKey}
	publish(t, site, "icearp/disco-zoo", "1.1.0", next)
	if there, err := f.Inspect("zoo"); err != nil || !errors.Is(there.Unverified, release.ErrSignature) {
		t.Errorf("Inspect gave %+v and the error %v", there, err)
	}
	if done, err := f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false); err != nil || done.Is.Unverified != nil {
		t.Errorf("Upgrade gave %+v and the error %v", done, err)
	}
	f.holds(t, "1.1.0", "program 1.1.0")
}

// A release that was installed before disco had its key is the project's once disco has it.
func TestAPluginWhoseKeyDiscoGotLater(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	keys := f.Keys
	f.Keys, f.AllowUnverified = nil, true
	if _, err := f.Install(t.Context(), "zoo", releasetest.Release(t, "zoo", "1.0.0", "a program", f.key)); err != nil {
		t.Fatal(err)
	}
	f.Keys, f.AllowUnverified = keys, false
	publish(t, site, "icearp/disco-zoo", "1.1.0", f.key)
	if there, err := f.Inspect("zoo"); err != nil || there.Unverified != nil || there.Source != "icearp/disco-zoo" {
		t.Errorf("Inspect gave %+v and the error %v", there, err)
	}
	if _, err := f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false); err != nil {
		t.Errorf("Upgrade gave the error %v", err)
	}
	f.holds(t, "1.1.0", "program 1.1.0")
}

// The command that a refused start names must bring the plugin of the same publisher, and
// must not be one that is refused.
func TestTheCommandThatInstallsAfresh(t *testing.T) {
	t.Parallel()

	const (
		manifest   = "manifest.json"
		executable = "disco-zoo"
		upgrade    = "run disco upgrade zoo"
		unknown    = "disco install zoo --from"
	)
	for name, test := range map[string]struct {
		from   string // the repository, or empty for a file
		broken string
		want   string
	}{
		"another publisher's, altered":              {"acme/zoo", executable, upgrade},
		"another publisher's, with a bad manifest":  {"acme/zoo", manifest, "disco uninstall zoo and then disco install acme/zoo"},
		"the project's, with a bad manifest":        {"icearp/disco-zoo", manifest, "disco uninstall zoo and then disco install zoo"},
		"of an unknown publisher, altered":          {"", executable, unknown},
		"of an unknown publisher, with no manifest": {"", manifest, unknown},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, site := online(t)
			f.AllowUnverified = true
			from, plugin := app.From{}, test.from
			if test.from == "" {
				from.File, plugin = releasetest.Release(t, "zoo", "1.0.0", "a program", nil), "zoo"
			} else {
				publish(t, site, test.from, "1.0.0", nil)
			}
			if _, err := f.Plugins.Install(t.Context(), plugin, from); err != nil {
				t.Fatal(err)
			}
			f.AllowUnverified = false
			broken := filepath.Join(f.Folder, "disco-zoo", test.broken)
			releasetest.Write(t, broken, []byte("{"))
			if _, err := f.Start(t.Context(), "zoo"); !errors.Is(err, app.ErrUnverifiedPlugin) || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Start gave the error %v, want app.ErrUnverifiedPlugin with %q", err, test.want)
			}
			if test.broken != executable {
				return
			}
			if err := os.Remove(broken); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Start(t.Context(), "zoo"); !errors.Is(err, app.ErrNoPlugin) || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Start with no executable gave the error %v, want app.ErrNoPlugin with %q", err, test.want)
			}
		})
	}
}

// Where nothing is installed there is nothing to uninstall first.
func TestTheCommandForAPluginThatIsNotThere(t *testing.T) {
	t.Parallel()

	_, err := emptyFolder(t).Start(t.Context(), "zoo")
	if !errors.Is(err, app.ErrNoPlugin) || !strings.HasSuffix(err.Error(), "; run disco install zoo") {
		t.Errorf("Start gave the error %v, want app.ErrNoPlugin with disco install", err)
	}
}

// Another publisher can hand its repository on to the project, whose signature says so.
func TestAPublisherThatHandsOverToTheProject(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	f.AllowUnverified = true
	publish(t, site, "acme/zoo", "1.0.0", nil)
	if _, err := f.Plugins.Install(t.Context(), "acme/zoo", app.From{}); err != nil {
		t.Fatal(err)
	}
	publish(t, site, "acme/zoo", "1.1.0", f.key)
	if done, err := f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false); err != nil || done.Is.Source != "icearp/disco-zoo" {
		t.Errorf("Upgrade gave %+v and the error %v", done, err)
	}
}

// A source that cannot be read must not send an upgrade to another publisher.
func TestASourceThatCannotBeRead(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	f.AllowUnverified = true
	publish(t, site, "acme/zoo", "1.0.0", nil)
	publish(t, site, "icearp/disco-zoo", "5.0.0", f.key)
	if _, err := f.Plugins.Install(t.Context(), "acme/zoo", app.From{}); err != nil {
		t.Fatal(err)
	}
	releasetest.Write(t, filepath.Join(f.Folder, "disco-zoo", "source"), []byte("nonsense"))
	if there, err := f.Inspect("zoo"); err != nil || there.Source != "" || !strings.Contains(f.log.String(), "nonsense") {
		t.Errorf("Inspect gave %+v and the error %v, and logged\n%s", there, err, f.log.String())
	}
	if _, err := f.Plugins.Upgrade(t.Context(), "zoo", app.From{}, false); !errors.Is(err, release.ErrRepository) {
		t.Errorf("Upgrade gave the error %v, want release.ErrRepository", err)
	}
	f.holds(t, "1.0.0", "program 1.0.0")
}

// The project's own repository is the plugin's key by another name.
func TestTheFirstPartyRepositoryByItsName(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	publish(t, site, "icearp/disco-zoo", "1.0.0", f.key)
	if made, err := f.Plugins.Install(t.Context(), "icearp/disco-zoo", app.From{}); err != nil || made.Unverified != nil {
		t.Errorf("Install gave %+v and the error %v", made, err)
	}
	f.holds(t, "1.0.0", "program 1.0.0")
	if err := f.Uninstall("zoo"); err != nil {
		t.Fatal(err)
	}
	// It has the plugin of its own name, and no other, also with a good signature.
	site.Publish(t, "icearp/disco-zoo", "1.0.0", releasetest.Release(t, "farm", "1.0.0", "a program", f.key))
	if _, err := f.Plugins.Install(t.Context(), "icearp/disco-zoo", app.From{}); !errors.Is(err, app.ErrOtherName) {
		t.Errorf("Install of another plugin gave the error %v, want app.ErrOtherName", err)
	}
	f.holds(t, "", "")
}

// The name in a manifest becomes a part of a path.
func TestAManifestWithANameThatIsNoKey(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	f.AllowUnverified = true
	path := releasetest.Release(t, "zoo", "1.0.0", "a program", nil)
	packed := releasetest.Pack(t, "zoo", []byte("a program"))
	manifest := releasetest.Manifest("zoo", "1.0.0", packed, []byte("a program"))
	manifest.Name = "../../zoo"
	releasetest.WriteManifest(t, filepath.Dir(path), manifest, nil)
	site.Publish(t, "acme/zoo", "1.0.0", path)
	if _, err := f.Plugins.Install(t.Context(), "acme/zoo", app.From{}); !errors.Is(err, app.ErrPluginKey) {
		t.Errorf("Install gave the error %v, want app.ErrPluginKey", err)
	}
	f.holds(t, "", "")
}

// docs/architecture.md, "CLI surface", at The commands for plugins: a release that is
// published between two requests does not mix with the one whose manifest was read.
func TestAReleaseThatIsPublishedMeanwhile(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	publish(t, site, "icearp/disco-zoo", "1.0.0", f.key)
	newer := releasetest.Release(t, "zoo", "1.1.0", "program 1.1.0", f.key)
	site.Answer("/icearp/disco-zoo/releases/download/v1.0.0/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		site.Publish(t, "icearp/disco-zoo", "1.1.0", newer)
		site.Answer(r.URL.Path, nil)
		site.ServeHTTP(w, r)
	})
	if _, err := f.Plugins.Install(t.Context(), "zoo", app.From{}); err != nil {
		t.Errorf("Install gave the error %v", err)
	}
	f.holds(t, "1.0.0", "program 1.0.0")
}

func TestADownloadThatIsNotInstalled(t *testing.T) {
	t.Parallel()

	const folder = "/icearp/disco-zoo/releases/download/v1.0.0/"
	const latest = "/icearp/disco-zoo/releases/latest/download/manifest.json"
	send := func(text string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(text)) } //nolint:errcheck // the test sees what did not come
	}
	for name, wrong := range map[string]struct {
		want  error
		from  app.From
		alter func(site *releasetest.Site)
	}{
		"NoRepository":  {release.ErrNoRelease, app.From{}, func(site *releasetest.Site) { site.Answer(latest, http.NotFound) }},
		"NoSuchVersion": {release.ErrNoRelease, app.From{Version: "3.0.0"}, func(*releasetest.Site) {}},
		"NoArchive":     {release.ErrNoRelease, app.From{}, func(site *releasetest.Site) { site.Answer(folder+"disco-zoo.tar.gz", http.NotFound) }},
		"NoSignature":   {app.ErrNotSigned, app.From{}, func(site *releasetest.Site) { site.Answer(folder+"manifest.json.sig", http.NotFound) }},
		"SignatureFails": {release.ErrDownload, app.From{}, func(site *releasetest.Site) {
			site.Answer(folder+"manifest.json.sig", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
		}},
		"AWrongArchive": {release.ErrArchive, app.From{}, func(site *releasetest.Site) { site.Answer(folder+"disco-zoo.tar.gz", send("another")) }},
		"ACutOffArchive": {release.ErrDownload, app.From{}, func(site *releasetest.Site) {
			site.Answer(folder+"disco-zoo.tar.gz", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "1000")
				send("the start")(w, r)
			})
		}},
		"AnEndlessManifest": {release.ErrTooLarge, app.From{}, func(site *releasetest.Site) { site.Answer(latest, send(strings.Repeat(" ", 1<<20+1))) }},
		"NoManifest":        {release.ErrManifest, app.From{}, func(site *releasetest.Site) { site.Answer(latest, send("<html>")) }},
		"NotAVersion":       {app.ErrVersionForm, app.From{Version: "v1.0.0"}, func(*releasetest.Site) {}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, site := online(t)
			publish(t, site, "icearp/disco-zoo", "1.0.0", f.key)
			wrong.alter(site)
			if _, err := f.Plugins.Install(t.Context(), "zoo", wrong.from); !errors.Is(err, wrong.want) {
				t.Errorf("Install gave the error %v, want %v", err, wrong.want)
			}
			f.holds(t, "", "")
		})
	}
}

// A tag that holds another version's manifest is not the release that was asked for.
func TestAReleaseOfAnotherVersion(t *testing.T) {
	t.Parallel()

	f, site := online(t)
	site.Publish(t, "icearp/disco-zoo", "2.0.0", releasetest.Release(t, "zoo", "1.0.0", "a program", f.key))
	if _, err := f.Plugins.Install(t.Context(), "zoo", app.From{Version: "2.0.0"}); !errors.Is(err, app.ErrOtherVersion) {
		t.Errorf("Install gave the error %v, want app.ErrOtherVersion", err)
	}
	f.holds(t, "", "")
}

// A file has no repository to name.
func TestARepositoryWithAFile(t *testing.T) {
	t.Parallel()

	f := emptyFolder(t)
	f.AllowUnverified = true
	if _, err := f.Install(t.Context(), "acme/zoo", releasetest.Release(t, "zoo", "1.0.0", "a program", nil)); !errors.Is(err, app.ErrPluginKey) {
		t.Errorf("Install gave the error %v, want app.ErrPluginKey", err)
	}
}
