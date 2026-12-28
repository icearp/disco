package release_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/internal/release"
	"github.com/icearp/disco/internal/release/releasetest"
)

const zoo = release.Repository("icearp/disco-zoo")

// published returns a site with two releases of the plugin zoo that hold a file each.
func published(t *testing.T) *releasetest.Site {
	t.Helper()
	site := releasetest.NewSite(t)
	for _, version := range []string{"1.0.0", "1.1.0"} {
		path := filepath.Join(t.TempDir(), "a.txt")
		releasetest.Write(t, path, []byte("the file of "+version))
		site.Publish(t, string(zoo), version, path)
	}
	return site
}

// docs/architecture.md, "Decisions", at Finding a plugin: the latest release is found
// through the repository's link to it.
func TestFetch(t *testing.T) {
	t.Parallel()

	site := published(t)
	github := release.NewGitHub(site.Transport(t), time.Minute)
	for version, want := range map[string]string{"": "the file of 1.1.0", "1.1.0": "the file of 1.1.0", "1.0.0": "the file of 1.0.0"} {
		var got bytes.Buffer
		if err := github.Fetch(t.Context(), zoo, version, "a.txt", 17, &got); err != nil || got.String() != want {
			t.Errorf("Fetch of the version %q gave %q and the error %v, want %q", version, got.String(), err, want)
		}
	}
	if first := site.Requests()[0]; !strings.HasPrefix(first, "github.com/icearp/disco-zoo/releases/") {
		t.Errorf("the first request was for %s", first)
	}
}

func TestADownloadThatFails(t *testing.T) {
	t.Parallel()

	const path = "/icearp/disco-zoo/releases/download/v1.0.0/a.txt"
	for name, wrong := range map[string]struct {
		want   error
		answer http.HandlerFunc
	}{
		"Missing":  {release.ErrNoRelease, http.NotFound},
		"TooLarge": {release.ErrTooLarge, func(w http.ResponseWriter, _ *http.Request) { write(w, strings.Repeat("x", 18)) }},
		"Endless": {release.ErrTooLarge, func(w http.ResponseWriter, r *http.Request) {
			for r.Context().Err() == nil {
				write(w, "x")
			}
		}},
		"CutOff": {release.ErrDownload, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "17")
			write(w, "the file")
		}},
		"AnError": {release.ErrDownload, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "", http.StatusBadGateway) }},
		"NotHTTPS": {release.ErrDownload, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://github.com"+path, http.StatusFound)
		}},
		"RoundAndRound": {release.ErrDownload, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, path, http.StatusFound) }},
		"SilentAtOnce":  {release.ErrDownload, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }},
		"SilentLater": {release.ErrDownload, func(w http.ResponseWriter, r *http.Request) {
			write(w, "x")
			<-r.Context().Done()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			site := published(t)
			site.Answer(path, wrong.answer)
			silence := time.Minute
			if strings.HasPrefix(name, "Silent") {
				silence = 200 * time.Millisecond
			}
			err := release.NewGitHub(site.Transport(t), silence).Fetch(t.Context(), zoo, "1.0.0", "a.txt", 17, &bytes.Buffer{})
			if !errors.Is(err, wrong.want) {
				t.Errorf("Fetch gave the error %v, want %v", err, wrong.want)
			}
			// disco reads a canceled context as the user's interrupt.
			if errors.Is(err, context.Canceled) {
				t.Errorf("Fetch gave the error %v, and nobody interrupted it", err)
			}
			requests := site.Requests()
			if len(requests) > 10 || slices.ContainsFunc(requests, func(one string) bool { return strings.HasPrefix(one, "http://") }) {
				t.Errorf("the requests were %q", requests)
			}
		})
	}
}

func write(w http.ResponseWriter, text string) {
	_, err := w.Write([]byte(text))
	if err == nil {
		err = http.NewResponseController(w).Flush()
	}
	if err != nil {
		panic(http.ErrAbortHandler)
	}
}

