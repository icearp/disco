package redact

import (
	"errors"
	"fmt"
	"sync"

	"github.com/betterleaks/betterleaks/detect"
	"github.com/pkoukk/tiktoken-go"
)

// A Scanner finds secrets in text. One Scanner serves several goroutines at once, and
// so do several Scanners. Its zero value is not usable: NewScanner makes one.
type Scanner struct {
	detector *detect.Detector
}

// A Finding is one secret that a rule of the scanner matched.
type Finding struct {
	// Rule is the rule's ID in the scanner's ruleset, such as "github-pat".
	Rule string
	// Secret is the secret as it stands in the text.
	Secret string
}

// NewScanner returns a scanner that holds the rules Betterleaks ships. It fails with
// ErrNoTokenizer when the tokenizer of Betterleaks does not load.
//
// Not every fault comes back as the error. Where the validation expressions or the
// filters of those rules do not compile, or the runtime that evaluates them cannot be
// made, Betterleaks logs the fault and ends the process.
func NewScanner() (*Scanner, error) {
	detector, err := detect.NewDetectorDefaultConfig()
	if err != nil {
		return nil, fmt.Errorf("redact: load the rules that Betterleaks ships: %w", err)
	}
	// Betterleaks leaves out a match on a line that holds "gitleaks:allow" or
	// "betterleaks:allow". That is for source code, where a person marks a known match.
	// Here the text is a provider's answer, and nothing in it may hide a secret.
	detector.IgnoreGitleaksAllow = true
	if err := loadTokenizer(detector.Tokenizer); err != nil {
		return nil, err
	}
	return &Scanner{detector: detector}, nil
}

// ErrNoTokenizer says that Betterleaks could not load the tokenizer that the filters of
// its rules use.
var ErrNoTokenizer = errors.New("redact: the tokenizer of Betterleaks did not load")

// tokenizerLoading is held while a detector loads its tokenizer.
//
//nolint:gochecknoglobals // it guards a package-level variable of a library, which every detector in the process sets
var tokenizerLoading sync.Mutex

// loadTokenizer calls load, which makes a detector load its tokenizer and returns it,
// or nil when it did not load. It does so under the lock that every call of
// loadTokenizer takes. Left alone, a detector loads its tokenizer at the first match of
// a rule whose filter uses it, and first sets a package-level variable of the
// tokenizer's library, with no lock. Two detectors that reach that point in two
// goroutines race. Loading here leaves no detector that has still to set the variable.
func loadTokenizer(load func() *tiktoken.Tiktoken) error {
	tokenizerLoading.Lock()
	defer tokenizerLoading.Unlock()
	if load() == nil {
		return fmt.Errorf("%w: Betterleaks logged the cause; the tokenizer's data is built into disco, so this is a fault in disco and not in how it was run", ErrNoTokenizer)
	}
	return nil
}

// Find returns the secrets that the rules match in text, and nil when they match none.
func (s *Scanner) Find(text string) []Finding {
	matches := s.detector.DetectString(text)
	if len(matches) == 0 {
		return nil
	}
	found := make([]Finding, len(matches))
	for i, match := range matches {
		found[i] = Finding{Rule: match.RuleID, Secret: match.Secret}
	}
	return found
}
