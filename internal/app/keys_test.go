package app_test

import (
	"crypto/elliptic"
	"testing"

	"github.com/icearp/disco/internal/app"
)

// TestTrustedKeys covers "Signing key" in docs/architecture.md: disco embeds the current public
// key and the next one, both on the curve P-384, so that a key is retired by an ordinary release.
func TestTrustedKeys(t *testing.T) {
	t.Parallel()

	keys, err := app.TrustedKeys()
	if err != nil {
		t.Fatalf("TrustedKeys gave the error %v", err)
	}
	if len(keys) != 2 || keys[0].Equal(keys[1]) {
		t.Fatalf("disco embeds the keys %v, want two that differ", keys)
	}
	for i, key := range keys {
		if key.Curve != elliptic.P384() {
			t.Errorf("the key %d is on the curve %s, want P-384", i, key.Curve.Params().Name)
		}
	}
}
