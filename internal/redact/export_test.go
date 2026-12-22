package redact

import "github.com/pkoukk/tiktoken-go"

// LoadTokenizer is loadTokenizer, for the test of a tokenizer that does not load: the
// tokenizer of Betterleaks reads data that is built into the binary, so no test can
// make the real one fail.
func LoadTokenizer(load func() *tiktoken.Tiktoken) error {
	return loadTokenizer(load)
}
