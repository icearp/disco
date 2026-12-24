package canon

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"
)

// Rewriting says which values of a document Rewrite replaces, and by what. The paths
// start at the document's root. None of the three functions may be nil.
type Rewriting struct {
	// Whole names the values that are replaced whole, whatever their kind.
	Whole []Path

	// Volatile and Ordered are the paths that shape the hash form which WholeValue is
	// given.
	Volatile, Ordered []Path

	// Text returns what stands in place of a text that no path of Whole leads to. name
	// is the name of the nearest member above the text.
	Text func(name, text string) string

	// WholeText and WholeValue return what stands in place of a value that a path of
	// Whole names: WholeText for a text, WholeValue for any other value. WholeValue is
	// given an object or a list in hash form, after each single value inside it has been
	// replaced in this same way. null and an empty text stay as they are, and neither
	// function is called for them.
	WholeText  func(text string) string
	WholeValue func(hashForm jsontext.Value) string
}

// Rewrite returns a document in stored form with some of its values replaced by text.
// Every other byte stays as it was, so a number keeps its digits and the result is in
// stored form too. A member's name is never changed.
//
// It fails with ErrBadPath for a path with an index, and as read does for a document
// that is not one JSON value. Rewrite does not check that the document is in stored
// form.
func Rewrite(stored jsontext.Value, by Rewriting) (jsontext.Value, error) {
	return RewriteAt(stored, Path{}, by)
}

// RewriteAt is Rewrite for a value that stands at a path of a document, such as a side
// of a diff entry. The paths of by still start at the document's root. An index in at
// stands for the element that it names.
func RewriteAt(stored jsontext.Value, at Path, by Rewriting) (jsontext.Value, error) {
	if err := withoutIndex(slices.Concat(by.Whole, by.Volatile, by.Ordered)); err != nil {
		return nil, err
	}
	root, err := read(stored)
	if err != nil {
		return nil, err
	}
	name, whole := "", stepsOf(by.Whole)
	hashed := rules{volatile: stepsOf(by.Volatile), ordered: stepsOf(by.Ordered)}
	for _, next := range at.steps {
		if next.kind == member {
			name = next.name
		} else {
			next = step{kind: every}
		}
		if named(whole) {
			break // a value inside one that is replaced whole is replaced too
		}
		whole, hashed = following(whole, next), hashed.into(next)
	}
	return by.appendRewritten(make([]byte, 0, len(stored)), root, name, whole, hashed)
}

// appendRewritten appends the value n, rewritten, to to. name is the name of the
// nearest member above n. whole and hashed hold what is left at n of the paths.
func (by Rewriting) appendRewritten(to []byte, n node, name string, whole [][]step, hashed rules) ([]byte, error) {
	if named(whole) {
		return by.appendWhole(to, n, hashed)
	}
	if n.kind == '{' {
		return by.appendObject(to, n, whole, hashed)
	}
	if n.kind == '[' {
		return by.appendList(to, n, name, whole, hashed)
	}
	if n.kind == '"' {
		return appendText(to, n, func(text string) string { return by.Text(name, text) })
	}
	return append(to, n.raw...), nil
}

func (by Rewriting) appendObject(to []byte, n node, whole [][]step, hashed rules) ([]byte, error) {
	to = append(to, '{')
	for _, m := range n.members {
		next := step{kind: member, name: m.name}
		to = append(append(to, m.rawName...), ':')
		var err error
		if to, err = by.appendRewritten(to, m.value, m.name, following(whole, next), hashed.into(next)); err != nil {
			return nil, err
		}
		to = append(to, ',')
	}
	return closed(to, len(n.members), '}'), nil
}

func (by Rewriting) appendList(to []byte, n node, name string, whole [][]step, hashed rules) ([]byte, error) {
	next := step{kind: every}
	whole, hashed = following(whole, next), hashed.into(next)
	to = append(to, '[')
	for _, element := range n.elements {
		var err error
		if to, err = by.appendRewritten(to, element, name, whole, hashed); err != nil {
			return nil, err
		}
		to = append(to, ',')
	}
	return closed(to, len(n.elements), ']'), nil
}

// appendWhole appends what stands in place of a value that a path of Whole names.
func (by Rewriting) appendWhole(to []byte, n node, hashed rules) ([]byte, error) {
	if n.kind == 'n' {
		return append(to, n.raw...), nil
	}
	if n.kind == '"' {
		return appendText(to, n, func(text string) string {
			if text == "" {
				return ""
			}
			return by.WholeText(text)
		})
	}
	inside, err := by.replacedInside(n)
	if err != nil {
		return nil, err
	}
	return appendQuoted(to, by.WholeValue(inside.appendHashed(nil, hashed)))
}

// replacedInside returns an object or a list with each single value in it, at any
// depth, replaced as a value that a path of Whole names is. It returns a single value
// as it is.
func (by Rewriting) replacedInside(n node) (node, error) {
	replaced := func(value node) (node, error) {
		if value.kind == '{' || value.kind == '[' {
			return by.replacedInside(value)
		}
		raw, err := by.appendWhole(nil, value, rules{})
		return node{kind: jsontext.Value(raw).Kind(), raw: raw}, err
	}
	inside := node{kind: n.kind, raw: n.raw}
	for _, m := range n.members {
		value, err := replaced(m.value)
		if err != nil {
			return node{}, err
		}
		inside.members = append(inside.members, memberNode{name: m.name, rawName: m.rawName, value: value})
	}
	for _, element := range n.elements {
		value, err := replaced(element)
		if err != nil {
			return node{}, err
		}
		inside.elements = append(inside.elements, value)
	}
	return inside, nil
}

// appendText appends what rewrite makes of the text n.
func appendText(to []byte, n node, rewrite func(text string) string) ([]byte, error) {
	text, err := jsontext.AppendUnquote(nil, n.raw)
	if err != nil {
		return nil, fmt.Errorf("read a text: %w", err)
	}
	return appendQuoted(to, rewrite(string(text)))
}

func appendQuoted(to []byte, text string) ([]byte, error) {
	to, err := jsontext.AppendQuote(to, text)
	if err != nil {
		return nil, fmt.Errorf("write a text: %w", err)
	}
	return to, nil
}
