package app_test

import (
	"bytes"
	hash "crypto/sha256"
	"encoding/json/jsontext"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/internal/redact"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// noRules is a redactor from before any rule was written.
type noRules struct{}

func (noRules) Properties(stored jsontext.Value, _ redact.Paths) (jsontext.Value, error) {
	return stored, nil
}
func (noRules) Tags(tags map[string]string) map[string]string { return tags }
func (noRules) RulesSHA256() string                           { return "none" }

// tokenOf returns a made-up GitHub token. It is put together here, so that no scanner of
// this repository finds one.
func tokenOf(name string) string {
	return "gh" + "p_" + fmt.Sprintf("%x", hash.Sum256([]byte("a made-up token: "+name)))[:36]
}

// TestRedactAfterARuleChange covers "Done when" of build step 2 in the design: once the
// rules changed, a redaction logs no change and leaves no planted secret in a stored
// version or a diff entry, nor anywhere in the database file. What it leaves is what a
// scan with the new rules stores, so the next scan logs no change either.
func TestRedactAfterARuleChange(t *testing.T) {
	t.Parallel()

	p := play(t)
	secrets := []string{tokenOf("first"), tokenOf("second"), tokenOf("tag"), "Summer-2026-rain!"}
	sending := func(round int) plugin.Provider {
		return twisted{Provider: fakeprovider.New(), edit: func(resource *plugin.Resource) {
			properties := fmt.Sprintf(`{"Env":{"TOKEN":%q},"Lines":["first",%q]}`, secrets[0], "use "+secrets[0])
			resource.Tags = map[string]string{"Note": "see " + secrets[0]}
			if round > 1 {
				properties = fmt.Sprintf(`{"Env":{"TOKEN":%q},"Extra":{"DB_PASSWORD":%q},"Lines":["first",%q]}`, secrets[1], secrets[3], "use "+secrets[1])
				resource.Tags = map[string]string{"Note": "see " + secrets[2]}
			}
			resource.Properties = []byte(properties)
		}}
	}
	scan := func(round int, redactor app.Redactor) store.Scan {
		scanner := p.scanner(sending(round), sha256)
		scanner.Redactor = redactor
		report, err := scanner.Start(t.Context(), app.Request{})
		if err != nil {
			t.Fatalf("Start gave the error %v", err)
		}
		return p.row(report.ScanId)
	}
	scan(1, noRules{})
	second := scan(2, noRules{})
	if held := p.holding(secrets); len(held) != len(secrets) {
		t.Fatalf("before the redaction the file holds %d of the %d secrets", len(held), len(secrets))
	}

	redacted, err := p.store.Redact(t.Context(), p.tick(), app.Redacting(p.redactor))

	const things = fakeprovider.ThingCount
	want := store.Redacted{Versions: 2 * things, VersionsChanged: 2 * things, Diffs: things, DiffsChanged: things}
	if err != nil || redacted != want {
		t.Fatalf("Redact gave %+v and the error %v, want %+v", redacted, err, want)
	}
	if held := p.holding(secrets); len(held) > 0 {
		t.Errorf("after the redaction the file holds %d of the secrets", len(held))
	}
	changes, err := p.store.Changes(t.Context(), second.ScanId)
	if err != nil || len(changes) != things || len(changes[0].Diff) < 4 {
		t.Fatalf("the second scan's changes are %+v, with the error %v", changes, err)
	}
	for _, entry := range changes[0].Diff {
		if entry.Path != "Properties.Lines[*]" && !strings.Contains(string(entry.After), "[redacted:") {
			t.Errorf("the diff entry at %s is %s after the change, with no marker", entry.Path, entry.After)
		}
	}
	third := scan(2, p.redactor)
	if counted, err := p.store.CountChanges(t.Context(), third.ScanId); err != nil || len(counted) != 0 {
		t.Errorf("a scan of the same resources logged %v, with the error %v", counted, err)
	}
}

// The same section: the values of a diff are redacted at the secret paths too.
func TestADiffAtASecretPath(t *testing.T) {
	t.Parallel()

	secret, err := canon.ParsePath("Env.Pin")
	if err != nil {
		t.Fatal(err)
	}
	entries := []canon.Entry{
		{Path: "Properties.Env.Pin", Before: jsontext.Value(`"plain 1"`), After: jsontext.Value(`"plain 2"`)},
		{Path: "Properties.Env.Size", Before: jsontext.Value(`"plain 1"`), After: jsontext.Value(`"plain 2"`)},
	}

	redacted, err := app.Redacting(play(t).redactor).Diff(entries, change.Schema{Secret: []canon.Path{secret}})

	if err != nil || len(redacted) != 2 {
		t.Fatalf("Diff gave %v and the error %v", redacted, err)
	}
	for _, side := range []jsontext.Value{redacted[0].Before, redacted[0].After} {
		if !strings.HasPrefix(string(side), `"[redacted:declared:`) {
			t.Errorf("a side at the secret path is %s", side)
		}
	}
	if string(redacted[1].Before) != `"plain 1"` || string(redacted[1].After) != `"plain 2"` {
		t.Errorf("the entry beside it is %v", redacted[1])
	}
}

// holding returns those of the texts that are in the database's files.
func (p *played) holding(texts []string) []string {
	p.t.Helper()

	var held []string
	files := []string{p.path, p.path + "-wal"}
	for _, text := range texts {
		for _, file := range files {
			content, err := os.ReadFile(file) //nolint:gosec // the test's own file
			if err != nil {
				p.t.Fatal(err)
			}
			if bytes.Contains(content, []byte(text)) {
				held = append(held, text)
				break
			}
		}
	}
	return held
}
