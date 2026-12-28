package releasetest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const assets = "release-assets.githubusercontent.com"

// Site stands in for github.com, behind a proxy that leads every connection to it.
type Site struct {
	// Proxy is the address for the environment variable HTTPS_PROXY, and Certificate the
	// path for SSL_CERT_FILE.
	Proxy       string
	Certificate string

	pool *x509.CertPool

	mutex    sync.Mutex
	files    map[string][]byte
	latest   map[string]string
	answers  map[string]http.HandlerFunc
	requests []string
}

// NewSite starts a site with no release. It ends with the test.
func NewSite(tb testing.TB) *Site {
	tb.Helper()
	s := &Site{files: map[string][]byte{}, latest: map[string]string{}, answers: map[string]http.HandlerFunc{}}
	server := httptest.NewUnstartedServer(s)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{s.certify(tb)}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	tb.Cleanup(server.Close)
	proxy := httptest.NewServer(s.leadTo(server.Listener.Addr().String()))
	tb.Cleanup(proxy.Close)
	s.Proxy = proxy.URL
	return s
}

// certify makes the certificate of github.com that only this site's callers trust.
func (s *Site) certify(tb testing.TB) tls.Certificate {
	tb.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatal(err)
	}
	about := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{"github.com", assets},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
	}
	made, err := x509.CreateCertificate(rand.Reader, about, about, &key.PublicKey, key)
	if err != nil {
		tb.Fatal(err)
	}
	text := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: made})
	s.pool = x509.NewCertPool()
	s.pool.AppendCertsFromPEM(text)
	s.Certificate = filepath.Join(tb.TempDir(), "github.pem")
	Write(tb, s.Certificate, text)
	return tls.Certificate{Certificate: [][]byte{made}, PrivateKey: key}
}

// leadTo returns a proxy that connects every caller with the address. A request without
// TLS is recorded and refused.
func (s *Site) leadTo(address string) http.HandlerFunc {
	return func(answer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodConnect {
			s.record(request.URL.String())
			http.Error(answer, "only CONNECT", http.StatusMethodNotAllowed)
			return
		}
		there, err := (&net.Dialer{}).DialContext(request.Context(), "tcp", address)
		if err != nil {
			http.Error(answer, err.Error(), http.StatusBadGateway)
			return
		}
		defer there.Close() //nolint:errcheck // the test sees what did not come
		answer.WriteHeader(http.StatusOK)
		here, read, err := http.NewResponseController(answer).Hijack()
		if err != nil {
			return
		}
		defer here.Close() //nolint:errcheck // as above
		done := make(chan struct{}, 2)
		pass := func(to io.Writer, from io.Reader) {
			io.Copy(to, from) //nolint:errcheck,gosec // as above
			done <- struct{}{}
		}
		go pass(here, there)
		// The server can have read the start of what the caller sent after the answer.
		go pass(there, read)
		<-done
	}
}

// Transport returns a transport that reaches the site, and nothing else.
func (s *Site) Transport(tb testing.TB) http.RoundTripper {
	tb.Helper()
	proxy, err := url.Parse(s.Proxy)
	if err != nil {
		tb.Fatal(err)
	}
	made := &http.Transport{Proxy: http.ProxyURL(proxy), TLSClientConfig: &tls.Config{RootCAs: s.pool, MinVersion: tls.VersionTLS12}}
	tb.Cleanup(made.CloseIdleConnections)
	return made
}

// Publish puts every file in the folder of an archive into the release of a version, which
// becomes the latest one of the repository.
func (s *Site) Publish(tb testing.TB, repository, version, archive string) {
	tb.Helper()
	folder := filepath.Dir(archive)
	entries, err := os.ReadDir(folder)
	if err != nil {
		tb.Fatal(err)
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for _, entry := range entries {
		content, err := os.ReadFile(filepath.Join(folder, entry.Name())) //nolint:gosec // the test made it
		if err != nil {
			tb.Fatal(err)
		}
		s.files["/"+repository+"/releases/download/v"+version+"/"+entry.Name()] = content
	}
	s.latest["/"+repository+"/releases/latest/download/"] = "/" + repository + "/releases/download/v" + version + "/"
}

// Answer has the site answer a path in another way.
func (s *Site) Answer(path string, with http.HandlerFunc) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.answers[path] = with
}

func (s *Site) record(request string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.requests = append(s.requests, request)
}

// Requests returns the host and the path of each request so far, and the whole address of
// one that came without TLS.
func (s *Site) Requests() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]string{}, s.requests...)
}

// ServeHTTP answers as GitHub did on December 27, 2026: the latest release leads to its
// version, and a file of a version to another host, with a token.
func (s *Site) ServeHTTP(answer http.ResponseWriter, request *http.Request) {
	path := request.URL.Path
	s.record(request.Host + path)
	s.mutex.Lock()
	other := s.answers[path]
	content, found := s.files[path]
	folder, file := path[:strings.LastIndex(path, "/")+1], path[strings.LastIndex(path, "/")+1:]
	version, latest := s.latest[folder]
	s.mutex.Unlock()
	switch {
	case other != nil:
		other(answer, request)
	case latest:
		http.Redirect(answer, request, version+file, http.StatusFound) //nolint:gosec // only a test asks
	case found && request.Host != assets:
		http.Redirect(answer, request, "https://"+assets+path+"?sig=a-token", http.StatusFound) //nolint:gosec // as above
	case found:
		http.ServeContent(answer, request, file, time.Time{}, bytes.NewReader(content))
	default:
		http.NotFound(answer, request)
	}
}
