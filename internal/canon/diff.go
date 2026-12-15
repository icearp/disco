package canon

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"unicode/utf16"
)

// Entry is one difference between two documents: the value at a path before, after, or
// both. An entry without Before is a value that was added, and one without After is a
// value that was removed. A value that is the JSON null is not a missing one.
type Entry struct {
	Path   string         `json:"Path"`
	Before jsontext.Value `json:"Before,omitzero"`
	After  jsontext.Value `json:"After,omitzero"`
}

// ErrNotHashForm is the error of a document given to Diff that is not in hash form: it
// is no JSON object, or the members of one of its objects are not in the stored form's
// order, or one of its lists that no ordered path names is not sorted.
var ErrNotHashForm = errors.New("a document to compare is not in hash form")

// Diff returns the differences between two documents in hash form, in the order of the
// documents' members. Objects are compared member by member, to any depth. A list is
// compared element by element, as whole values: as a sequence when one of the ordered
// paths names it, with an entry at [n], and as a bag otherwise, with an entry at [*].
// The ordered paths start at the document.
//
// Both documents must be in the hash form that HashForm makes with these same ordered
// paths. Diff checks three things of that form, at every depth, and gives
// ErrNotHashForm for a document that is no JSON object, that holds an object whose
// members are not in the stored form's order, or that holds a list which no ordered
// path names and which is not sorted: the diff of such a document would report an order
// that is no content as a change. It checks nothing else of the form: a number written
// 1.0 in one document and 1 in the other is an entry. An ordered path with an index
// gives ErrBadPath.
//
// A document without the member Unread is compared as one whose Unread is an empty
// list. The stored form leaves the member out when every call could read the resource,
// and the design gives a call that stops or starts being readable an entry at
// Unread[*].
func Diff(before, after jsontext.Value, ordered []Path) ([]Entry, error) {
	if err := withoutIndex(ordered); err != nil {
		return nil, err
	}
	old, err := read(before)
	if err != nil {
		return nil, err
	}
	now, err := read(after)
	if err != nil {
		return nil, err
	}
	for _, document := range []node{old, now} {
		if document.kind != '{' {
			return nil, fmt.Errorf("%w: it is not a JSON object", ErrNotHashForm)
		}
		var check formCheck
		if err := check.value(document, stepsOf(ordered)); err != nil {
			return nil, err
		}
	}
	var d differ
	d.object(withUnread(old), withUnread(now), stepsOf(ordered))
	return d.entries, nil
}

// withUnread returns a document with an empty list as its member Unread, when it has
// no such member.
func withUnread(document node) node {
	const name = "Unread"
	at, found := slices.BinarySearchFunc(document.members, name, func(m memberNode, name string) int {
		return compareNames(m.name, name)
	})
	if !found {
		empty := memberNode{name: name, value: node{kind: '[', raw: []byte("[]")}}
		document.members = slices.Insert(document.members, at, empty)
	}
	return document
}

// formCheck checks that a document is as the hash form has it: each object's members in
// the stored form's order, and each list that no ordered path names sorted by the bytes
// of its elements. at is the path of the value being checked, kept for an error's text.
type formCheck struct {
	at []step
}

func (c *formCheck) value(value node, ordered [][]step) error {
	if value.kind == '{' {
		return c.object(value, ordered)
	}
	if value.kind == '[' {
		return c.list(value, ordered)
	}
	return nil
}

func (c *formCheck) object(object node, ordered [][]step) error {
	if !slices.IsSortedFunc(object.members, func(a, b memberNode) int { return compareNames(a.name, b.name) }) {
		return fmt.Errorf("%w: the members at the path %q are not in order", ErrNotHashForm, Path{steps: c.at}.String())
	}
	for _, m := range object.members {
		here := step{kind: member, name: m.name}
		if err := c.inside(here, m.value, following(ordered, here)); err != nil {
			return err
		}
	}
	return nil
}

func (c *formCheck) list(list node, ordered [][]step) error {
	if !named(ordered) && !slices.IsSortedFunc(list.elements, byBytes) {
		return fmt.Errorf("%w: the list at the path %q is not sorted, and no ordered path names it", ErrNotHashForm, Path{steps: c.at}.String())
	}
	here := step{kind: every}
	inner := following(ordered, here)
	for _, element := range list.elements {
		if err := c.inside(here, element, inner); err != nil {
			return err
		}
	}
	return nil
}

