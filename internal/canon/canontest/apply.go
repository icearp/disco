package canontest

import (
	"encoding/json"
	"encoding/json/jsontext"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/canon"
)

// Paths returns the volatile paths and the ordered lists of the documents made so
// far, as a collector's schema holds them: they start inside Properties.
func (g *Generated) Paths(t *testing.T) (volatile, ordered []canon.Path) {
	t.Helper()

	parsed := func(texts map[string]bool) []canon.Path {
		paths := make([]canon.Path, 0, len(texts))
		for _, text := range slices.Sorted(maps.Keys(texts)) {
			path, err := canon.ParsePath(text)
			if err != nil {
				t.Fatalf("ParsePath(%s) gave the error %v", text, err)
			}
			paths = append(paths, path)
		}
		return paths
	}
	return parsed(g.volatile), parsed(g.ordered)
}

// InDocument returns the paths of a schema as paths of a whole document, in which the
// properties are the member Properties.
func InDocument(inProperties []canon.Path) []canon.Path {
	inDocument := make([]canon.Path, 0, len(inProperties))
	for _, path := range inProperties {
		inDocument = append(inDocument, path.Inside("Properties"))
	}
	return inDocument
}

// HashForm returns the hash form of a document that holds nothing but these
// properties, under the volatile paths and the ordered lists of a schema.
func HashForm(t *testing.T, properties any, volatile, ordered []canon.Path) jsontext.Value {
	t.Helper()

	written, err := json.Marshal(properties)
	if err != nil {
		t.Fatalf("write the generated document: %v", err)
	}
	stored, err := canon.Document{Properties: written}.Stored()
	if err != nil {
		t.Fatalf("Stored gave the error %v for the generated document %s", err, written)
	}
	hashed, err := canon.HashForm(stored, InDocument(volatile), InDocument(ordered))
	if err != nil {
		t.Fatalf("HashForm gave the error %v for the generated document %s", err, stored)
	}
	return hashed
}

// Rebuilt applies a diff to a document in hash form and returns the hash form of what
// it gives. The lists that are not ordered come out of a diff in no order, so the
// result is put in hash form as a new document is. It holds no volatile member.
func Rebuilt(t *testing.T, before jsontext.Value, entries []canon.Entry, ordered []canon.Path) jsontext.Value {
	t.Helper()

	rebuilt, err := json.Marshal(Applied(t, before, entries)["Properties"])
	if err != nil {
		t.Fatalf("write the document the diff gave: %v", err)
	}
	return HashForm(t, json.RawMessage(rebuilt), nil, ordered)
}

// Applied returns a document in hash form after the entries of a diff are applied to
// it. It reads the paths of generated documents only, whose member names need no
// quotes.
func Applied(t *testing.T, before jsontext.Value, entries []canon.Entry) map[string]any {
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
			applyToMember(t, document, entry, is)
		case index == "*]":
			applyToBag(t, document, list, entry, was, is)
		default:
			at := placeOf(t, entry.Path, index)
			if entry.Before != nil {
				removed[list] = append(removed[list], at)
			}
			if entry.After != nil {
				added[list] = withElement(added[list], at, is)
			}
		}
	}
	applyToSequences(t, document, removed, added)
	return document
}

func applyToMember(t *testing.T, document map[string]any, entry canon.Entry, is any) {
	t.Helper()

	holder, name := holderOf(t, document, entry.Path)
	if entry.After == nil {
		delete(holder, name)
		return
	}
	holder[name] = is
}

// placeOf returns the number in the index of a path that ends in an element of an
// ordered list.
func placeOf(t *testing.T, path, index string) int {
	t.Helper()

	at, err := strconv.Atoi(strings.TrimSuffix(index, "]"))
	if err != nil {
		t.Fatalf("the path %s has an index that is no number", path)
	}
	return at
}

func withElement(elements map[int]any, at int, element any) map[int]any {
	if elements == nil {
		elements = map[int]any{}
	}
	elements[at] = element
	return elements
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
