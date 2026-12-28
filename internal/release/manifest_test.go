package release_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/release"
)

func newKey(t *testing.T, curve elliptic.Curve) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatalf("make a key: %v", err)
	}
	return key
}

func sign(t *testing.T, key *ecdsa.PrivateKey, text string) []byte {
	t.Helper()
	sum := sha512.Sum384([]byte(text))
	signature, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return signature
}

// docs/architecture.md, "Threat model and release integrity", at Two embedded keys: the
// core trusts the current key and the next one, and no other. The signature covers the
// exact bytes of the manifest.
func TestTheSignatureOfAManifest(t *testing.T) {
	t.Parallel()

	const text = `{"Name": "zoo"}`
	current, next, other := newKey(t, elliptic.P384()), newKey(t, elliptic.P384()), newKey(t, elliptic.P384())
	keys := release.Keys{&current.PublicKey, &next.PublicKey}
	for name, key := range map[string]*ecdsa.PrivateKey{"current": current, "next": next} {
		if err := keys.Verify([]byte(text), sign(t, key, text)); err != nil {
			t.Errorf("a manifest signed with the %s key gave the error %v", name, err)
		}
	}

	good := sign(t, current, text)
	altered := append([]byte(nil), good...)
	altered[len(altered)-1] ^= 1
	for name, wrong := range map[string]struct {
		keys      release.Keys
		text      string
		signature []byte
	}{
		"AnotherKey":     {keys, text, sign(t, other, text)},
		"NoKeys":         {nil, text, good},
		"AnotherText":    {keys, text + "\n", good},
		"AlteredBytes":   {keys, text, altered},
		"MoreBytes":      {keys, text, append(append([]byte(nil), good...), 0)},
		"NoSignature":    {keys, text, nil},
		"NotASN1":        {keys, text, []byte(strings.Repeat("a", 96))},
		"OfAnotherText":  {keys, text, sign(t, current, "{}")},
		"SwappedForText": {keys, string(good), []byte(text)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := wrong.keys.Verify([]byte(wrong.text), wrong.signature); !errors.Is(err, release.ErrSignature) {
				t.Errorf("Verify gave the error %v, want release.ErrSignature", err)
			}
		})
	}
}

// The same section, at Signing key: signatures are ECDSA with the curve P-384.
func TestAKeyOnAnotherCurveIsNotTrusted(t *testing.T) {
	t.Parallel()

	key := newKey(t, elliptic.P256())
	if err := (release.Keys{&key.PublicKey}).Verify([]byte("{}"), sign(t, key, "{}")); err == nil {
		t.Error("Verify trusted a key on the curve P-256")
	}
	// Nor does it stay unseen behind a key that is right.
	good := newKey(t, elliptic.P384())
	if err := (release.Keys{&good.PublicKey, &key.PublicKey}).Verify([]byte("{}"), sign(t, good, "{}")); err == nil {
		t.Error("Verify gave no error for a second key on the curve P-256")
	}
}

const (
	sumA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sumB = "0000000000000000000000000000000000000000000000000000000000000000"
)

func manifestText() string {
	return `{"Name": "zoo", "Version": "1.20.3", "ContractVersion": "0.1", "Archives": [
	{"OS": "linux", "Arch": "amd64", "FileName": "disco-zoo_1.20.3_linux_amd64.tar.gz", "SHA256": "` + sumA + `", "ExecutableSHA256": "` + sumB + `"},
	{"OS": "linux", "Arch": "arm64", "FileName": "b.tar.gz", "SHA256": "` + sumB + `", "ExecutableSHA256": "` + sumA + `"}]}`
}

