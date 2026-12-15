package canon_test

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"reflect"
	"testing"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/canon/canontest"
)

// entriesAsJSON writes entries as the design shows them, one to a line.
func entriesAsJSON(t *testing.T, entries []canon.Entry) string {
	t.Helper()

	text := ""
	for _, entry := range entries {
		line, err := json.Marshal(entry)
		if err != nil {
			t.Fatalf("write the entry at %s as JSON: %v", entry.Path, err)
		}
		text += string(line) + "\n"
	}
	return text
}

// wantDiff compares the diff of two documents with the entries a test expects, one to a
// line and in order.
func wantDiff(t *testing.T, name, before, after string, ordered []string, want string) {
	t.Helper()

	entries, err := canon.Diff(jsontext.Value(before), jsontext.Value(after), paths(t, ordered...))
	if err != nil {
		t.Errorf("%s: Diff gave the error %v", name, err)
		return
	}
	if got := entriesAsJSON(t, entries); got != want {
		t.Errorf("%s: the diff is\n%swant\n%s", name, got, want)
	}
}

// TestDiffOfTheDesignsExample covers the example at the end of "Diffs" in the design's
// section "Canonical form, paths and diffs": an instance changes type, swaps one
// security group, and has one tag changed and one added, while a volatile member
// changed too and the group it kept only moved. The entries are the design's, in its
// order.
func TestDiffOfTheDesignsExample(t *testing.T) {
	t.Parallel()

	edge := func(group string) string {
		return `{"TargetResourceId":"arn:aws:ec2:us-east-1:123456789012:security-group/` + group +
			`","RelationshipType":"References","PropertyPath":"SecurityGroups[*].GroupId"}`
	}
	before := canon.Document{
		ResourceName: "web-1",
		Tags:         map[string]string{"env": "dev"},
		Properties: jsontext.Value(`{"InstanceType":"m5.large","LaunchCount":7,"SecurityGroups":[` +
			`{"GroupId":"sg-0def","GroupName":"web-sg"},{"GroupId":"sg-0aaa","GroupName":"base-sg"}]}`),
		Relationships: jsontext.Value(`[` + edge("sg-0def") + `,` + edge("sg-0aaa") + `]`),
	}
	after := canon.Document{
		ResourceName: "web-1",
		Tags:         map[string]string{"env": "prod", "owner": "platform"},
		Properties: jsontext.Value(`{"InstanceType":"m5.xlarge","LaunchCount":8,"SecurityGroups":[` +
			`{"GroupId":"sg-0aaa","GroupName":"base-sg"},{"GroupId":"sg-0123","GroupName":"db-sg"}]}`),
		Relationships: jsontext.Value(`[` + edge("sg-0aaa") + `,` + edge("sg-0123") + `]`),
	}
	volatile := []canon.Path{paths(t, "LaunchCount")[0].Inside("Properties")}
	hashForm := func(d canon.Document) jsontext.Value {
		stored, err := d.Stored()
		if err != nil {
			t.Fatalf("Stored gave the error %v", err)
		}
		hashed, err := canon.HashForm(stored, volatile, nil)
		if err != nil {
			t.Fatalf("HashForm gave the error %v", err)
		}
		return hashed
	}

	entries, err := canon.Diff(hashForm(before), hashForm(after), nil)
	if err != nil {
		t.Fatalf("Diff gave the error %v", err)
	}
	const want = `{"Path":"Properties.InstanceType","Before":"m5.large","After":"m5.xlarge"}
{"Path":"Properties.SecurityGroups[*]","After":{"GroupId":"sg-0123","GroupName":"db-sg"}}
{"Path":"Properties.SecurityGroups[*]","Before":{"GroupId":"sg-0def","GroupName":"web-sg"}}
{"Path":"Relationships[*]","After":{"PropertyPath":"SecurityGroups[*].GroupId","RelationshipType":"References","TargetResourceId":"arn:aws:ec2:us-east-1:123456789012:security-group/sg-0123"}}
{"Path":"Relationships[*]","Before":{"PropertyPath":"SecurityGroups[*].GroupId","RelationshipType":"References","TargetResourceId":"arn:aws:ec2:us-east-1:123456789012:security-group/sg-0def"}}
{"Path":"Tags.env","Before":"dev","After":"prod"}
{"Path":"Tags.owner","After":"platform"}
`
	if got := entriesAsJSON(t, entries); got != want {
		t.Errorf("the diff is\n%swant\n%s", got, want)
	}
}

