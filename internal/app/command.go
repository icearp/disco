package app

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// startCommand returns the command that starts a new scan of the plugin with the
// request, ready to run in a shell.
func startCommand(key string, request Request) string {
	words := []string{"disco", "scan", "start", shellWord(key)}
	for _, flag := range []struct {
		name   string
		values []string
	}{
		{"sub-account", request.Only.SubAccounts},
		{"region", request.Only.Regions},
		{"service", request.Only.Services},
		{"resource-type", request.Only.ResourceTypes},
	} {
		for _, value := range flag.values {
			words = append(words, "--"+flag.name, shellWord(value))
		}
	}
	if request.Concurrency > 0 {
		words = append(words, "--concurrency", strconv.Itoa(request.Concurrency))
	}
	if request.UnitTimeout > 0 {
		words = append(words, "--unit-timeout", request.UnitTimeout.String())
	}
	for _, name := range slices.Sorted(maps.Keys(request.Options)) {
		words = append(words, "--"+shellWord(name), shellWord(request.Options[name]))
	}
	return strings.Join(words, " ")
}

// resumeCommand returns the command that resumes a scan with the concurrency and the
// unit time-out that a resume was given, ready to run in a shell. A resume that is
// run again without them would run as the scan began, and not as it was asked to.
func resumeCommand(scanId int64, pace Pace) string {
	words := []string{"disco", "scan", "resume", strconv.FormatInt(scanId, 10)}
	if pace.Concurrency != nil {
		words = append(words, "--concurrency", strconv.Itoa(*pace.Concurrency))
	}
	if pace.UnitTimeout != nil {
		words = append(words, "--unit-timeout", pace.UnitTimeout.String())
	}
	return strings.Join(words, " ")
}

// shellWord returns a word as a POSIX shell reads it back: as it is when every
// character is safe there, and in single quotes otherwise. Control characters are left
// out.
func shellWord(word string) string {
	word = printable(word)
	if word != "" && !strings.ContainsFunc(word, unsafeInShell) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// unsafeInShell reports whether a shell could read a character as more than itself.
// Quoting costs nothing, so only letters, digits and a few marks that no common shell
// reads specially are left bare.
func unsafeInShell(r rune) bool {
	if r >= unicode.MaxASCII {
		return true
	}
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_-./:@", r)
}

// printable returns text with its control characters left out, so that text from an
// account cannot move the cursor or change colours where it is printed.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
}
