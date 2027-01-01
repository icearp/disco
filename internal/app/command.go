package app

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// StartCommand returns the command that starts a new scan of the plugin with the
// request, ready to run in a shell. It is the line for the message of a scan that was
// cut short. It has the flags that the request holds, and then the flags given as more,
// each a word of the command line.
func StartCommand(key string, request Request, more ...string) string {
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
	for _, word := range more {
		words = append(words, shellWord(word))
	}
	return strings.Join(words, " ")
}

// CommandLine returns a disco command with its words, ready to run in a shell.
func CommandLine(words ...string) string {
	line := []string{"disco"}
	for _, word := range words {
		line = append(line, shellWord(word))
	}
	return strings.Join(line, " ")
}

// shellWord returns a word as a POSIX shell reads it back: as it is when every
// character is safe there, and in single quotes otherwise. Control characters are left
// out.
func shellWord(word string) string {
	word = Printable(word)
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

// Printable returns text with its control characters left out, so that text from an
// account cannot move the cursor or change colours where it is printed.
func Printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
}