// TestDiffOfTheDesignsSecondExample covers the second example under "Diffs": a bucket
// has its two CORS rules swapped. `CORSRules` is declared ordered, so the move shows,
// and the methods inside a rule are sorted because that inner list is not declared.
func TestDiffOfTheDesignsSecondExample(t *testing.T) {
	t.Parallel()

	const app = `{"AllowedOrigins":["https://app.example.com"],"AllowedMethods":["PUT","GET"]}`
	const all = `{"AllowedOrigins":["*"],"AllowedMethods":["GET"]}`
	ordered := []canon.Path{paths(t, "CORSRules")[0].Inside("Properties")}
	hashForm := func(rules string) jsontext.Value {
		stored, err := canon.Document{Properties: jsontext.Value(`{"CORSRules":[` + rules + `]}`)}.Stored()
		if err != nil {
			t.Fatalf("Stored gave the error %v", err)
		}
		hashed, err := canon.HashForm(stored, nil, ordered)
		if err != nil {
			t.Fatalf("HashForm gave the error %v", err)
		}
		return hashed
	}

	entries, err := canon.Diff(hashForm(app+","+all), hashForm(all+","+app), ordered)
	if err != nil {
		t.Fatalf("Diff gave the error %v", err)
	}
	const want = `{"Path":"Properties.CORSRules[0]","Before":{"AllowedMethods":["GET","PUT"],"AllowedOrigins":["https://app.example.com"]}}
{"Path":"Properties.CORSRules[1]","After":{"AllowedMethods":["GET","PUT"],"AllowedOrigins":["https://app.example.com"]}}
`
	if got := entriesAsJSON(t, entries); got != want {
		t.Errorf("the diff is\n%swant\n%s", got, want)
	}
}

// TestDiffOfUnreadCalls covers "`Unread` works the same way: a call that stops or
// starts being readable is an entry at `Unread[*]`", for the first such call and the
// last, where one of the two documents has no member `Unread`.
func TestDiffOfUnreadCalls(t *testing.T) {
	t.Parallel()

	const policy, tagging = `{"ErrorCode":"AccessDenied","Operation":"GetBucketPolicy"}`, `{"ErrorCode":"AccessDenied","Operation":"GetBucketTagging"}`
	hashForm := func(unread string) jsontext.Value {
		stored, err := canon.Document{Unread: jsontext.Value(unread)}.Stored()
		if err != nil {
			t.Fatalf("Stored gave the error %v", err)
		}
		hashed, err := canon.HashForm(stored, nil, nil)
		if err != nil {
			t.Fatalf("HashForm gave the error %v", err)
		}
		return hashed
	}
	for _, unread := range []struct{ name, before, after, want string }{
		{name: "the first call that is not readable", before: `[]`, after: `[` + policy + `]`, want: `{"Path":"Unread[*]","After":` + policy + "}\n"},
		{name: "the last call that is readable again", before: `[` + policy + `]`, after: ``, want: `{"Path":"Unread[*]","Before":` + policy + "}\n"},
		{name: "one more call", before: `[` + policy + `]`, after: `[` + tagging + `,` + policy + `]`, want: `{"Path":"Unread[*]","After":` + tagging + "}\n"},
		{name: "every call readable in both", before: ``, after: `[]`, want: ``},
	} {
		entries, err := canon.Diff(hashForm(unread.before), hashForm(unread.after), nil)
		if err != nil {
			t.Fatalf("%s: Diff gave the error %v", unread.name, err)
		}
		if got := entriesAsJSON(t, entries); got != unread.want {
			t.Errorf("%s: the diff is\n%swant\n%s", unread.name, got, unread.want)
		}
	}
}

