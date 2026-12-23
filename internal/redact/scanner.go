package redact

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/betterleaks/betterleaks/config"
	"github.com/betterleaks/betterleaks/detect"
	"github.com/betterleaks/betterleaks/report"
	"github.com/pkoukk/tiktoken-go"
)

// A Scanner finds secrets in text. One Scanner serves several goroutines at once, and
// so do several Scanners. Its zero value is not usable: NewScanner makes one.
type Scanner struct {
	// find returns what the rules match in a text.
	find func(text string) []Finding
	// rules holds the ID of every rule that find can name.
	rules map[string]bool
	// rulesSHA256 is what RulesSHA256 returns.
	rulesSHA256 string
}

// logicVersion is the number of the way in which the core uses the rules. Raise it with
// each change, here or in canon.Rewrite, that has the redactor replace something else,
// or by another marker. No test can tell that it was forgotten.
const logicVersion = 1

// betterleaksVersion is the version of Betterleaks in go.mod, whose code runs the
// rules. A test holds the two together.
const betterleaksVersion = "v1.10.1"

// ErrRuleID says that a rule of the scanner has an ID that cannot stand in a redaction
// marker, or the ID that marks a path a plugin declares secret.
var ErrRuleID = errors.New("redact: a rule's ID cannot stand in a redaction marker")

// A Finding is one secret that a rule of the scanner matched.
type Finding struct {
	// Rule is the rule's ID in the scanner's ruleset, such as "github-pat".
	Rule string
	// Secret is the secret as it stands in the text.
	Secret string
}

// NewScanner returns a scanner that holds the rules Betterleaks ships. It fails with
// ErrNoTokenizer when the tokenizer of Betterleaks does not load, and with ErrRuleID
// when one of those rules has an ID that a redaction marker cannot hold.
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
	if err = loadTokenizer(detector.Tokenizer); err != nil {
		return nil, err
	}
	scanner, err := newScanner(slices.Collect(maps.Keys(detector.Config.Rules)), func(text string) []Finding {
		return findings(detector.DetectString(text))
	})
	if err != nil {
		return nil, err
	}
	scanner.rulesSHA256 = sha256Of(config.DefaultConfig)
	return scanner, nil
}

// sha256Of returns the SHA-256 that tells rules, given as their text, and the code that
// applies them from any other.
func sha256Of(rules string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "disco redaction rules %d\n%s\n%s", logicVersion, betterleaksVersion, rules))
	return hex.EncodeToString(sum[:])
}

// RulesSHA256 returns a SHA-256, in hexadecimal, over the text of the scanner's rules,
// the version of Betterleaks and the number of the core's own logic. It does not cover
// the modules that Betterleaks uses, such as its tokenizer, nor the paths that a plugin
// declares secret.
func (s *Scanner) RulesSHA256() string { return s.rulesSHA256 }

// newScanner returns a scanner whose rules have the IDs given and match what find
// returns. It fails with ErrRuleID for an ID that a marker cannot hold or that a marker
// uses for a declared path: a marker with such an ID could not be told from other text.
func newScanner(ids []string, find func(text string) []Finding) (*Scanner, error) {
	rules := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == declaredRule || !ruleForm.MatchString(id) {
			return nil, fmt.Errorf("%w: the rule %q; the rules are built into disco, so this is a fault in disco and not in how it was run", ErrRuleID, id)
		}
		rules[id] = true
	}
	return &Scanner{find: find, rules: rules}, nil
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
	return s.find(text)
}

// findings returns Betterleaks' matches as findings, and nil for none.
func findings(matches []report.Finding) []Finding {
	if len(matches) == 0 {
		return nil
	}
	found := make([]Finding, len(matches))
	for i, match := range matches {
		found[i] = Finding{Rule: match.RuleID, Secret: match.Secret}
	}
	return found
}
