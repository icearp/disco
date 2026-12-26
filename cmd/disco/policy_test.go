package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// docs/architecture.md, "CLI surface", at Permissions are inspectable.
func TestThePolicyOfAPlugin(t *testing.T) {
	t.Parallel()

	i := install(t)
	for _, form := range []string{asTable, asJSON} {
		run := i.want(0, "service-provider", "policy", "fake", "--output", form)
		if want := "{\n  \"Allow\": \"one\"\n}\n\n{\"Allow\": \"two\"}\n"; run.stdout != want {
			t.Errorf("--output %s printed\n%s\nwant\n%s", form, run.stdout, want)
		}
		wantMatch(t, "stderr", run.stderr, `(?m)^Policies: 2\.`)
	}
	if _, err := os.Stat(filepath.Join(i.data, "disco", "disco.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the command left a database: %v", err)
	}
}

// Nothing on stdout may pass for the policy of a scan where there is none.
func TestAPolicyThatIsNotPrinted(t *testing.T) {
	t.Parallel()

	i := install(t)
	refused := func(args ...string) {
		t.Helper()
		run := i.want(exitError, append([]string{"service-provider", "policy"}, args...)...)
		if run.stdout != "" || !strings.Contains(run.stderr, "error: ") {
			t.Errorf("policy %q printed %q on stdout, and on stderr\n%s", args, run.stdout, run.stderr)
		}
	}
	refused()
	refused("fake", "other")
	refused("missing")
	refused("fake", "--output", asCSV)
	refused("fake", "--output", asJSONLines)
	refused("fake", "--allow-unverified-plugins=false")
	i.env = append(i.env, noPolicyVariable+"=yes")
	refused("fake")
}