// TestDiff covers the rules under "Diffs" one at a time.
func TestDiff(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		before  string
		after   string
		ordered []string
		want    string
	}{
		{name: "the same document", before: `{"a":[1,{"b":null}]}`, after: `{"a":[1,{"b":null}]}`},
		{
			name:   "objects are compared member by member, to any depth",
			before: `{"a":{"b":{"c":1,"d":2,"e":3}},"z":1}`, after: `{"a":{"b":{"c":1,"d":9,"f":4}},"z":1}`,
			want: `{"Path":"a.b.d","Before":2,"After":9}
{"Path":"a.b.e","Before":3}
{"Path":"a.b.f","After":4}
`,
		},
		{
			name:   "a name that holds a quote is written with its escape, once",
			before: `{"a\"b":1}`, after: `{"a\"b":2}`,
			want: `{"Path":"\"a\\\"b\"","Before":1,"After":2}` + "\n",
		},
		{
			name:   "a member that is null differs from one that is absent",
			before: `{"a":null,"c":1}`, after: `{"b":null,"c":null}`,
			want: `{"Path":"a","Before":null}
{"Path":"b","After":null}
{"Path":"c","Before":1,"After":null}
`,
		},
		{
			name:   "a value of another kind is one entry with both values",
			before: `{"a":{"b":1},"l":[1],"s":"1"}`, after: `{"a":[{"b":1}],"l":{"0":1},"s":1}`,
			want: `{"Path":"a","Before":{"b":1},"After":[{"b":1}]}
{"Path":"l","Before":[1],"After":{"0":1}}
{"Path":"s","Before":"1","After":1}
`,
		},
		{
			name:   "an object that is added or removed is one entry, whole",
			before: `{"old":{"a":1,"b":[1]}}`, after: `{"new":{"c":{"d":2}}}`,
			want: `{"Path":"new","After":{"c":{"d":2}}}
{"Path":"old","Before":{"a":1,"b":[1]}}
`,
		},
		{
			name:   "a list is compared as a bag, duplicates counted",
			before: `{"l":["a","a","b","c"]}`, after: `{"l":["a","b","b","d"]}`,
			want: `{"Path":"l[*]","Before":"a"}
{"Path":"l[*]","After":"b"}
{"Path":"l[*]","Before":"c"}
{"Path":"l[*]","After":"d"}
`,
		},
		{
			name:   "the differ never looks inside a list element",
			before: `{"l":[{"Id":"a","Size":1},{"Id":"b","Size":2}]}`, after: `{"l":[{"Id":"a","Size":1},{"Id":"b","Size":3}]}`,
			want: `{"Path":"l[*]","Before":{"Id":"b","Size":2}}
{"Path":"l[*]","After":{"Id":"b","Size":3}}
`,
		},
		{
			name:   "a list that empties, and one that fills",
			before: `{"a":["x"],"b":[]}`, after: `{"a":[],"b":["y","y"]}`,
			want: `{"Path":"a[*]","Before":"x"}
{"Path":"b[*]","After":"y"}
{"Path":"b[*]","After":"y"}
`,
		},
		{
			name:    "an ordered list: a removed element is counted in the old list",
			before:  `{"Command":["sh","-x","-c","app"]}`,
			after:   `{"Command":["sh","-c","app"]}`,
			ordered: []string{"Command"},
			want: `{"Path":"Command[1]","Before":"-x"}
`,
		},
		{
			name:    "an ordered list: an added element is counted in the new list",
			before:  `{"Command":["sh","-c","app"]}`,
			after:   `{"Command":["env","sh","-c","app","--port"]}`,
			ordered: []string{"Command"},
			want: `{"Path":"Command[0]","After":"env"}
{"Path":"Command[4]","After":"--port"}
`,
		},
		{
			name:    "an ordered list: an element that moved gives both",
			before:  `{"CORSRules":[{"Id":"a"},{"Id":"b"},{"Id":"c"}]}`,
			after:   `{"CORSRules":[{"Id":"b"},{"Id":"c"},{"Id":"a"}]}`,
			ordered: []string{"CORSRules"},
			want: `{"Path":"CORSRules[0]","Before":{"Id":"a"}}
{"Path":"CORSRules[2]","After":{"Id":"a"}}
`,
		},
		{
			name:    "an ordered list deep in objects, beside a bag",
			before:  `{"a":{"Bag":[1,2],"Seq":[1,2]}}`,
			after:   `{"a":{"Bag":[1,3],"Seq":[2,1]}}`,
			ordered: []string{"a.Seq"},
			want: `{"Path":"a.Bag[*]","Before":2}
{"Path":"a.Bag[*]","After":3}
{"Path":"a.Seq[0]","Before":1}
{"Path":"a.Seq[1]","After":1}
`,
		},
		{
			name:   "a member name that needs quotes",
			before: `{"Tags":{"":"e","1st":"x","aws:cloudformation:stack-name":"a"}}`, after: `{"Tags":{"aws:cloudformation:stack-name":"b"}}`,
			want: `{"Path":"Tags.\"\"","Before":"e"}
{"Path":"Tags.\"1st\"","Before":"x"}
{"Path":"Tags.\"aws:cloudformation:stack-name\"","Before":"a","After":"b"}
`,
		},
		{
			name:   "members in the order of the stored form, by UTF-16 code units",
			before: "{\"\U0001f600\":1,\"\ue000\":1}", after: "{\"\U0001f600\":2,\"\ue000\":2}",
			want: "{\"Path\":\"\\\"\U0001f600\\\"\",\"Before\":1,\"After\":2}\n{\"Path\":\"\\\"\ue000\\\"\",\"Before\":1,\"After\":2}\n",
		},
		{
			name:   "a member only in the new document, between two that changed",
			before: "{\"\U0001f600\":1,\"\ue000\":1}", after: "{\"\ud7ff\":3,\"\U0001f600\":2,\"\ue000\":2}",
			want: "{\"Path\":\"\\\"\ud7ff\\\"\",\"After\":3}\n{\"Path\":\"\\\"\U0001f600\\\"\",\"Before\":1,\"After\":2}\n" +
				"{\"Path\":\"\\\"\ue000\\\"\",\"Before\":1,\"After\":2}\n",
		},
		{
			name:   "a member that only one document has is found by the order of UTF-16 code units",
			before: "{\"\U0001f600\":1,\"\ue000\":1}", after: "{\"\ue000\":1}",
			want: "{\"Path\":\"\\\"\U0001f600\\\"\",\"Before\":1}\n",
		},
		{
			name:   "two documents with one member each, in the order of UTF-16 code units",
			before: "{\"\ue000\":1}", after: "{\"\U0001f600\":2}",
			want: "{\"Path\":\"\\\"\U0001f600\\\"\",\"After\":2}\n" +
				"{\"Path\":\"\\\"\ue000\\\"\",\"Before\":1}\n",
		},
		{
			name:   "numbers are compared as they are written",
			before: `{"m":1,"n":18446744073709551615}`, after: `{"m":1,"n":18446744073709551616}`,
			want: `{"Path":"n","Before":18446744073709551615,"After":18446744073709551616}
`,
		},
	}
	for _, c := range cases {
		wantDiff(t, c.name, c.before, c.after, c.ordered, c.want)
	}
}

