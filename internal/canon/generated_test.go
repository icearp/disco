package canon_test

import (
	"encoding/json"
	"encoding/json/jsontext"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/canon"
)

// generated makes documents for the generated tests of the design's section "Testing",
// under "Canonical form". A member named "vol" is volatile wherever it is, and a member
// named "seq" is a list declared ordered. Every other list is a bag.
type generated struct {
	rng *rand.Rand

	// volatile and ordered collect the paths of the members made so far.
	volatile map[string]bool
	ordered  map[string]bool
}

// newGenerated returns a generator, and logs its seed so that a failure can be run
// again.
func newGenerated(t *testing.T) *generated {
	t.Helper()

	seed := rand.Uint64() //nolint:gosec // test data, which needs no secrecy
	t.Logf("the seed of the generated documents is %d", seed)
	return &generated{
		rng:      rand.New(rand.NewPCG(seed, 0)), //nolint:gosec // test data, made again from the logged seed
		volatile: map[string]bool{},
		ordered:  map[string]bool{},
	}
}

func (g *generated) pick(from ...string) string { return from[g.rng.IntN(len(from))] }

// forget drops the paths made so far, before the documents of another pair are made.
func (g *generated) forget() {
	g.volatile, g.ordered = map[string]bool{}, map[string]bool{}
}

// scalar returns one of a few values, so that lists hold duplicates.
func (g *generated) scalar() any {
	switch g.rng.IntN(5) {
	case 0:
		return nil
	case 1:
		return g.rng.IntN(2) == 0
	case 2:
		return float64(g.rng.IntN(4))
	default:
		return g.pick("a", "b", "c", "d")
	}
}

func (g *generated) object(path string, depth int) map[string]any {
	made := map[string]any{}
	for range g.rng.IntN(5) {
		name := g.pick("id", "name", "size", "state", "rules", "items", "seq")
		made[name] = g.member(path, name, depth)
	}
	if g.rng.IntN(3) == 0 {
		made["vol"] = g.member(path, "vol", depth)
	}
	return made
}

// member returns a value for the member of a name in the object at a path.
func (g *generated) member(path, name string, depth int) any {
	at := name
	if path != "" {
		at = path + "." + name
	}
	switch {
	case name == "vol":
		g.volatile[at] = true
		return float64(g.rng.IntN(1000))
	case name == "seq":
		g.ordered[at] = true
		return g.list(at, depth)
	case depth > 0 && g.rng.IntN(3) == 0:
		return g.list(at, depth)
	case depth > 0 && g.rng.IntN(3) == 0:
		return g.object(at, depth-1)
	default:
		return g.scalar()
	}
}

func (g *generated) list(path string, depth int) []any {
	made := []any{}
	for range g.rng.IntN(5) {
		made = append(made, g.element(path, depth))
	}
	return made
}

func (g *generated) element(path string, depth int) any {
	if depth > 0 && g.rng.IntN(3) == 0 {
		return g.object(path+"[*]", depth-1)
	}
	return g.scalar()
}

// changed returns a copy of an object with some members removed, replaced or added,
// and the same done to what it holds.
func (g *generated) changed(object map[string]any, path string, depth int) map[string]any {
	made := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(object)) {
		switch value := object[name]; g.rng.IntN(8) {
		case 0:
		case 1:
			made[name] = g.member(path, name, depth)
		default:
			made[name] = g.changedValue(value, path, name, depth)
		}
	}
	if g.rng.IntN(3) == 0 {
		name := g.pick("id", "name", "size", "state", "rules", "items", "seq", "vol")
		made[name] = g.member(path, name, depth)
	}
	return made
}

func (g *generated) changedValue(value any, path, name string, depth int) any {
	at := name
	if path != "" {
		at = path + "." + name
	}
	switch value := value.(type) {
	case map[string]any:
		return g.changed(value, at, depth-1)
	case []any:
		return g.changedList(value, at, depth)
	default:
		return value
	}
}

// changedList returns a copy of a list in another order, with some elements removed,
// doubled or added.
func (g *generated) changedList(list []any, path string, depth int) []any {
	made := []any{}
	for _, element := range list {
		switch g.rng.IntN(8) {
		case 0:
		case 1:
			made = append(made, element, element)
		default:
			made = append(made, element)
		}
	}
	if g.rng.IntN(3) == 0 {
		made = append(made, g.element(path, depth))
	}
	g.rng.Shuffle(len(made), func(i, j int) { made[i], made[j] = made[j], made[i] })
	return made
}

