package redact

import (
	"encoding/json/jsontext"

	"github.com/icearp/disco/internal/canon"
)

// Paths are the paths of a collector that redaction reads. They start inside
// Properties. The zero value declares nothing.
type Paths struct {
	// Secret names the values that always hold a secret.
	Secret []canon.Path

	// Volatile and Ordered are the collector's paths of those names. They shape the
	// checksum of an object or a list at a secret path, so that a volatile value in it,
	// or another order of a list that is not ordered, does not change it.
	Volatile, Ordered []canon.Path
}

// Properties returns a record's properties with their secrets replaced by markers. It
// takes them in stored form and returns them in stored form.
//
// A value at a secret path is replaced whole, whatever its kind, but null and an empty
// text stay. The checksum of an object or a list is taken once each value in it is a
// marker: over the value as it stands, each stored version of an object would tell more
// about a password that did not change in it. A member's name is not replaced, so this
// does not hold for a secret that is itself a name.
//
// Every other text is redacted under the name of the nearest member above it, as Redact
// does. A number, true, false and a member's name are not scanned.
//
// It fails with canon.ErrBadPath for a path with an index, and with the reader's error
// for properties that are not one JSON value.
func (s *Scanner) Properties(stored jsontext.Value, paths Paths) (jsontext.Value, error) {
	return canon.Rewrite(stored, s.rewriting(paths)) //nolint:wrapcheck // canon's error says what it is
}

func (s *Scanner) rewriting(paths Paths) canon.Rewriting {
	return canon.Rewriting{
		Whole:      paths.Secret,
		Volatile:   paths.Volatile,
		Ordered:    paths.Ordered,
		Text:       s.Redact,
		WholeText:  s.declaredText,
		WholeValue: func(hashForm jsontext.Value) string { return marker(declaredRule, string(hashForm)) },
	}
}

// Side returns a side of a diff entry with its secrets replaced by markers, as they are
// in the version that the side is from: under Properties as Properties does it, and
// under Tags as Tags does. The entry's path starts at the document. A side anywhere else
// comes back as it is, because no other part of a version is redacted.
func (s *Scanner) Side(value jsontext.Value, at canon.Path, paths Paths) (jsontext.Value, error) {
	by := s.rewriting(Paths{Secret: inside(paths.Secret), Volatile: inside(paths.Volatile), Ordered: inside(paths.Ordered)})
	if len(value) == 0 || !at.StartsIn("Properties", "Tags") {
		return value, nil
	}
	return canon.RewriteAt(value, at, by) //nolint:wrapcheck // canon's error says what it is
}

func inside(paths []canon.Path) []canon.Path {
	var inside []canon.Path
	for _, path := range paths {
		inside = append(inside, path.Inside("Properties"))
	}
	return inside
}

// declaredText returns the marker of a text at a secret path. A text that is a marker
// and nothing else is kept, so that redacting twice gives the same as once.
func (s *Scanner) declaredText(text string) string {
	if at := s.markersIn(text); len(at) == 1 && at[0] == [2]int{0, len(text)} {
		return text
	}
	return marker(declaredRule, text)
}

// Tags returns a record's tags with the secrets in their values replaced by markers.
// Each value is redacted under its key, as Redact does, and a key is never changed. It
// leaves the map it is given as it is, and returns nil for nil. It does not check that
// a tag can be put in stored form.
func (s *Scanner) Tags(tags map[string]string) map[string]string {
	if tags == nil {
		return nil
	}
	redacted := make(map[string]string, len(tags))
	for key, value := range tags {
		redacted[key] = s.Redact(key, value)
	}
	return redacted
}
