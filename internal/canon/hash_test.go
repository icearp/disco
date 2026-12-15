package canon_test

import (
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"testing"

	"github.com/icearp/disco/internal/canon"
)

// paths parses paths that a test wrote.
func paths(t *testing.T, texts ...string) []canon.Path {
	t.Helper()

	parsed := make([]canon.Path, 0, len(texts))
	for _, text := range texts {
		p, err := canon.ParsePath(text)
		if err != nil {
			t.Fatalf("ParsePath(%s) gave the error %v", text, err)
		}
		parsed = append(parsed, p)
	}
	return parsed
}

// TestHashForm covers "Hash form" in the design's section "Canonical form, paths and
// diffs": the stored form with the volatile paths removed, and then every list that is
// not declared ordered sorted by the bytes of its elements, innermost lists first and
// duplicates kept.
func TestHashForm(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		stored   string
		volatile []string
		ordered  []string
		want     string
	}{
		{
			name:   "a list is sorted by the bytes of its elements",
			stored: `{"l":[3,10,2,"b","a",{"k":2},{"k":1},null,true]}`,
			want:   `{"l":["a","b",10,2,3,null,true,{"k":1},{"k":2}]}`,
		},
		{
			name:   "duplicates are kept",
			stored: `{"l":["b","a","b","a","a"]}`,
			want:   `{"l":["a","a","a","b","b"]}`,
		},
		{
			name:   "innermost lists first",
			stored: `{"l":[[3,2],[1,9],[2,3,1]]}`,
			want:   `{"l":[[1,2,3],[1,9],[2,3]]}`,
		},
		{
			name:   "a list inside a list element is sorted before the element is compared",
			stored: `{"l":[{"g":[2,1]},{"g":[1,3]},{"g":[0,9]}]}`,
			want:   `{"l":[{"g":[0,9]},{"g":[1,2]},{"g":[1,3]}]}`,
		},
		{
			name:    "a list declared ordered keeps its order",
			stored:  `{"Command":["sh","-c","app"],"Other":["b","a"]}`,
			ordered: []string{"Command"},
			want:    `{"Command":["sh","-c","app"],"Other":["a","b"]}`,
		},
		{
			name:    "an ordered list inside the elements of a sorted one",
			stored:  `{"Rules":[{"Actions":["z","a"],"Id":"b"},{"Actions":["y","b"],"Id":"a"}]}`,
			ordered: []string{"Rules[*].Actions"},
			want:    `{"Rules":[{"Actions":["y","b"],"Id":"a"},{"Actions":["z","a"],"Id":"b"}]}`,
		},
		{
			name:    "a sorted list inside the elements of an ordered one",
			stored:  `{"Rules":[{"Actions":["z","a"],"Id":"b"},{"Actions":["y","b"],"Id":"a"}]}`,
			ordered: []string{"Rules"},
			want:    `{"Rules":[{"Actions":["a","z"],"Id":"b"},{"Actions":["b","y"],"Id":"a"}]}`,
		},
		{
			name:    "the lists of a list, declared ordered",
			stored:  `{"Matrix":[[2,1],[1,0]]}`,
			ordered: []string{"Matrix[*]"},
			want:    `{"Matrix":[[1,0],[2,1]]}`,
		},
		{
			name:     "a volatile member is removed",
			stored:   `{"InstanceType":"m5.large","State":{"Code":16,"LastSeen":"2026-12-01T00:00:00Z"}}`,
			volatile: []string{"State.LastSeen"},
			want:     `{"InstanceType":"m5.large","State":{"Code":16}}`,
		},
		{
			name:     "a volatile object is removed whole",
			stored:   `{"InstanceType":"m5.large","State":{"Code":16}}`,
			volatile: []string{"State"},
			want:     `{"InstanceType":"m5.large"}`,
		},
		{
			name:     "a volatile member of every element",
			stored:   `{"Attachments":[{"Id":"b","Status":"attaching"},{"Id":"a","Status":"attached"},{"Id":"c"}]}`,
			volatile: []string{"Attachments[*].Status"},
			want:     `{"Attachments":[{"Id":"a"},{"Id":"b"},{"Id":"c"}]}`,
		},
		{
			name:     "volatile elements leave an empty list",
			stored:   `{"Events":[{"At":"1"},{"At":"2"}],"Id":"a"}`,
			volatile: []string{"Events[*]"},
			want:     `{"Events":[],"Id":"a"}`,
		},
		{
			name:     "the sort sees no volatile member",
			stored:   `{"l":[{"Counter":1,"Id":"b"},{"Counter":2,"Id":"a"}]}`,
			volatile: []string{"l[*].Counter"},
			want:     `{"l":[{"Id":"a"},{"Id":"b"}]}`,
		},
		{
			name:     "a path that names nothing in this document",
			stored:   `{"a":{"b":1},"l":[1],"s":"text"}`,
			volatile: []string{"missing", "a.missing", "a.b.deeper", "a[*]", "l.member", "s.member", "s[*]"},
			ordered:  []string{"missing", "a", "s"},
			want:     `{"a":{"b":1},"l":[1],"s":"text"}`,
		},
		{
			name:     "a member name that needs quotes",
			stored:   `{"Tags":{"aws:name":"a","env":"b"}}`,
			volatile: []string{`Tags."aws:name"`},
			want:     `{"Tags":{"env":"b"}}`,
		},
		{
			name:   "scalars and numbers keep their bytes",
			stored: `{"e":1e+21,"f":1.5,"n":18446744073709551615,"s":"\u0000\"","t":true,"z":null}`,
			want:   `{"e":1e+21,"f":1.5,"n":18446744073709551615,"s":"\u0000\"","t":true,"z":null}`,
		},
	}
	for _, c := range cases {
		got, err := canon.HashForm(jsontext.Value(c.stored), paths(t, c.volatile...), paths(t, c.ordered...))
		if err != nil {
			t.Errorf("%s: HashForm gave the error %v", c.name, err)
			continue
		}
		if string(got) != c.want {
			t.Errorf("%s: the hash form is\n     %s\nwant %s", c.name, got, c.want)
		}
	}
}