// reordered returns the same resource as a provider might return it on another day:
// every bag in another order, and every volatile member with a new value.
func (g *generated) reordered(value any, name string) any {
	switch value := value.(type) {
	case map[string]any:
		// The members are taken in the order of their names, so that a seed gives the
		// same documents on every run.
		made := map[string]any{}
		for _, member := range slices.Sorted(maps.Keys(value)) {
			made[member] = g.reordered(value[member], member)
		}
		return made
	case []any:
		made := make([]any, 0, len(value))
		for _, element := range value {
			made = append(made, g.reordered(element, ""))
		}
		if name != "seq" {
			g.rng.Shuffle(len(made), func(i, j int) { made[i], made[j] = made[j], made[i] })
		}
		return made
	default:
		if name == "vol" {
			return float64(g.rng.IntN(1000) + 1000)
		}
		return value
	}
}

func (g *generated) paths(t *testing.T, of map[string]bool) []canon.Path {
	t.Helper()

	return paths(t, slices.Sorted(maps.Keys(of))...)
}

// hashForm returns the hash form of a generated document under the paths made so far.
func (g *generated) hashForm(t *testing.T, document any) jsontext.Value {
	t.Helper()

	written, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("write the generated document: %v", err)
	}
	stored, err := canon.Document{Properties: written}.Stored()
	if err != nil {
		t.Fatalf("Stored gave the error %v for the generated document %s", err, written)
	}
	volatile, ordered := g.paths(t, g.volatile), g.paths(t, g.ordered)
	for i := range volatile {
		volatile[i] = volatile[i].Inside("Properties")
	}
	for i := range ordered {
		ordered[i] = ordered[i].Inside("Properties")
	}
	hashed, err := canon.HashForm(stored, volatile, ordered)
	if err != nil {
		t.Fatalf("HashForm gave the error %v for the generated document %s", err, stored)
	}
	return hashed
}

func (g *generated) orderedInDocument(t *testing.T) []canon.Path {
	t.Helper()

	ordered := g.paths(t, g.ordered)
	for i := range ordered {
		ordered[i] = ordered[i].Inside("Properties")
	}
	return ordered
}

// applied returns a document in hash form after the entries of a diff are applied to
// it. It reads the paths of generated documents only, whose member names need no
// quotes.
func applied(t *testing.T, before jsontext.Value, entries []canon.Entry) map[string]any {
	t.Helper()

	var document map[string]any
	if err := json.Unmarshal(before, &document); err != nil {
		t.Fatalf("read the document %s: %v", before, err)
	}
	removed, added := map[string][]int{}, map[string]map[int]any{}
	for _, entry := range entries {
		var was, is any
		if entry.Before != nil {
			mustUnmarshal(t, entry.Before, &was)
		}
		if entry.After != nil {
			mustUnmarshal(t, entry.After, &is)
		}
		switch list, index, isList := strings.Cut(entry.Path, "["); {
		case !isList:
			holder, name := holderOf(t, document, entry.Path)
			if entry.After == nil {
				delete(holder, name)
			} else {
				holder[name] = is
			}
		case index == "*]":
			applyToBag(t, document, list, entry, was, is)
		default:
			n, err := strconv.Atoi(strings.TrimSuffix(index, "]"))
			if err != nil {
				t.Fatalf("the path %s has an index that is no number", entry.Path)
			}
			if entry.Before != nil {
				removed[list] = append(removed[list], n)
			}
			if entry.After != nil {
				if added[list] == nil {
					added[list] = map[int]any{}
				}
				added[list][n] = is
			}
		}
	}
	applyToSequences(t, document, removed, added)
	return document
}

func mustUnmarshal(t *testing.T, value jsontext.Value, into *any) {
	t.Helper()

	if err := json.Unmarshal(value, into); err != nil {
		t.Fatalf("read the value %s of an entry: %v", value, err)
	}
}

// holderOf returns the object that holds the member a path names, and that member's
// name.
func holderOf(t *testing.T, document map[string]any, path string) (holder map[string]any, name string) {
	t.Helper()

	names := strings.Split(path, ".")
	holder = document
	for _, name := range names[:len(names)-1] {
		inner, isObject := holder[name].(map[string]any)
		if !isObject {
			t.Fatalf("the path %s leads through %s, which is no object", path, name)
		}
		holder = inner
	}
	return holder, names[len(names)-1]
}

func applyToBag(t *testing.T, document map[string]any, list string, entry canon.Entry, was, is any) {
	t.Helper()

	holder, name := holderOf(t, document, list)
	bag, isList := holder[name].([]any)
	if !isList {
		t.Fatalf("the path %s names no list", entry.Path)
	}
	if entry.Before != nil {
		at := slices.IndexFunc(bag, func(element any) bool { return reflect.DeepEqual(element, was) })
		if at < 0 {
			t.Fatalf("the entry at %s removes %s, which the list does not hold", entry.Path, entry.Before)
		}
		bag = slices.Delete(bag, at, at+1)
	}
	if entry.After != nil {
		bag = append(bag, is)
	}
	holder[name] = bag
}

