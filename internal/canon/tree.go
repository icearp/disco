package canon

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
)

// node is one value of a JSON document that has been read. It keeps the value's own
// bytes, so that a number is never decoded and comes out with the digits it went in
// with.
type node struct {
	kind jsontext.Kind

	// raw is the value as the document writes it: a part of the document's bytes.
	raw []byte

	// members are an object's members, in the document's order.
	members []memberNode

	// elements are a list's elements, in the document's order.
	elements []node
}

type memberNode struct {
	name string

	// rawName is the name as the document writes it, in its quotes.
	rawName []byte

	value node
}

// read reads a document that holds one JSON value. It refuses what the library's
// decoder refuses, a member name that comes twice among it.
func read(document jsontext.Value) (node, error) {
	from := jsontext.NewDecoder(bytes.NewReader(document))
	root, err := readNode(from, document)
	if err != nil {
		return node{}, fmt.Errorf("read the document: %w", err)
	}
	switch _, err := from.ReadToken(); {
	case errors.Is(err, io.EOF):
		return root, nil
	case err != nil:
		return node{}, fmt.Errorf("read the document after its one value: %w", err)
	default:
		return node{}, errMoreThanOne
	}
}

// errMoreThanOne is the error of a document that holds a second JSON value.
var errMoreThanOne = errors.New("read the document: it holds more than one JSON value")

// readNode reads the decoder's next value. The decoder's offset is the place in the
// document just after what it last returned, which is how a value's bytes are found
// without a copy.
func readNode(from *jsontext.Decoder, document []byte) (node, error) {
	kind := from.PeekKind()
	if kind != '{' && kind != '[' {
		raw, err := readRaw(from, document)
		return node{kind: kind, raw: raw}, err
	}

	if _, err := from.ReadToken(); err != nil {
		return node{}, err //nolint:wrapcheck // read says what was being read
	}
	start := from.InputOffset() - 1
	read := node{kind: kind}
	var err error
	if kind == '{' {
		read.members, err = readMembers(from, document)
	} else {
		read.elements, err = readElements(from, document)
	}
	if err != nil {
		return node{}, err
	}
	read.raw = document[start:from.InputOffset()]
	return read, nil
}

// readRaw reads the decoder's next value whole, and returns its bytes in the document.
func readRaw(from *jsontext.Decoder, document []byte) ([]byte, error) {
	value, err := from.ReadValue()
	if err != nil {
		return nil, err //nolint:wrapcheck // read says what was being read
	}
	end := from.InputOffset()
	return document[end-int64(len(value)) : end], nil
}

// readMembers reads an object's members and its closing brace.
func readMembers(from *jsontext.Decoder, document []byte) ([]memberNode, error) {
	var members []memberNode
	for from.PeekKind() != '}' {
		rawName, err := readRaw(from, document)
		if err != nil {
			return nil, err
		}
		name, err := jsontext.AppendUnquote(nil, rawName)
		if err != nil {
			return nil, err //nolint:wrapcheck // read says what was being read
		}
		value, err := readNode(from, document)
		if err != nil {
			return nil, err
		}
		members = append(members, memberNode{name: string(name), rawName: rawName, value: value})
	}
	_, err := from.ReadToken()
	return members, err //nolint:wrapcheck // read says what was being read
}

// readElements reads a list's elements and its closing bracket.
func readElements(from *jsontext.Decoder, document []byte) ([]node, error) {
	var elements []node
	for from.PeekKind() != ']' {
		element, err := readNode(from, document)
		if err != nil {
			return nil, err
		}
		elements = append(elements, element)
	}
	_, err := from.ReadToken()
	return elements, err //nolint:wrapcheck // read says what was being read
}