// TestHashFormOfADocument covers the document's own lists: "`Relationships` is never
// ordered", and neither is `Unread`. A collector's paths start inside Properties, so a
// path does not reach a member of the same name beside it.
func TestHashFormOfADocument(t *testing.T) {
	t.Parallel()

	const stored = `{"AvailabilityZone":"us-east-1a","Properties":{"Command":["b","a"],"Tags":["b","a"]},` +
		`"Relationships":[{"TargetResourceId":"b"},{"TargetResourceId":"a"}],"ResourceName":"web",` +
		`"Tags":{"env":"prod"},"Unread":[{"Operation":"b"},{"Operation":"a"}]}`
	const want = `{"AvailabilityZone":"us-east-1a","Properties":{"Command":["b","a"]},` +
		`"Relationships":[{"TargetResourceId":"a"},{"TargetResourceId":"b"}],"ResourceName":"web",` +
		`"Tags":{"env":"prod"},"Unread":[{"Operation":"a"},{"Operation":"b"}]}`

	inProperties := func(texts ...string) []canon.Path {
		rooted := make([]canon.Path, 0, len(texts))
		for _, p := range paths(t, texts...) {
			rooted = append(rooted, p.Inside("Properties"))
		}
		return rooted
	}
	got, err := canon.HashForm(jsontext.Value(stored), inProperties("Tags"), inProperties("Command", "Relationships", "Unread"))
	if err != nil {
		t.Fatalf("HashForm gave the error %v", err)
	}
	if string(got) != want {
		t.Errorf("the hash form is\n     %s\nwant %s", got, want)
	}
}

// TestHashFormRefuses covers what HashForm cannot work on: a path with an index, which
// "appears only in a diff entry", and text that is not one JSON value.
func TestHashFormRefuses(t *testing.T) {
	t.Parallel()

	indexed := paths(t, "CORSRules[1]")
	if got, err := canon.HashForm(jsontext.Value(`{"CORSRules":[1,2]}`), indexed, nil); !errors.Is(err, canon.ErrBadPath) {
		t.Errorf("with a volatile path that has an index HashForm gave %v and %s, want ErrBadPath", err, got)
	}
	if got, err := canon.HashForm(jsontext.Value(`{"CORSRules":[1,2]}`), nil, indexed); !errors.Is(err, canon.ErrBadPath) {
		t.Errorf("with an ordered path that has an index HashForm gave %v and %s, want ErrBadPath", err, got)
	}
	for _, text := range []string{``, `{"a":`, `{"a":1} {"b":2}`, `{"a":1,"a":2}`} {
		if got, err := canon.HashForm(jsontext.Value(text), nil, nil); err == nil {
			t.Errorf("HashForm of %q gave no error, and the form %s", text, got)
		}
	}
	var librarys *jsontext.SyntacticError
	if got, err := canon.HashForm(jsontext.Value(`{"a":1} x`), nil, nil); !errors.As(err, &librarys) {
		t.Errorf("HashForm of a document with text after it gave %v and the form %s, want the library's error", err, got)
	}
}

// TestContentHash covers "what `ContentHash` covers, as SHA-256 over its bytes". The
// expected value is the SHA-256 of the two bytes of an empty object, from sha256sum.
func TestContentHash(t *testing.T) {
	t.Parallel()

	const want = "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a"
	hash := canon.ContentHash(jsontext.Value(`{}`))
	if got := hex.EncodeToString(hash[:]); got != want {
		t.Errorf("the content hash of {} is %s, want %s", got, want)
	}
}
