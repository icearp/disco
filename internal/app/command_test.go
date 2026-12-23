package app_test

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/engine"
)

// TestThePrintedStartCommand covers the rule on error messages that a printed command
// is ready to run, and "A scan that was cut short is not continued" under "CLI surface"
// in the design: a POSIX shell reads the `disco scan start` line of a scan's request
// back as the plugin's key, the flags of the request and the provider's options, word
// for word, with control characters left out. The test runs the line with printf in the
// place of disco; the tests of cmd/disco run what it prints.
func TestThePrintedStartCommand(t *testing.T) {
	t.Parallel()

	narrowed := engine.Only{
		SubAccounts: []string{"123456789012"}, Regions: []string{"eu-west-1", "$HOME"},
		Services: []string{`a b\c`}, ResourceTypes: []string{"red\u001b[31m\u009bred"},
	}
	options := map[string]string{"profile": "it's a $(test)", "=ls": "`x`;y", "empty": ""}
	for name, test := range map[string]struct {
		request app.Request
		more    []string
		want    []string
	}{
		"EveryFlag": {
			request: app.Request{Options: options, Only: narrowed, Concurrency: 3, UnitTimeout: 90 * time.Second},
			want: []string{
				"disco", "scan", "start", "fake",
				"--sub-account", "123456789012", "--region", "eu-west-1", "--region", "$HOME",
				"--service", `a b\c`, "--resource-type", "red[31mred",
				"--concurrency", "3", "--unit-timeout", "1m30s",
				"--=ls", "`x`;y", "--empty", "", "--profile", "it's a $(test)",
			},
		},
		"MoreFlags": {
			request: app.Request{Concurrency: 2}, more: []string{"--wait", "--db", "a b.db"},
			want: []string{"disco", "scan", "start", "fake", "--concurrency", "2", "--wait", "--db", "a b.db"},
		},
		"NoFlag": {want: []string{"disco", "scan", "start", "fake"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			command := app.StartCommand("fake", test.request, test.more...)
			if got := shellWords(t, command); !slices.Equal(got, test.want) {
				t.Errorf("sh reads %q as\n%q, want\n%q", command, got, test.want)
			}
		})
	}
}

// shellWords returns the words that a POSIX shell reads a printed command as: printf
// prints each on a line of its own.
func shellWords(t *testing.T, command string) []string {
	t.Helper()

	out, err := exec.CommandContext(t.Context(), "sh", "-c", `printf '%s\n' `+command).Output() //nolint:gosec // running the command is the test
	if err != nil {
		t.Fatalf("sh could not run %q: %v", command, err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}