// A download that is slow and does not stop goes on.
func TestASlowDownload(t *testing.T) {
	t.Parallel()

	site := published(t)
	site.Answer("/icearp/disco-zoo/releases/download/v1.0.0/a.txt", func(w http.ResponseWriter, _ *http.Request) {
		pace := time.NewTicker(250 * time.Millisecond)
		defer pace.Stop()
		for range 8 {
			write(w, "x")
			<-pace.C
		}
	})
	var got bytes.Buffer
	if err := release.NewGitHub(site.Transport(t), time.Second).Fetch(t.Context(), zoo, "1.0.0", "a.txt", 17, &got); err != nil || got.Len() != 8 {
		t.Errorf("Fetch gave %d bytes and the error %v, want 8", got.Len(), err)
	}
}

// A download that was given up can still end as one that came whole: a server that is told
// of the end of the connection ends its answer too.
func TestAnInterruptAtTheLastByte(t *testing.T) {
	t.Parallel()

	site := published(t)
	ctx, cancel := context.WithCancel(t.Context())
	err := release.NewGitHub(site.Transport(t), time.Minute).Fetch(ctx, zoo, "1.0.0", "a.txt", 17, canceler(cancel))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Fetch gave the error %v, want context.Canceled", err)
	}
}

// canceler is a writer that ends a context.
type canceler func()

func (c canceler) Write(text []byte) (int, error) {
	c()
	return len(text), nil
}

// The address after a redirect holds a token.
func TestAnErrorHoldsNoToken(t *testing.T) {
	t.Parallel()

	site := published(t)
	site.Answer("/icearp/disco-zoo/releases/download/v1.0.0/a.txt", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery == "" {
			http.Redirect(w, r, r.URL.Path+"?sig=a-token", http.StatusFound) //nolint:gosec // the test asks for this path
			return
		}
		panic(http.ErrAbortHandler)
	})
	err := release.NewGitHub(site.Transport(t), time.Minute).Fetch(t.Context(), zoo, "1.0.0", "a.txt", 17, &bytes.Buffer{})
	if !errors.Is(err, release.ErrDownload) || strings.Contains(err.Error(), "a-token") {
		t.Errorf("Fetch gave the error %v, want release.ErrDownload and no token", err)
	}
}

// Each answer on the way counts as a sign of life, not only the last one.
func TestSlowRedirects(t *testing.T) {
	t.Parallel()

	const start = "/icearp/disco-zoo/releases/download/v1.0.0/a.txt"
	site := published(t)
	site.Answer(start, func(w http.ResponseWriter, r *http.Request) {
		pace := time.NewTimer(400 * time.Millisecond)
		defer pace.Stop()
		<-pace.C
		if next := r.URL.RawQuery + "x"; len(next) < 5 {
			http.Redirect(w, r, start+"?"+next, http.StatusFound) //nolint:gosec // the test asks for this path
			return
		}
		write(w, "the file")
	})
	var got bytes.Buffer
	if err := release.NewGitHub(site.Transport(t), time.Second).Fetch(t.Context(), zoo, "1.0.0", "a.txt", 17, &got); err != nil {
		t.Errorf("Fetch gave the error %v", err)
	}
}

func TestADownloadThatIsInterrupted(t *testing.T) {
	t.Parallel()

	site := published(t)
	ctx, cancel := context.WithCancel(t.Context())
	site.Answer("/icearp/disco-zoo/releases/download/v1.0.0/a.txt", func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	})
	err := release.NewGitHub(site.Transport(t), time.Minute).Fetch(ctx, zoo, "1.0.0", "a.txt", 17, &bytes.Buffer{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Fetch gave the error %v, want context.Canceled", err)
	}
}

func TestParseRepository(t *testing.T) {
	t.Parallel()

	for _, right := range []string{"icearp/disco-aws", "A.b_c/D", "a/.github"} {
		if got, err := release.ParseRepository(right); err != nil || string(got) != right {
			t.Errorf("ParseRepository(%q) gave %q and the error %v", right, got, err)
		}
	}
	wrong := []string{"", "aws", "/", "a/", "/a", "a/b/c", "a/..", "../a", "a/b?c", "a/b#c", "a/b c", "https://github.com/a/b", "a%2Fb/c", "a/b\n"}
	if at := slices.IndexFunc(wrong, func(text string) bool {
		_, err := release.ParseRepository(text)
		return !errors.Is(err, release.ErrRepository)
	}); at >= 0 {
		t.Errorf("ParseRepository(%q) did not give release.ErrRepository", wrong[at])
	}
}
