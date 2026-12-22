package redact

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// checksumPrefix is the fixed text that the hash of a checksum starts with. The design,
// under "Change detection rules", says why the prefix is one and the same everywhere.
const checksumPrefix = "disco redaction checksum 1\n"

// declaredRule is the rule part of the marker of a value at a path that a plugin
// declares secret. No rule of the scanner may have it as its ID.
const declaredRule = "declared"

var (
	// markerForm matches a text with the form of a marker, and takes its rule part.
	markerForm = regexp.MustCompile(`\[redacted:([A-Za-z0-9._-]+):[0-9a-f]{2}\]`)
	// ruleForm matches a rule's ID that the rule part of a marker can hold.
	ruleForm = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// marker returns the text that stands in place of a secret: the ID of the rule that
// found it and the first 8 bits of SHA-256 over checksumPrefix and the secret, as
// [redacted:<rule>:<two hex digits>].
func marker(rule, secret string) string {
	sum := sha256.Sum256([]byte(checksumPrefix + secret))
	return "[redacted:" + rule + ":" + hex.EncodeToString(sum[:1]) + "]"
}

// markersIn returns where the markers stand in text, each as its start and its end. A
// text with the form of a marker counts as one only when its rule part is the ID of a
// rule of the scanner, or declaredRule. So nothing but such an ID and two hex digits
// can stand inside a marker, and a secret written into that form is still scanned.
func (s *Scanner) markersIn(text string) [][2]int {
	var found [][2]int
	for _, at := range markerForm.FindAllStringSubmatchIndex(text, -1) {
		if rule := text[at[2]:at[3]]; rule == declaredRule || s.rules[rule] {
			found = append(found, [2]int{at[0], at[1]})
		}
	}
	return found
}

// withoutRules returns text with the rule part of each of its markers written over by
// the letters of declaredRule, at the same length. A rule's ID may hold a word that
// another rule reads as a keyword, such as "password", and what follows the marker
// would then be taken for a secret.
func withoutRules(text string, markers [][2]int) string {
	const before, after = len("[redacted:"), len(":00]")
	neutral := []byte(text)
	for _, at := range markers {
		rule := neutral[at[0]+before : at[1]-after]
		copy(rule, strings.Repeat(declaredRule, len(rule)/len(declaredRule)+1))
	}
	return string(neutral)
}