// inside checks a value one step further in.
func (c *formCheck) inside(here step, value node, ordered [][]step) error {
	c.at = append(c.at, here)
	err := c.value(value, ordered)
	c.at = c.at[:len(c.at)-1]
	return err
}

func byBytes(a, b node) int { return bytes.Compare(a.raw, b.raw) }

// differ collects the entries of one comparison. at is the path of the value being
// compared.
type differ struct {
	at      []step
	entries []Entry
}

// entry records a difference at one step beyond the value being compared.
func (d *differ) entry(last step, before, after []byte) {
	path := Path{steps: append(slices.Clone(d.at), last)}
	d.entries = append(d.entries, Entry{Path: path.String(), Before: bytes.Clone(before), After: bytes.Clone(after)})
}

// object compares two objects. Both hold their members in the order of the stored
// form, so one pass over the two finds the members that only one of them has.
func (d *differ) object(old, now node, ordered [][]step) {
	i, j := 0, 0
	for i < len(old.members) || j < len(now.members) {
		switch order := inOrder(old.members, i, now.members, j); {
		case order < 0:
			d.entry(step{kind: member, name: old.members[i].name}, old.members[i].value.raw, nil)
			i++
		case order > 0:
			d.entry(step{kind: member, name: now.members[j].name}, nil, now.members[j].value.raw)
			j++
		default:
			d.member(old.members[i], now.members[j], ordered)
			i++
			j++
		}
	}
}

// inOrder compares the names of the next member of two objects. An object that has no
// member left comes after the other.
func inOrder(old []memberNode, i int, now []memberNode, j int) int {
	switch {
	case i == len(old):
		return 1
	case j == len(now):
		return -1
	default:
		return compareNames(old[i].name, now[j].name)
	}
}

// compareNames compares two member names as the stored form orders them: by UTF-16 code
// units, which RFC 8785 asks for. That is not the order of their UTF-8 bytes: U+1F600
// comes before U+E000.
//
// The library puts the members in that order, and this only reads it, to walk two
// objects in step. If the two ever disagreed, Diff would refuse a document the library
// made, with ErrNotHashForm, and would not give a wrong diff.
func compareNames(a, b string) int {
	return slices.Compare(utf16.Encode([]rune(a)), utf16.Encode([]rune(b)))
}

// member compares a member that both objects have.
func (d *differ) member(old, now memberNode, ordered [][]step) {
	here := step{kind: member, name: old.name}
	ordered = following(ordered, here)
	bothAre := func(kind jsontext.Kind) bool { return old.value.kind == kind && now.value.kind == kind }
	if !bothAre('{') && !bothAre('[') {
		if !bytes.Equal(old.value.raw, now.value.raw) {
			d.entry(here, old.value.raw, now.value.raw)
		}
		return
	}

	d.at = append(d.at, here)
	defer func() { d.at = d.at[:len(d.at)-1] }()
	switch {
	case bothAre('{'):
		d.object(old.value, now.value, ordered)
	case named(ordered):
		d.sequence(old.value.elements, now.value.elements)
	default:
		d.bag(old.value.elements, now.value.elements)
	}
}

// bag compares two lists that the hash form has sorted by the bytes of their elements.
// One pass finds each element that one list holds more often than the other.
func (d *differ) bag(old, now []node) {
	i, j := 0, 0
	for i < len(old) || j < len(now) {
		var order int
		switch {
		case i == len(old):
			order = 1
		case j == len(now):
			order = -1
		default:
			order = byBytes(old[i], now[j])
		}
		switch {
		case order < 0:
			d.entry(step{kind: every}, old[i].raw, nil)
			i++
		case order > 0:
			d.entry(step{kind: every}, nil, now[j].raw)
			j++
		default:
			i++
			j++
		}
	}
}

// maxEdits is the longest edit script that sequence looks for. The search keeps what
// each of its rounds reached, which is about the square of the script's length in
// numbers: a million at this limit. Past it, a diff would have more entries than a
// reader takes in, and the memory would grow without a bound that a record's size sets.
const maxEdits = 1000

