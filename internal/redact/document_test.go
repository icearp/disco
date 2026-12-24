package redact_test

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"testing"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/redact"
)

func paths(t *testing.T, texts ...string) []canon.Path {
	t.Helper()
	var parsed []canon.Path
	for _, text := range texts {
		path, err := canon.ParsePath(text)
		if err != nil {
			t.Fatalf("ParsePath(%q): %v", text, err)
		}
		parsed = append(parsed, path)
	}
	return parsed
}

// redacted returns what Properties makes of properties that the caller writes in stored
// form, and checks the two promises that hold for every document: the result is in
// stored form, and redacting it again changes nothing.
func redacted(t *testing.T, scanner *redact.Scanner, properties string, declared redact.Paths) string {
	t.Helper()
	got, err := scanner.Properties(jsontext.Value(properties), declared)
	if err != nil {
		t.Fatalf("Properties(%s): %v", properties, err)
	}
	whole, err := canon.Document{Properties: got}.Stored()
	if err != nil {
		t.Fatalf("Stored: %v", err)
	}
	if want := `{"AvailabilityZone":null,"Properties":` + string(got) + `,"Relationships":[],"ResourceName":null,"Tags":{}}`; string(whole) != want {
		t.Errorf("the redacted properties are not in stored form: the document is\n%s\nwant\n%s", whole, want)
	}
	again, err := scanner.Properties(got, declared)
	if err != nil {
		t.Fatalf("Properties of its own result: %v", err)
	}
	if string(again) != string(got) {
		t.Errorf("redacting again gave\n%s\nwant it unchanged:\n%s", again, got)
	}
	return string(got)
}

// docs/architecture.md, change rule 6: the scanner runs over a record's properties, and
// only the matched secret is replaced. Every other byte stays, the digits of a number
// among them.
func TestPropertiesReplacesTheSecretsAndNothingElse(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	token := madeUpToken()
	mark := markerOf("github-pat", token)

	got := redacted(t, scanner, `{"Arn":"arn:aws:lambda:us-east-1:123456789012:function:orders","Big":18446744073709551615,`+
		`"Env":{"Say \"a\"":"b","Stage":"prod \"a\"","TOKEN":"`+token+`"},"Lines":["first","use `+token+`"],"None":null,"Off":false}`, redact.Paths{})

	want := `{"Arn":"arn:aws:lambda:us-east-1:123456789012:function:orders","Big":18446744073709551615,` +
		`"Env":{"Say \"a\"":"b","Stage":"prod \"a\"","TOKEN":"` + mark + `"},"Lines":["first","use ` + mark + `"],"None":null,"Off":false}`
	if got != want {
		t.Errorf("Properties gave\n%s\nwant\n%s", got, want)
	}
}

// docs/architecture.md, "How a text value is redacted": an element of a list stands
// under the name of the nearest member above it. Under a name that ends like an
// identifier's, the element is scanned without the name.
func TestAnElementOfAListStandsUnderTheNameAboveIt(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	const password = "Summer-2026-rain!"
	mark := markerOf("generic-password", password)

	got := redacted(t, scanner, `{"db_password":["`+password+`",["`+password+`"],{"Note":"`+password+`"}],"db_passwordIds":["`+password+`"]}`, redact.Paths{})

	want := `{"db_password":["` + mark + `",["` + mark + `"],{"Note":"` + password + `"}],"db_passwordIds":["` + password + `"]}`
	if got != want {
		t.Errorf("Properties gave\n%s\nwant\n%s", got, want)
	}
}

// docs/architecture.md, change rule 6: "Paths a collector declares as secrets are always
// redacted". The whole value goes, whatever its kind, but null and an empty text stay.
func TestADeclaredPathIsReplacedWhole(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	declared := redact.Paths{Secret: paths(t, "Absent", "Env.Variables", "Parts[*].Pin", "UserData")}

	got := redacted(t, scanner, `{"Env":{"Variables":{"A":"1","B":"2"}},"Kept":"plain text",`+
		`"Parts":[{"Name":"x","Pin":1234},{"Pin":true},{"Pin":null},{"Pin":""},{"Pin":[]},{"Pin":{}}],"UserData":"plain text"}`, declared)

	want := `{"Env":{"Variables":"` + markerOf("declared", `{"A":"`+markerOf("declared", "1")+`","B":"`+markerOf("declared", "2")+`"}`) + `"},"Kept":"plain text",` +
		`"Parts":[{"Name":"x","Pin":"` + markerOf("declared", "1234") + `"},{"Pin":"` + markerOf("declared", "true") + `"},{"Pin":null},{"Pin":""},` +
		`{"Pin":"` + markerOf("declared", "[]") + `"},{"Pin":"` + markerOf("declared", "{}") + `"}],"UserData":"` + markerOf("declared", "plain text") + `"}`
	if got != want {
		t.Errorf("Properties gave\n%s\nwant\n%s", got, want)
	}
}

