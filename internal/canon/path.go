package canon

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"
)

// ErrBadPath is the error of text that is not a path in disco's grammar, and of a path
// with an index where an index is not allowed.
var ErrBadPath = errors.New("not a path")

// Path names a part of a JSON document: a member, the members of an object's members,
// every element of a list, or one element of an ordered list. The zero value names the
// document itself.
type Path struct {
	steps []step
}

// step is one step of a path. A member step has a name, and a one step has an index.
type step struct {
	kind  stepKind
	name  string
	index int
}

type stepKind int

const (
	// member is a member of an object, by name.
	member stepKind = iota

	// every is every element of a list, written [*].
	every

	// one is the element of an ordered list at an index, written [n].
	one
)

// ParsePath reads a path in the grammar of the design's section "Canonical form, paths
// and diffs", which is a subset of JMESPath. A path starts with a member, and an index
// is its last step only. Text outside the grammar gives ErrBadPath.
func ParsePath(text string) (Path, error) {
	first, rest, err := readMember(text)
	parsed := Path{steps: []step{first}}
	for err == nil && rest != "" {
		var next step
		next, rest, err = readStep(rest)
		parsed.steps = append(parsed.steps, next)
		if err == nil && next.kind == one && rest != "" {
			err = errors.New("an index is not the last step")
		}
	}
	if err != nil {
		return Path{}, fmt.Errorf("%w: %q: %w", ErrBadPath, text, err)
	}
	return parsed, nil
}

// readStep reads a step that follows another from the start of text.
func readStep(text string) (read step, rest string, err error) {
	switch text[0] {
	case '.':
		return readMember(text[1:])
	case '[':
		return readListStep(text)
	default:
		return step{}, "", fmt.Errorf("a step starts with %q", text[0])
	}
}

// readMember reads a member's name from the start of text: bare, or in double quotes as
// a JSON string.
func readMember(text string) (read step, rest string, err error) {
	if strings.HasPrefix(text, `"`) {
		return readQuoted(text)
	}
	length := 0
	for length < len(text) && isNameByte(text[length], length == 0) {
		length++
	}
	if length == 0 {
		return step{}, "", errors.New("a member's name is missing, or needs double quotes")
	}
	return step{kind: member, name: text[:length]}, text[length:], nil
}

// isNameByte reports whether a byte may stand in a name written without quotes: a
// letter of ASCII, an underscore, or, after the first byte, a digit.
func isNameByte(b byte, first bool) bool {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b == '_':
		return true
	default:
		return !first && b >= '0' && b <= '9'
	}
}

func isBareName(name string) bool {
	for i := range len(name) {
		if !isNameByte(name[i], i == 0) {
			return false
		}
	}
	return name != ""
}

func readQuoted(text string) (read step, rest string, err error) {
	end := 1
	for end < len(text) && text[end] != '"' {
		if text[end] == '\\' {
			end++
		}
		end++
	}
	if end >= len(text) {
		return step{}, "", errors.New("a quoted name does not end")
	}
	name, err := jsontext.AppendUnquote(nil, text[:end+1])
	if err != nil {
		return step{}, "", fmt.Errorf("a quoted name is no JSON string: %w", err)
	}
	return step{kind: member, name: string(name)}, text[end+1:], nil
}

// readListStep reads [*] or [n] from the start of text.
func readListStep(text string) (read step, rest string, err error) {
	inside, rest, closed := strings.Cut(text[1:], "]")
	if !closed {
		return step{}, "", errors.New("a list step does not end")
	}
	if inside == "*" {
		return step{kind: every}, rest, nil
	}
	index, err := strconv.Atoi(inside)
	// Atoi also reads "+1" and "01", which JMESPath does not write.
	if err != nil || strconv.Itoa(index) != inside || index < 0 {
		return step{}, "", fmt.Errorf("a list step holds %q, want * or an index counted from 0", inside)
	}
	return step{kind: one, index: index}, rest, nil
}

// String returns the path in the design's grammar. A member's name is in double quotes
// only where the grammar needs them. The zero value gives no text.
func (p Path) String() string {
	var text strings.Builder
	for i, s := range p.steps {
		switch s.kind {
		case every:
			text.WriteString("[*]")
		case one:
			text.WriteString("[" + strconv.Itoa(s.index) + "]")
		case member:
			if i > 0 {
				text.WriteString(".")
			}
			text.WriteString(written(s.name))
		}
	}
	return text.String()
}

// written returns a member's name as a path holds it.
func written(name string) string {
	if isBareName(name) {
		return name
	}
	// AppendQuote fails only for a name that is not valid UTF-8, and has then written
	// U+FFFD for each byte it could not read, which is how such a name is shown.
	quoted, _ := jsontext.AppendQuote(nil, name) //nolint:errcheck // see above
	return string(quoted)
}

// Inside returns the path as it reads from the object that holds the path's own root in
// the member named. A collector's path starts inside Properties, and a diff's path at
// the document that holds Properties.
func (p Path) Inside(name string) Path {
	steps := make([]step, 0, len(p.steps)+1)
	steps = append(steps, step{kind: member, name: name})
	return Path{steps: append(steps, p.steps...)}
}

// StartsIn reports whether the path starts with a member of one of the names.
func (p Path) StartsIn(names ...string) bool {
	return len(p.steps) > 0 && p.steps[0].kind == member && slices.Contains(names, p.steps[0].name)
}

// Covers reports whether the path names what q names or something that holds it: the
// steps of the path are the first steps of q.
func (p Path) Covers(q Path) bool {
	return len(p.steps) <= len(q.steps) && slices.Equal(p.steps, q.steps[:len(p.steps)])
}

// Prefixes yields the paths that cover the path, the shortest first and the path
// itself last.
func (p Path) Prefixes() iter.Seq[Path] {
	return func(yield func(Path) bool) {
		for length := 1; length <= len(p.steps); length++ {
			if !yield(Path{steps: p.steps[:length:length]}) {
				return
			}
		}
	}
}

// hasIndex reports whether the path names one element of a list by its place.
func (p Path) hasIndex() bool {
	return len(p.steps) > 0 && p.steps[len(p.steps)-1].kind == one
}
