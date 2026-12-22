package redact

import (
	"fmt"

	"github.com/betterleaks/betterleaks/detect"
)

// A Scanner finds secrets in text. One Scanner serves several goroutines at once. Its
// zero value is not usable: NewScanner makes one.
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

// NewScanner returns a scanner that holds the rules Betterleaks ships.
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
	return &Scanner{detector: detector}, nil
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
