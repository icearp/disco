package canon_test

import (
	"encoding/json"
	"encoding/json/jsontext"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/canon/canontest"
)

// hashForm returns the hash form of a generated document under the paths made so far.
func hashForm(t *testing.T, g *canontest.Generated, document any) jsontext.Value {
	t.Helper()

	volatile, ordered := g.Paths(t)
	return canontest.HashForm(t, document, volatile, ordered)
}

func orderedInDocument(t *testing.T, g *canontest.Generated) []canon.Path {
	t.Helper()

	_, ordered := g.Paths(t)
	return canontest.InDocument(ordered)
}

// TestGeneratedDiffsApply is the first generated test of the design's section
// "Testing": applying a diff to the old document gives the new one.
func TestGeneratedDiffsApply(t *testing.T) {
	t.Parallel()

	g := canontest.NewGenerated(t)
	changes := 0
	for pair := range 2000 {
		// Both documents are made before either is put in hash form, because making
		// one adds to the paths that the hash form of both is made under.
		g.Forget()
		old := g.Object("", 3)
		changed := g.Changed(old, "", 3)
		before, after := hashForm(t, g, old), hashForm(t, g, changed)

		entries, err := canon.Diff(before, after, orderedInDocument(t, g))
		if err != nil {
			t.Fatalf("pair %d: Diff gave the error %v\nold %s\nnew %s", pair, err, before, after)
		}
		if (len(entries) == 0) != (string(before) == string(after)) {
			t.Fatalf("pair %d: the diff has %d entries\nold %s\nnew %s", pair, len(entries), before, after)
		}
		changes += len(entries)

		_, ordered := g.Paths(t)
		if got := canontest.Rebuilt(t, before, entries, ordered); string(got) != string(after) {
			t.Fatalf("pair %d: the diff applied to the old document gives\n     %s\nwant %s\nold  %s\ndiff\n%s",
				pair, got, after, before, entriesAsJSON(t, entries))
		}
	}
	if changes == 0 {
		t.Error("no generated pair differed, so the test compared nothing")
	}
}

// TestGeneratedReorderIsNoChange is the second generated test of the design's section
// "Testing": the same resource in another order, with new volatile values, has the same
// hash.
func TestGeneratedReorderIsNoChange(t *testing.T) {
	t.Parallel()

	g := canontest.NewGenerated(t)
	moved := 0
	for pair := range 2000 {
		g.Forget()
		old := g.Object("", 3)
		again := g.Reordered(old, "")
		before, after := hashForm(t, g, old), hashForm(t, g, again)
		if canon.ContentHash(before) != canon.ContentHash(after) {
			t.Fatalf("pair %d: the hash changed\nold %s\nnew %s", pair, before, after)
		}
		entries, err := canon.Diff(before, after, orderedInDocument(t, g))
		if err != nil || len(entries) != 0 {
			t.Fatalf("pair %d: Diff gave %d entries and the error %v\nold %s\nnew %s", pair, len(entries), err, before, after)
		}
		if !reflect.DeepEqual(old, again) {
			moved++
		}
	}
	if moved == 0 {
		t.Error("no generated document came back in another order, so the test compared nothing")
	}
}

// TestGeneratedReorderOfAnOrderedList covers "A reorder of a declared list was
// reported": the hash changes, and every entry of the diff names a place in that list.
func TestGeneratedReorderOfAnOrderedList(t *testing.T) {
	t.Parallel()

	g := canontest.NewGenerated(t)
	ordered := paths(t, "seq")
	for pair := range 500 {
		// The elements differ from one another, so that every other order is a change.
		length := 2 + g.Rand.IntN(6)
		elements := g.Rand.Perm(length)
		turned := slices.Clone(elements)
		for slices.Equal(turned, elements) {
			g.Rand.Shuffle(length, func(i, j int) { turned[i], turned[j] = turned[j], turned[i] })
		}
		before, after := sequence(t, elements), sequence(t, turned)

		if canon.ContentHash(before) == canon.ContentHash(after) {
			t.Fatalf("pair %d: a reorder of an ordered list left the hash as it was\nold %s\nnew %s", pair, before, after)
		}
		entries, err := canon.Diff(before, after, ordered)
		if err != nil || len(entries) == 0 {
			t.Fatalf("pair %d: Diff gave %d entries and the error %v\nold %s\nnew %s", pair, len(entries), err, before, after)
		}
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Path, "seq[") || strings.HasPrefix(entry.Path, "seq[*") {
				t.Fatalf("pair %d: an entry is at %s, want a place in seq\nold %s\nnew %s", pair, entry.Path, before, after)
			}
		}
		if got := canontest.Applied(t, before, entries); !reflect.DeepEqual(got["seq"], asAny(turned)) {
			t.Fatalf("pair %d: the diff applied to the old list gives %v, want %v\ndiff\n%s", pair, got["seq"], turned, entriesAsJSON(t, entries))
		}
	}
}

func asAny(numbers []int) []any {
	list := make([]any, 0, len(numbers))
	for _, n := range numbers {
		list = append(list, float64(n))
	}
	return list
}

// sequence returns the hash form of a document that holds one ordered list.
func sequence(t *testing.T, elements []int) jsontext.Value {
	t.Helper()

	return hashFormOf(t, map[string]any{"seq": elements}, paths(t, "seq"))
}

