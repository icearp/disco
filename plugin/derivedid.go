package plugin

import (
	"errors"
	"fmt"
	"strings"
)

// derivedIdPrefix is the prefix the contract reserves for derived IDs.
const derivedIdPrefix = "disco:"

// ErrDerivedIdPart reports a derived ID that cannot be built because its resource type
// or its parent's ResourceId is empty.
var ErrDerivedIdPart = errors.New("derived ID with an empty part")

// KeyField is one named part of a derived ID's key.
type KeyField struct {
	// Name is the key field's name.
	Name string

	// Value is the field's value. It may be empty.
	Value string
}

// DerivedId returns the ResourceId of a resource whose provider issues no ID of its own:
// disco:<ResourceType>[;<field>=<value>...]@<ParentResourceId>. The key fields keep the
// order given. In the type, the field names and the values, each of the characters
// % ; = @ is written as a percent sign and its two hexadecimal digits. The parent's
// ResourceId is copied unchanged.
//
// An empty resourceType or parentResourceId gives an error that wraps ErrDerivedIdPart:
// without a parent, the children of two parents would get one ResourceId. That refusal
// is a proposal the project owner has not confirmed: docs/architecture.md lists it under
// Open questions. A field name is not checked.
func DerivedId(resourceType string, key []KeyField, parentResourceId string) (string, error) {
	if resourceType == "" {
		return "", fmt.Errorf("%w: the resource type, under parent %q", ErrDerivedIdPart, parentResourceId)
	}
	if parentResourceId == "" {
		return "", fmt.Errorf("%w: the parent's ResourceId, for type %q", ErrDerivedIdPart, resourceType)
	}

	var id strings.Builder
	id.WriteString(derivedIdPrefix)
	writeEscaped(&id, resourceType)
	for _, field := range key {
		id.WriteByte(';')
		writeEscaped(&id, field.Name)
		id.WriteByte('=')
		writeEscaped(&id, field.Value)
	}
	id.WriteByte('@')
	id.WriteString(parentResourceId)
	return id.String(), nil
}

// writeEscaped writes text with the grammar's three separators escaped, and the percent
// sign that marks an escape.
func writeEscaped(id *strings.Builder, text string) {
	for i := range len(text) {
		switch c := text[i]; c {
		case '%':
			id.WriteString("%25")
		case ';':
			id.WriteString("%3B")
		case '=':
			id.WriteString("%3D")
		case '@':
			id.WriteString("%40")
		default:
			id.WriteByte(c)
		}
	}
}
