package redact

import (
	"encoding/json/jsontext"

	"github.com/icearp/disco/internal/canon"
)

// Paths are the paths of a collector that a redactor can read. They start inside
// Properties. The zero value declares nothing.
type Paths struct {
	// Secret names the values that always hold a secret.
	Secret []canon.Path

	// Volatile names the values that change with no change of the resource, and Ordered
	// the lists whose order is content.
	Volatile, Ordered []canon.Path
}

// None is a redactor that replaces nothing: every secret stays as the provider sent it.
type None struct{}

// Properties returns the properties as they are, also at a secret path.
func (None) Properties(stored jsontext.Value, _ Paths) (jsontext.Value, error) { return stored, nil }

// Tags returns the tags as they are.
func (None) Tags(tags map[string]string) map[string]string { return tags }

// Text returns the text as it is.
func (None) Text(_, text string) string { return text }

// RulesSHA256 returns an empty text, because None has no rules.
func (None) RulesSHA256() string { return "" }