// The same section, at The manifest: its fields.
func TestParseAManifest(t *testing.T) {
	t.Parallel()

	manifest, err := release.Parse([]byte(manifestText()))
	if err != nil {
		t.Fatalf("Parse gave the error %v", err)
	}
	amd64 := release.Archive{OS: "linux", Arch: "amd64", FileName: "disco-zoo_1.20.3_linux_amd64.tar.gz", SHA256: sumA, ExecutableSHA256: sumB}
	want := release.Manifest{Name: "zoo", Version: "1.20.3", ContractVersion: "0.1", Archives: []release.Archive{
		amd64, {OS: "linux", Arch: "arm64", FileName: "b.tar.gz", SHA256: sumB, ExecutableSHA256: sumA},
	}}
	if !reflect.DeepEqual(manifest, want) {
		t.Errorf("Parse gave\n%+v\nwant\n%+v", manifest, want)
	}
	if archive, err := manifest.For("linux", "amd64"); err != nil || archive != amd64 {
		t.Errorf("For gave %+v and the error %v", archive, err)
	}
	for _, platform := range [][2]string{{"linux", "386"}, {"darwin", "arm64"}, {"", ""}} {
		if _, err := manifest.For(platform[0], platform[1]); !errors.Is(err, release.ErrPlatform) {
			t.Errorf("For %q gave the error %v, want release.ErrPlatform", platform, err)
		}
	}
}

func TestAManifestThatIsRefused(t *testing.T) {
	t.Parallel()

	for name, change := range map[string][2]string{
		"NotJSON":             {`{"Name"`, `{Name`},
		"MoreThanOneValue":    {`]}`, `]} {}`},
		"TwoVersions":         {`"Version": "1.20.3"`, `"Version": "1.20.3", "Version": "9.0.0"`},
		"NoName":              {`"Name": "zoo", `, ``},
		"NoContractVersion":   {`"ContractVersion": "0.1", `, ``},
		"AWrongName":          {`"Archives"`, `"archives"`},
		"NoOS":                {`{"OS": "linux", "Arch": "arm64"`, `{"Arch": "arm64"`},
		"NoArch":              {`"Arch": "arm64", `, ``},
		"NoVersion":           {`"Version": "1.20.3", `, ``},
		"AVersionWithAV":      {`"1.20.3"`, `"v1.20.3"`},
		"ATwoPartVersion":     {`"1.20.3"`, `"1.20"`},
		"APreRelease":         {`"1.20.3"`, `"1.20.3-rc.1"`},
		"ALeadingZero":        {`"1.20.3"`, `"1.020.3"`},
		"APathForAFile":       {`"b.tar.gz"`, `"../b.tar.gz"`},
		"AnAddressForAFile":   {`"b.tar.gz"`, `"b.tar.gz?x=.tar.gz"`},
		"AHiddenFile":         {`"b.tar.gz"`, `".tar.gz"`},
		"AnotherKindOfFile":   {`"b.tar.gz"`, `"b.zip"`},
		"AShortSum":           {sumA, sumA[1:]},
		"AnUpperCaseSum":      {sumA, strings.ToUpper(sumA)},
		"NoExecutableSum":     {`"ExecutableSHA256": "` + sumB + `"`, `"Other": ""`},
		"TwoOfOnePlatform":    {`"arm64"`, `"amd64"`},
		"ALineBreakInAString": {`"b.tar.gz"`, `"b.tar.gz\n"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			text := strings.Replace(manifestText(), change[0], change[1], 1)
			if text == manifestText() {
				t.Fatalf("the manifest has no %q to change", change[0])
			}
			if manifest, err := release.Parse([]byte(text)); !errors.Is(err, release.ErrManifest) || !reflect.DeepEqual(manifest, release.Manifest{}) {
				t.Errorf("Parse gave %+v and the error %v, want release.ErrManifest", manifest, err)
			}
		})
	}
}

// docs/architecture.md, "Installing and verifying a plugin", at Downgrade.
func TestWhichVersionIsOlder(t *testing.T) {
	t.Parallel()

	inOrder := []string{"", "0.0.0", "0.0.9", "0.0.10", "0.2.0", "0.10.0", "0.10.1", "1.0.0", "9.0.0", "10.0.0", "10.0.99999999999999999999", "10.0.100000000000000000000"}
	for first, one := range inOrder {
		for second, other := range inOrder {
			if got := release.Older(one, other); got != (first < second) {
				t.Errorf("Older(%s, %s) is %t", one, other, got)
			}
		}
	}
}
