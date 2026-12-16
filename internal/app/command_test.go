package app_test

import (
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/internal/store"
)

// TestThePrintedStartCommand covers the rule on error messages that a printed command
// is ready to run: a POSIX shell reads the `disco scan start` line that a refused
// resume prints back as the plugin's key, the flags of the scan's request and the
// provider's options, word for word, with control characters left out. The commands
// are not built, so the test runs the line with printf in their place.
func TestThePrintedStartCommand(t *testing.T) {
	t.Parallel()

	p := play(t)
	stored := `{"Request": {
		"Options": {"profile": "it's a $(test)", "=ls": "` + "`x`" + `;y", "empty": ""},
		"Only": {
			"SubAccounts": ["123456789012"], "Regions": ["eu-west-1", "$HOME"],
			"Services": ["a b\\c"], "ResourceTypes": ["red\u001b[31m\u009bred"]
		},
		"Concurrency": 3,
		"UnitTimeout": "1m30s"
	}, "Places": []}`
	scanId, err := p.store.BeginScan(t.Context(), store.NewScan{
		ServiceProviderName: "Fake", PrincipalId: "fake:principal/tester", PluginVersion: version, PluginSHA256: sha256,
		Options: stored, Started: p.tick(),
	})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	p.advance(store.StaleAfter + time.Minute)

	_, err = p.scanner(fakeprovider.New(), "0"+sha256[1:]).Resume(t.Context(), scanId)
	if !errors.Is(err, app.ErrChanged) {
		t.Fatalf("Resume gave the error %v, want app.ErrChanged", err)
	}
	// The message ends with the command, in backticks.
	message := err.Error()
	start := strings.Index(message, "`disco scan start ")
	if start < 0 || !strings.HasSuffix(message, "`") {
		t.Fatalf("the message %q prints no start command at its end", message)
	}
	command := message[start+1 : len(message)-1]

	// printf prints each word that the shell reads on a line of its own.
	out, err := exec.CommandContext(t.Context(), "sh", "-c", `printf '%s\n' `+command).Output() //nolint:gosec // running the command is the test
	if err != nil {
		t.Fatalf("sh could not run %q: %v", command, err)
	}
	want := []string{
		"disco", "scan", "start", "fake",
		"--sub-account", "123456789012", "--region", "eu-west-1", "--region", "$HOME",
		"--service", "a b\\c", "--resource-type", "red[31mred",
		"--concurrency", "3", "--unit-timeout", "1m30s",
		"--=ls", "`x`;y", "--empty", "", "--profile", "it's a $(test)",
	}
	if got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"); !slices.Equal(got, want) {
		t.Errorf("sh reads %q as\n%q, want\n%q", command, got, want)
	}
}
