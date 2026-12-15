package canon_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/canon"
)

// TestParsePath covers the table of steps under "Paths" in the design's section
// "Canonical form, paths and diffs": each path it accepts is written back as it was read.
func TestParsePath(t *testing.T) {
	t.Parallel()

	paths := []string{
		"InstanceType",
		"Placement.AvailabilityZone",
		`Tags."aws:cloudformation:stack-name"`,
		"SecurityGroups[*].GroupId",
		"CORSRules[1]",
		"CORSRules[0]",
		"Rules[*].Actions[*].Target",
		"Matrix[*][*]",
		"_private.a_1",
		`"1st"`,
		`""`,
		`"with \"quotes\" and \\ a backslash"."and a dot."`,
		`"é"`,
	}
	for _, text := range paths {
		parsed, err := canon.ParsePath(text)
		if err != nil {
			t.Errorf("ParsePath(%s) gave the error %v", text, err)
			continue
		}
		if got := parsed.String(); got != text {
			t.Errorf("ParsePath(%s) is written back as %s", text, got)
		}
	}
}

// TestParsePathWritesTheShortestForm covers a path whose quotes are not needed: the
// path is written back in the one form the design's table gives a member.
func TestParsePathWritesTheShortestForm(t *testing.T) {
	t.Parallel()

	forms := map[string]string{
		`"InstanceType"`:        "InstanceType",
		`Tags."env"`:            "Tags.env",
		`"\u0041b"`:             "Ab",
		`Tags."aws\u003aname"`:  `Tags."aws:name"`,
		`"a"."b"[*]."c d"[12]`:  `a.b[*]."c d"[12]`,
		`Rules[*]."Actions"[0]`: "Rules[*].Actions[0]",
	}
	escapes := 0
	for text, want := range forms {
		if strings.Contains(text, `\`) {
			escapes++
		}
		parsed, err := canon.ParsePath(text)
		if err != nil {
			t.Errorf("ParsePath(%s) gave the error %v", text, err)
			continue
		}
		if got := parsed.String(); got != want {
			t.Errorf("ParsePath(%s) is written back as %s, want %s", text, got, want)
		}
	}
	// Two of the forms are meant to hold an escape, and a tool that wrote this file may
	// have put the character in its place.
	if escapes != 2 {
		t.Errorf("%d of the forms hold a backslash, want 2", escapes)
	}
}

// TestParsePathRefuses covers text outside the grammar. An index is the last step
// only: "`[n]` appears only in a diff entry, as its last step".
func TestParsePathRefuses(t *testing.T) {
	t.Parallel()

	refused := map[string]string{
		"nothing":                              "",
		"a dot with no member after it":        "Placement.",
		"two dots":                             "Placement..AvailabilityZone",
		"a dot first":                          ".Placement",
		"a list step first":                    "[*].GroupId",
		"a name that starts with a digit":      "1st",
		"a name with a hyphen":                 "stack-name",
		"a name with a colon":                  "Tags.aws:name",
		"a name with a letter outside ASCII":   "é",
		"a space":                              "Placement AvailabilityZone",
		"a quote that never closes":            `Tags."env`,
		"a quoted name that is no JSON string": `Tags."a\qb"`,
		"an index that is not the last step":   "CORSRules[1].AllowedMethods",
		"an index before a list step":          "Matrix[0][*]",
		"a negative index":                     "CORSRules[-1]",
		"an index with a leading zero":         "CORSRules[01]",
		"an index that is not a number":        "CORSRules[x]",
		"an index too large for an int":        "CORSRules[99999999999999999999]",
		"an empty list step":                   "CORSRules[]",
		"a list step that never closes":        "CORSRules[*",
		"a member with no dot after a list":    "SecurityGroups[*]GroupId",
		"a JMESPath filter":                    "BlockDeviceMappings[?DeviceName=='/dev/xvda']",
		"a JMESPath pipe":                      "a | b",
	}
	for name, text := range refused {
		if parsed, err := canon.ParsePath(text); !errors.Is(err, canon.ErrBadPath) {
			t.Errorf("ParsePath of %s, %q, gave %v and the path %s, want ErrBadPath", name, text, err, parsed)
		}
	}
}

// TestPathInside covers "Two roots": a collector's path starts inside Properties, and a
// diff path starts at the version document.
func TestPathInside(t *testing.T) {
	t.Parallel()

	inner, err := canon.ParsePath("SecurityGroups[*].GroupId")
	if err != nil {
		t.Fatalf("ParsePath gave the error %v", err)
	}
	if got, want := inner.Inside("Properties").String(), "Properties.SecurityGroups[*].GroupId"; got != want {
		t.Errorf("the path inside Properties is %s, want %s", got, want)
	}
	if got, want := inner.Inside("aws:tags").String(), `"aws:tags".SecurityGroups[*].GroupId`; got != want {
		t.Errorf("the path inside a member that needs quotes is %s, want %s", got, want)
	}
	if got, want := inner.String(), "SecurityGroups[*].GroupId"; got != want {
		t.Errorf("Inside changed the path it was called on to %s", got)
	}
	if got, want := (canon.Path{}).Inside("Tags").String(), "Tags"; got != want {
		t.Errorf("the document's own path inside Tags is %s, want %s", got, want)
	}
	if got := (canon.Path{}).String(); got != "" {
		t.Errorf("the document's own path is written as %q, want no text", got)
	}
	// A name that is not valid UTF-8 is shown with U+FFFD for the byte that is not.
	if got, want := (canon.Path{}).Inside("a\xffb").String(), "\"a\ufffdb\""; got != want {
		t.Errorf("the path inside a member whose name is not valid UTF-8 is %s, want %s", got, want)
	}
}

// TestPathCovers covers the two ways the change rules compare the paths of two
// collector schemas: one path at or above another, and the paths above a path.
func TestPathCovers(t *testing.T) {
	t.Parallel()

	parse := func(text string) canon.Path {
		parsed, err := canon.ParsePath(text)
		if err != nil {
			t.Fatalf("ParsePath gave the error %v", err)
		}
		return parsed
	}
	for _, c := range []struct {
		path, other string
		covers      bool
	}{
		{path: "Extra", other: "Extra", covers: true},
		{path: "Extra", other: "Extra.Level", covers: true},
		{path: "Extra.Level", other: "Extra", covers: false},
		{path: "Rules", other: "Rules[*].Actions", covers: true},
		{path: "Rules[*]", other: "Rules[*].Actions", covers: true},
		{path: "Rules[*].Actions", other: "Rules[*].Action", covers: false},
		{path: "Extra", other: "Extras", covers: false},
		{path: "Rules[*]", other: "Rules.Actions", covers: false},
	} {
		if got := parse(c.path).Covers(parse(c.other)); got != c.covers {
			t.Errorf("%s covers %s: got %t, want %t", c.path, c.other, got, c.covers)
		}
	}

	var above []string
	for prefix := range parse(`Rules[*]."a.b".Level`).Prefixes() {
		above = append(above, prefix.String())
	}
	if want := []string{"Rules", "Rules[*]", `Rules[*]."a.b"`, `Rules[*]."a.b".Level`}; !slices.Equal(above, want) {
		t.Errorf("the prefixes are %q, want %q", above, want)
	}
}
