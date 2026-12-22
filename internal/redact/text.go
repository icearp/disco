package redact

import (
	"cmp"
	"slices"
	"strings"
)

// Redact returns text with each secret that the rules find in it replaced by a marker.
// name is the name the text stands under in its record: a member's name, or a tag's
// key. The scanner sees the name beside the text, because many rules tell a secret by
// the name it is given. A name that ends like an identifier's is left out: see
// namesAnIdentifier.
//
// A marker already in text is kept as it is. Redact goes on until the rules find
// nothing more outside the markers, so redacting its result again changes nothing. It
// ends, because each pass that changes the text leaves less of it outside a marker.
func (s *Scanner) Redact(name, text string) string {
	for {
		redacted, changed := s.redactOnce(name, text)
		if !changed {
			return text
		}
		text = redacted
	}
}

// redactOnce scans text once and returns it with what the rules found replaced, and
// whether that changed it.
func (s *Scanner) redactOnce(name, text string) (redacted string, changed bool) {
	markers := s.markersIn(text)
	// The scanner is shown neutral, which is as long as text and differs from it only
	// inside the markers, so a place in the one is the same place in the other.
	neutral := withoutRules(text, markers)
	found := s.findUnder(name, neutral)
	if len(found) == 0 {
		return text, false
	}
	secrets, ok := spansOf(neutral, found)
	if !ok {
		// A rule matched and what it took for the secret is not in the text as it
		// stands: it reaches into the name, or the scanner changed it. The secret is
		// somewhere in the text, so all of it goes.
		secrets = []span{{start: 0, end: len(text), rule: found[0].Rule}}
	}
	secrets = outside(secrets, markers)
	if len(secrets) == 0 {
		return text, false
	}
	var out strings.Builder
	rest := 0
	for _, secret := range secrets {
		out.WriteString(text[rest:secret.start])
		out.WriteString(marker(secret.rule, text[secret.start:secret.end]))
		rest = secret.end
	}
	out.WriteString(text[rest:])
	return out.String(), true
}

// findUnder returns what the rules find in text under name, without what they find in
// the name alone.
//
// Under a name the scanner is shown the text twice. As name=text, because rules read a
// longer text line by line. And as name="text" on one line, because a rule that knows
// the name reads a value without quotes only up to a space, a quote, a comma or a
// semicolon. Of the second, only a match on the whole text counts: a rule can read past
// the end of a line there, and the first form finds what is in a part of the text.
func (s *Scanner) findUnder(name, text string) []Finding {
	if name == "" || namesAnIdentifier(name) {
		return s.Find(text)
	}
	found := s.Find(name + "=" + text)
	whole := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`).Replace(text)
	for _, finding := range s.Find(name + `="` + whole + `"`) {
		if finding.Secret == whole {
			found = append(found, Finding{Rule: finding.Rule, Secret: text})
		}
	}
	return inTheText(found, name, text)
}

// inTheText returns the findings without those whose secret lies in the name the
// scanner was shown and nowhere in the text. A name is never changed, so such a
// finding leaves nothing to replace.
func inTheText(found []Finding, shown, text string) []Finding {
	return slices.DeleteFunc(found, func(finding Finding) bool {
		return strings.Contains(shown, finding.Secret) && !strings.Contains(text, finding.Secret)
	})
}

// namesAnIdentifier reports whether a name ends in Id, ID, Ids, Arn, ARN or Arns. The
// value under such a name is scanned without the name: a token that its own form gives
// away is still found, and a random-looking identifier is not taken for a secret
// because its name holds a word like "Key".
func namesAnIdentifier(name string) bool {
	for _, ending := range []string{"Id", "ID", "Ids", "Arn", "ARN", "Arns"} {
		if strings.HasSuffix(name, ending) {
			return true
		}
	}
	return false
}

// span is a stretch of a text, from start up to end, and the rule that the marker in
// its place names.
type span struct {
	start, end int
	rule       string
}

// spansOf returns the stretches of text that the findings' secrets cover, in order,
// with stretches that overlap joined into one. It reports false when a finding's secret
// is empty or is not in text.
func spansOf(text string, found []Finding) ([]span, bool) {
	var all []span
	// The scanner names a repeated secret once for each place, and each naming stands for
	// every place, so one is enough.
	looked := map[Finding]bool{}
	for _, finding := range found {
		if looked[finding] {
			continue
		}
		looked[finding] = true
		in := occurrences(text, finding)
		if len(in) == 0 {
			return nil, false
		}
		all = append(all, in...)
	}
	// The earliest first, and of two that start together the longer, so that a joined
	// stretch carries the rule of the secret that opens it.
	slices.SortFunc(all, func(a, b span) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end), cmp.Compare(a.rule, b.rule))
	})
	joined := all[:1]
	for _, next := range all[1:] {
		last := &joined[len(joined)-1]
		if next.start >= last.end {
			joined = append(joined, next)
			continue
		}
		last.end = max(last.end, next.end)
	}
	return joined, true
}

// occurrences returns every place where a finding's secret stands in text, those that
// overlap one another too, and nil for an empty secret.
func occurrences(text string, finding Finding) []span {
	if finding.Secret == "" {
		return nil
	}
	var in []span
	for from := 0; ; {
		at := strings.Index(text[from:], finding.Secret)
		if at < 0 {
			return in
		}
		in = append(in, span{start: from + at, end: from + at + len(finding.Secret), rule: finding.Rule})
		from += at + 1
	}
}

// outside returns what is left of the stretches when the markers are cut out of them,
// and leaves out a stretch of which nothing is left. A marker holds a rule's ID and two
// hex digits and no secret, so it stays where a rule's match runs over it. Both lists
// are in order, and neither overlaps itself.
func outside(secrets []span, markers [][2]int) []span {
	var left []span
	for _, secret := range secrets {
		for _, kept := range markers {
			if kept[1] <= secret.start || kept[0] >= secret.end {
				continue
			}
			if kept[0] > secret.start {
				left = append(left, span{start: secret.start, end: kept[0], rule: secret.rule})
			}
			secret.start = kept[1]
		}
		if secret.start < secret.end {
			left = append(left, secret)
		}
	}
	return left
}
