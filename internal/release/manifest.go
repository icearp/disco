package release

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha512"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var (
	// ErrSignature is the error for a signature that no trusted key made of the
	// manifest. It does not say which of the two is wrong: a manifest that was altered
	// and one signed with another key look the same.
	ErrSignature = errors.New("no trusted key made the signature of the manifest")

	// ErrManifest is the error for a manifest that cannot be read or lacks something.
	ErrManifest = errors.New("the manifest is not one of a plugin release")

	// ErrPlatform is the error for a release with no archive for a platform.
	ErrPlatform = errors.New("the release has no archive for this platform")
)

// Keys are the public keys whose signature is trusted. With none, no signature is.
type Keys []*ecdsa.PublicKey

// Verify gives ErrSignature unless one of the keys made the signature, in ASN.1 DER, of
// exactly the bytes of the manifest. It gives another error where any of the keys is not
// on the curve P-384.
func (k Keys) Verify(manifest, signature []byte) error {
	for _, key := range k {
		if key.Curve != elliptic.P384() {
			return fmt.Errorf("a trusted key is on the curve %s, and it must be on P-384", key.Curve.Params().Name)
		}
	}
	sum := sha512.Sum384(manifest)
	for _, key := range k {
		if ecdsa.VerifyASN1(key, sum[:], signature) {
			return nil
		}
	}
	return ErrSignature
}

// Manifest says what one release of a plugin holds.
type Manifest struct {
	// Name is the plugin's key: "aws" for the plugin disco-aws.
	Name string `json:"Name"`

	// Version is the version of the release, as MAJOR.MINOR.PATCH.
	Version string `json:"Version"`

	// ContractVersion is the version of the plugin contract that the release speaks.
	ContractVersion string `json:"ContractVersion"`

	// Archives has one archive for each platform.
	Archives []Archive `json:"Archives"`
}

// Archive is the archive of one platform.
type Archive struct {
	// OS and Arch name the platform as Go does: "linux" and "amd64".
	OS   string `json:"OS"`
	Arch string `json:"Arch"`

	// FileName is the name of the archive in the release. It holds no path.
	FileName string `json:"FileName"`

	// SHA256 is that of the archive, and ExecutableSHA256 that of the plugin's
	// executable in it. Both are in lower-case hexadecimal.
	SHA256           string `json:"SHA256"`
	ExecutableSHA256 string `json:"ExecutableSHA256"`
}

// The forms of the fields. A file name becomes a part of an address, so it has no
// separator and does not start with a dot.
var (
	versionForm  = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	fileNameForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.tar\.gz$`)
	sha256Form   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Parse reads a manifest, and gives ErrManifest for one that lacks a field or has one that
// is not of its form. It does not look at the signature. Of Name and ContractVersion it
// asks only that they are there: the caller has the rules for their form.
func Parse(text []byte) (Manifest, error) {
	var manifest Manifest
	if err := json.Unmarshal(text, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("%w: it is not JSON, or a field of it has another type than it must have", ErrManifest)
	}
	if !versionForm.MatchString(manifest.Version) {
		return Manifest{}, fmt.Errorf("%w: its Version is %q, which is not of the form MAJOR.MINOR.PATCH", ErrManifest, manifest.Version)
	}
	if manifest.Name == "" || manifest.ContractVersion == "" || len(manifest.Archives) == 0 {
		return Manifest{}, fmt.Errorf("%w: it lacks its Name, its ContractVersion or its Archives", ErrManifest)
	}
	platforms := map[string]bool{}
	for _, archive := range manifest.Archives {
		platform := archive.OS + "/" + archive.Arch
		if platforms[platform] {
			return Manifest{}, fmt.Errorf("%w: it has two archives for %q", ErrManifest, platform)
		}
		platforms[platform] = true
		if archive.OS == "" || archive.Arch == "" {
			return Manifest{}, fmt.Errorf("%w: it has an archive with no OS or no Arch", ErrManifest)
		}
		if !fileNameForm.MatchString(archive.FileName) {
			return Manifest{}, fmt.Errorf("%w: its archive for %q has the FileName %q, which is not a plain name that ends in .tar.gz", ErrManifest, platform, archive.FileName)
		}
		if !sha256Form.MatchString(archive.SHA256) || !sha256Form.MatchString(archive.ExecutableSHA256) {
			return Manifest{}, fmt.Errorf("%w: its archive for %q lacks a SHA-256 of 64 lower-case hexadecimal digits", ErrManifest, platform)
		}
	}
	return manifest, nil
}

// For returns the archive for a platform, or ErrPlatform.
func (m Manifest) For(goos, goarch string) (Archive, error) {
	for _, archive := range m.Archives {
		if archive.OS == goos && archive.Arch == goarch {
			return archive, nil
		}
	}
	return Archive{}, fmt.Errorf("%w: %s %s, %s/%s", ErrPlatform, m.Name, m.Version, goos, goarch)
}

// IsVersion reports whether a text is of the form that Parse asks of a version.
func IsVersion(text string) bool { return versionForm.MatchString(text) }

// Older reports whether a version comes before another. Both are of the form that Parse
// asks for.
func Older(version, than string) bool {
	return slices.CompareFunc(strings.Split(version, "."), strings.Split(than, "."), compareNumbers) < 0
}

// compareNumbers compares two numbers that have no leading zero.
func compareNumbers(one, other string) int {
	return cmp.Or(cmp.Compare(len(one), len(other)), cmp.Compare(one, other))
}
