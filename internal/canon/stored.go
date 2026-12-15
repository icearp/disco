package canon

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
)

// ErrNotStorable is the error of a document that cannot be put in stored form: a member
// name that comes twice, text that is not valid UTF-8, nesting that is too deep, text
// that is not JSON, or a member of the wrong kind. Where the fault is in the JSON, the
// wrapped error is the library's own, and its text quotes parts of the document.
var ErrNotStorable = errors.New("the document cannot be put in stored form")

// Document is what disco stores, hashes and compares for one version of a resource.
type Document struct {
	// ResourceName and AvailabilityZone are empty when the resource has none. The stored
	// form then holds null for them: the design's data model writes an absent value as
	// null and never as an empty string.
	ResourceName     string
	AvailabilityZone string
	Tags             map[string]string

	// Properties is the provider's own description, as the plugin sent it. It is a JSON
	// object, or empty when the plugin sent none.
	Properties jsontext.Value

	// Relationships is the JSON list of the version's edges, or empty when it has none.
	Relationships jsontext.Value

	// Unread is the JSON list of the calls that could not read the resource, or empty
	// when every call could.
	Unread jsontext.Value
}

// Stored returns the document in stored form: one JSON object with the members
// AvailabilityZone, Properties, Relationships, ResourceName and Tags, and with Unread
// when a call could not read the resource. It fails with ErrNotStorable, and leaves the
// document's own bytes as they are.
func (d Document) Stored() (jsontext.Value, error) {
	// The design puts the library's call before anything decodes Properties: a decoder
	// would keep one of two equal member names, and round a large integer, with no error.
	// Nothing here decodes a part, and the encoder below refuses the same faults, so
	// what the call on each part adds today is an error that names the part, and for
	// Unread the form in which an empty list is told. Redaction, which the design
	// builds later, works on what these calls return.
	properties, err := storedPart(d.Properties, '{', "{}")
	if err != nil {
		return nil, fmt.Errorf("%w: Properties: %w", ErrNotStorable, err)
	}
	relationships, err := storedPart(d.Relationships, '[', "[]")
	if err != nil {
		return nil, fmt.Errorf("%w: Relationships: %w", ErrNotStorable, err)
	}
	unread, err := storedPart(d.Unread, '[', "[]")
	if err != nil {
		return nil, fmt.Errorf("%w: Unread: %w", ErrNotStorable, err)
	}

	var assembled bytes.Buffer
	if err := d.write(jsontext.NewEncoder(&assembled), properties, relationships, unread); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotStorable, err)
	}
	stored := jsontext.Value(assembled.Bytes())
	if err := canonicalize(&stored); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotStorable, err)
	}
	return stored, nil
}

// canonicalize puts a value in the form of the design's rules 2 to 7. The option keeps
// an integer as it is written: without it, one beyond 2^53 loses digits.
func canonicalize(value *jsontext.Value) error {
	return value.Canonicalize(jsontext.CanonicalizeRawInts(false)) //nolint:wrapcheck // the callers say which part it was
}

// storedPart returns a copy of one JSON member of the document in stored form, or the
// empty value of its kind where the document has none.
func storedPart(sent jsontext.Value, kind jsontext.Kind, empty string) (jsontext.Value, error) {
	if len(sent) == 0 {
		return jsontext.Value(empty), nil
	}
	part := sent.Clone()
	if err := canonicalize(&part); err != nil {
		return nil, err
	}
	if part.Kind() != kind {
		return nil, fmt.Errorf("it is JSON of the kind %s, want %s", part.Kind(), kind)
	}
	return part, nil
}

// write writes the document's members, in any order. The encoder refuses text that is
// not valid UTF-8.
func (d Document) write(to *jsontext.Encoder, properties, relationships, unread jsontext.Value) error {
	tokens := []jsontext.Token{
		jsontext.BeginObject,
		jsontext.String("AvailabilityZone"), textOrNull(d.AvailabilityZone),
		jsontext.String("ResourceName"), textOrNull(d.ResourceName),
		jsontext.String("Tags"), jsontext.BeginObject,
	}
	for key, value := range d.Tags {
		tokens = append(tokens, jsontext.String(key), jsontext.String(value))
	}
	tokens = append(tokens, jsontext.EndObject)
	for _, token := range tokens {
		if err := to.WriteToken(token); err != nil {
			return err //nolint:wrapcheck // the caller wraps it
		}
	}

	if err := writeMember(to, "Properties", properties); err != nil {
		return err
	}
	if err := writeMember(to, "Relationships", relationships); err != nil {
		return err
	}
	if string(unread) != "[]" {
		if err := writeMember(to, "Unread", unread); err != nil {
			return err
		}
	}
	return to.WriteToken(jsontext.EndObject) //nolint:wrapcheck // the caller wraps it
}

func textOrNull(text string) jsontext.Token {
	if text == "" {
		return jsontext.Null
	}
	return jsontext.String(text)
}

func writeMember(to *jsontext.Encoder, name string, value jsontext.Value) error {
	if err := to.WriteToken(jsontext.String(name)); err != nil {
		return err //nolint:wrapcheck // the caller wraps it
	}
	return to.WriteValue(value) //nolint:wrapcheck // the caller wraps it
}
