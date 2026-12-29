package app

import (
	"crypto/ecdsa"
	"crypto/x509"
	_ "embed" // for the two keys
	"encoding/pem"
	"errors"
	"fmt"

	"github.com/icearp/disco/internal/release"
)

// The public halves of the two keys in AWS KMS that docs/release-signing/ sets up.
var (
	//go:embed keys/current.pem
	currentKey string

	//go:embed keys/next.pem
	nextKey string
)

// errKey is the error for an embedded key that is no public key for ECDSA.
var errKey = errors.New("an embedded key is no public key for ECDSA; this build of disco is broken")

// Keys are the public keys that make a plugin first-party.
type Keys = release.Keys

// TrustedKeys returns the keys that this build of disco embeds: the one that signs releases
// now, and the one that takes its place.
func TrustedKeys() (Keys, error) {
	var keys Keys
	for _, text := range []string{currentKey, nextKey} {
		block, _ := pem.Decode([]byte(text))
		if block == nil {
			return nil, errKey
		}
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errKey, err)
		}
		key, is := parsed.(*ecdsa.PublicKey)
		if !is {
			return nil, errKey
		}
		keys = append(keys, key)
	}
	return keys, nil
}
