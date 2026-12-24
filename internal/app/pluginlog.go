package app

import (
	"bytes"
	"log/slog"
	"regexp"
	"strings"
	"unicode"
)

// maxLogLine is how long a line of a plugin's stderr may be to reach the log.
const maxLogLine = 64 << 10

// pluginLog writes what a plugin writes to stderr to the log, a line at a time, each
// once it has passed the redactor. A redactor sees each line alone, so it cannot find a
// secret that runs over several lines, or that a rule knows only by a line near it.
//
// One goroutine writes to it. end is called once, after that has ended.
type pluginLog struct {
	log    *slog.Logger
	redact func(name, text string) string

	line []byte
	// long says that the line under way has passed maxLogLine and is being dropped.
	long bool
}

// Write takes what the plugin wrote. It never fails.
func (l *pluginLog) Write(text []byte) (int, error) {
	taken := len(text)
	for {
		part, rest, ended := bytes.Cut(text, []byte{'\n'})
		l.add(part)
		if !ended {
			return taken, nil
		}
		l.flush()
		text = rest
	}
}

// add adds to the line under way. A line that grows too long is dropped whole: what is
// kept of a line that is cut could be a part of a secret, which no rule would find.
func (l *pluginLog) add(part []byte) {
	if l.long || len(l.line)+len(part) > maxLogLine {
		l.long, l.line = true, nil
		return
	}
	l.line = append(l.line, part...)
}

// end ends the log of a plugin that ended with the error, or with none. What a plugin that ended well
// wrote after its last line break is its last line. After any other end it can be a line
// that was cut, and it is dropped for the reason that add gives.
func (l *pluginLog) end(ending error) {
	if ending != nil && !l.long && len(l.line) > 0 {
		l.log.Warn("the plugin did not finish its last line, and it was left out")
		l.line = nil
	}
	l.flush()
}

// flush ends the line under way.
func (l *pluginLog) flush() {
	switch {
	case l.long:
		l.log.Warn("the plugin wrote a line that is too long for the log, and it was left out", "limitBytes", maxLogLine)
	case len(l.line) > 0:
		l.log.Warn(readable(string(l.line), l.redact))
	}
	l.line, l.long = l.line[:0], false
}

// escapeSequence is what a program writes to colour a terminal, to move its cursor, to
// set its title or to make a link: ECMA-48's control sequences, in both their forms, its
// control strings, and the escapes of two characters.
var escapeSequence = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]|\x1b[\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\|$)|\x1b[ -/]*[0-~]`)

// readable returns what a person would read of a text that a program wrote for a
// terminal, with its secrets replaced. Escape sequences are taken out, and any other
// control character becomes a space.
//
// It redacts twice. A sequence can part a secret from the word beside it, and without it
// the two are one word that no rule knows. It can also stand inside a secret, which no
// rule knows with it. Limit: a secret with a sequence inside it stays
// where a rule needs more than its form: a word's end that a second sequence marked, or
// another secret beside it.
func readable(text string, redact func(name, text string) string) string {
	const parted = "\f" // a space to the rules, and no other is left in the text
	spaced := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\x1b' && r != '\u009b' && r != '\a' {
			return ' '
		}
		return r
	}, text)
	spaced = escapeSequence.ReplaceAllString(spaced, parted)
	joined := strings.ReplaceAll(redact("", spaced), parted, "")
	return redact("", Printable(joined))
}