// TestDiffRefuses covers what Diff cannot compare: text that is not one JSON value, and
// a document that is not an object, which has no member to name in a path.
func TestDiffRefuses(t *testing.T) {
	t.Parallel()

	indexed := paths(t, "CORSRules[1]")
	if entries, err := canon.Diff(jsontext.Value(`{"CORSRules":[1,2]}`), jsontext.Value(`{"CORSRules":[1,2]}`), indexed); !errors.Is(err, canon.ErrBadPath) {
		t.Errorf("with an ordered path that has an index Diff gave %v and %d entries, want ErrBadPath", err, len(entries))
	}

	// Text that is not one JSON value is refused with the library's own error.
	for name, pair := range map[string][2]string{
		"an old document that is cut short":             {`{"a":`, `{}`},
		"a new document that is cut short":              {`{}`, `{"a":`},
		"a member name twice":                           {`{"a":1,"a":2}`, `{"a":3}`},
		"an old document with text after it":            {`{"a":1} x`, `{"a":1}`},
		"a new document with text after it":             {`{"a":1}`, `{"a":1} x`},
		"a new document that is cut short after a list": {`{"l":[1]}`, `{"l":[1]`},
	} {
		var librarys *jsontext.SyntacticError
		if entries, err := canon.Diff(jsontext.Value(pair[0]), jsontext.Value(pair[1]), nil); !errors.As(err, &librarys) {
			t.Errorf("Diff of %s gave %v and %d entries, want the library's error", name, err, len(entries))
		}
	}
	if entries, err := canon.Diff(jsontext.Value(`{"a":1}`), jsontext.Value(`{"a":1} {"a":2}`), nil); err == nil {
		t.Errorf("Diff of a new document that is two values gave no error, and %d entries", len(entries))
	}

	// A document that is not in hash form is refused: its diff would report an order
	// that is no content as a change.
	ordered := paths(t, "seq")
	for name, pair := range map[string][2]string{
		"an old list that is not sorted":         {`{"l":["b","a"]}`, `{"l":["a","b"]}`},
		"a new list that is not sorted":          {`{"l":["a","b"]}`, `{"l":["b","a"]}`},
		"a list that is not sorted, in a member": {`{"o":{"l":[2,1]}}`, `{"o":{"l":[2,1]}}`},
		"old members that are not in order":      {`{"b":1,"a":1}`, `{"a":1,"b":1}`},
		"new members that are not in order":      {`{"a":1,"b":1}`, `{"b":1,"a":1}`},
		"deep members that are not in order":     {`{"o":{"b":1,"a":1}}`, `{"o":{"a":1,"b":1}}`},
		"an old document that is a list":         {`[1]`, `{}`},
		"a new document that is text":            {`{}`, `"a"`},
		"a list in an element, not sorted":       {`{"l":[[2,1]]}`, `{"l":[[1,2]]}`},
		"members of an element, not in order":    {`{"l":[{"a":1,"b":1}]}`, `{"l":[{"b":1,"a":1}]}`},
		"a list in an ordered list's element":    {`{"seq":[{"l":[2,1]}]}`, `{"seq":[{"l":[1,2]}]}`},
		"a list in a member that only one has":   {`{"a":1}`, `{"a":1,"new":{"l":[2,1]}}`},
		"a list beside one that an ordered path": {`{"l":[{"seq":[2,1],"other":[2,1]}]}`, `{}`},
	} {
		if entries, err := canon.Diff(jsontext.Value(pair[0]), jsontext.Value(pair[1]), ordered); !errors.Is(err, canon.ErrNotHashForm) {
			t.Errorf("Diff of %s gave %v and %d entries, want ErrNotHashForm", name, err, len(entries))
		}
	}
	// A list that an ordered path names is in the provider's order, and is not refused,
	// wherever the path leads.
	ordered = paths(t, "seq", "l[*].seq", "Matrix[*]")
	for _, document := range []string{`{"seq":["b","a"]}`, `{"l":[{"seq":[2,1]}]}`, `{"Matrix":[[2,1],[3,0]]}`} {
		if _, err := canon.Diff(jsontext.Value(document), jsontext.Value(document), ordered); err != nil {
			t.Errorf("Diff of %s, whose unsorted lists the ordered paths name, gave the error %v", document, err)
		}
	}
}