// sequence compares two lists whose order is content. An element that is gone is named
// by its place in the old list, and a new one by its place in the new list.
//
// What the lists share at their start and at their end is set aside first. Between
// those, the entries are a shortest edit script when one of at most maxEdits edits
// exists. When none does, every element between is given as gone and every new one as
// new, which is a script too and not the shortest.
func (d *differ) sequence(old, now []node) {
	same := func(a, b node) bool { return bytes.Equal(a.raw, b.raw) }
	start := 0
	for start < len(old) && start < len(now) && same(old[start], now[start]) {
		start++
	}
	oldEnd, nowEnd := len(old), len(now)
	for oldEnd > start && nowEnd > start && same(old[oldEnd-1], now[nowEnd-1]) {
		oldEnd--
		nowEnd--
	}

	edits, found := shortestEdits(old[start:oldEnd], now[start:nowEnd], maxEdits)
	if !found {
		edits = everyEdit(oldEnd-start, nowEnd-start)
	}
	for _, e := range edits {
		at := start + e.index
		if e.removed {
			d.entry(step{kind: one, index: at}, old[at].raw, nil)
		} else {
			d.entry(step{kind: one, index: at}, nil, now[at].raw)
		}
	}
}

// edit is one step of an edit script: the element at an index of the old list is
// removed, or the element at an index of the new list is added.
type edit struct {
	removed bool
	index   int
}

// everyEdit returns the script that removes each of n elements and adds each of m.
func everyEdit(n, m int) []edit {
	edits := make([]edit, 0, n+m)
	for i := range n {
		edits = append(edits, edit{removed: true, index: i})
	}
	for j := range m {
		edits = append(edits, edit{index: j})
	}
	return edits
}

// shortestEdits returns a shortest script of removals and additions that turns old into
// now, in the order of the lists, when one of at most limit edits exists. What both
// lists keep is then a longest common subsequence. It is the greedy algorithm of Myers,
// "An O(ND) Difference Algorithm and Its Variations" (1986): its time grows with the
// lists' lengths times the number of edits, and not with the product of the lengths.
func shortestEdits(old, now []node, limit int) (edits []edit, found bool) {
	n, m := len(old), len(now)
	most := min(limit, n+m)
	// furthest[k+zero] is the furthest place in old reached on diagonal k, where k is
	// the place in old minus the place in now.
	furthest := make([]int, 2*most+2)
	zero := most
	var rounds [][]int
	for d := 0; d <= most; d++ {
		rounds = append(rounds, slices.Clone(furthest[zero-d:zero+d+2]))
		for k := -d; k <= d; k += 2 {
			x := stepFrom(furthest, zero, k, d)
			y := x - k
			for x < n && y < m && bytes.Equal(old[x].raw, now[y].raw) {
				x++
				y++
			}
			furthest[zero+k] = x
			if x >= n && y >= m {
				return editsFrom(rounds, n, m), true
			}
		}
	}
	return nil, false
}

// stepFrom returns the place in old from which round d goes on along diagonal k: one
// addition on from the diagonal above, or one removal on from the diagonal below,
// whichever is further.
func stepFrom(furthest []int, zero, k, d int) int {
	if k == -d || (k != d && furthest[zero+k-1] < furthest[zero+k+1]) {
		return furthest[zero+k+1]
	}
	return furthest[zero+k-1] + 1
}

// editsFrom walks back from the end of both lists through what each round reached, and
// returns the edits in the order of the lists. rounds[d] holds the diagonals -d to d+1
// as they were before round d.
func editsFrom(rounds [][]int, n, m int) []edit {
	var edits []edit
	x, y := n, m
	for d := len(rounds) - 1; d > 0; d-- {
		k := x - y
		before := rounds[d]
		fromAbove := k == -d || (k != d && before[d+k-1] < before[d+k+1])
		if fromAbove {
			x = before[d+k+1]
			y = x - (k + 1)
			edits = append(edits, edit{index: y})
		} else {
			x = before[d+k-1]
			y = x - (k - 1)
			edits = append(edits, edit{removed: true, index: x})
		}
	}
	slices.Reverse(edits)
	return edits
}
