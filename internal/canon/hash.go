package canon

import (
	"bytes"
	"crypto/sha256"
	"encoding/json/jsontext"
	"fmt"
	"slices"
)

// HashForm returns the hash form of a document in stored form: the document without
// the values that the volatile paths name, and then with every list sorted by the bytes
// of its elements, but for the lists that the ordered paths name. The paths start at
// the document, and a path that names nothing in it changes nothing. A path with an
// index gives ErrBadPath. HashForm does not check that the document is in stored form.
//
// A list is copied once for each list it is nested in, so the work grows with the
// document's size times the depth of its lists.
func HashForm(stored jsontext.Value, volatile, ordered []Path) (jsontext.Value, error) {
	if err := withoutIndex(slices.Concat(volatile, ordered)); err != nil {
		return nil, err
	}
	root, err := read(stored)
	if err != nil {
		return nil, err
	}
	return root.appendHashed(make([]byte, 0, len(stored)), rules{volatile: stepsOf(volatile), ordered: stepsOf(ordered)}), nil
}

// ContentHash returns the content hash of a document in hash form: SHA-256 over its
// bytes.
func ContentHash(hashForm jsontext.Value) [sha256.Size]byte {
	return sha256.Sum256(hashForm)
}

// rules are the paths that still apply at one value of a document: of each path, the
// steps that lead on from that value. A path with no step left names the value itself.
type rules struct {
	volatile [][]step
	ordered  [][]step
}

// withoutIndex gives ErrBadPath when one of a collector's paths has an index.
func withoutIndex(paths []Path) error {
	for _, path := range paths {
		if path.hasIndex() {
			return fmt.Errorf("%w: %s names one element, and a collector's path names every element with [*]", ErrBadPath, path)
		}
	}
	return nil
}

func stepsOf(paths []Path) [][]step {
	steps := make([][]step, 0, len(paths))
	for _, path := range paths {
		steps = append(steps, path.steps)
	}
	return steps
}

// into returns the rules at the values one step further in.
func (r rules) into(next step) rules {
	return rules{volatile: following(r.volatile, next), ordered: following(r.ordered, next)}
}

// following returns what is left of the paths that take the step next.
func following(paths [][]step, next step) [][]step {
	var left [][]step
	for _, path := range paths {
		if len(path) > 0 && path[0] == next {
			left = append(left, path[1:])
		}
	}
	return left
}

// named reports whether one of the paths names the value they have led to.
func named(paths [][]step) bool {
	return slices.ContainsFunc(paths, func(path []step) bool { return len(path) == 0 })
}

// appendHashed appends the value's hash form to to.
func (n node) appendHashed(to []byte, r rules) []byte {
	if n.kind == '{' {
		return n.appendHashedObject(to, r)
	}
	if n.kind == '[' {
		return n.appendHashedList(to, r)
	}
	return append(to, n.raw...)
}

func (n node) appendHashedObject(to []byte, r rules) []byte {
	to = append(to, '{')
	kept := 0
	for _, m := range n.members {
		inner := r.into(step{kind: member, name: m.name})
		if named(inner.volatile) {
			continue
		}
		to = append(append(to, m.rawName...), ':')
		to = append(m.value.appendHashed(to, inner), ',')
		kept++
	}
	return closed(to, kept, '}')
}

// closed ends an object or a list whose values were each written with a comma after it.
func closed(to []byte, values int, end byte) []byte {
	if values == 0 {
		return append(to, end)
	}
	to[len(to)-1] = end
	return to
}

// span is the place of one element in the bytes written so far.
type span struct{ start, end int }

func (n node) appendHashedList(to []byte, r rules) []byte {
	to = append(to, '[')
	inner := r.into(step{kind: every})
	if named(inner.volatile) {
		return append(to, ']')
	}
	first := len(to)
	elements := make([]span, 0, len(n.elements))
	for _, element := range n.elements {
		start := len(to)
		to = element.appendHashed(to, inner)
		elements = append(elements, span{start: start, end: len(to)})
		to = append(to, ',')
	}
	if !named(r.ordered) {
		sortElements(to, first, elements)
	}
	return closed(to, len(elements), ']')
}

// sortElements puts the elements written from first on in the order of their bytes.
// Each element keeps the comma after it.
func sortElements(to []byte, first int, elements []span) {
	byBytes := func(a, b span) int { return bytes.Compare(to[a.start:a.end], to[b.start:b.end]) }
	if slices.IsSortedFunc(elements, byBytes) {
		return
	}
	unsorted := slices.Clone(to[first:])
	slices.SortFunc(elements, func(a, b span) int {
		return bytes.Compare(unsorted[a.start-first:a.end-first], unsorted[b.start-first:b.end-first])
	})
	sorted := to[:first]
	for _, element := range elements {
		sorted = append(append(sorted, unsorted[element.start-first:element.end-first]...), ',')
	}
}
