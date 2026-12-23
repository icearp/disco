package redact_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os/exec"
	"strings"
	"testing"

	"github.com/betterleaks/betterleaks/config"

	"github.com/icearp/disco/internal/redact"
)

// docs/architecture.md, "How a text value is redacted": a scan records a SHA-256 over
// the rules in use, the version of Betterleaks and a number for disco's own logic.
func TestTheSHA256OfTheRules(t *testing.T) {
	t.Parallel()

	sum := sha256.Sum256([]byte("disco redaction rules 1\n" + redact.BetterleaksVersion + "\n" + config.DefaultConfig))
	want := hex.EncodeToString(sum[:])
	if got := newScanner(t).RulesSHA256(); got != want {
		t.Errorf("RulesSHA256 gave %q, want %q", got, want)
	}
	if redact.SHA256Of(config.DefaultConfig+"\n") == want {
		t.Error("other rules have the same SHA-256")
	}
}

// The code of Betterleaks decides what a rule matches, so its version is part of the
// SHA-256, and an upgrade that leaves the constant behind would go unseen.
func TestTheVersionOfBetterleaksIsTheOneInGoMod(t *testing.T) {
	t.Parallel()

	out, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Version}}", "github.com/betterleaks/betterleaks").Output()
	if err != nil {
		t.Fatalf("go list gave the error %v", err)
	}
	if version := strings.TrimSpace(string(out)); version != redact.BetterleaksVersion {
		t.Errorf("go.mod has Betterleaks %s, and betterleaksVersion is %s", version, redact.BetterleaksVersion)
	}
}
