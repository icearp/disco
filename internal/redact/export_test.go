package redact

import "github.com/pkoukk/tiktoken-go"

// LoadTokenizer is loadTokenizer, for the test of a tokenizer that does not load: the
// tokenizer of Betterleaks reads data that is built into the binary, so no test can
// make the real one fail.
func LoadTokenizer(load func() *tiktoken.Tiktoken) error {
	return loadTokenizer(load)
}

// ScannerThatFinds returns a scanner whose rules have the IDs given and match what find
// returns, for a test that needs a finding Betterleaks would not give. Each finding
// that find returns must name one of the IDs.
func ScannerThatFinds(find func(text string) []Finding, ids ...string) (*Scanner, error) {
	return newScanner(ids, find)
}
