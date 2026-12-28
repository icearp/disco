package release

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	// ErrRepository is the error for a text that does not name a GitHub repository.
	ErrRepository = errors.New("not a GitHub repository")

	// ErrNoRelease is the error for a file of a release that GitHub does not have. GitHub
	// gives one answer for a missing repository, a private one, a missing version and a
	// missing file.
	ErrNoRelease = errors.New("GitHub has no such file")

	// ErrDownload is the error for a download that did not come to its end.
	ErrDownload = errors.New("the download failed")
)

// Repository is a GitHub repository, as OWNER/REPO.
type Repository string

// ParseRepository gives ErrRepository for a text that is not of the form OWNER/REPO.
func ParseRepository(text string) (Repository, error) {
	owner, name, _ := strings.Cut(text, "/")
	form := regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	if !form.MatchString(owner) || !form.MatchString(name) || strings.Trim(owner, ".") == "" || strings.Trim(name, ".") == "" {
		return "", fmt.Errorf("%w: %q; name it as OWNER/REPO", ErrRepository, text)
	}
	return Repository(text), nil
}

// GitHub downloads the files of releases from github.com.
type GitHub struct {
	client  *http.Client
	silence time.Duration
}

// NewGitHub returns a GitHub that sends its requests over the transport. A download ends
// with ErrDownload when nothing has come for as long as silence says.
func NewGitHub(transport http.RoundTripper, silence time.Duration) GitHub {
	return GitHub{&http.Client{Transport: transport}, silence}
}

// onlyHTTPS follows a redirect as net/http does by default, and only to HTTPS.
func onlyHTTPS(next *http.Request, before []*http.Request) error {
	if next.URL.Scheme != "https" {
		return fmt.Errorf("it was sent on to %s://%s, which is not HTTPS", next.URL.Scheme, next.URL.Host)
	}
	if len(before) >= 10 {
		return errors.New("it was sent on 10 times")
	}
	return nil
}

// Fetch copies a file of a release to a writer: of the version, or of the latest release
// where the version is empty. A file of more bytes than most gives ErrTooLarge. The caller
// discards what was written where there is an error.
func (g GitHub) Fetch(ctx context.Context, from Repository, version, file string, most int64, to io.Writer) (err error) {
	place := "latest/download"
	if version != "" {
		place = "download/v" + version
	}
	address := "https://github.com/" + string(from) + "/releases/" + place + "/" + file

	heard, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	alarm := time.AfterFunc(g.silence, func() { cancel(fmt.Errorf("nothing came for %s", g.silence)) })
	defer alarm.Stop()

	request, err := http.NewRequestWithContext(heard, http.MethodGet, address, http.NoBody)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrDownload, address, err)
	}
	request.Header.Set("User-Agent", "disco")
	client := *g.client
	client.CheckRedirect = func(next *http.Request, before []*http.Request) error {
		alarm.Reset(g.silence)
		return onlyHTTPS(next, before)
	}
	answer, err := client.Do(request)
	if err != nil {
		return failed(address, err)
	}
	defer func() { err = errors.Join(err, answer.Body.Close()) }()
	if answer.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %s", ErrNoRelease, address)
	}
	if answer.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %s: the answer is %s", ErrDownload, address, answer.Status)
	}
	body := reader(func(into []byte) (int, error) {
		alarm.Reset(g.silence)
		return answer.Body.Read(into)
	})
	_, err = io.Copy(to, atMost(most, body))
	// Asked also where there is no error: a server that is told of the end of the connection
	// ends its answer too, and what came then looks whole.
	if given := context.Cause(heard); given != nil {
		err = given
	}
	if err != nil {
		return failed(address, err)
	}
	return nil
}

// failed returns the error of a download. It leaves out the address that net/http puts
// into an error: after a redirect, that one holds a token.
func failed(address string, err error) error {
	if wrapped, is := errors.AsType[*url.Error](err); is {
		err = wrapped.Err
	}
	return fmt.Errorf("%w: %s: %w", ErrDownload, address, err)
}
