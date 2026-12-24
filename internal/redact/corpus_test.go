package redact_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/redact"
)

// corpusRecord is a record of the corpus. It is in the form of a provider's answer, and
// {{kind}} stands where a secret of that kind is planted.
type corpusRecord struct {
	Of         string
	Secret     []string
	Properties jsontext.Value
	Tags       map[string]string
}

// noise returns made-up random text of an alphabet. It is the same in every run.
func noise(of, alphabet string, length int) string {
	var text strings.Builder
	for block := 0; text.Len() < length; block++ {
		for _, b := range sha256.Sum256([]byte("disco corpus " + of + strconv.Itoa(block))) {
			text.WriteByte(alphabet[int(b)%len(alphabet)])
		}
	}
	return text.String()[:length]
}

// madeUpSecrets returns a secret of each kind, in the form that its service gives them.
// They are put together here, so that no scanner of this repository finds one.
func madeUpSecrets() map[string]string {
	const digits = "0123456789"
	const upper = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const lower = "abcdefghijklmnopqrstuvwxyz"
	const letters = upper + lower + digits
	encoded := func(text string) string { return base64.RawURLEncoding.EncodeToString([]byte(text)) }
	pem := func(what, of string) string {
		body := noise(of, letters+"+/", 64*12)
		lines := []string{"-----BEGIN " + what + "-----"}
		for line := range slices.Chunk([]byte(body), 64) {
			lines = append(lines, string(line))
		}
		return strings.Join(append(lines, "-----END "+what+"-----"), "\n")
	}
	return map[string]string{
		"apikey":       noise("apikey", letters, 40),
		"awskeyid":     "AK" + "IA" + noise("awskeyid", upper+"234567", 16),
		"awssecret":    noise("awssecret", letters+"+/", 40),
		"azurestorage": base64.StdEncoding.EncodeToString([]byte(noise("azurestorage", letters, 64))),
		"declared":     "plain words that no rule would take for a secret",
		"gcpapikey":    "AI" + "za" + noise("gcpapikey", letters+"_-", 35),
		"github":       "gh" + "p_" + noise("github", letters, 36),
		"gitlab":       "gl" + "pat-" + noise("gitlab", letters, 20),
		"jwt":          encoded(`{"alg":"HS256","typ":"JWT"}`) + "." + encoded(`{"sub":"orders","iat":1700000000,"name":"made up"}`) + "." + noise("jwt", letters, 43),
		"npm":          "np" + "m_" + noise("npm", letters, 36),
		"password":     noise("password", letters, 18),
		"privatekey":   pem("RSA PRIVATE "+"KEY", "privatekey"),
		"sendgrid":     "S" + "G." + noise("sendgrid", letters, 22) + "." + noise("sendgrid2", letters, 43),
		"slack":        "xo" + "xb-" + noise("slack", digits, 12) + "-" + noise("slack2", digits, 13) + "-" + noise("slack3", letters, 24),
		"slackhook":    "https://hooks.slack.com/" + "services/T" + noise("hook", upper+digits, 10) + "/B" + noise("hook2", upper+digits, 10) + "/" + noise("hook3", letters, 24),
		"stripe":       "sk_" + "live_" + noise("stripe", letters, 24),
		"uuidkey":      "6be7c9d9-685f-4b93-aee1-9bdab7f8cc3b",

		// These are no secrets, and the rules take them for secrets by the names they
		// stand under. The design lists them under "Limits". One that is no longer
		// replaced fails the test, and then leaves both lists.
		"mistaken-algorithm": "KEY_ALG_RSA_2048",
		"mistaken-group":     "sg-0a1b2c3d4e5f67890",
		"mistaken-stage":     "a1b2c3d4e5/prod",
		"mistaken-uuid":      "3f6b1f0e-8c1d-4a55-9b0e-6a1c2d3e4f50",
	}
}

func planted() *regexp.Regexp { return regexp.MustCompile(`\{\{([a-z-]+)\}\}`) }

