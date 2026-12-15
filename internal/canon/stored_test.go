package canon_test

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/canon"
)

// storedWith returns the stored form the design gives a document that holds nothing but
// these properties.
func storedWith(properties string) string {
	return `{"AvailabilityZone":null,"Properties":` + properties + `,"Relationships":[],"ResourceName":null,"Tags":{}}`
}

// TestStoredForm holds the golden vectors of "Stored form" in the design's section
// "Canonical form, paths and diffs", rules 2 to 7, and of the measurements under "How
// the stored form is made". A Go release that changes the library's output fails here.
func TestStoredForm(t *testing.T) {
	t.Parallel()

	vectors := []struct {
		name       string
		properties string
		want       string
		// escaped says that the input must hold a backslash, so that the vector tests
		// an escape and not the character a tool wrote in its place.
		escaped bool
	}{
		{name: "members sorted by name", properties: `{"b":1,"a":2,"C":3}`, want: `{"C":3,"a":2,"b":1}`},
		{name: "members sorted at every depth", properties: `{"z":{"y":1,"x":[{"q":1,"p":2}]}}`, want: `{"z":{"x":[{"p":2,"q":1}],"y":1}}`},
		{
			name:       "names compared as UTF-16 code units, not as UTF-8 bytes",
			properties: "{\"\ue000\":1,\"\U0001f600\":2}", want: "{\"\U0001f600\":2,\"\ue000\":1}",
		},
		{name: "a null member is kept", properties: `{"a":null}`, want: `{"a":null}`},
		{name: "empty values are kept", properties: `{"s":"","l":[],"o":{}}`, want: `{"l":[],"o":{},"s":""}`},
		{name: "minus zero", properties: `{"n":-0}`, want: `{"n":0}`},
		{name: "the largest 64-bit unsigned integer keeps its digits", properties: `{"n":18446744073709551615}`, want: `{"n":18446744073709551615}`},
		{name: "a 30-digit integer keeps its digits", properties: `{"n":-123456789012345678901234567890}`, want: `{"n":-123456789012345678901234567890}`},
		{name: "a fraction is written as a double", properties: `{"n":1.50,"m":1.0,"k":0.1e1}`, want: `{"k":1,"m":1,"n":1.5}`},
		{name: "an exponent is written as a double", properties: `{"n":1E2,"m":1e21}`, want: `{"m":1e+21,"n":100}`},
		{name: "beyond a double's range", properties: `{"n":1e400,"m":-1e400}`, want: `{"m":-1.7976931348623157e+308,"n":1.7976931348623157e+308}`},
		{name: "too small for a double", properties: `{"n":1e-400,"m":-1e-400}`, want: `{"m":0,"n":0}`},
		{name: "strings are not normalized", properties: "{\"a\":\"\u00e9\",\"b\":\"e\u0301\",\"c\":\" Mixed Case \"}", want: "{\"a\":\"\u00e9\",\"b\":\"e\u0301\",\"c\":\" Mixed Case \"}"},
		{name: "an escape is rewritten to its shortest form", properties: `{"a":"\u0041\u00e9\/"}`, want: "{\"a\":\"A\u00e9/\"}", escaped: true},
		{name: "no whitespace between tokens", properties: "{ \"a\" : [ 1 ,\n\t2 ] }", want: `{"a":[1,2]}`},
		{name: "a list keeps the provider's order", properties: `{"l":[3,1,2,{"b":1,"a":2},1]}`, want: `{"l":[3,1,2,{"a":2,"b":1},1]}`},
	}
	for _, v := range vectors {
		if v.escaped && !strings.Contains(v.properties, `\`) {
			t.Fatalf("the vector %q is meant to hold an escape, and its input holds no backslash", v.name)
		}
		got, err := canon.Document{Properties: jsontext.Value(v.properties)}.Stored()
		if err != nil {
			t.Errorf("%s: Stored gave the error %v", v.name, err)
			continue
		}
		if want := storedWith(v.want); string(got) != want {
			t.Errorf("%s: the stored form is\n     %s\nwant %s", v.name, got, want)
		}
	}
}

// TestStoredFormIsStable covers "A second pass changed nothing": a document in stored
// form, given as the properties of another, comes back as it was.
func TestStoredFormIsStable(t *testing.T) {
	t.Parallel()

	first, err := canon.Document{Properties: jsontext.Value(`{"n":1e400,"b":[2,1],"a":{"d":null,"c":-0}}`)}.Stored()
	if err != nil {
		t.Fatalf("Stored gave the error %v", err)
	}
	second, err := canon.Document{Properties: first}.Stored()
	if err != nil {
		t.Fatalf("Stored of a stored form gave the error %v", err)
	}
	if want := storedWith(string(first)); string(second) != want {
		t.Errorf("the stored form of a stored form is\n     %s\nwant %s", second, want)
	}
}

// TestStoredFormOfADocument covers "One document per version": the six members, of
// which Unread is absent when every call could read the resource.
func TestStoredFormOfADocument(t *testing.T) {
	t.Parallel()

	whole := canon.Document{
		ResourceName:     "web-1",
		AvailabilityZone: "us-east-1a",
		Tags:             map[string]string{"env": "prod", "Owner": "platform", "aws:cloudformation:stack-name": "web"},
		Properties:       jsontext.Value(`{"InstanceType":"m5.large"}`),
		Relationships: jsontext.Value(`[{"TargetResourceId":"arn:aws:ec2:us-east-1:123456789012:security-group/sg-0def",` +
			`"RelationshipType":"References","PropertyPath":"SecurityGroups[*].GroupId"}]`),
		Unread: jsontext.Value(`[{"Operation":"GetBucketPolicy","Code":"AccessDenied"}]`),
	}
	const want = `{"AvailabilityZone":"us-east-1a","Properties":{"InstanceType":"m5.large"},` +
		`"Relationships":[{"PropertyPath":"SecurityGroups[*].GroupId","RelationshipType":"References",` +
		`"TargetResourceId":"arn:aws:ec2:us-east-1:123456789012:security-group/sg-0def"}],` +
		`"ResourceName":"web-1","Tags":{"Owner":"platform","aws:cloudformation:stack-name":"web","env":"prod"},` +
		`"Unread":[{"Code":"AccessDenied","Operation":"GetBucketPolicy"}]}`
	got, err := whole.Stored()
	if err != nil {
		t.Fatalf("Stored gave the error %v", err)
	}
	if string(got) != want {
		t.Errorf("the stored form is\n     %s\nwant %s", got, want)
	}

	for name, unread := range map[string]jsontext.Value{"no list": nil, "an empty list": jsontext.Value(" [ ] ")} {
		empty, err := canon.Document{Unread: unread}.Stored()
		if err != nil {
			t.Fatalf("Stored of a document with %s of unread calls gave the error %v", name, err)
		}
		if want := storedWith("{}"); string(empty) != want {
			t.Errorf("with %s of unread calls the stored form is\n     %s\nwant %s", name, empty, want)
		}
	}
}

// TestStoredFormRefuses holds each input that the design says the library refuses,
// under "How the stored form is made", and the same faults in the members beside
// Properties.
func TestStoredFormRefuses(t *testing.T) {
	t.Parallel()

	properties := func(text string) canon.Document { return canon.Document{Properties: jsontext.Value(text)} }
	refused := []struct {
		name     string
		document canon.Document
		// escaped is as in TestStoredForm.
		escaped bool
		// librarys says that the fault is one the library finds in the JSON, so that
		// the error also holds the library's own.
		librarys bool
	}{
		{name: "a member name twice", document: properties(`{"a":1,"a":2}`), librarys: true},
		{name: "a member name twice, once with an escape", document: properties(`{"a":1,"\u0061":2}`), escaped: true},
		{name: "a member name twice, deep in a list", document: properties(`{"l":[{"a":1,"b":2,"a":3}]}`)},
		{name: "text that is not valid UTF-8", document: properties("{\"a\":\"\xff\"}"), librarys: true},
		{name: "a member name that is not valid UTF-8", document: properties("{\"\xff\":1}")},
		{name: "a lone surrogate escape", document: properties(`{"a":"\ud800"}`), escaped: true},
		{
			name:     "nesting deeper than 10,000 levels",
			document: properties(`{"a":` + strings.Repeat("[", 10_000) + strings.Repeat("]", 10_000) + `}`),
			librarys: true,
		},
		{name: "a number with a leading zero", document: properties(`{"n":01}`)},
		{name: "two JSON values", document: properties(`{} {}`)},
		{name: "text cut short", document: properties(`{"a":`), librarys: true},
		{name: "properties that are a list", document: properties(`[1,2]`)},
		{name: "properties that are null", document: properties(`null`)},
		{name: "properties that are text", document: properties(`"InstanceType"`)},
		{name: "a name that is not valid UTF-8", document: canon.Document{ResourceName: "web-\xff"}, librarys: true},
		{name: "a zone that is not valid UTF-8", document: canon.Document{AvailabilityZone: "\xff"}},
		{name: "a tag key that is not valid UTF-8", document: canon.Document{Tags: map[string]string{"\xff": "v"}}},
		{name: "a tag value that is not valid UTF-8", document: canon.Document{Tags: map[string]string{"k": "\xff"}}},
		{name: "relationships that are no list", document: canon.Document{Relationships: jsontext.Value(`{}`)}},
		{
			name:     "relationships with a member name twice",
			document: canon.Document{Relationships: jsontext.Value(`[{"a":1,"a":2}]`)},
			librarys: true,
		},
		{name: "unread calls with a member name twice", document: canon.Document{Unread: jsontext.Value(`[{"a":1,"a":2}]`)}, librarys: true},
		{name: "unread calls that are no list", document: canon.Document{Unread: jsontext.Value(`"AccessDenied"`)}},
	}
	for _, r := range refused {
		if r.escaped && !bytes.Contains(r.document.Properties, []byte(`\`)) {
			t.Fatalf("the vector %q is meant to hold an escape, and its input holds no backslash", r.name)
		}
		got, err := r.document.Stored()
		if !errors.Is(err, canon.ErrNotStorable) {
			t.Errorf("%s: Stored gave %v and the form %s, want ErrNotStorable", r.name, err, got)
		}
		var librarys *jsontext.SyntacticError
		if r.librarys && !errors.As(err, &librarys) {
			t.Errorf("%s: the error %v does not hold the library's own", r.name, err)
		}
	}
}

// TestStoredLeavesItsInputAlone covers the caller's bytes: the plugin's record still
// holds them, and they are not rewritten in place.
func TestStoredLeavesItsInputAlone(t *testing.T) {
	t.Parallel()

	const sent = `{ "b" : 1, "a" : -0 }`
	properties := jsontext.Value(sent)
	if _, err := (canon.Document{Properties: properties}).Stored(); err != nil {
		t.Fatalf("Stored gave the error %v", err)
	}
	if string(properties) != sent {
		t.Errorf("Stored rewrote the properties it was given to %s", properties)
	}
}
