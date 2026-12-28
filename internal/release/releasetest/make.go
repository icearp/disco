// Package releasetest makes releases of plugins for tests, and the keys that sign them.
package releasetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/icearp/disco/internal/release"
)

// Key returns a new private key of the kind that signs releases.
func Key(tb testing.TB) *ecdsa.PrivateKey {
	tb.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		tb.Fatalf("make a key: %v", err)
	}
	return key
}

// Manifest returns the manifest of a release with one archive, for this machine. The
// caller changes what the test is about.
func Manifest(name, version string, archive, executable []byte) release.Manifest {
	return release.Manifest{Name: name, Version: version, ContractVersion: "0.1", Archives: []release.Archive{{
		OS: runtime.GOOS, Arch: runtime.GOARCH, FileName: "disco-" + name + ".tar.gz", SHA256: sumOf(archive), ExecutableSHA256: sumOf(executable),
	}}}
}

func sumOf(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// Pack returns an archive that holds the executable of the plugin with the name. It is not
// compressed, which takes the race detector most of a test's time for an executable.
func Pack(tb testing.TB, name string, executable []byte) []byte {
	tb.Helper()
	var packed bytes.Buffer
	zipped, err := gzip.NewWriterLevel(&packed, gzip.NoCompression)
	if err != nil {
		tb.Fatal(err)
	}
	archive := tar.NewWriter(zipped)
	err = archive.WriteHeader(&tar.Header{Name: "disco-" + name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(executable))})
	if err != nil {
		tb.Fatal(err)
	}
	_, err = archive.Write(executable)
	if err = errors.Join(err, archive.Close(), zipped.Close()); err != nil {
		tb.Fatal(err)
	}
	return packed.Bytes()
}

// WriteManifest writes manifest.json into a folder, and manifest.json.sig where the key is
// not nil.
func WriteManifest(tb testing.TB, folder string, manifest release.Manifest, key *ecdsa.PrivateKey) {
	tb.Helper()
	text, err := json.Marshal(manifest)
	if err != nil {
		tb.Fatal(err)
	}
	Write(tb, filepath.Join(folder, "manifest.json"), text)
	if key == nil {
		return
	}
	sum := sha512.Sum384(text)
	signature, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		tb.Fatal(err)
	}
	Write(tb, filepath.Join(folder, "manifest.json.sig"), signature)
}

// Write writes a file that only its user can read.
func Write(tb testing.TB, path string, content []byte) {
	tb.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		tb.Fatal(err)
	}
}

// Release writes a release into a new folder and returns the path of its archive. It is
// signed where the key is not nil.
func Release(tb testing.TB, name, version, executable string, key *ecdsa.PrivateKey) string {
	tb.Helper()
	folder := tb.TempDir()
	packed := Pack(tb, name, []byte(executable))
	WriteManifest(tb, folder, Manifest(name, version, packed, []byte(executable)), key)
	path := filepath.Join(folder, "disco-"+name+".tar.gz")
	Write(tb, path, packed)
	return path
}
