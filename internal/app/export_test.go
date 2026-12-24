package app

import (
	"strconv"

	"github.com/icearp/disco/internal/store"
)

// ContractMajor is contractMajor as text, for the test that compares it with go.mod.
func ContractMajor() string { return strconv.Itoa(contractMajor) }

// CheckContract is Plugins.checkContract, for a core that speaks another major number than this
// one does.
func CheckContract(key, stated string, own uint64) error {
	return Plugins{}.checkContract(key, stated, own)
}

// Readable is readable, which a plugin's stderr goes through line by line.
func Readable(text string, redact func(name, text string) string) string {
	return readable(text, redact)
}

// Redacting returns how a Database redacts what it holds with the rules.
func Redacting(rules *Rules) store.Redacting { return redacting(rules) }