// TestGeneratedDuplicateIsOneEntry covers "Each of 10,000 duplicates added or removed
// was reported as exactly one entry".
func TestGeneratedDuplicateIsOneEntry(t *testing.T) {
	t.Parallel()

	g := canontest.NewGenerated(t)
	for pair := range 2000 {
		g.Forget()
		fewer := g.List("l", 1)
		for len(fewer) == 0 {
			fewer = g.List("l", 1)
		}
		doubled := fewer[g.Rand.IntN(len(fewer))]
		more := slices.Insert(slices.Clone(fewer), g.Rand.IntN(len(fewer)+1), doubled)
		element, err := json.Marshal(doubled)
		if err != nil {
			t.Fatalf("write the generated element: %v", err)
		}

		for name, direction := range map[string][2][]any{"added": {fewer, more}, "removed": {more, fewer}} {
			before := hashForm(t, g, map[string]any{"l": direction[0]})
			after := hashForm(t, g, map[string]any{"l": direction[1]})
			entries, err := canon.Diff(before, after, orderedInDocument(t, g))
			if err != nil || len(entries) != 1 || entries[0].Path != "Properties.l[*]" {
				t.Fatalf("pair %d: a duplicate %s gave the error %v and the diff\n%sold %s\nnew %s",
					pair, name, err, entriesAsJSON(t, entries), before, after)
			}
			if (entries[0].Before != nil) != (name == "removed") || (entries[0].After != nil) != (name == "added") {
				t.Fatalf("pair %d: a duplicate %s gave the entry %s", pair, name, entriesAsJSON(t, entries))
			}
			held := entries[0].After
			if name == "removed" {
				held = entries[0].Before
			}
			var got any
			if err := json.Unmarshal(held, &got); err != nil {
				t.Fatalf("pair %d: read the value %s of an entry: %v", pair, held, err)
			}
			if !reflect.DeepEqual(got, withoutVolatile(doubled)) {
				t.Fatalf("pair %d: a duplicate %s gave the entry %s, want the element %s", pair, name, entriesAsJSON(t, entries), element)
			}
		}
	}
}

// withoutVolatile returns a generated value as its hash form holds it.
func withoutVolatile(value any) any {
	switch value := value.(type) {
	case map[string]any:
		made := map[string]any{}
		for name, inner := range value {
			if name != "vol" {
				made[name] = withoutVolatile(inner)
			}
		}
		return made
	case []any:
		made := make([]any, 0, len(value))
		for _, element := range value {
			made = append(made, withoutVolatile(element))
		}
		return made
	default:
		return value
	}
}

// longestCommon returns the length of a longest common subsequence of two lists, by the
// textbook table.
func longestCommon(a, b []any) int {
	table := make([][]int, len(a)+1)
	for i := range table {
		table[i] = make([]int, len(b)+1)
	}
	for i := range a {
		for j := range b {
			if reflect.DeepEqual(a[i], b[j]) {
				table[i+1][j+1] = table[i][j] + 1
			} else {
				table[i+1][j+1] = max(table[i][j+1], table[i+1][j])
			}
		}
	}
	return table[len(a)][len(b)]
}

// TestGeneratedSequenceDiffIsShortest covers "A list in `Ordered` is compared as a
// sequence, by a longest-common-subsequence edit script": the entries applied to the
// old list give the new one, and they are as few as a longest common subsequence
// allows. The lists hold few values, so that most elements come more than once.
func TestGeneratedSequenceDiffIsShortest(t *testing.T) {
	t.Parallel()

	g := canontest.NewGenerated(t)
	ordered := paths(t, "seq")
	list := func() []any {
		made := []any{}
		for range g.Rand.IntN(12) {
			made = append(made, g.Pick("a", "b", "c"))
		}
		return made
	}
	for pair := range 5000 {
		old, now := list(), list()
		before, after := hashFormOf(t, map[string]any{"seq": old}, ordered), hashFormOf(t, map[string]any{"seq": now}, ordered)

		entries, err := canon.Diff(before, after, ordered)
		if err != nil {
			t.Fatalf("pair %d: Diff gave the error %v\nold %s\nnew %s", pair, err, before, after)
		}
		if got := canontest.Applied(t, before, entries)["seq"]; !reflect.DeepEqual(got, now) {
			t.Fatalf("pair %d: the diff applied to the old list gives %v\nold %s\nnew %s\ndiff\n%s", pair, got, before, after, entriesAsJSON(t, entries))
		}
		if want := len(old) + len(now) - 2*longestCommon(old, now); len(entries) != want {
			t.Fatalf("pair %d: the diff has %d entries, and the shortest has %d\nold %s\nnew %s\ndiff\n%s",
				pair, len(entries), want, before, after, entriesAsJSON(t, entries))
		}
	}
}

// hashFormOf returns the hash form of a document that a test wrote as Go values.
func hashFormOf(t *testing.T, document map[string]any, ordered []canon.Path) jsontext.Value {
	t.Helper()

	written, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("write the generated document: %v", err)
	}
	hashed, err := canon.HashForm(written, nil, ordered)
	if err != nil {
		t.Fatalf("HashForm gave the error %v", err)
	}
	return hashed
}