// TestTheCorpus covers "Done when" of build step 2 in the design: in a corpus of
// cloud-shaped JSON every planted secret is redacted, and nothing else is changed but the
// few values that the corpus marks as mistaken for secrets.
func TestTheCorpus(t *testing.T) {
	t.Parallel()

	scanner := newScanner(t)
	secrets := madeUpSecrets()
	unused := maps.Clone(secrets)
	files, err := filepath.Glob("testdata/corpus/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("the corpus is not there: %v", err)
	}
	for _, file := range files {
		text, err := os.ReadFile(file) //nolint:gosec // the test names the folder
		if err != nil {
			t.Fatal(err)
		}
		var records []corpusRecord
		if err := json.Unmarshal(text, &records); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for _, record := range records {
			for _, kind := range planted().FindAllStringSubmatch(string(record.Properties)+strings.Join(slices.Collect(maps.Values(record.Tags)), " "), -1) {
				delete(unused, kind[1])
			}
			record.check(t, scanner, secrets)
		}
	}
	if len(unused) > 0 {
		t.Errorf("no record holds a secret of the kinds %v", slices.Sorted(maps.Keys(unused)))
	}
}

func (r corpusRecord) check(t *testing.T, scanner *redact.Scanner, secrets map[string]string) {
	t.Helper()

	inJSON := planted().ReplaceAllStringFunc(string(r.Properties), func(place string) string {
		quoted, err := jsontext.AppendQuote(nil, secrets[strings.Trim(place, "{}")])
		if err != nil {
			t.Fatal(err)
		}
		return string(quoted[1 : len(quoted)-1])
	})
	tags := map[string]string{}
	for key, value := range r.Tags {
		tags[key] = planted().ReplaceAllStringFunc(value, func(place string) string { return secrets[strings.Trim(place, "{}")] })
	}
	redacted, err := scanner.Properties(storedForm(t, inJSON), redact.Paths{Secret: paths(t, r.Secret...)})
	if err != nil {
		t.Fatalf("%s: %v", r.Of, err)
	}
	compare(t, r.Of, "", asTemplate(t, storedForm(t, string(r.Properties))), asTemplate(t, redacted))
	redactedTags := scanner.Tags(tags)
	for key, value := range r.Tags {
		compare(t, r.Of+", the tag", key, value, redactedTags[key])
	}
}

// storedForm returns properties in stored form.
func storedForm(t *testing.T, properties string) jsontext.Value {
	t.Helper()

	document, err := canon.Document{Properties: jsontext.Value(properties)}.Stored()
	if err != nil {
		t.Fatalf("Stored gave the error %v", err)
	}
	var parts struct{ Properties jsontext.Value }
	if err := json.Unmarshal(document, &parts, json.RejectUnknownMembers(false)); err != nil {
		t.Fatal(err)
	}
	return parts.Properties
}

func asTemplate(t *testing.T, value jsontext.Value) any {
	t.Helper()

	var decoded any
	if err := json.Unmarshal(value, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

// compare goes through what is wanted and what the redaction gave. A text must be the
// template's, with a marker in each place where a secret is planted.
func compare(t *testing.T, of, at string, want, got any) {
	t.Helper()

	switch want := want.(type) {
	case map[string]any:
		members, ok := got.(map[string]any)
		if !ok || !slices.Equal(slices.Sorted(maps.Keys(want)), slices.Sorted(maps.Keys(members))) {
			t.Errorf("%s, at %s: the members changed", of, at)
		}
		for name, value := range want {
			compare(t, of, at+"."+name, value, members[name])
		}
	case []any:
		elements, ok := got.([]any)
		if !ok || len(elements) != len(want) {
			t.Fatalf("%s, at %s: the elements changed", of, at)
		}
		for index, value := range want {
			compare(t, of, at+"["+strconv.Itoa(index)+"]", value, elements[index])
		}
	case string:
		form := regexp.MustCompile(`\\\{\\\{[a-z-]+\\\}\\\}`).ReplaceAllString(regexp.QuoteMeta(want), `\[redacted:[a-z0-9.-]+:[0-9a-f]{2}\]`)
		if text, ok := got.(string); !ok || !regexp.MustCompile("^(?s:"+form+")$").MatchString(text) {
			t.Errorf("%s, at %s: got %q, want the form of %q", of, at, got, want)
		}
	default:
		if got != want {
			t.Errorf("%s, at %s: got %v, want %v", of, at, got, want)
		}
	}
}
