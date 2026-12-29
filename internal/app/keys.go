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
var errKey = errors.New("a key that disco embeds is no public key for ECDSA in PEM; this build of disco is broken, so install another")

// Keys are the public keys that make a plugin first-party.
type Keys = release.Keys

// TrustedKeys returns the keys that this build of disco embeds: the one that signs releases
// now, and the one that takes its place.
func TrustedKeys() (Keys, error) {
	current, err := parseKey(currentKey)
	if err != nil {
		return nil, fmt.Errorf("the current key: %w", err)
	}
	next, err := parseKey(nextKey)
	if err != nil {
		return nil, fmt.Errorf("the next key: %w", err)
	}
	return Keys{current, next}, nil
}

// parseKey reads a text that holds one public key and nothing else.
func parseKey(text string) (*ecdsa.PublicKey, error) {
	block, rest := pem.Decode([]byte(text))
	if block == nil || len(rest) > 0 {
		return nil, errKey
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, errKey
	}
	key, is := parsed.(*ecdsa.PublicKey)
	if !is {
		return nil, errKey
	}
	return key, nil
}