// applyToSequences removes the elements that entries name by their place in the old
// list, and then adds those that entries name by their place in the new one.
func applyToSequences(t *testing.T, document map[string]any, removed map[string][]int, added map[string]map[int]any) {
	t.Helper()

	lists := map[string]bool{}
	for list := range removed {
		lists[list] = true
	}
	for list := range added {
		lists[list] = true
	}
	for list := range lists {
		holder, name := holderOf(t, document, list)
		old, isList := holder[name].([]any)
		if !isList {
			t.Fatalf("the path %s names no list", list)
		}
		made := []any{}
		for at, element := range old {
			if !slices.Contains(removed[list], at) {
				made = append(made, element)
			}
		}
		for _, at := range slices.Sorted(maps.Keys(added[list])) {
			if at > len(made) {
				t.Fatalf("an entry adds an element at %s[%d], beyond the list's end", list, at)
			}
			made = slices.Insert(made, at, added[list][at])
		}
		holder[name] = made
	}
}

// TestGeneratedDiffsApply is the first generated test of the design's section
// "Testing": applying a diff to the old document gives the new one.
func TestGeneratedDiffsApply(t *testing.T) {
	t.Parallel()

	g := newGenerated(t)
	changes := 0
	for pair := range 2000 {
		// Both documents are made before either is put in hash form, because making
		// one adds to the paths that the hash form of both is made under.
		g.forget()
		old := g.object("", 3)
		changed := g.changed(old, "", 3)
		before, after := g.hashForm(t, old), g.hashForm(t, changed)

		entries, err := canon.Diff(before, after, g.orderedInDocument(t))
		if err != nil {
			t.Fatalf("pair %d: Diff gave the error %v\nold %s\nnew %s", pair, err, before, after)
		}
		if (len(entries) == 0) != (string(before) == string(after)) {
			t.Fatalf("pair %d: the diff has %d entries\nold %s\nnew %s", pair, len(entries), before, after)
		}
		changes += len(entries)

		rebuilt, err := json.Marshal(applied(t, before, entries)["Properties"])
		if err != nil {
			t.Fatalf("pair %d: write the document the diff gave: %v", pair, err)
		}
		// The bags of the rebuilt document are in no order yet, so it is put in hash
		// form as the new document was. It holds no volatile member any more.
		g.volatile = map[string]bool{}
		if got := g.hashForm(t, json.RawMessage(rebuilt)); string(got) != string(after) {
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

	g := newGenerated(t)
	moved := 0
	for pair := range 2000 {
		g.forget()
		old := g.object("", 3)
		again := g.reordered(old, "")
		before, after := g.hashForm(t, old), g.hashForm(t, again)
		if canon.ContentHash(before) != canon.ContentHash(after) {
			t.Fatalf("pair %d: the hash changed\nold %s\nnew %s", pair, before, after)
		}
		entries, err := canon.Diff(before, after, g.orderedInDocument(t))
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

	g := newGenerated(t)
	ordered := paths(t, "seq")
	for pair := range 500 {
		// The elements differ from one another, so that every other order is a change.
		length := 2 + g.rng.IntN(6)
		elements := g.rng.Perm(length)
		turned := slices.Clone(elements)
		for slices.Equal(turned, elements) {
			g.rng.Shuffle(length, func(i, j int) { turned[i], turned[j] = turned[j], turned[i] })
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
		if got := applied(t, before, entries); !reflect.DeepEqual(got["seq"], asAny(turned)) {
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

	g := newGenerated(t)
	for pair := range 2000 {
		g.forget()
		fewer := g.list("l", 1)
		for len(fewer) == 0 {
			fewer = g.list("l", 1)
		}
		doubled := fewer[g.rng.IntN(len(fewer))]
		more := slices.Insert(slices.Clone(fewer), g.rng.IntN(len(fewer)+1), doubled)
		element, err := json.Marshal(doubled)
		if err != nil {
			t.Fatalf("write the generated element: %v", err)
		}

		for name, direction := range map[string][2][]any{"added": {fewer, more}, "removed": {more, fewer}} {
			before := g.hashForm(t, map[string]any{"l": direction[0]})
			after := g.hashForm(t, map[string]any{"l": direction[1]})
			entries, err := canon.Diff(before, after, g.orderedInDocument(t))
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
			mustUnmarshal(t, held, &got)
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

	g := newGenerated(t)
	ordered := paths(t, "seq")
	list := func() []any {
		made := []any{}
		for range g.rng.IntN(12) {
			made = append(made, g.pick("a", "b", "c"))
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
		if got := applied(t, before, entries)["seq"]; !reflect.DeepEqual(got, now) {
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