// numbered returns the elements first to first+count-1.
func numbered(first, count int) []any {
	elements := make([]any, 0, count)
	for i := range count {
		elements = append(elements, float64(first+i))
	}
	return elements
}

// TestDiffOfSequencesFarApart covers the limit on the edit script of an ordered list,
// which is 1,000 edits. Each pair of lists shares three elements at its start, one in
// its middle and three at its end, and nothing else.
func TestDiffOfSequencesFarApart(t *testing.T) {
	t.Parallel()

	ordered := paths(t, "seq")
	ends := func(middle ...[]any) []any {
		list := []any{"p", "p", "p"}
		for _, part := range middle {
			list = append(list, part...)
		}
		return append(list, "s", "s", "s")
	}
	for _, far := range []struct {
		name string
		// half is how many elements each list has on each side of the shared middle,
		// and more is how many more the old list has before it.
		half, more int
		// entries is how many entries the diff has, and firstAdded is where its first
		// added element is among them.
		entries, firstAdded int
	}{
		{name: "at the limit the middle element is kept", half: 250, entries: 1000, firstAdded: 250},
		{name: "one edit past the limit, every element between the shared ends is an entry", half: 250, more: 1, entries: 1003, firstAdded: 502},
	} {
		old := ends(numbered(0, far.half+far.more), []any{"x"}, numbered(1000, far.half))
		now := ends(numbered(2000, far.half), []any{"x"}, numbered(3000, far.half))
		before, after := hashFormOf(t, map[string]any{"seq": old}, ordered), hashFormOf(t, map[string]any{"seq": now}, ordered)

		entries, err := canon.Diff(before, after, ordered)
		if err != nil {
			t.Fatalf("%s: Diff gave the error %v", far.name, err)
		}
		if len(entries) != far.entries {
			t.Fatalf("%s: the diff has %d entries, want %d", far.name, len(entries), far.entries)
		}
		if got := canontest.Applied(t, before, entries)["seq"]; !reflect.DeepEqual(got, now) {
			t.Errorf("%s: the diff applied to the old list does not give the new one", far.name)
		}
		first, added := entries[0], entries[far.firstAdded]
		if first.Path != "seq[3]" || string(first.Before) != "0" || added.Path != "seq[3]" || string(added.After) != "2000" {
			t.Errorf("%s: the first removed entry is %s %s and the first added entry is %s %s, want seq[3] 0 and seq[3] 2000",
				far.name, first.Path, first.Before, added.Path, added.After)
		}
	}
}

// TestDiffEntriesKeepTheirValues covers the bytes of an entry's values: they are the
// entry's own, so that a caller may use the two documents' memory again.
func TestDiffEntriesKeepTheirValues(t *testing.T) {
	t.Parallel()

	before, after := jsontext.Value(`{"a":"old","l":["gone"]}`), jsontext.Value(`{"a":"new","l":["here"]}`)
	entries, err := canon.Diff(before, after, nil)
	if err != nil {
		t.Fatalf("Diff gave the error %v", err)
	}
	want := entriesAsJSON(t, entries)
	for i := range before {
		before[i] = 'x'
	}
	for i := range after {
		after[i] = 'x'
	}
	if got := entriesAsJSON(t, entries); got != want || len(entries) != 3 {
		t.Errorf("after the documents' bytes were written over, the %d entries are\n%swant 3 entries\n%s", len(entries), got, want)
	}
}
