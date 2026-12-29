package app

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"slices"
	"testing"
)

// TestTrustedKeys covers "Signing key" in docs/architecture.md: disco embeds the current public
// key and the next one, and no other. The SHA-256 values are of the keys as AWS KMS gave them on
// December 29, 2026, in the form that `aws kms get-public-key` returns.
func TestTrustedKeys(t *testing.T) {
	t.Parallel()

	keys, err := TrustedKeys()
	if err != nil {
		t.Fatalf("TrustedKeys gave the error %v", err)
	}
	var got []string
	for _, key := range keys {
		der, err := x509.MarshalPKIXPublicKey(key)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(der)
		got = append(got, hex.EncodeToString(sum[:]))
	}
	want := []string{
		"b2efc6727073063c8ce033e03e53cac91114b107647e03db7622b7a4fd3ddc4d",
		"a50fb6d1baf8b891b693b0525ef21b58095a021a21034e3479e1a8ab079a894f",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the embedded keys have the SHA-256 values %q, want %q", got, want)
	}
}

// A build with a broken key must say so. Otherwise it trusts nobody, or somebody else, unseen.
func TestAKeyThatCannotBeRead(t *testing.T) {
	t.Parallel()

	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"nothing":        "",
		"no PEM":         "a key",
		"no key in it":   "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n",
		"an Ed25519 key": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})),
		"two keys":       currentKey + nextKey,
	} {
		if key, err := parseKey(text); !errors.Is(err, errKey) {
			t.Errorf("%s: parseKey gave the key %v and the error %v, want errKey", name, key, err)
		}
	}
}