// docs/architecture.md, "How a text value is redacted": the checksum of a declared
// object or list is over its hash form, once each value inside is a marker. A list in
// another order and a new value at a volatile path leave the marker as it is, and an
// ordered list in another order changes it. null and an empty text stay inside too.
func TestTheChecksumOfADeclaredValueIsOverItsHashForm(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	declared := redact.Paths{
		Secret:   paths(t, "Secret", "Parts[*].Secret"),
		Volatile: paths(t, "Secret.LastUsed", "Parts[*].Secret.Seen"), Ordered: paths(t, "Secret.Steps"),
	}
	mark := func(text string) string { return `"` + markerOf("declared", text) + `"` }
	// The bytes of the markers of a and b sort in that order: d8 and fd.
	inside := func(steps string) string {
		return `{"Empty":"","Keys":[` + mark("a") + `,` + mark("b") + `],"None":null,"Size":` + mark("7") + `,"Steps":` + steps + `}`
	}
	want := `{"Secret":` + mark(inside(`[`+mark("y")+`,`+mark("x")+`]`)) + `}`

	for _, properties := range []string{
		`{"Secret":{"Empty":"","Keys":["a","b"],"LastUsed":1,"None":null,"Size":7,"Steps":["y","x"]}}`,
		`{"Secret":{"Empty":"","Keys":["b","a"],"LastUsed":2,"None":null,"Size":7,"Steps":["y","x"]}}`,
	} {
		if got := redacted(t, scanner, properties, declared); got != want {
			t.Errorf("Properties(%s) gave %s, want %s", properties, got, want)
		}
	}

	reordered := `{"Secret":{"Empty":"","Keys":["a","b"],"LastUsed":1,"None":null,"Size":7,"Steps":["x","y"]}}`
	want = `{"Secret":` + mark(inside(`[`+mark("x")+`,`+mark("y")+`]`)) + `}`
	if got := redacted(t, scanner, reordered, declared); got != want {
		t.Errorf("Properties(%s) gave %s, want %s", reordered, got, want)
	}

	inAList := `{"Parts":[{"Secret":{"Pin":"1","Seen":2}}]}`
	want = `{"Parts":[{"Secret":` + mark(`{"Pin":`+mark("1")+`}`) + `}]}`
	if got := redacted(t, scanner, inAList, declared); got != want {
		t.Errorf("Properties(%s) gave %s, want %s", inAList, got, want)
	}
}

// docs/architecture.md, "How a text value is redacted": however many versions of a
// declared object are stored, they say no more of a password inside it than the 8 bits
// of its own checksum. So two passwords with the same checksum give the same marker,
// whatever stands beside them.
func TestTheMarkersOfADeclaredObjectSayNoMoreThanOneChecksum(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	declared := redact.Paths{Secret: paths(t, "Secret")}
	const password = "Summer-2026-rain!"
	other := ""
	for number := range 100000 {
		guess := fmt.Sprintf("guess-%d", number)
		if markerOf("declared", guess) == markerOf("declared", password) {
			other = guess
			break
		}
	}
	if other == "" {
		t.Fatal("no guess has the checksum of the password")
	}

	for _, beside := range []string{"v1", "v2", "v3", "v4"} {
		one := redacted(t, scanner, `{"Secret":{"Note":"`+beside+`","Password":"`+password+`"}}`, declared)
		two := redacted(t, scanner, `{"Secret":{"Note":"`+beside+`","Password":"`+other+`"}}`, declared)
		if one != two {
			t.Errorf("beside %s the markers are %s and %s: they tell two passwords with one checksum apart", beside, one, two)
		}
	}
}

// docs/architecture.md, "How a text value is redacted": a marker is kept. At a declared
// path that holds only for a text that is a marker and nothing else: with a text beside
// it, or with a rule part that no rule has, the value is a secret like any other.
func TestADeclaredPathKeepsAMarkerAndNothingBesideIt(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	declared := redact.Paths{Secret: paths(t, "Pin")}
	ofARule := markerOf("github-pat", "x")

	for value, want := range map[string]string{
		ofARule:                        ofARule,
		ofARule + "1234":               markerOf("declared", ofARule+"1234"),
		ofARule + ofARule:              markerOf("declared", ofARule+ofARule),
		"[redacted:no-such-rule-1:00]": markerOf("declared", "[redacted:no-such-rule-1:00]"),
	} {
		if got := redacted(t, scanner, `{"Pin":"`+value+`"}`, declared); got != `{"Pin":"`+want+`"}` {
			t.Errorf("Properties with the pin %s gave %s, want the pin %s", value, got, want)
		}
	}
}

func TestPropertiesRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)

	if got, err := scanner.Properties(jsontext.Value(`{"A":1,"A":2}`), redact.Paths{}); err == nil {
		t.Errorf("a member name twice: Properties gave %s and no error", got)
	}
	index := paths(t, "Parts[0]")
	for name, declared := range map[string]redact.Paths{
		"Secret": {Secret: index}, "Volatile": {Volatile: index}, "Ordered": {Ordered: index},
	} {
		if _, err := scanner.Properties(jsontext.Value(`{"Parts":[1]}`), declared); !errors.Is(err, canon.ErrBadPath) {
			t.Errorf("a path with an index in %s: Properties gave %v, want canon.ErrBadPath", name, err)
		}
	}
}

// docs/architecture.md, change rule 6: the scanner runs over a record's tags too. A
// tag's key is the name its value stands under.
func TestTagsRedactsEachValueUnderItsKey(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	const password = "Summer-2026-rain!"
	tags := map[string]string{"db_password": password, "note": password, "team": "orders"}
	before := maps.Clone(tags)

	got := scanner.Tags(tags)

	want := map[string]string{"db_password": markerOf("generic-password", password), "note": password, "team": "orders"}
	if !maps.Equal(got, want) {
		t.Errorf("Tags gave %v, want %v", got, want)
	}
	if !maps.Equal(tags, before) {
		t.Errorf("Tags changed the map it was given to %v", tags)
	}
	if scanner.Tags(nil) != nil {
		t.Error("Tags of no tags gave a map, want nil")
	}
}

// docs/architecture.md, "Rule upgrades": a side of a diff entry is redacted as the
// version is that it is from, so at every path the two hold the same markers. An element
// of a list is at [*], or at [n] where the list is ordered.
func TestASideIsRedactedAsItsVersionIs(t *testing.T) {
	t.Parallel()
	scanner := newScanner(t)
	token := madeUpToken()
	declared := redact.Paths{
		Secret:   paths(t, "Env.Variables", "Parts[*].Pin", "Steps[*]"),
		Volatile: paths(t, "Env.Variables.LastUsed"), Ordered: paths(t, "Steps", "Env.Variables.Order"),
	}
	password := `"Summer-2026-rain!"`
	marked := func(rule, text string) string { return `"` + markerOf(rule, text) + `"` }
	variables := `{"A":"1","LastUsed":7,"Order":["y","x"]}`
	wantVariables := marked("declared", `{"A":`+marked("declared", "1")+`,"Order":[`+marked("declared", "y")+`,`+marked("declared", "x")+`]}`)

	for _, c := range []struct{ at, side, want string }{
		{"Properties.Env", `{"Variables":` + variables + `}`, `{"Variables":` + wantVariables + `}`},
		{"Properties.Env.Variables", variables, wantVariables},
		{"Properties.Env.Variables.A", `"1"`, marked("declared", "1")},
		{"Properties.Parts[*]", `{"Name":"x","Pin":1234}`, `{"Name":"x","Pin":` + marked("declared", "1234") + `}`},
		{"Properties.Steps[1]", `"plain"`, marked("declared", "plain")},
		{"Properties.DB_PASSWORD", password, marked("generic-password", "Summer-2026-rain!")},
		{"Properties.DB_PASSWORD[*]", password, marked("generic-password", "Summer-2026-rain!")},
		{"Properties.Label", password, password},
		{"Properties.Pin", "1234", "1234"},
		{"Tags.Note", `"` + token + `"`, marked("github-pat", token)},
		{"ResourceName", `"` + token + `"`, `"` + token + `"`},
		{"Properties.Gone", "", ""},
	} {
		at, err := canon.ParsePath(c.at)
		if err != nil {
			t.Fatalf("ParsePath(%q): %v", c.at, err)
		}
		got, err := scanner.Side(jsontext.Value(c.side), at, declared)
		if err != nil || string(got) != c.want {
			t.Errorf("the side %s at %s became %s, with the error %v, want %s", c.side, c.at, got, err, c.want)
		}
	}
}
