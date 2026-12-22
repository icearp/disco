package redact_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/redact"
)

// markerOf returns the marker that the design gives a secret: the rule's name and the
// first 8 bits of SHA-256 over the fixed prefix and the secret. It is written out here
// a second time, from the design's text, so that the test does not repeat the code.
func markerOf(rule, secret string) string {
	sum := sha256.Sum256([]byte("disco redaction checksum 1\n" + secret))
	return "[redacted:" + rule + ":" + hex.EncodeToString(sum[:1]) + "]"
}

func scannerThatFinds(t *testing.T, find func(text string) []redact.Finding, ids ...string) *redact.Scanner {
	t.Helper()
	scanner, err := redact.ScannerThatFinds(find, ids...)
	if err != nil {
		t.Fatalf("ScannerThatFinds: %v", err)
	}
	return scanner
}

func newScanner(t *testing.T) *redact.Scanner {
	t.Helper()
	scanner, err := redact.NewScanner()
	if err != nil {
		t.Fatalf("NewScanner: %v", err)
	}
	return scanner
}

// docs/architecture.md, change rule 6: "Only the matched secret value is replaced, by a
// marker holding the rule name and a short checksum of the secret."
func TestRedactReplacesOnlyTheSecret(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	token := madeUpToken()
	mark := markerOf("github-pat", token)

	cases := []struct{ what, name, text, want string }{
		{"the whole text", "Token", token, mark},
		{"inside a sentence, twice", "Note", "use " + token + " here, and " + token + " there", "use " + mark + " here, and " + mark + " there"},
		{"in a line of a script", "UserData", "#!/bin/bash\nexport GITHUB_TOKEN=" + token + "\n./run\n", "#!/bin/bash\nexport GITHUB_TOKEN=" + mark + "\n./run\n"},
		{"no secret", "Runtime", "provided.al2023", "provided.al2023"},
		{"an ARN", "Arn", "arn:aws:lambda:us-east-1:123456789012:function:orders", "arn:aws:lambda:us-east-1:123456789012:function:orders"},
		{"empty", "Description", "", ""},
	}
	for _, c := range cases {
		if got := scanner.Redact(c.name, c.text); got != c.want {
			t.Errorf("%s: Redact gave %q, want %q", c.what, got, c.want)
		}
	}
}

// Many rules tell a secret by the name it stands under, so the scanner is shown the
// name. Measured for the design with made-up values: a password is found under
// "DB_PASSWORD" and not under "Value".
func TestRedactShowsTheScannerTheName(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	const password = "Summer-2026-rain!"

	if got, want := scanner.Redact("DB_PASSWORD", password), markerOf("generic-password", password); got != want {
		t.Errorf("under DB_PASSWORD: Redact gave %q, want %q", got, want)
	}
	if got := scanner.Redact("Value", password); got != password {
		t.Errorf("under Value: Redact gave %q, want the text as it was", got)
	}
}

// docs/architecture.md, "How a text value is redacted": the scanner is shown the value
// in quotes too. Betterleaks' password rule reads a value without quotes only up to a
// space, a quote, a comma or a semicolon, and would leave the rest of these stored.
func TestRedactReplacesAPasswordWhole(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)

	for _, password := range []string{
		"kJ8sQ2,9dFq2-xyz!", "kJ8sQ2;9dFq2-xyz!", "kJ8s,Q29dFq2-xyz", "kJ8sQ2 9dFq2-xyz!",
		`kJ8s'Q29dFq2-xyz`, `kJ8s"Q29dFq2-xyz`, `kJ8s\Q2,9dFq2-xyz`, "kJ8s<Q2,9dFq2&xyz", "correct horse battery staple",
		"first line\nkJ8sQ29dFq2", "first line\r\nkJ8sQ29dFq2", `kJ8s,Q29dFq2-xyz\`,
	} {
		if got, want := scanner.Redact("DB_PASSWORD", password), markerOf("generic-password", password); got != want {
			t.Errorf("Redact of %q gave %q, want %q", password, got, want)
		}
	}
}

// The scanner is shown the value without quotes too, so a secret on a line of its own
// in a longer text goes, and the lines beside it stay.
func TestRedactReplacesASecretOnALineOfALongerText(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	digest := sha256.Sum256([]byte("a made-up key for the tests of disco"))
	key, token := hex.EncodeToString(digest[:]), madeUpToken()
	const password = "Summer-2026-rain!"

	got := scanner.Redact("Settings", "STAGE=prod\nSERVICE_API_KEY="+key+"\nGITHUB="+token+"\nDB_PASSWORD="+password+"\nREGION=us-east-1\n")

	want := "STAGE=prod\nSERVICE_API_KEY=" + markerOf("generic-api-key", key) + "\nGITHUB=" + markerOf("github-pat", token) +
		"\nDB_PASSWORD=" + markerOf("generic-password", password) + "\nREGION=us-east-1\n"
	if got != want {
		t.Errorf("Redact gave\n%q\nwant\n%q", got, want)
	}
}

// Every place where the secret stands in the value goes, also one that no rule would
// match. The design states the cost: a longer word that holds the secret is cut.
func TestRedactReplacesEveryPlaceWhereTheSecretStands(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	mark := markerOf("generic-password", "Summer-26")

	got := scanner.Redact("Note", "password=Summer-26;\n# old note: Summer-26 was reused, not Summer-2600")

	if want := "password=" + mark + ";\n# old note: " + mark + " was reused, not " + mark + "00"; got != want {
		t.Errorf("Redact gave %q, want %q", got, want)
	}
}

// A secret that overlaps itself in the text leaves no part behind.
func TestRedactReplacesPlacesThatOverlap(t *testing.T) {
	t.Parallel()
	scanner := scannerThatFinds(t, func(text string) []redact.Finding {
		if !strings.Contains(text, "aba") {
			return nil
		}
		return []redact.Finding{{Rule: "made-up", Secret: "aba"}}
	}, "made-up")

	if got, want := scanner.Redact("", "x ababa y"), "x "+markerOf("made-up", "ababa")+" y"; got != want {
		t.Errorf("Redact gave %q, want %q", got, want)
	}
}

// The scanner names a repeated secret once for each place. The memory for the places
// must grow with their number, and not with its square: the text is the account's own,
// and 4,000 lines with one password took 2.2 GB before.
//
//nolint:paralleltest // it reads the process's memory counters, so nothing may run beside it
func TestARepeatedSecretTakesLittleMemory(t *testing.T) {
	const repeats = 2000
	scanner := scannerThatFinds(t, func(text string) []redact.Finding {
		return slices.Repeat([]redact.Finding{{Rule: "made-up", Secret: "secret"}}, strings.Count(text, "secret"))
	}, "made-up")
	text := strings.Repeat("secret\n", repeats)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := scanner.Redact("", text)
	runtime.ReadMemStats(&after)

	if want := strings.Repeat(markerOf("made-up", "secret")+"\n", repeats); got != want {
		t.Errorf("Redact did not replace the secret in each of the %d lines", repeats)
	}
	// One span for each place and finding would be 4 million of them, over 100 MB.
	if used := (after.TotalAlloc - before.TotalAlloc) >> 20; used > 20 {
		t.Errorf("Redact allocated %d MB for a text of %d bytes, want at most 20", used, len(text))
	}
}

// Without a name the scanner is shown the text and nothing else.
func TestRedactShowsATextWithoutANameAsItIs(t *testing.T) {
	t.Parallel()
	var seen []string
	scanner := scannerThatFinds(t, func(text string) []redact.Finding {
		seen = append(seen, text)
		return nil
	})

	scanner.Redact("", "a text")

	if !slices.Equal(seen, []string{"a text"}) {
		t.Errorf("the scanner was shown %q, want the text alone, once", seen)
	}
}

// docs/architecture.md, "How a text value is redacted": Betterleaks ships rules for a
// password inside a URL. One of them leaves out a host that is kept for examples.
func TestRedactReplacesThePasswordInAURL(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	const planted = "kJ8sQ29dFq2xyz"

	for _, url := range []string{
		"postgres://app:" + planted + "@db.internal:5432/orders",
		"mysql://app:" + planted + "@orders.abc123def456.us-east-1.rds.amazonaws.com/orders",
		"redis://:" + planted + "@cache.internal:6379",
		"https://app:" + planted + "@git.internal/repo",
	} {
		if got, want := scanner.Redact("Url", url), strings.Replace(url, planted, markerOf("generic-credential-uri", planted), 1); got != want {
			t.Errorf("Redact gave %q, want %q", got, want)
		}
	}
}

// The rule's ID inside a marker may hold a word that a rule reads as a keyword. The
// scanner is not shown that ID, so the text after a marker stays, and a secret there
// is found as if the marker were not there.
func TestTheRuleInAMarkerIsNoKeyword(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	const password = "Summer-2026-rain!"

	harmless := "see [redacted:generic-password:56]/orders/table"
	if got := scanner.Redact("Note", harmless); got != harmless {
		t.Errorf("Redact gave %q, want %q as it was", got, harmless)
	}
	got := scanner.Redact("Note", "[redacted:generic-password:56]password="+password)
	if want := "[redacted:generic-password:56]password=" + markerOf("generic-password", password); got != want {
		t.Errorf("Redact gave %q, want %q", got, want)
	}
}

// The owner's rule for identifiers: under a name that ends in Id, ID, Ids, Arn, ARN or
// Arns the value is scanned without the name. A random-looking identifier stays, and a
// token that its own form gives away is still replaced.
func TestRedactScansAnIdentifierWithoutItsName(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	digest := sha256.Sum256([]byte("a made-up identifier for the tests of disco"))
	random := hex.EncodeToString(digest[:])
	token := madeUpToken()

	if got, want := scanner.Redact("CurrentKey", random), markerOf("generic-api-key", random); got != want {
		t.Fatalf("under CurrentKey: Redact gave %q, want %q: the rule this test rests on did not match", got, want)
	}
	for _, name := range []string{"CurrentKeyMaterialId", "KeyID", "KeyIds", "KeyArn", "KeyARN", "KeyArns"} {
		if got := scanner.Redact(name, random); got != random {
			t.Errorf("under %s: Redact gave %q, want the text as it was", name, got)
		}
		if got, want := scanner.Redact(name, token), markerOf("github-pat", token); got != want {
			t.Errorf("under %s: Redact gave %q for a token, want %q", name, got, want)
		}
	}
}

// A marker is kept and is not scanned, and redacting a redacted text changes nothing.
// Measured for the design: Betterleaks' password rule matches a marker under a name
// like DB_PASSWORD.
func TestRedactKeepsAMarker(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	token := madeUpToken()

	for _, text := range []string{
		"[redacted:generic-password:3f]",
		"export GITHUB_TOKEN=[redacted:github-pat:3f]",
		"[redacted:declared:00] and " + token,
	} {
		once := scanner.Redact("DB_PASSWORD", text)
		if !strings.Contains(once, text[strings.Index(text, "["):strings.Index(text, "]")+1]) {
			t.Errorf("Redact gave %q, which has lost the marker of %q", once, text)
		}
		if strings.Contains(once, token) {
			t.Errorf("Redact gave %q, which still holds the token", once)
		}
		if twice := scanner.Redact("DB_PASSWORD", once); twice != once {
			t.Errorf("Redact of %q gave %q, want it unchanged", once, twice)
		}
	}
}

// What a rule takes for the secret may not be in the text as it stands. Then the whole
// text goes: the design redacts when in doubt.
func TestRedactReplacesTheWholeTextWhenTheSecretIsNotInIt(t *testing.T) {
	t.Parallel()
	cases := []struct{ what, secret string }{
		{"a secret that reaches into the name", "Key=abc"},
		{"an empty secret", ""},
	}
	for _, c := range cases {
		scanner := scannerThatFinds(t, func(text string) []redact.Finding {
			if !strings.Contains(text, "abc def") {
				return nil
			}
			return []redact.Finding{{Rule: "made-up", Secret: c.secret}, {Rule: "later", Secret: "abc"}}
		}, "made-up", "later")

		if got, want := scanner.Redact("Key", "abc def"), markerOf("made-up", "abc def"); got != want {
			t.Errorf("%s: Redact gave %q, want %q", c.what, got, want)
		}
	}
}

// An empty text holds no secret, whatever a rule makes of the name beside it, and gets
// no marker. With a marker for an empty stretch Redact would never end here: the match
// that reaches from the name into the text would be found beside each marker again.
func TestRedactLeavesAnEmptyTextEmpty(t *testing.T) {
	t.Parallel()
	scanner := scannerThatFinds(t, func(text string) []redact.Finding {
		if !strings.Contains(text, "Key=") {
			return nil
		}
		return []redact.Finding{{Rule: "made-up", Secret: "Key="}}
	}, "made-up")

	if got := scanner.Redact("Key", ""); got != "" {
		t.Errorf("Redact gave %q, want an empty text", got)
	}
}

// A member's name is never changed, so a secret that lies in the name alone leaves the
// text under it as it was. Without that rule Redact would never end here: every pass
// would find the secret in the name again.
func TestRedactLeavesTheTextUnderANameThatHoldsTheSecret(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	token := madeUpToken()

	if got := scanner.Redact(token, "as a name"); got != "as a name" {
		t.Errorf("Redact gave %q, want the text as it was", got)
	}
	if got, want := scanner.Redact(token, "the same "+token), "the same "+markerOf("github-pat", token); got != want {
		t.Errorf("with the secret in the text too: Redact gave %q, want %q", got, want)
	}
}

// Text that switches a rule of Betterleaks off reaches no further than its own line of
// its own value. Measured for the design: the filter of the rule generic-api-key leaves
// a match out where its line holds "--mount=type=secret,".
func TestTextInAnotherValueHidesNoSecret(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	digest := sha256.Sum256([]byte("a made-up key for the tests of disco"))
	key := hex.EncodeToString(digest[:])
	mark := markerOf("generic-api-key", key)

	if got := scanner.Redact("SERVICE_API_KEY", key); got != mark {
		t.Fatalf("Redact gave %q, want %q: the rule this test rests on did not match", got, mark)
	}
	script := "RUN --mount=type=secret,id=k\nexport SERVICE_API_KEY="
	if got, want := scanner.Redact("Script", "RUN --mount=type=secret,id=k\nexport SERVICE_API_KEY="+key), script+mark; got != want {
		t.Errorf("with the text on another line: Redact gave %q, want %q", got, want)
	}
	// The limit that the design states: on the secret's own line the text still hides it.
	sameLine := "RUN --mount=type=secret,id=k SERVICE_API_KEY=" + key
	if got := scanner.Redact("Script", sameLine); got != sameLine {
		t.Errorf("with the text on the same line: Redact gave %q, and the design says that this is stored as it is", got)
	}
}

// The scanner sees the value whole, so a marker that the account wrote between a
// keyword and a password does not cut the two apart. The marker itself stays.
func TestAMarkerBeforeAPasswordDoesNotHideIt(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	const password = "Summer-2026-rain!"
	text := "DB_PASSWORD=[redacted:declared:00]" + password
	if got := scanner.Redact("Script", "DB_PASSWORD="+password); strings.Contains(got, password) {
		t.Fatalf("Redact gave %q: the rule this test rests on did not match", got)
	}

	once := scanner.Redact("Script", text)

	if strings.Contains(once, password) {
		t.Errorf("Redact gave %q, which still holds the password", once)
	}
	if !strings.Contains(once, "[redacted:declared:00]") {
		t.Errorf("Redact gave %q, which has lost the marker that was there", once)
	}
	if twice := scanner.Redact("Script", once); twice != once {
		t.Errorf("Redact of %q gave %q, want it unchanged", once, twice)
	}
}

// What a rule takes for the secret may hold a marker. Then the text on each side of
// the marker is replaced, and the marker stays as it is.
func TestRedactReplacesASecretAroundAMarker(t *testing.T) {
	t.Parallel()
	const whole = "ab[redacted:declared:00]cd"
	scanner := scannerThatFinds(t, func(text string) []redact.Finding {
		if !strings.Contains(text, whole) {
			return nil
		}
		return []redact.Finding{{Rule: "made-up", Secret: whole}}
	}, "made-up")

	want := "x " + markerOf("made-up", "ab") + "[redacted:declared:00]" + markerOf("made-up", "cd") + " y"
	if got := scanner.Redact("", "x "+whole+" y"); got != want {
		t.Errorf("Redact gave %q, want %q", got, want)
	}
}

// A rule that matches the text of a marker, and nothing beside it, changes nothing.
func TestRedactLeavesAMarkerThatARuleMatches(t *testing.T) {
	t.Parallel()
	const text = "see [redacted:made-up:3f] there"
	scanner := scannerThatFinds(t, func(seen string) []redact.Finding {
		start, end := strings.Index(seen, "["), strings.Index(seen, "]")
		if start < 0 || end < 0 {
			return nil
		}
		return []redact.Finding{{Rule: "made-up", Secret: seen[start : end+1]}, {Rule: "made-up", Secret: seen[start+2 : end]}}
	}, "made-up")

	if got := scanner.Redact("Note", text); got != text {
		t.Errorf("Redact gave %q, want the text as it was", got)
	}
}

// The limits that the design states under "How a text value is redacted", each on a
// made-up secret that the rules find when it stands plainly after its keyword. A value
// that is no longer stored as it was here means that the design's list is out of date.
func TestTheLimitsThatTheDesignStates(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	digest := sha256.Sum256([]byte("a made-up key for the tests of disco"))
	key := hex.EncodeToString(digest[:])
	const password = "Summer-2026-rain!"
	if got := scanner.Redact("Script", "export SERVICE_API_KEY="+key); strings.Contains(got, key) {
		t.Fatalf("Redact gave %q: the rule this test rests on did not match", got)
	}

	cases := []struct{ what, name, text string }{
		{"a key in round brackets after its keyword", "Script", "export SERVICE_API_KEY=(" + key + ")"},
		{"a key behind a marker after its keyword", "Script", "export SERVICE_API_KEY=[redacted:declared:00]" + key},
		{"a password of four characters", "DB_PASSWORD", "Rain"},
		{"a password with a comma beside a placeholder on another line", "DB_PASSWORD", "kJ8s,Q29dFq2-xyz\n${a}"},
		{"a password with a space on a line of a longer text", "Script", "DB_PASSWORD=kJ8s Q29dFq2-xyz\nSTAGE=prod"},
		{"a password before a marker", "Script", "DB_PASSWORD=kJ8sQ29d[redacted:declared:00]"},
		{"a password in the URL of an example host", "Url", "postgres://app:" + password + "@db.example.com:5432/orders"},
		{"a password under a name that says nothing", "Value", password},
	}
	for _, c := range cases {
		if got := scanner.Redact(c.name, c.text); got != c.text {
			t.Errorf("%s: Redact gave %q, and the design says that this is stored as it is", c.what, got)
		}
	}
	// Of a password with a comma in it, on a line of a longer text, and of a key with a
	// semicolon in it, the part behind the sign is stored.
	if got, want := scanner.Redact("Script", "DB_PASSWORD=kJ8sQ2,9dFq2-xyz!\n"), "DB_PASSWORD="+markerOf("generic-password", "kJ8sQ2")+",9dFq2-xyz!\n"; got != want {
		t.Errorf("a password with a comma on a line of a longer text: Redact gave %q, and the design says %q", got, want)
	}
	if got, want := scanner.Redact("SERVICE_API_KEY", key+";"+key[:20]), markerOf("generic-api-key", key)+";"+key[:20]; got != want {
		t.Errorf("a key with a semicolon in it: Redact gave %q, and the design says %q", got, want)
	}
}

// Two secrets that overlap leave no part of either behind: one marker covers both, and
// names the rule of the one that starts first. Of two that start together that is the
// longer, and of two that are the same the rule whose ID sorts first.
func TestRedactJoinsSecretsThatOverlap(t *testing.T) {
	t.Parallel()
	cases := []struct {
		what         string
		found        []redact.Finding
		rule, secret string
	}{
		{"one starts in the other", []redact.Finding{{Rule: "a", Secret: "cdef"}, {Rule: "b", Secret: "abcd"}}, "b", "abcdef"},
		{"one lies inside the other", []redact.Finding{{Rule: "a", Secret: "bcd"}, {Rule: "b", Secret: "abcdef"}}, "b", "abcdef"},
		{"both start together", []redact.Finding{{Rule: "a", Secret: "abcd"}, {Rule: "b", Secret: "abcdef"}}, "b", "abcdef"},
		{"both are the same", []redact.Finding{{Rule: "b", Secret: "abcdef"}, {Rule: "a", Secret: "abcdef"}}, "a", "abcdef"},
	}
	for _, c := range cases {
		scanner := scannerThatFinds(t, func(text string) []redact.Finding {
			if !strings.Contains(text, "abcdef") {
				return nil
			}
			return c.found
		}, "a", "b")

		if got, want := scanner.Redact("", "x abcdef y"), "x "+markerOf(c.rule, c.secret)+" y"; got != want {
			t.Errorf("%s: Redact gave %q, want %q", c.what, got, want)
		}
	}
}

// Redacting a redacted text changes nothing, also where the scanner names one secret at
// a time: Redact goes on until the scanner finds nothing.
func TestRedactGoesOnUntilNothingIsFound(t *testing.T) {
	t.Parallel()
	scanner := scannerThatFinds(t, func(text string) []redact.Finding {
		for _, secret := range []string{"aaa", "bbb"} {
			if strings.Contains(text, secret) {
				return []redact.Finding{{Rule: "made-up", Secret: secret}}
			}
		}
		return nil
	}, "made-up")

	if got, want := scanner.Redact("", "aaa and bbb"), markerOf("made-up", "aaa")+" and "+markerOf("made-up", "bbb"); got != want {
		t.Errorf("Redact gave %q, want %q", got, want)
	}
}

// A marker holds a rule's ID between a colon and a colon, so an ID that the form cannot
// hold, and the ID that marks a declared path, are refused when the scanner is made.
func TestAScannerRefusesARuleIDAMarkerCannotHold(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"odd:rule", "odd]rule", "odd rule", "", "declared"} {
		if _, err := redact.ScannerThatFinds(nil, "github-pat", id); !errors.Is(err, redact.ErrRuleID) {
			t.Errorf("a rule with the ID %q: the scanner was made with the error %v, want redact.ErrRuleID", id, err)
		}
	}
}

// Text from the account cannot pass for a marker and so go unscanned: only the ID of a
// rule and two hex digits can stand inside a marker that is kept.
func TestASecretInTheFormOfAMarkerIsStillReplaced(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	token := madeUpToken()

	for _, text := range []string{"[redacted:" + token + ":00]", "[redacted:github-pat:" + token + "]"} {
		if got := scanner.Redact("Note", text); strings.Contains(got, token) {
			t.Errorf("Redact gave %q, which still holds the token", got)
		}
	}
}
